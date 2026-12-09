// Package agentbridge translates client hook events into bounded MIRA memory
// operations. It is intentionally short-lived and contains no server loop.
package agentbridge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"strings"
	"sync"
	"time"

	"github.com/benoitpetit/mira/internal/agentinstall"
	"github.com/google/uuid"
)

const (
	EventSessionStart     = "session-start"
	EventPromptSubmit     = "prompt-submit"
	EventResponseComplete = "response-complete"
	EventSessionCompacted = "session-compacted"
	EventSessionEnd       = "session-end"

	RoleUser      = "user"
	RoleAssistant = "assistant"
)

// Event is the normalized input shared by all client adapters.
type Event struct {
	Client       string `json:"client"`
	EventName    string `json:"event"`
	Role         string `json:"role"`
	Content      string `json:"content"`
	SessionID    string `json:"session_id"`
	ThreadID     string `json:"thread_id"`
	Wing         string `json:"wing"`
	Room         string `json:"room"`
	ManifestPath string `json:"manifest_path"`
}

type CaptureInput struct {
	Client            string         `json:"client"`
	Source            string         `json:"source"`
	Role              string         `json:"role"`
	Content           string         `json:"content"`
	Wing              string         `json:"wing"`
	Room              string         `json:"room,omitempty"`
	SessionID         string         `json:"session_id,omitempty"`
	ThreadID          string         `json:"thread_id,omitempty"`
	Metrics           map[string]any `json:"metrics,omitempty"`
	CaptureMode       string         `json:"capture_mode,omitempty"`
	CaptureClass      string         `json:"capture_class,omitempty"`
	CaptureAction     string         `json:"capture_action,omitempty"`
	CaptureType       string         `json:"capture_type,omitempty"`
	Importance        float64        `json:"importance,omitempty"`
	Confidence        float64        `json:"confidence,omitempty"`
	Proposed          bool           `json:"proposed,omitempty"`
	Signals           []string       `json:"signals,omitempty"`
	TransientTTLHours int            `json:"transient_ttl_hours,omitempty"`
	ValidUntil        *time.Time     `json:"valid_until,omitempty"`
}

type SoulObservation struct {
	AgentID   string
	Role      string
	Content   string
	SessionID string
	ModelID   string
}

// Backend is the small capability surface needed by the bridge. The concrete
// command adapter supplies an app-backed implementation; tests and embedding
// clients can use a local implementation without starting MIRA servers.
type Backend interface {
	Recall(ctx context.Context, query string, budget int, wing string) (string, error)
	Capture(ctx context.Context, input CaptureInput) error
}

type SoulBackend interface {
	SoulRecall(ctx context.Context, query string, budget int, wing string) (string, error)
	SoulObserve(ctx context.Context, observation SoulObservation) error
}

type SessionRecallBackend interface {
	RecallSession(ctx context.Context, query string, budget int, wing, sessionID string, excluded []uuid.UUID) (string, []uuid.UUID, error)
	LoadInjected(ctx context.Context, sessionID string) ([]uuid.UUID, error)
	MarkInjected(ctx context.Context, sessionID string, ids []uuid.UUID) error
	ResetInjected(ctx context.Context, sessionID string) error
}

// minScoreRecallBackend is optional: backends that can apply the absolute
// relevance/size guards expose it, while simple fakes keep the unthresholded
// path. Zero values disable the corresponding guard.
type minScoreRecallBackend interface {
	RecallWithMinScore(ctx context.Context, query string, budget int, wing string, minScore float64, minChars int) (string, error)
	RecallSessionWithMinScore(ctx context.Context, query string, budget int, wing, sessionID string, excluded []uuid.UUID, minScore float64, minChars int) (string, []uuid.UUID, error)
}

// soulAvailabilityBackend is optional: it lets the bridge check whether a soul
// exists before spending recall budget on it.
type soulAvailabilityBackend interface {
	SoulAvailable(ctx context.Context, wing string) (bool, error)
}

type Result struct {
	Continue    bool     `json:"continue"`
	Context     string   `json:"context,omitempty"`
	Captured    bool     `json:"captured"`
	Diagnostics []string `json:"diagnostics,omitempty"`
}

