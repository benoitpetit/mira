// Package rest provides the optional HTTP REST API interface adapter.
package rest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/benoitpetit/mira/internal/security"
	"github.com/benoitpetit/mira/internal/usecases/interactors"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/google/uuid"
)

// ── Executor interfaces ───────────────────────────────────────────────────────

type (
	// StoreMemoryExecutor stores a memory.
	StoreMemoryExecutor interface {
		Execute(ctx context.Context, input interactors.StoreMemoryInput) (*interactors.StoreMemoryOutput, error)
	}

	// RecallMemoryExecutor recalls memories.
	RecallMemoryExecutor interface {
		Execute(ctx context.Context, input interactors.RecallMemoryInput) (*interactors.RecallMemoryOutput, error)
	}

	// LoadMemoryExecutor loads a single memory by ID.
	LoadMemoryExecutor interface {
		Execute(ctx context.Context, input interactors.LoadMemoryInput) (*interactors.LoadMemoryOutput, error)
	}

	// UpdateMemoryExecutor updates a memory's content.
	UpdateMemoryExecutor interface {
		Execute(ctx context.Context, input interactors.UpdateMemoryInput) (*interactors.UpdateMemoryOutput, error)
	}

	// DeleteMemoryExecutor deletes a memory by ID.
	DeleteMemoryExecutor interface {
		Execute(ctx context.Context, input interactors.DeleteMemoryInput) error
	}

	// SearchSemanticExecutor performs pure vector search.
	SearchSemanticExecutor interface {
		Execute(ctx context.Context, input interactors.SearchSemanticInput) ([]*interactors.SearchSemanticResult, error)
	}

	// ConsolidateMemoriesExecutor consolidates redundant memories.
	ConsolidateMemoriesExecutor interface {
		Execute(ctx context.Context, input interactors.ConsolidateMemoriesInput) (*interactors.ConsolidateMemoriesOutput, error)
	}

	// RevokeConsolidationExecutor reverts a synthesis to its source memories.
	RevokeConsolidationExecutor interface {
		Execute(ctx context.Context, synthesizedID uuid.UUID) error
	}

	// ClearMemoryExecutor clears memories by mode.
	ClearMemoryExecutor interface {
		Execute(ctx context.Context, input interactors.ClearMemoryInput) (*interactors.ClearMemoryOutput, error)
	}

	// GetTimelineExecutor returns timeline events.
	GetTimelineExecutor interface {
		Execute(ctx context.Context, input interactors.GetTimelineInput) (*interactors.GetTimelineOutput, error)
	}

	// ArchiveMemoriesExecutor archives old memories.
	ArchiveMemoriesExecutor interface {
		Execute(ctx context.Context) (*interactors.ArchiveMemoriesOutput, error)
	}

	// GetCausalChainExecutor returns the causal chain for a memory.
	GetCausalChainExecutor interface {
		Execute(ctx context.Context, input interactors.GetCausalChainInput) (*interactors.GetCausalChainOutput, error)
	}

	// GetStatusExecutor returns system status.
	GetStatusExecutor interface {
		Execute(ctx context.Context) (*interactors.GetStatusOutput, error)
	}

	// AgentMemoryStatusQuerier provides agent continuity data for the status endpoint.
	AgentMemoryStatusQuerier interface {
		QueryStatus(ctx context.Context) (*interactors.AgentMemoryStatusSummary, error)
	}
)

type conversationValidationError struct {
	MessageIndex int    `json:"message_index"`
	Error        string `json:"error"`
}

// ── Handler ───────────────────────────────────────────────────────────────────

// Handler is the REST API controller.
type Handler struct {
	store             StoreMemoryExecutor
	recall            RecallMemoryExecutor
	load              LoadMemoryExecutor
	update            UpdateMemoryExecutor
	del               DeleteMemoryExecutor
	search            SearchSemanticExecutor
	consolidate       ConsolidateMemoriesExecutor
	revoke            RevokeConsolidationExecutor
	clear             ClearMemoryExecutor
	timeline          GetTimelineExecutor
	archive           ArchiveMemoriesExecutor
	causal            GetCausalChainExecutor
	status            GetStatusExecutor
	audit             ports.AuditRepository
	policy            ports.PolicyRepository
	agentMemoryStatus AgentMemoryStatusQuerier
	maxContentLength  int
	maxRequestBody    int64
	operationLock     func() func()
}

