package agentbridge

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/benoitpetit/mira/internal/agentmemory"
	"github.com/benoitpetit/mira/internal/app"
	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/sharing"
	"github.com/benoitpetit/mira/internal/usecases/interactors"
	"github.com/google/uuid"
)

// MiraBackend adapts the existing use cases to the short-lived bridge. It
// deliberately uses the same recall and store paths as MCP and REST clients.
type MiraBackend struct {
	application *app.Application
	storeMemory *interactors.StoreMemory
}

func NewMiraBackend(application *app.Application) *MiraBackend {
	backend := &MiraBackend{application: application}
	if application != nil {
		backend.storeMemory = application.StoreMemoryUC()
	}
	return backend
}

func (b *MiraBackend) Recall(ctx context.Context, query string, budget int, wing string) (string, error) {
	shared, localBudget := b.recallPreferences(ctx, query, budget)
	wingRef := strings.TrimSpace(wing)
	out, err := b.application.RecallMemoryUC().Execute(ctx, interactors.RecallMemoryInput{
		Query: query, Budget: localBudget, Wing: &wingRef,
	})
	if err != nil {
		return "", err
	}
	parts := make([]string, 0, len(out.Memories))
	for _, memory := range out.Memories {
		if memory != nil && strings.TrimSpace(memory.Rendered) != "" {
			parts = append(parts, memory.Rendered)
		}
	}
	return joinRecallText(strings.Join(parts, "\n"), shared), nil
}

func (b *MiraBackend) recallPreferences(ctx context.Context, query string, budget int) (string, int) {
	if b == nil || b.application == nil {
		return "", budget
	}
	return recallSharedPreferences(ctx, b.application.SharingRouter(), query, budget)
}

func recallSharedPreferences(ctx context.Context, router *sharing.Router, query string, budget int) (string, int) {
	args := map[string]interface{}{
		"query": query, "budget": budget, "wing": "general", "kind": "user",
	}
	if router == nil {
		return "", budget
	}
	result, err := router.Recall(ctx, args)
	if err != nil {
		return "", budget
	}
	if result == nil {
		return "", budget
	}
	shared := sharing.Text(result)
	if shared == "" {
		return "", budget
	}
	return shared, router.LocalRecallBudget(args)
}

func joinRecallText(local, shared string) string {
	if local == "" {
		return shared
	}
	if shared == "" {
		return local
	}
	return local + "\n" + shared
}

func (b *MiraBackend) RecallWithMinScore(ctx context.Context, query string, budget int, wing string, minScore float64, minChars int) (string, error) {
	if b == nil || b.application == nil {
		return "", nil
	}
	shared, localBudget := b.recallPreferences(ctx, query, budget)
	wingRef := strings.TrimSpace(wing)
	out, err := b.application.RecallMemoryUC().Execute(ctx, interactors.RecallMemoryInput{
		Query: query, Budget: localBudget, Wing: &wingRef, MinScore: minScore, MinChars: minChars,
	})
	if err != nil {
		return "", err
	}
	parts := make([]string, 0, len(out.Memories))
	for _, memory := range out.Memories {
		if memory != nil && strings.TrimSpace(memory.Rendered) != "" {
			parts = append(parts, memory.Rendered)
		}
	}
	return joinRecallText(strings.Join(parts, "\n"), shared), nil
}

func (b *MiraBackend) RecallSession(ctx context.Context, query string, budget int, wing, sessionID string, excluded []uuid.UUID) (string, []uuid.UUID, error) {
	if b == nil || b.application == nil {
		return "", nil, nil
	}
	shared, localBudget := b.recallPreferences(ctx, query, budget)
	wingRef := strings.TrimSpace(wing)
	output, err := b.application.RecallMemoryUC().Execute(ctx, interactors.RecallMemoryInput{
		Query: query, Budget: localBudget, Wing: &wingRef, SessionID: &sessionID, ExcludeMemoryIDs: excluded,
	})
	if err != nil {
		return "", nil, err
	}
	parts := make([]string, 0, len(output.Memories))
	ids := make([]uuid.UUID, 0, len(output.Memories))
	for _, memory := range output.Memories {
		if memory == nil || strings.TrimSpace(memory.Rendered) == "" {
			continue
		}
		parts = append(parts, memory.Rendered)
		ids = append(ids, memory.CandidateID)
	}
	return joinRecallText(strings.Join(parts, "\n"), shared), ids, nil
}