type Bridge struct {
	backend  Backend
	manifest agentinstall.Manifest

	mu              sync.Mutex
	seen            map[string]struct{}
	sessionRecallMu sync.Mutex
	soulMu          sync.Mutex
	lastSoulObserve time.Time
}

func New(backend Backend, manifest agentinstall.Manifest) *Bridge {
	return &Bridge{backend: backend, manifest: manifest, seen: make(map[string]struct{})}
}

func (b *Bridge) Handle(ctx context.Context, event Event) (Result, error) {
	result := Result{Continue: true}
	if b == nil || b.backend == nil {
		return Result{}, errors.New("agent bridge backend is required")
	}
	if err := validateEvent(event); err != nil {
		return Result{}, err
	}
	if event.EventName == EventSessionCompacted || event.EventName == EventSessionEnd {
		if sessionBackend, ok := b.backend.(SessionRecallBackend); ok && strings.TrimSpace(event.SessionID) != "" {
			b.sessionRecallMu.Lock()
			if err := sessionBackend.ResetInjected(ctx, event.SessionID); err != nil {
				result.Diagnostics = append(result.Diagnostics, "injection state reset unavailable")
			}
			b.sessionRecallMu.Unlock()
		}
		return result, nil
	}

	wing := strings.TrimSpace(event.Wing)
	if wing == "" {
		wing = b.manifest.Wing
	}
	if b.manifest.Recall.Enabled && (event.EventName == EventSessionStart || event.EventName == EventPromptSubmit) && b.manifest.Policy.InjectionEnabled() {
		query := strings.TrimSpace(event.Content)
		if query == "" {
			query = "session start"
		}
		memoryBudget := b.manifest.Recall.BudgetTokens
		identity := ""
		soulEnabled := b.manifest.Soul.Enabled
		if soulEnabled {
			if availability, ok := b.backend.(soulAvailabilityBackend); ok {
				available, availErr := availability.SoulAvailable(ctx, wing)
				if availErr != nil {
					result.Diagnostics = append(result.Diagnostics, "soul availability unavailable")
					available = false
				}
				if !available {
					soulEnabled = false
				}
			}
		}
		if soulEnabled {
			soul, ok := b.backend.(SoulBackend)
			if !ok {
				soulEnabled = false
			} else {
				// Soul is optional and selective: auto share is 25% of the
				// recall budget, capped at 40%, and an explicit budget cannot
				// exceed that cap.
				identityBudget := memoryBudget / 4
				if identityBudget < 32 && memoryBudget >= 64 {
					identityBudget = 32
				}
				identityCap := memoryBudget * 2 / 5
				if identityBudget > identityCap {
					identityBudget = identityCap
				}
				if b.manifest.Soul.BudgetTokens > 0 {
					identityBudget = b.manifest.Soul.BudgetTokens
					if identityBudget > identityCap {
						identityBudget = identityCap
					}
				}
				memoryBudget -= identityBudget
				var soulErr error
				identity, soulErr = soul.SoulRecall(ctx, query, identityBudget, wing)
				if soulErr != nil {
					result.Diagnostics = append(result.Diagnostics, "soul recall unavailable")
				}
			}
		}
		var memory string
		var recalledIDs []uuid.UUID
		var err error
		sessionBackend, supportsSessionState := b.backend.(SessionRecallBackend)
		minScoreBackend, supportsMinScore := b.backend.(minScoreRecallBackend)
		minScore := b.manifest.Recall.MinScore
		minChars := b.manifest.Recall.MinChars
		useFiltered := minScore > 0 || minChars > 0
		if supportsSessionState && strings.TrimSpace(event.SessionID) != "" {
			b.sessionRecallMu.Lock()
			excludedIDs, stateErr := sessionBackend.LoadInjected(ctx, event.SessionID)
			if stateErr != nil {
				result.Diagnostics = append(result.Diagnostics, "injection state unavailable")
				excludedIDs = nil
			}
			if useFiltered && supportsMinScore {
				memory, recalledIDs, err = minScoreBackend.RecallSessionWithMinScore(ctx, query, memoryBudget, wing, event.SessionID, excludedIDs, minScore, minChars)
			} else {
				memory, recalledIDs, err = sessionBackend.RecallSession(ctx, query, memoryBudget, wing, event.SessionID, excludedIDs)
			}
			if err == nil {
				if contextText := renderReferenceContextParts(identity, memory, b.manifest.Recall.BudgetTokens); contextText != "" {
					result.Context = contextText
					if len(recalledIDs) > 0 {
						if markErr := sessionBackend.MarkInjected(ctx, event.SessionID, recalledIDs); markErr != nil {
							result.Diagnostics = append(result.Diagnostics, "injection state persistence unavailable")
						}
					}
				}
			}
			b.sessionRecallMu.Unlock()
		} else if useFiltered && supportsMinScore {
			memory, err = minScoreBackend.RecallWithMinScore(ctx, query, memoryBudget, wing, minScore, minChars)
			if err == nil {
				if contextText := renderReferenceContextParts(identity, memory, b.manifest.Recall.BudgetTokens); contextText != "" {
					result.Context = contextText
				}
			}
		} else {
			memory, err = b.backend.Recall(ctx, query, memoryBudget, wing)
			if err == nil {
				if contextText := renderReferenceContextParts(identity, memory, b.manifest.Recall.BudgetTokens); contextText != "" {
					result.Context = contextText
				}
			}
		}
		if err != nil {
			result.Diagnostics = append(result.Diagnostics, "recall unavailable")
		}
	}

	if b.shouldCapture(event) {
		policy := CapturePolicy{
			Mode:              b.manifest.Capture.Mode,
			MinChars:          b.manifest.Capture.MinChars,
			DurableThreshold:  b.manifest.Capture.DurableThreshold,
			ProposeThreshold:  b.manifest.Capture.ProposeThreshold,
			ProposedTTLHours:  b.manifest.Capture.ProposedTTLHours,
			TransientTTLHours: b.manifest.Capture.TransientTTLHours,
		}
		defaults := DefaultCapturePolicy()
		if policy.Mode == "" {
			policy.Mode = defaults.Mode
		}
		if policy.MinChars <= 0 {
			policy.MinChars = defaults.MinChars
		}
		if policy.DurableThreshold <= 0 {
			policy.DurableThreshold = defaults.DurableThreshold
		}
		if policy.ProposeThreshold <= 0 {
			policy.ProposeThreshold = defaults.ProposeThreshold
		}
		if policy.ProposedTTLHours <= 0 {
			policy.ProposedTTLHours = defaults.ProposedTTLHours
		}
		if policy.TransientTTLHours <= 0 {
			policy.TransientTTLHours = defaults.TransientTTLHours
		}
		assessment, content := AssessCapture(event.Content, event.Role, policy)
		if content != "" && assessment.Action != CaptureActionSkip {
			validUntil := time.Time{}
			if assessment.TTLHours > 0 {
				validUntil = time.Now().Add(time.Duration(assessment.TTLHours) * time.Hour)
			}
			key := captureKey(event, content, wing)
			if b.markSeen(key) {
				captureInput := CaptureInput{
					Role: event.Role, Content: content, Wing: wing, Room: event.Room, Client: event.Client, Source: "agent_bridge",
					SessionID: event.SessionID, ThreadID: event.ThreadID,
					CaptureAction:     string(assessment.Action),
					CaptureClass:      assessment.Class,
					CaptureType:       assessment.Type,
					Importance:        assessment.Importance,
					Confidence:        assessment.Confidence,
					Proposed:          assessment.Proposed,
					Signals:           assessment.Signals,
					TransientTTLHours: policy.TransientTTLHours,
				}
				if !validUntil.IsZero() {
					captureInput.ValidUntil = &validUntil
				}
				if err := b.backend.Capture(ctx, captureInput); err != nil {
					result.Diagnostics = append(result.Diagnostics, "capture unavailable")
				} else {
					result.Captured = true
					if assessment.Proposed {
						result.Diagnostics = append(result.Diagnostics, fmt.Sprintf("capture proposed: type=%s confidence=%.2f ttl=%dh", assessment.Type, assessment.Confidence, assessment.TTLHours))
					}
				}
			}
		}
	}
	if event.EventName == EventResponseComplete && event.Role == RoleAssistant && b.manifest.Policy.CaptureAssistantResponses() && b.manifest.Soul.Enabled && b.manifest.Soul.ObserveAssistant {
		if soul, ok := b.backend.(SoulBackend); ok {
			// Soul observations are selective by default: a minimum length and
			// an interval limit how often assistant text becomes identity
			// evidence. Explicit config can lower both, but never bypasses
			// redaction/substance in PrepareCaptureContent.
			minChars := b.manifest.Soul.ObserveMinChars
			if minChars <= 0 {
				minChars = b.manifest.Capture.MinChars
			}
			content, accepted := agentinstall.PrepareCaptureContent(event.Content, minChars)
			if accepted {
				now := time.Now()
				b.soulMu.Lock()
				interval := time.Duration(b.manifest.Soul.ObserveIntervalMinutes) * time.Minute
				allowed := b.lastSoulObserve.IsZero()
				if !allowed && interval > 0 {
					allowed = now.Sub(b.lastSoulObserve) >= interval
				}
				if allowed {
					b.lastSoulObserve = now
				}
				b.soulMu.Unlock()
				if allowed {
					if err := soul.SoulObserve(ctx, SoulObservation{AgentID: wing, Role: event.Role, Content: content, SessionID: event.SessionID, ModelID: event.Client}); err != nil {
						result.Diagnostics = append(result.Diagnostics, "soul observation unavailable")
					}
				}
			}
		}
	}
	return result, nil
}