const (
	maxRESTRequestBody   = 4 << 20 // 4 MiB default request body limit
	maxConversationItems = 1000
	maxRESTQueryLength   = 10000
)

// NewHandler creates a Handler with all dependencies wired.
func NewHandler(
	store StoreMemoryExecutor,
	recall RecallMemoryExecutor,
	load LoadMemoryExecutor,
	update UpdateMemoryExecutor,
	del DeleteMemoryExecutor,
	search SearchSemanticExecutor,
	consolidate ConsolidateMemoriesExecutor,
	clearMemory ClearMemoryExecutor,
	timeline GetTimelineExecutor,
	archive ArchiveMemoriesExecutor,
	causal GetCausalChainExecutor,
	status GetStatusExecutor,
	audit ports.AuditRepository,
	policy ports.PolicyRepository,
) *Handler {
	return &Handler{
		store:            store,
		recall:           recall,
		load:             load,
		update:           update,
		del:              del,
		search:           search,
		consolidate:      consolidate,
		clear:            clearMemory,
		timeline:         timeline,
		archive:          archive,
		causal:           causal,
		status:           status,
		audit:            audit,
		policy:           policy,
		maxContentLength: valueobjects.DefaultMaxContentLength,
		maxRequestBody:   maxRESTRequestBody,
	}
}

// WithRevokeConsolidation enables synthesis revocation without changing the
// positional constructor contract. Without it the route answers 503.
func (h *Handler) WithRevokeConsolidation(revoke RevokeConsolidationExecutor) *Handler {
	h.revoke = revoke
	return h
}

// SetMaxContentLength sets the REST memory content limit in Unicode code points.
// The request body allowance grows as needed for JSON-escaped UTF-8 content.
func (h *Handler) SetMaxContentLength(maxContentLength int) {
	if maxContentLength <= 0 {
		maxContentLength = valueobjects.DefaultMaxContentLength
	}
	h.maxContentLength = maxContentLength

	const jsonEscapedRuneBytes = int64(12)
	const jsonOverheadBytes = int64(64 << 10)
	maxInt64 := int64(^uint64(0) >> 1)
	maxBody := int64(maxRESTRequestBody)
	if int64(maxContentLength) > (maxInt64-jsonOverheadBytes)/jsonEscapedRuneBytes {
		maxBody = maxInt64
	} else if configuredBody := int64(maxContentLength)*jsonEscapedRuneBytes + jsonOverheadBytes; configuredBody > maxBody {
		maxBody = configuredBody
	}
	h.maxRequestBody = maxBody
}

// SetAgentMemoryQuerier injects the built-in agent-memory status provider.
func (h *Handler) SetAgentMemoryQuerier(q AgentMemoryStatusQuerier) {
	if q != nil {
		h.agentMemoryStatus = q
	}
}

// SetOperationLock pauses REST operations while the application rebuilds or
// reembeds the shared vector index.
func (h *Handler) SetOperationLock(lock func() func()) { h.operationLock = lock }

// RegisterRoutes mounts all routes on mux using Go 1.22+ method+path patterns.
// More-specific fixed paths (e.g. /recall, /search) are registered before the
// wildcard {id} pattern so they take precedence automatically.
func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	// Fixed sub-paths first (must beat the {id} wildcard)
	mux.HandleFunc("POST /api/v1/memories/recall", h.handleRecall)
	mux.HandleFunc("POST /api/v1/memories/search", h.handleSearch)
	mux.HandleFunc("POST /api/v1/memories/consolidate", h.handleConsolidate)
	mux.HandleFunc("POST /api/v1/memories/revoke-consolidation", h.handleRevokeConsolidation)
	mux.HandleFunc("POST /api/v1/memories/ingest", h.handleIngest)

	// CRUD
	mux.HandleFunc("POST /api/v1/memories", h.handleStore)
	mux.HandleFunc("GET /api/v1/memories/{id}", h.handleLoad)
	mux.HandleFunc("PUT /api/v1/memories/{id}", h.handleUpdate)
	mux.HandleFunc("DELETE /api/v1/memories/{id}", h.handleDelete)
	mux.HandleFunc("DELETE /api/v1/memories", h.handleClear)

	// Other resources
	mux.HandleFunc("GET /api/v1/timeline", h.handleTimeline)
	mux.HandleFunc("POST /api/v1/archive", h.handleArchive)
	mux.HandleFunc("GET /api/v1/causal/{id}", h.handleCausal)
	mux.HandleFunc("GET /api/v1/status", h.handleStatus)
	mux.HandleFunc("GET /openapi.json", ServeSpec)
}

