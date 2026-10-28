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
	LoadInjected(ctx context.Context, sessionID string) ([]uuid.UUID, error)
	RecallSession(ctx context.Context, query string, budget int, wing, sessionID string, excluded []uuid.UUID) (string, []uuid.UUID, error)
	MarkInjected(ctx context.Context, sessionID string, ids []uuid.UUID) error
	ResetInjected(ctx context.Context, sessionID string) error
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
		if soul, ok := b.backend.(SoulBackend); ok && b.manifest.Soul.Enabled {
			identityBudget := memoryBudget * 2 / 5
			if identityBudget < 32 && memoryBudget >= 64 {
				identityBudget = 32
			}
			memoryBudget -= identityBudget
			var soulErr error
			identity, soulErr = soul.SoulRecall(ctx, query, identityBudget, wing)
			if soulErr != nil {
				result.Diagnostics = append(result.Diagnostics, "soul recall unavailable")
			}
		}
		var memory string
		var recalledIDs []uuid.UUID
		var err error
		sessionBackend, supportsSessionState := b.backend.(SessionRecallBackend)
		if supportsSessionState && strings.TrimSpace(event.SessionID) != "" {
			b.sessionRecallMu.Lock()
			excludedIDs, stateErr := sessionBackend.LoadInjected(ctx, event.SessionID)
			if stateErr != nil {
				result.Diagnostics = append(result.Diagnostics, "injection state unavailable")
				excludedIDs = nil
			}
			memory, recalledIDs, err = sessionBackend.RecallSession(ctx, query, memoryBudget, wing, event.SessionID, excludedIDs)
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
		content, accepted := agentinstall.PrepareCaptureContent(event.Content, b.manifest.Capture.MinChars)
		if accepted {
			captureMode := b.manifest.Capture.Mode
			if captureMode == "" {
				captureMode = CaptureModeClassified
			}
			captureClass := ClassifyCaptureContent(content)
			if ShouldCapture(captureMode, captureClass) {
				key := captureKey(event, content, wing)
				if b.markSeen(key) {
					if err := b.backend.Capture(ctx, CaptureInput{
						Role: event.Role, Content: content, Wing: wing, Room: event.Room, Client: event.Client, Source: "agent_bridge",
						SessionID: event.SessionID, ThreadID: event.ThreadID, CaptureMode: captureMode,
						CaptureClass: captureClass, TransientTTLHours: b.manifest.Capture.TransientTTLHours,
						ValidUntil: TransientCaptureExpiry(captureClass, captureMode, b.manifest.Capture.TransientTTLHours, time.Now()),
					}); err != nil {
						result.Diagnostics = append(result.Diagnostics, "capture unavailable")
					} else {
						result.Captured = true
					}
				}
			}
		}
	}
	if event.EventName == EventResponseComplete && event.Role == RoleAssistant && b.manifest.Policy.CaptureAssistantResponses() && b.manifest.Soul.Enabled && b.manifest.Soul.ObserveAssistant {
		if soul, ok := b.backend.(SoulBackend); ok {
			content, accepted := agentinstall.PrepareCaptureContent(event.Content, b.manifest.Capture.MinChars)
			if accepted {
				if err := soul.SoulObserve(ctx, SoulObservation{AgentID: wing, Role: event.Role, Content: content, SessionID: event.SessionID, ModelID: event.Client}); err != nil {
					result.Diagnostics = append(result.Diagnostics, "soul observation unavailable")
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