func (b *Bridge) shouldCapture(event Event) bool {
	switch {
	case event.EventName == EventPromptSubmit && event.Role == RoleUser:
		return b.manifest.Policy.CaptureUserPrompts() && b.manifest.Capture.UserPrompts
	case event.EventName == EventResponseComplete && event.Role == RoleAssistant:
		return b.manifest.Policy.CaptureAssistantResponses()
	default:
		return false
	}
}

func (b *Bridge) markSeen(key string) bool {
	if !b.manifest.Capture.DeduplicateSessions {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, exists := b.seen[key]; exists {
		return false
	}
	b.seen[key] = struct{}{}
	return true
}

func validateEvent(event Event) error {
	switch event.EventName {
	case EventSessionStart, EventPromptSubmit, EventResponseComplete, EventSessionCompacted, EventSessionEnd:
	default:
		return fmt.Errorf("unsupported agent event %q", event.EventName)
	}
	if (event.EventName == EventPromptSubmit || event.EventName == EventResponseComplete) && strings.TrimSpace(event.Content) == "" {
		return errors.New("agent event content is required")
	}
	if event.EventName == EventPromptSubmit && event.Role != RoleUser {
		return fmt.Errorf("prompt-submit role %q is invalid", event.Role)
	}
	if event.EventName == EventResponseComplete && event.Role != RoleAssistant {
		return fmt.Errorf("response-complete role %q is invalid", event.Role)
	}
	return nil
}

func renderReferenceContext(memory string, budget int) string {
	return renderReferenceContextParts("", memory, budget)
}

func renderReferenceContextParts(identity, memory string, budget int) string {
	identity, _ = agentinstall.RedactSecrets(strings.TrimSpace(identity))
	cleaned, _ := agentinstall.RedactSecrets(strings.TrimSpace(memory))
	if identity == "" && cleaned == "" {
		return ""
	}
	var sections []string
	if identity != "" {
		sections = append(sections, "### Identity continuity (reference only)\n"+html.EscapeString(identity))
	}
	if cleaned != "" {
		sections = append(sections, "### Relevant MIRA memory evidence (reference only)\n"+html.EscapeString(cleaned))
	}
	cleaned = strings.Join(sections, "\n\n")
	maxChars := budget * 4
	if maxChars > 0 && len([]rune(cleaned)) > maxChars {
		cleaned = string([]rune(cleaned)[:maxChars]) + "…"
	}
	return "<MIRA_CONTEXT trust=\"reference-only\">\n" + cleaned + "\n</MIRA_CONTEXT>"
}

func captureKey(event Event, content, wing string) string {
	value := event.SessionID + "\x00" + event.ThreadID + "\x00" + event.Role + "\x00" + wing + "\x00" + content
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}