// ── JSON helpers ──────────────────────────────────────────────────────────────

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.Warn("rest: json encode error", "error", err)
	}
}

type errorBody struct {
	Error string `json:"error"`
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, errorBody{Error: msg})
}

func parseUUID(s string) (uuid.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil, fmt.Errorf("invalid UUID %q: %w", s, err)
	}
	return id, nil
}

// ── Handlers ──────────────────────────────────────────────────────────────────

// POST /api/v1/memories
func (h *Handler) handleStore(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Content    string         `json:"content"`
		Wing       string         `json:"wing"`
		Room       *string        `json:"room"`
		Type       *string        `json:"type"`
		Kind       *string        `json:"kind"`
		Metrics    map[string]any `json:"metrics"`
		ValidFrom  *time.Time     `json:"valid_from"`
		ValidUntil *time.Time     `json:"valid_until"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}

	input := interactors.StoreMemoryInput{
		Content:    body.Content,
		Wing:       body.Wing,
		Room:       body.Room,
		Metrics:    body.Metrics,
		ValidFrom:  body.ValidFrom,
		ValidUntil: body.ValidUntil,
	}
	if body.Type != nil {
		mt := valueobjects.MemoryType(*body.Type)
		input.Type = &mt
	}
	if body.Kind != nil {
		kind := valueobjects.MemoryKind(*body.Kind)
		input.Kind = &kind
	}

	if err := input.ValidateWithMaxContentLength(h.maxContentLength); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	out, err := h.store.Execute(r.Context(), input)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

// POST /api/v1/memories/ingest
func (h *Handler) handleIngest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Messages         []interactors.ConversationMessage `json:"messages"`
		Wing             string                            `json:"wing"`
		Room             *string                           `json:"room"`
		IncludeAssistant bool                              `json:"include_assistant"`
		MinChars         *int                              `json:"min_chars"`
		DryRun           bool                              `json:"dry_run"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if len(body.Messages) > maxConversationItems {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("messages exceeds maximum of %d items", maxConversationItems))
		return
	}
	if _, err := interactors.ValidateConversationMessages(body.Messages); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	minChars := 20
	if body.MinChars != nil {
		minChars = *body.MinChars
	}
	inputs, err := interactors.ConversationMemoryInputs(body.Messages, body.Wing, body.Room, body.IncludeAssistant, minChars)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if len(inputs) == 0 {
		writeError(w, http.StatusUnprocessableEntity, fmt.Sprintf("no messages matched the selected roles and min_chars=%d", minChars))
		return
	}
	response := struct {
		Selected            int                           `json:"selected"`
		Stored              int                           `json:"stored"`
		Failed              int                           `json:"failed"`
		WouldFailValidation int                           `json:"would_fail_validation"`
		ValidationErrors    []conversationValidationError `json:"validation_errors"`
		DryRun              bool                          `json:"dry_run"`
	}{Selected: len(inputs), ValidationErrors: make([]conversationValidationError, 0), DryRun: body.DryRun}
	if body.DryRun {
		for index, err := range interactors.ValidateConversationMemoryInputs(inputs, h.maxContentLength) {
			if err != nil {
				response.WouldFailValidation++
				messageIndex, ok := inputs[index].Metrics["message_index"].(int)
				if !ok {
					messageIndex = index + 1
				}
				response.ValidationErrors = append(response.ValidationErrors, conversationValidationError{MessageIndex: messageIndex, Error: err.Error()})
			}
		}
		writeJSON(w, http.StatusOK, response)
		return
	}
	for _, input := range inputs {
		if _, err := h.store.Execute(r.Context(), input); err != nil {
			response.Failed++
			continue
		}
		response.Stored++
	}
	writeJSON(w, http.StatusCreated, response)
}

