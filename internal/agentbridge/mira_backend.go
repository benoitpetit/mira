package agentbridge

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/benoitpetit/mira/internal/agentmemory"
	"github.com/benoitpetit/mira/internal/app"
	"github.com/benoitpetit/mira/internal/domain/entities"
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
	wingRef := strings.TrimSpace(wing)
	out, err := b.application.RecallMemoryUC().Execute(ctx, interactors.RecallMemoryInput{
		Query: query, Budget: budget, Wing: &wingRef,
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
	return strings.Join(parts, "\n"), nil
}

func (b *MiraBackend) RecallSession(ctx context.Context, query string, budget int, wing, sessionID string, excluded []uuid.UUID) (string, []uuid.UUID, error) {
	if b == nil || b.application == nil {
		return "", nil, nil
	}
	wingRef := strings.TrimSpace(wing)
	output, err := b.application.RecallMemoryUC().Execute(ctx, interactors.RecallMemoryInput{
		Query: query, Budget: budget, Wing: &wingRef, SessionID: &sessionID, ExcludeMemoryIDs: excluded,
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
	return strings.Join(parts, "\n"), ids, nil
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
	for key, value := range input.Metrics {
		metrics[key] = value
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

func (b *MiraBackend) SoulObserve(ctx context.Context, observation SoulObservation) error {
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
