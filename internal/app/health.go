// Package app provides the application composition root and lifecycle management.
// Health check endpoint for MIRA service
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/benoitpetit/mira/internal/adapters/vector"
	"github.com/google/uuid"
)

const (
	statusUnhealthy = "unhealthy"
	statusHealthy   = "healthy"
	statusDegraded  = "degraded"
	statusFail      = "fail"
	statusPass      = "pass"
	statusWarn      = "warn"
	statusNotInit   = "not_initialized"
	typeHNSW        = "hnsw"
)

// HealthStatus represents the health status of the system
type HealthStatus struct {
	Status    string                 `json:"status"` // "healthy", "degraded", "unhealthy"
	Timestamp time.Time              `json:"timestamp"`
	Version   string                 `json:"version"`
	Checks    map[string]HealthCheck `json:"checks"`
}

// HealthCheck represents the status of a component
type HealthCheck struct {
	Status  string `json:"status"` // "pass", "fail", "warn"
	Message string `json:"message,omitempty"`
}

// HealthChecker checks the health of the application
type HealthChecker struct {
	app       *Application
	version   string
	startTime time.Time
}

// NewHealthChecker creates a new health checker
func NewHealthChecker(app *Application, version string) *HealthChecker {
	return &HealthChecker{
		app:       app,
		version:   version,
		startTime: time.Now(),
	}
}

// Check checks the overall health status
func (h *HealthChecker) Check(ctx context.Context) HealthStatus {
	status := HealthStatus{
		Status:    "healthy",
		Timestamp: time.Now(),
		Version:   h.version,
		Checks:    make(map[string]HealthCheck),
	}

	// Check database
	dbCheck := h.checkDatabase(ctx)
	status.Checks["database"] = dbCheck
	if dbCheck.Status == statusFail {
		status.Status = statusUnhealthy
	}

	// Check vector store
	vectorCheck := h.checkVectorStore(ctx)
	status.Checks["vector_store"] = vectorCheck
	if vectorCheck.Status != statusPass && status.Status == statusHealthy {
		status.Status = statusDegraded
	}

	// Check embedder
	embedderCheck := h.checkEmbedder(ctx)
	status.Checks["embedder"] = embedderCheck
	if embedderCheck.Status != statusPass && status.Status == statusHealthy {
		status.Status = statusDegraded
	}

	compatibilityCheck := h.checkEmbeddingCompatibility()
	status.Checks["embedding_compatibility"] = compatibilityCheck
	if compatibilityCheck.Status != statusPass && status.Status == statusHealthy {
		status.Status = statusDegraded
	}

	return status
}

func (h *HealthChecker) checkEmbeddingCompatibility() HealthCheck {
	compatibility := h.app.EmbeddingCompatibility()
	if compatibility.Compatible && compatibility.State == embeddingStateCompatible {
		return HealthCheck{Status: statusPass, Message: "persisted embeddings match the configured model"}
	}
	message := compatibility.Message
	if message == "" {
		message = "persisted embedding compatibility has not been verified"
	}
	return HealthCheck{
		Status:  statusWarn,
		Message: fmt.Sprintf("%s: %s", compatibility.State, message),
	}
}

func (h *HealthChecker) checkDatabase(ctx context.Context) HealthCheck {
	if h.app.repository == nil {
		return HealthCheck{Status: statusFail, Message: "repository not initialized"}
	}

	// Try to get stats
	_, err := h.app.repository.GetStats(ctx)
	if err != nil {
		return HealthCheck{Status: statusFail, Message: err.Error()}
	}

	return HealthCheck{Status: statusPass}
}