// GET /api/v1/memories/{id}
func (h *Handler) handleLoad(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	out, err := h.load.Execute(r.Context(), interactors.LoadMemoryInput{ID: id})
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "memory not found")
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, out.Verbatim)
}

// PUT /api/v1/memories/{id}
func (h *Handler) handleUpdate(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	var body struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if body.Content == "" {
		writeError(w, http.StatusUnprocessableEntity, "content is required")
		return
	}
	if err := interactors.ValidateContentLength(body.Content, h.maxContentLength); err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}

	out, err := h.update.Execute(r.Context(), interactors.UpdateMemoryInput{
		ID:      id,
		Content: body.Content,
	})
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "memory not found")
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, out.Verbatim)
}

// DELETE /api/v1/memories/{id}
func (h *Handler) handleDelete(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if err := h.del.Execute(r.Context(), interactors.DeleteMemoryInput{ID: id}); err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "memory not found")
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// POST /api/v1/memories/recall
func (h *Handler) handleRecall(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Query         string     `json:"query"`
		Budget        int        `json:"budget"`
		Wing          *string    `json:"wing"`
		Room          *string    `json:"room"`
		Kind          *string    `json:"kind"`
		FallbackWings []string   `json:"fallback_wings"`
		IncludeGlobal bool       `json:"include_global"`
		SessionID     *string    `json:"session_id"`
		At            *time.Time `json:"at"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if body.Budget < 0 || body.Budget > valueobjects.MaxRecallBudget {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("budget must be between 0 and %d", valueobjects.MaxRecallBudget))
		return
	}
	if body.Query == "" {
		writeError(w, http.StatusUnprocessableEntity, "query is required")
		return
	}
	if len([]rune(body.Query)) > maxRESTQueryLength {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("query exceeds maximum length of %d characters", maxRESTQueryLength))
		return
	}
	var memoryKind *valueobjects.MemoryKind
	if body.Kind != nil {
		kind := valueobjects.MemoryKind(*body.Kind)
		if !kind.IsValid() {
			writeError(w, http.StatusUnprocessableEntity, "invalid kind: "+*body.Kind)
			return
		}
		memoryKind = &kind
	}

	fallbackWings := body.FallbackWings
	if body.IncludeGlobal && (body.Wing == nil || *body.Wing != "general") {
		fallbackWings = append(fallbackWings, "general")
	}

	out, err := h.recall.Execute(r.Context(), interactors.RecallMemoryInput{
		Query:         body.Query,
		Budget:        body.Budget,
		Wing:          body.Wing,
		Room:          body.Room,
		Kind:          memoryKind,
		FallbackWings: fallbackWings,
		SessionID:     body.SessionID,
		At:            body.At,
	})
	if err != nil {
		if errors.Is(err, interactors.ErrInvalidRecallBudget) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// POST /api/v1/memories/search
func (h *Handler) handleSearch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Query     string  `json:"query"`
		TopK      int     `json:"top_k"`
		Threshold float64 `json:"threshold"`
		Kind      *string `json:"kind"`
		Wing      string  `json:"wing"`
		Room      *string `json:"room"`
		Global    bool    `json:"global"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if body.Query == "" {
		writeError(w, http.StatusUnprocessableEntity, "query is required")
		return
	}
	if body.Global {
		if strings.TrimSpace(body.Wing) != "" || body.Room != nil {
			writeError(w, http.StatusUnprocessableEntity, "global search cannot include a wing or room")
			return
		}
	} else if strings.TrimSpace(body.Wing) == "" {
		writeError(w, http.StatusUnprocessableEntity, "wing is required unless global search is explicitly requested")
		return
	}
	if len([]rune(body.Query)) > maxRESTQueryLength {
		writeError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("query exceeds maximum length of %d characters", maxRESTQueryLength))
		return
	}
	var memoryKind *valueobjects.MemoryKind
	if body.Kind != nil {
		kind := valueobjects.MemoryKind(*body.Kind)
		if !kind.IsValid() {
			writeError(w, http.StatusUnprocessableEntity, "invalid kind: "+*body.Kind)
			return
		}
		memoryKind = &kind
	}

	results, err := h.search.Execute(r.Context(), interactors.SearchSemanticInput{
		Query:     body.Query,
		TopK:      body.TopK,
		Threshold: body.Threshold,
		Kind:      memoryKind,
		Wing:      strings.TrimSpace(body.Wing),
		Room:      body.Room,
		Global:    body.Global,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if results == nil {
		results = []*interactors.SearchSemanticResult{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

// POST /api/v1/memories/consolidate
func (h *Handler) handleConsolidate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Wing                string  `json:"wing"`
		SimilarityThreshold float64 `json:"similarity_threshold"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if body.Wing == "" {
		writeError(w, http.StatusUnprocessableEntity, "wing is required")
		return
	}

	out, err := h.consolidate.Execute(r.Context(), interactors.ConsolidateMemoriesInput{
		Wing:                body.Wing,
		SimilarityThreshold: body.SimilarityThreshold,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// POST /api/v1/memories/revoke-consolidation
func (h *Handler) handleRevokeConsolidation(w http.ResponseWriter, r *http.Request) {
	if h.revoke == nil {
		writeError(w, http.StatusServiceUnavailable, "consolidation revocation is not available")
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	id, err := uuid.Parse(strings.TrimSpace(body.ID))
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, "id must be a memory or fingerprint UUID")
		return
	}
	if err := h.revoke.Execute(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true, "id": id})
}

// DELETE /api/v1/memories  (body: {"mode":"global|room","wing":"...","room":"..."}; "all" is a deprecated global alias)
//
//nolint:goconst // Scope names are repeated in the REST compatibility contract and error text.
func (h *Handler) handleClear(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Mode string  `json:"mode"`
		Wing string  `json:"wing"`
		Room *string `json:"room"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil && err != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid clear request: "+err.Error())
		return
	}
	// Preserve the old explicit global spelling as a compatibility alias.
	if body.Mode == "all" {
		body.Mode = "global"
	}
	switch body.Mode {
	case "global":
		if strings.TrimSpace(body.Wing) != "" || body.Room != nil {
			writeError(w, http.StatusUnprocessableEntity, "global clear cannot include a wing or room")
			return
		}
	case "room":
		if strings.TrimSpace(body.Wing) == "" {
			writeError(w, http.StatusUnprocessableEntity, "wing is required when mode is 'room'")
			return
		}
	default:
		writeError(w, http.StatusUnprocessableEntity, "mode is required and must be 'global' or 'room'")
		return
	}

	out, err := h.clear.Execute(r.Context(), interactors.ClearMemoryInput{
		Mode: body.Mode,
		Wing: body.Wing,
		Room: body.Room,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// GET /api/v1/timeline?wing=...&room=...&type=...&since=...&until=...&limit=...&cursor=...
func (h *Handler) handleTimeline(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	input := interactors.GetTimelineInput{
		Wing: q.Get("wing"),
	}
	if v := q.Get("room"); v != "" {
		input.Room = &v
	}
	if v := q.Get("type"); v != "" {
		mt := valueobjects.MemoryType(v)
		if !mt.IsValid() {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid type %q; valid values: decision, fact, preference, session_note, debug_log", v))
			return
		}
		input.Type = &mt
	}
	if v := q.Get("since"); v != "" {
		input.Since = &v
	}
	if v := q.Get("until"); v != "" {
		input.Until = &v
	}
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			input.Limit = n
		}
	}
	if input.Limit <= 0 {
		input.Limit = 100
	}
	if input.Limit > 1000 {
		input.Limit = 1000
	}
	if v := q.Get("cursor"); v != "" {
		input.Cursor = &v
	}

	out, err := h.timeline.Execute(r.Context(), input)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// POST /api/v1/archive
func (h *Handler) handleArchive(w http.ResponseWriter, r *http.Request) {
	out, err := h.archive.Execute(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// GET /api/v1/causal/{id}?max_depth=5&include_consequences=true
func (h *Handler) handleCausal(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUID(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	q := r.URL.Query()
	input := interactors.GetCausalChainInput{
		ID:       id,
		MaxDepth: valueobjects.DefaultCausalMaxDepth,
	}
	if v := q.Get("max_depth"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			writeError(w, http.StatusBadRequest, "max_depth must be an integer")
			return
		}
		if n < 0 || n > valueobjects.MaxCausalDepth {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("max_depth must be between 1 and %d, or 0 for the default", valueobjects.MaxCausalDepth))
			return
		}
		input.MaxDepth = n
	}
	if v := q.Get("include_consequences"); v == "true" || v == "1" {
		input.IncludeConsequences = true
	}

	out, err := h.causal.Execute(r.Context(), input)
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "memory not found")
		} else {
			writeError(w, http.StatusInternalServerError, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// GET /api/v1/status
func (h *Handler) handleStatus(w http.ResponseWriter, r *http.Request) {
	out, err := h.status.Execute(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if h.agentMemoryStatus != nil {
		if agentMemory, err := h.agentMemoryStatus.QueryStatus(r.Context()); err == nil {
			out.AgentMemory = agentMemory
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// ── helpers ───────────────────────────────────────────────────────────────────

// isNotFound returns true for "not found" errors emitted by the repositories.
func isNotFound(err error) bool {
	if err == nil {
		return false
	}
	var notFound interface{ IsNotFound() bool }
	if errors.As(err, &notFound) {
		return notFound.IsNotFound()
	}
	return false
}

// NewServer builds an *http.Server pre-configured with the Handler and
// the middleware chain (recovery → logging → optional auth).
// masterToken is the full-access bearer token (empty = disabled).
// wingTokens maps per-token bearer strings to the set of wings they may access.
func NewServer(h *Handler, addr, masterToken string, wingTokens map[string][]string, readTimeout, writeTimeout time.Duration) *http.Server {
	mux := http.NewServeMux()
	h.RegisterRoutes(mux)
	ServeDashboard(mux)

	var rootHandler http.Handler = mux
	if h.audit != nil {
		rootHandler = auditMiddleware(h.audit, rootHandler)
	}
	rootHandler = authMiddleware(masterToken, wingTokens, h.policy, rootHandler)
	rootHandler = rateLimitMiddleware(100, 1*time.Minute, rootHandler) // 100 requests per minute per IP
	rootHandler = loggingMiddleware(rootHandler)
	rootHandler = recoveryMiddleware(rootHandler)
	next := rootHandler
	rootHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bearer, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		// The dashboard shell contains no private data and must load before its
		// token prompt. Its Host and Origin are still checked.
		checkRequest := r
		if r.Method == http.MethodGet && isPublicRESTPath(r.URL.Path) && bearer == "" {
			checkRequest = r.Clone(r.Context())
			checkRequest.Header = r.Header.Clone()
			checkRequest.Header.Set("Authorization", "Bearer public-shell")
			bearer = "public-shell"
		}
		err := security.ValidateLocalRequest(checkRequest, addr, bearer)
		if err == security.ErrInvalidHost && !isPublicRESTPath(r.URL.Path) {
			// authMiddleware independently verifies the master/wing/policy token.
			err = security.ValidateAuthenticatedRequest(r, addr, bearer)
		}
		if err != nil {
			if err == security.ErrInvalidHost {
				http.Error(w, "forbidden", http.StatusForbidden)
			} else {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
			}
			return
		}
		maxBody := h.maxRequestBody
		if maxBody <= 0 {
			maxBody = maxRESTRequestBody
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		if h.operationLock != nil {
			release := h.operationLock()
			defer release()
		}
		next.ServeHTTP(w, r)
	})

	return &http.Server{
		Addr:         addr,
		Handler:      rootHandler,
		ReadTimeout:  readTimeout,
		WriteTimeout: writeTimeout,
	}
}