func (b *MiraBackend) RecallSessionWithMinScore(ctx context.Context, query string, budget int, wing, sessionID string, excluded []uuid.UUID, minScore float64, minChars int) (string, []uuid.UUID, error) {
	if b == nil || b.application == nil {
		return "", nil, nil
	}
	shared, localBudget := b.recallPreferences(ctx, query, budget)
	wingRef := strings.TrimSpace(wing)
	sessionID = strings.TrimSpace(sessionID)
	out, err := b.application.RecallMemoryUC().Execute(ctx, interactors.RecallMemoryInput{
		Query: query, Budget: localBudget, Wing: &wingRef, SessionID: &sessionID,
		ExcludeMemoryIDs: excluded, MinScore: minScore, MinChars: minChars,
	})
	if err != nil {
		return "", nil, err
	}
	parts := make([]string, 0, len(out.Memories))
	ids := make([]uuid.UUID, 0, len(out.Memories))
	for _, memory := range out.Memories {
		if memory == nil || strings.TrimSpace(memory.Rendered) == "" {
			continue
		}
		parts = append(parts, memory.Rendered)
		ids = append(ids, memory.CandidateID)
	}
	return joinRecallText(strings.Join(parts, "\n"), shared), ids, nil
}

func (b *MiraBackend) LoadInjected(ctx context.Context, sessionID string) ([]uuid.UUID, error) {
	if b == nil || b.application == nil {
		return nil, nil
	}
	store := b.application.SessionInjectionStore()
	if store == nil {
		return nil, nil
	}
	return store.LoadInjected(ctx, sessionID)
}

func (b *MiraBackend) MarkInjected(ctx context.Context, sessionID string, ids []uuid.UUID) error {
	if b == nil || b.application == nil {
		return nil
	}
	store := b.application.SessionInjectionStore()
	if store == nil {
		return nil
	}
	return store.MarkInjected(ctx, sessionID, ids, time.Now().Add(b.application.SessionInjectionTTL()))
}

func (b *MiraBackend) ResetInjected(ctx context.Context, sessionID string) error {
	if b == nil || b.application == nil {
		return nil
	}
	store := b.application.SessionInjectionStore()
	if store == nil {
		return nil
	}
	return store.ResetInjected(ctx, sessionID)
}

func (b *MiraBackend) Capture(ctx context.Context, input CaptureInput) error {
	if input.Role != RoleUser && input.Role != RoleAssistant {
		return fmt.Errorf("invalid capture role %q", input.Role)
	}
	if b == nil || b.storeMemory == nil {
		return fmt.Errorf("MIRA capture backend is not configured")
	}
	if input.CaptureAction != "" {
		if input.CaptureAction == string(CaptureActionSkip) {
			return nil
		}
		class := input.CaptureClass
		if class == "" {
			class = ClassifyCaptureContent(input.Content)
		}
		validUntil := input.ValidUntil
		if validUntil == nil && input.CaptureAction != string(CaptureActionStoreDurable) {
			ttl := input.TransientTTLHours
			if ttl <= 0 {
				ttl = DefaultCapturePolicy().TransientTTLHours
			}
			validUntil = TransientCaptureExpiry(class, CaptureModeFull, ttl, time.Now())
		}
		return b.storeCapture(ctx, input, class, validUntil)
	}

	mode := input.CaptureMode
	if mode == "" {
		mode = CaptureModeClassified
	}
	class := input.CaptureClass
	if class == "" {
		class = ClassifyCaptureContent(input.Content)
	}
	if !ShouldCapture(mode, class) {
		return nil
	}
	validUntil := input.ValidUntil
	if validUntil == nil {
		validUntil = TransientCaptureExpiry(class, mode, input.TransientTTLHours, time.Now())
	}
	return b.storeCapture(ctx, input, class, validUntil)
}