func (h *HealthChecker) checkVectorStore(ctx context.Context) HealthCheck {
	if h.app.vectorStore == nil {
		return HealthCheck{Status: statusFail, Message: "vector store not initialized"}
	}

	// Check if HNSW is ready (if it's an HNSWStore)
	if h.app.hnswIndex != nil && !h.app.hnswIndex.IsReady() {
		return HealthCheck{Status: statusWarn, Message: "HNSW index not ready"}
	}
	if h.app.hnswIndex != nil {
		embeddings, err := h.app.repository.GetAllEmbeddings(ctx)
		if err != nil {
			return HealthCheck{Status: statusWarn, Message: fmt.Sprintf("cannot verify HNSW index against authoritative embeddings: %v", err)}
		}
		ids := make([]uuid.UUID, 0, len(embeddings))
		for _, embedding := range embeddings {
			ids = append(ids, embedding.ID)
		}
		missing, orphaned := h.app.hnswIndex.CompareEmbeddingIDs(ids)
		if missing != 0 || orphaned != 0 {
			return HealthCheck{Status: statusWarn, Message: fmt.Sprintf("HNSW index integrity mismatch: missing=%d orphaned=%d", missing, orphaned)}
		}
	}

	return HealthCheck{Status: "pass"}
}

func (h *HealthChecker) checkEmbedder(ctx context.Context) HealthCheck {
	if h.app.embedder == nil {
		return HealthCheck{Status: "fail", Message: "embedder not initialized"}
	}

	// Test a simple encoding
	_, err := h.app.embedder.Encode(ctx, "test")
	if err != nil {
		return HealthCheck{Status: "fail", Message: err.Error()}
	}

	return HealthCheck{Status: "pass"}
}

// Handler returns an http.Handler for the health check
func (h *HealthChecker) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		status := h.Check(r.Context())

		// Determine HTTP code
		code := http.StatusOK
		if status.Status == statusUnhealthy {
			code = http.StatusServiceUnavailable
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(status)
	})
}

// LivenessHandler returns a simple handler for Kubernetes liveness probes
func (h *HealthChecker) LivenessHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"status": "alive",
		})
	})
}

// ReadinessHandler returns a handler for Kubernetes readiness probes
func (h *HealthChecker) ReadinessHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		status := h.Check(r.Context())

		// For readiness, we consider both "healthy" and "degraded" as ready
		code := http.StatusOK
		if status.Status == statusUnhealthy {
			code = http.StatusServiceUnavailable
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"status": status.Status,
			"ready":  status.Status != statusUnhealthy,
			"checks": status.Checks,
		})
	})
}

// RunWithHealthCheck starts the application with a health check HTTP server
func (a *Application) RunWithHealthCheck(addr string) error {
	healthChecker := NewHealthChecker(a, a.config.MCP.Version)

	mux := http.NewServeMux()
	mux.Handle("/health", healthChecker.Handler())
	mux.Handle("/health/live", healthChecker.LivenessHandler())
	mux.Handle("/health/ready", healthChecker.ReadinessHandler())

	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	return srv.ListenAndServe()
}

// Health returns the current health status
func (a *Application) Health(ctx context.Context) HealthStatus {
	checker := NewHealthChecker(a, a.config.MCP.Version)
	return checker.Check(ctx)
}

// IsHNSWReady returns true if the HNSW index is ready
func (a *Application) IsHNSWReady() bool {
	if a.hnswIndex == nil {
		return false
	}
	return a.hnswIndex.IsReady()
}

// GetVectorStoreStats returns statistics about the vector store
func (a *Application) GetVectorStoreStats() map[string]interface{} {
	stats := map[string]interface{}{
		"type":                    "unknown",
		"embedding_compatibility": a.EmbeddingCompatibility(),
	}

	if a.vectorStore == nil {
		stats["status"] = statusNotInit
		return stats
	}

	// Check if it's an HNSWStore
	if a.hnswIndex != nil {
		stats["type"] = typeHNSW
		stats["ready"] = a.hnswIndex.IsReady()
		stats["count"] = a.hnswIndex.Stats()
		if authoritative, err := a.repository.GetAllEmbeddings(context.Background()); err == nil {
			ids := make([]uuid.UUID, 0, len(authoritative))
			for _, embedding := range authoritative {
				ids = append(ids, embedding.ID)
			}
			missing, orphaned := a.hnswIndex.CompareEmbeddingIDs(ids)
			stats["authoritative_count"] = len(authoritative)
			stats["missing_from_index"] = missing
			stats["orphaned_in_index"] = orphaned
		}
	} else {
		stats["type"] = "brute_force"
	}

	return stats
}

// Ensure HNSWStore has the methods we need
var _ interface {
	IsReady() bool
	Stats() int
} = (*vector.HNSWStore)(nil)
