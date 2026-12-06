// Verbatim entity - T0 layer (immutable, append-only)
package entities

import (
	"encoding/json"
	"time"

	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/google/uuid"
)

const unknownProvenanceValue = "unknown"

// MemoryProvenance records where evidence originated.
type MemoryProvenance struct {
	Source    string `json:"source"`
	Role      string `json:"role"`
	Client    string `json:"client"`
	SessionID string `json:"session_id"`
}

// Verbatim represents the raw, unprocessed memory content (T0).
type Verbatim struct {
	ID                uuid.UUID               `json:"id"`
	Content           string                  `json:"content"`
	TokenCount        int                     `json:"token_count"`
	CreatedAt         time.Time               `json:"created_at"`
	ValidFrom         *time.Time              `json:"valid_from,omitempty"`
	ValidUntil        *time.Time              `json:"valid_until,omitempty"`
	Kind              valueobjects.MemoryKind `json:"kind"`
	Wing              string                  `json:"wing"`
	Room              *string                 `json:"room,omitempty"`
	Metadata          map[string]any          `json:"metadata,omitempty"`
	Metrics           map[string]any          `json:"metrics,omitempty"`
	Summary           *string                 `json:"summary,omitempty"`
	SummaryTokenCount int                     `json:"summary_token_count,omitempty"`
	LifecycleState    string                  `json:"lifecycle_state,omitempty"`
	SupersededBy      *uuid.UUID              `json:"superseded_by,omitempty"`
}

// NormalizeProvenance assigns legacy rows an unknown source while retaining metadata.
func (v *Verbatim) NormalizeProvenance() {
	if v.Metadata == nil {
		v.Metadata = make(map[string]any)
	}
	value, ok := v.Metadata["provenance"]
	if !ok || value == nil {
		v.Metadata["provenance"] = MemoryProvenance{Source: unknownProvenanceValue, Role: unknownProvenanceValue, Client: unknownProvenanceValue, SessionID: unknownProvenanceValue}
		return
	}
	if _, ok := value.(MemoryProvenance); ok {
		return
	}
	if fields, ok := value.(map[string]any); ok {
		for key := range fields {
			switch key {
			case "source", "role", "client", "session_id":
			default:
				return // Retain extensions from other clients.
			}
		}
	}
	if data, err := json.Marshal(value); err == nil {
		var provenance MemoryProvenance
		if json.Unmarshal(data, &provenance) == nil {
			v.Metadata["provenance"] = provenance
		}
	}
}

const (
	LifecycleActive     = "active"
	LifecycleSuperseded = "superseded"
	LifecycleArchived   = "archived"
	LifecycleContested  = "contested"
)

// IsValidAt reports whether this memory is valid at the requested time. Both
// bounds are inclusive: a fact ending at an instant is still valid at that
// instant, and excluded immediately afterwards.
func (v *Verbatim) IsValidAt(at time.Time) bool {
	if v.ValidFrom != nil && at.Before(*v.ValidFrom) {
		return false
	}
	return v.ValidUntil == nil || !at.After(*v.ValidUntil)
}

// NewVerbatim creates a new verbatim with generated ID
func NewVerbatim(content, wing string, room *string) *Verbatim {
	return &Verbatim{
		ID:             uuid.New(),
		Content:        content,
		Kind:           valueobjects.KindKnowledge,
		Wing:           wing,
		Room:           room,
		CreatedAt:      time.Now(),
		Metadata:       make(map[string]any),
		Metrics:        make(map[string]any),
		LifecycleState: LifecycleActive,
	}
}

// WithTokenCount sets the token count (after tokenization)
func (v *Verbatim) WithTokenCount(count int) *Verbatim {
	v.TokenCount = count
	return v
}

// HasSummary returns true when a compressed summary is available.
func (v *Verbatim) HasSummary() bool {
	return v.Summary != nil && *v.Summary != ""
}