// storeCapture writes a memory through the same StoreMemory use case as MCP,
// REST and the other agent entry points. The assessment fields are kept as
// metrics so capture decisions can be audited and evaluated later.
func (b *MiraBackend) storeCapture(ctx context.Context, input CaptureInput, class string, validUntil *time.Time) error {
	room := strings.TrimSpace(input.Room)
	source := strings.TrimSpace(input.Source)
	if source == "" {
		source = "agent_bridge"
	}
	var roomRef *string
	if room != "" {
		roomRef = &room
	}
	metrics := map[string]any{
		"source":        source,
		"role":          input.Role,
		"session_id":    input.SessionID,
		"thread_id":     input.ThreadID,
		"capture_class": class,
	}
	if input.CaptureAction != "" {
		metrics["capture_action"] = input.CaptureAction
	}
	if input.CaptureType != "" {
		metrics["capture_type"] = input.CaptureType
	}
	if input.Importance > 0 {
		metrics["importance"] = input.Importance
	}
	if input.Confidence > 0 {
		metrics["confidence"] = input.Confidence
	}
	if input.Proposed {
		metrics["proposed"] = true
	}
	if len(input.Signals) > 0 {
		metrics["signals"] = input.Signals
	}
	for key, value := range input.Metrics {
		metrics[key] = value
	}
	if strings.EqualFold(strings.TrimSpace(input.CaptureType), "preference") && b.application != nil {
		if router := b.application.SharingRouter(); router != nil {
			result, err := router.Store(ctx, map[string]interface{}{
				"content": input.Content, "wing": "general", "kind": "user", "type": "preference", "metrics": metrics,
			})
			if err != nil {
				return err
			}
			if result != nil {
				return nil
			}
		}
	}
	_, err := b.storeMemory.Execute(ctx, interactors.StoreMemoryInput{
		Content:    input.Content,
		Provenance: &entities.MemoryProvenance{Source: source, Role: input.Role, Client: input.Client, SessionID: input.SessionID},
		Wing:       input.Wing,
		Room:       roomRef,
		Metrics:    metrics,
		ValidUntil: validUntil,
	})
	return err
}

func (b *MiraBackend) SoulRecall(ctx context.Context, query string, budget int, wing string) (string, error) {
	if b != nil && b.application != nil {
		if router := b.application.SharingRouter(); router != nil {
			result, err := router.SoulRecall(ctx, map[string]interface{}{"context": query, "budget": budget})
			if err != nil || result != nil {
				return sharing.Text(result), err
			}
		}
	}
	runtime := b.application.AgentMemoryApplication()
	if runtime == nil {
		return "", nil
	}
	prompt, err := runtime.Recall(ctx, wing, query, budget)
	if err != nil {
		return "", err
	}
	return prompt.Content, nil
}

// SoulAvailable reports whether a soul snapshot exists for the wing. The
// bridge uses this to skip the optional identity block (and its budget) when
// there is nothing to recall, instead of spending a call on an empty soul.
func (b *MiraBackend) SoulAvailable(ctx context.Context, wing string) (bool, error) {
	if b == nil || b.application == nil {
		return false, nil
	}
	if router := b.application.SharingRouter(); router != nil && router.SoulEnabled() {
		return true, nil
	}
	runtime := b.application.AgentMemoryApplication()
	if runtime == nil {
		return false, nil
	}
	snapshot, err := runtime.Latest(ctx, wing)
	if err != nil {
		return false, err
	}
	return snapshot != nil, nil
}

func (b *MiraBackend) SoulObserve(ctx context.Context, observation SoulObservation) error {
	if b != nil && b.application != nil {
		if router := b.application.SharingRouter(); router != nil {
			result, err := router.SoulCapture(ctx, map[string]interface{}{
				"conversation": observation.Content,
				"model_id":     observation.ModelID,
				"session_id":   observation.SessionID,
			})
			if err != nil || result != nil {
				return err
			}
		}
	}
	runtime := b.application.AgentMemoryApplication()
	if runtime == nil {
		return nil
	}
	_, err := runtime.Capture(ctx, agentmemory.CaptureRequest{
		AgentID:   observation.AgentID,
		ModelID:   observation.ModelID,
		SessionID: observation.SessionID,
		Messages:  []agentmemory.ConversationObservation{{Role: observation.Role, Content: observation.Content, SessionID: observation.SessionID}},
	})
	return err
}
