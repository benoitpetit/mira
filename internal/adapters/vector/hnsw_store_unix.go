// Package vector provides vector search adapters using HNSW and SQLite.
//go:build !windows
// +build !windows

package vector

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/gob"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	mathrand "math/rand"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"crypto/sha256"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/benoitpetit/mira/internal/util"
	"github.com/coder/hnsw"
	"github.com/google/uuid"
)

// HNSWStore implements VectorStore using hierarchical approximate nearest-neighbor search.
type HNSWStore struct {
	graph         *hnsw.Graph[node]
	store         ports.EmbeddingSource
	dimension     int
	modelHash     string
	options       HNSWOptions
	indexPath     string
	encryptionKey []byte // 32-byte AES-256 key; nil = no encryption
	mu            sync.RWMutex
	idToUUID      map[string]uuid.UUID
	uuidToID      map[uuid.UUID]string
	nextID        int
	ready         bool
}

// node wraps a candidate for HNSW
type node struct {
	id        string
	embedding hnsw.Embedding
}

func (n node) ID() string                { return n.id }
func (n node) Embedding() hnsw.Embedding { return n.embedding }

// HNSWOptions holds configuration for HNSW
type HNSWOptions struct {
	M              int
	Ml             float64
	EfConstruction int
	EfSearch       int
	Seed           int64
}

// DefaultHNSWOptions returns default HNSW options
func DefaultHNSWOptions() HNSWOptions {
	return HNSWOptions{
		M:              16,
		Ml:             0.25,
		EfConstruction: 200,
		EfSearch:       50,
		Seed:           42,
	}
}

// NewHNSWStore creates a new HNSW vector store
func NewHNSWStore(store ports.EmbeddingSource, dimension int, indexPath string, opts HNSWOptions) (*HNSWStore, error) {
	h := &HNSWStore{
		store:     store,
		dimension: dimension,
		options:   opts,
		indexPath: indexPath,
		idToUUID:  make(map[string]uuid.UUID),
		uuidToID:  make(map[uuid.UUID]string),
		nextID:    0,
		ready:     false,
	}

	// Register cosine distance function
	hnsw.RegisterDistanceFunc("cosine", hnsw.DistanceFunc(util.CosineDistance))

	h.applyOptions(opts)

	// Create index directory if needed
	if indexPath != "" {
		if err := os.MkdirAll(filepath.Dir(indexPath), 0o755); err != nil {
			return nil, fmt.Errorf("failed to create index directory: %w", err)
		}
	}

	return h, nil
}

func (h *HNSWStore) applyOptions(opts HNSWOptions) {
	h.options = opts
	h.graph = h.newGraph()
}

func (h *HNSWStore) newGraph() *hnsw.Graph[node] {
	graph := hnsw.NewGraph[node]()
	graph.M = h.options.M
	graph.Ml = h.options.Ml
	graph.EfSearch = h.options.EfSearch
	graph.Distance = hnsw.DistanceFunc(util.CosineDistance)
	graph.Rng = mathrand.New(mathrand.NewSource(h.options.Seed)) //nolint:gosec // G404: graph construction is seeded to keep index generation reproducible.
	return graph
}

// SetModelHash sets the expected embedding model hash for validation.
func (h *HNSWStore) SetModelHash(hash string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.modelHash = hash
}

// SetEncryptionKey sets the AES-256-GCM key used to encrypt/decrypt vectors.bin.
// key must be exactly 32 bytes (derived externally, e.g. via SHA-256 of a passphrase).
// Passing nil disables encryption.
func (h *HNSWStore) SetEncryptionKey(key []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(key) == 32 {
		h.encryptionKey = key
	} else if len(key) == 0 {
		h.encryptionKey = nil
	} else {
		// Normalise to 32 bytes via SHA-256 so callers don't have to
		sum := sha256.Sum256(key)
		h.encryptionKey = sum[:]
	}
}

// encryptAESGCM encrypts plaintext with AES-256-GCM using the store's key.
// Output format: random 12-byte nonce || ciphertext || 16-byte GCM tag.
func (h *HNSWStore) encryptAESGCM(plaintext []byte) ([]byte, error) {
	block, err := aes.NewCipher(h.encryptionKey)
	if err != nil {
		return nil, fmt.Errorf("aes cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("aes gcm: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("nonce generation: %w", err)
	}
	ciphertext := gcm.Seal(nonce, nonce, plaintext, nil) // nonce prepended
	return ciphertext, nil
}

// decryptAESGCM decrypts data produced by encryptAESGCM.
func (h *HNSWStore) decryptAESGCM(data []byte) ([]byte, error) {
	block, err := aes.NewCipher(h.encryptionKey)
	if err != nil {
		return nil, fmt.Errorf("aes cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("aes gcm: %w", err)
	}
	ns := gcm.NonceSize()
	if len(data) < ns {
		return nil, fmt.Errorf("ciphertext too short")
	}
	nonce, ciphertext := data[:ns], data[ns:]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, fmt.Errorf("aes gcm decrypt: %w", err)
	}
	return plaintext, nil
}

// SearchLexical implements VectorStore by delegating to the underlying EmbeddingSource.
func (h *HNSWStore) SearchLexical(ctx context.Context, query string, limit int, wing, room *string) ([]*entities.Candidate, error) {
	return h.store.SearchLexical(ctx, query, limit, wing, room)
}

// SearchExact implements VectorStore exact search by delegating to the underlying store.
func (h *HNSWStore) SearchExact(ctx context.Context, query string, limit int, wing, room *string) ([]*entities.Candidate, error) {
	if h.store != nil {
		if exactStore, ok := h.store.(interface {
			SearchExact(ctx context.Context, query string, limit int, wing, room *string) ([]*entities.Candidate, error)
		}); ok {
			return exactStore.SearchExact(ctx, query, limit, wing, room)
		}
	}
	return nil, nil
}

// Search implements VectorStore
func (h *HNSWStore) Search(ctx context.Context, queryVec []float32, limit int, wing, room *string) ([]*entities.Candidate, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	if !h.ready {
		return nil, fmt.Errorf("HNSW index not ready")
	}

	// Validate query vector dimension
	if len(queryVec) != h.dimension {
		return nil, fmt.Errorf("query vector dimension mismatch: got %d, expected %d", len(queryVec), h.dimension)
	}

	queryEmbedding := floatsToEmbedding(queryVec)
	totalVectors := h.graph.Len()

	// When no wing/room filter is active a single pass at limit*2 is sufficient.
	// When a filter IS active (sparse wings), the initial pass may miss vectors that
	// belong to that wing but rank outside the top limit*2 globally.  We progressively
	// widen the search — limit*2 → limit*8 → limit*32 → all — until we have at least
	// one filtered result or we have exhausted the index.
	wideSearch := wing != nil || room != nil

	searchK := limit * 2
	if searchK > totalVectors {
		searchK = totalVectors
	}

	var candidates []*entities.Candidate
	for {
		results := h.graph.Search(queryEmbedding, searchK)

		// Collect unique verbatim UUIDs in ANN rank order. Hydration uses a SQL
		// IN query, whose row order is independent of this sequence.
		ids := make([]uuid.UUID, 0, len(results))
		seenIDs := make(map[uuid.UUID]struct{}, len(results))
		for _, r := range results {
			if id, ok := h.idToUUID[r.ID()]; ok {
				if _, duplicate := seenIDs[id]; duplicate {
					continue
				}
				seenIDs[id] = struct{}{}
				ids = append(ids, id)
			}
		}

		// Batch fetch candidates with single JOIN query
		var err error
		candidates, err = h.batchGetCandidates(ctx, ids, wing, room)
		if err != nil {
			return nil, err
		}
		candidates = orderCandidatesByIDs(ids, candidates)
		// Stop when we have enough results, or when no filter is active (single pass),
		// or when we have already searched the full index.
		if len(candidates) >= limit || !wideSearch || searchK >= totalVectors {
			break
		}

		// Expand: 4× each time until the whole index is covered.
		next := searchK * 4
		if next > totalVectors {
			next = totalVectors
		}
		if next == searchK {
			break // no progress possible
		}
		searchK = next
	}

	if len(candidates) > limit {
		candidates = candidates[:limit]
	}

	return candidates, nil
}

// orderCandidatesByIDs restores the ANN order after relational hydration. Rows
// missing from the repository (or filtered out there) are skipped, and
// repeated rows for the same fingerprint are returned only once.
func orderCandidatesByIDs(ids []uuid.UUID, candidates []*entities.Candidate) []*entities.Candidate {
	byVerbatimID := make(map[uuid.UUID][]*entities.Candidate, len(candidates))
	seenCandidateIDs := make(map[uuid.UUID]struct{}, len(candidates))
	for _, candidate := range candidates {
		if candidate == nil || candidate.Memory == nil || candidate.Verbatim == nil {
			continue
		}
		candidateID := candidate.ID()
		if _, duplicate := seenCandidateIDs[candidateID]; duplicate {
			continue
		}
		seenCandidateIDs[candidateID] = struct{}{}
		verbatimID := candidate.Verbatim.ID
		byVerbatimID[verbatimID] = append(byVerbatimID[verbatimID], candidate)
	}
	for _, group := range byVerbatimID {
		sort.Slice(group, func(i, j int) bool {
			return group[i].ID().String() < group[j].ID().String()
		})
	}

	ordered := make([]*entities.Candidate, 0, len(candidates))
	seenIDs := make(map[uuid.UUID]struct{}, len(ids))
	for _, id := range ids {
		if _, duplicate := seenIDs[id]; duplicate {
			continue
		}
		seenIDs[id] = struct{}{}
		ordered = append(ordered, byVerbatimID[id]...)
	}
	return ordered
}

// batchGetCandidates fetches multiple candidates using the EmbeddingSource interface
func (h *HNSWStore) batchGetCandidates(ctx context.Context, ids []uuid.UUID, wing, room *string) ([]*entities.Candidate, error) {
	return h.store.GetCandidatesWithEmbeddings(ctx, ids, wing, room)
}

// GetCausalCandidates hydrates causal neighbors, including contested evidence
// intentionally excluded from the active vector graph.
func (h *HNSWStore) GetCausalCandidates(ctx context.Context, ids []uuid.UUID) ([]*entities.Candidate, error) {
	hydrator, ok := h.store.(ports.CausalCandidateHydrator)
	if !ok {
		return nil, nil
	}
	return hydrator.GetCausalCandidates(ctx, ids)
}

// AddCandidate implements VectorStore
func (h *HNSWStore) AddCandidate(ctx context.Context, c *entities.Candidate) error {
	if c == nil || c.Verbatim == nil {
		return fmt.Errorf("cannot index a nil candidate")
	}
	if len(c.Embedding) != h.dimension {
		return fmt.Errorf("embedding dimension mismatch: got %d, expected %d", len(c.Embedding), h.dimension)
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	// Updates may reuse the same verbatim ID. Remove the old node first so
	// repeated writes cannot leave stale duplicate vectors in the graph.
	if oldID, ok := h.uuidToID[c.Verbatim.ID]; ok {
		h.graph.Delete(oldID)
		delete(h.idToUUID, oldID)
	}
	if h.graph.Len() == 0 {
		// coder/hnsw can retain an empty layer after deleting the last node;
		// replace it so the next Add starts from a valid empty graph.
		h.graph = h.newGraph()
	}

	id := h.getNextID()
	h.idToUUID[id] = c.Verbatim.ID
	h.uuidToID[c.Verbatim.ID] = id

	n := node{
		id:        id,
		embedding: floatsToEmbedding(c.Embedding),
	}

	h.graph.Add(n)
	return nil
}

// Delete implements VectorStore
func (h *HNSWStore) Delete(ctx context.Context, id uuid.UUID) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	if strID, ok := h.uuidToID[id]; ok {
		h.graph.Delete(strID)
		delete(h.uuidToID, id)
		delete(h.idToUUID, strID)
	}
	return nil
}

// ClearAll implements VectorStore
func (h *HNSWStore) ClearAll(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.graph = h.newGraph()
	h.idToUUID = make(map[string]uuid.UUID)
	h.uuidToID = make(map[uuid.UUID]string)
	h.nextID = 0
	// An empty graph is a valid, searchable index. Keeping it ready also lets
	// subsequent AddCandidate calls become searchable without a rebuild.
	h.ready = true

	if h.indexPath != "" {
		_ = os.Remove(h.indexPath)
	}

	return nil
}

// ClearByRoom implements VectorStore
func (h *HNSWStore) ClearByRoom(ctx context.Context, wing string, room *string) error {
	// Rebuild the index from the database, which has already been cleared
	return h.BuildFromStore(ctx)
}

// BuildFromStore builds the index from existing data in the store
func (h *HNSWStore) BuildFromStore(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()

	embeddings, err := h.store.GetAllEmbeddings(ctx)
	if err != nil {
		// A failed rebuild must never leave the previous graph marked ready:
		// after a committed consolidation or revocation it would keep serving
		// stale vectors until a manual reindex. Reset like the mismatch path
		// below, so Search reports "HNSW index not ready" and the fallback
		// vector store switches to SQL-backed search.
		h.graph = h.newGraph()
		h.idToUUID = make(map[string]uuid.UUID)
		h.uuidToID = make(map[uuid.UUID]string)
		h.nextID = 0
		h.ready = false
		log.Printf("[Vector] BuildFromStore failed: %v; index reset and marked not ready", err)
		return fmt.Errorf("failed to query embeddings: %w", err)
	}

	// Rebuild from a clean graph. This method is also used for recovery after a
	// stale/corrupt index and must not append a second copy of every vector.
	h.graph = h.newGraph()
	h.idToUUID = make(map[string]uuid.UUID, len(embeddings))
	h.uuidToID = make(map[uuid.UUID]string, len(embeddings))
	h.nextID = 0
	h.ready = false
	sort.Slice(embeddings, func(i, j int) bool {
		return embeddings[i].ID.String() < embeddings[j].ID.String()
	})

	count := 0
	modelHashMismatches := 0
	dimensionMismatches := 0
	for _, emb := range embeddings {
		if h.modelHash != "" && emb.ModelHash != "" && emb.ModelHash != h.modelHash {
			log.Printf("[Vector] Warning: skipping embedding %s from model %s; expected %s", emb.ID, emb.ModelHash, h.modelHash)
			modelHashMismatches++
			continue
		}
		if len(emb.Vector) != h.dimension {
			log.Printf("[Vector] Warning: skipping embedding %s with wrong dimension: got %d, expected %d", emb.ID, len(emb.Vector), h.dimension)
			dimensionMismatches++
			continue
		}
		// Add to HNSW
		strID := h.getNextID()
		h.idToUUID[strID] = emb.ID
		h.uuidToID[emb.ID] = strID

		n := node{
			id:        strID,
			embedding: floatsToEmbedding(emb.Vector),
		}
		h.graph.Add(n)
		count++
	}

	if modelHashMismatches > 0 || dimensionMismatches > 0 {
		return fmt.Errorf("HNSW index incomplete: skipped authoritative embeddings (model hash mismatch: %d, dimension mismatch: %d)", modelHashMismatches, dimensionMismatches)
	}

	h.ready = true
	log.Printf("[Vector] Index ready: %d vectors, %dd dims", count, h.dimension)
	return nil
}

// Rebuild reconstructs the index from the authoritative embedding store and
// persists it atomically. It is used after a write/delete cannot be reflected
// in the in-memory graph.
func (h *HNSWStore) Rebuild(ctx context.Context) error {
	if err := h.BuildFromStore(ctx); err != nil {
		return err
	}
	return h.Save()
}

// IsReady returns whether the index is ready for queries
func (h *HNSWStore) IsReady() bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.ready
}

// Stats returns index statistics
func (h *HNSWStore) Stats() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.graph.Len()
}

// CompareEmbeddingIDs returns distinct authoritative IDs missing from the
// index and distinct indexed IDs absent from the authoritative store.
func (h *HNSWStore) CompareEmbeddingIDs(authoritativeIDs []uuid.UUID) (missing, orphaned int) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	authoritative := make(map[uuid.UUID]struct{}, len(authoritativeIDs))
	for _, id := range authoritativeIDs {
		authoritative[id] = struct{}{}
		if _, indexed := h.uuidToID[id]; !indexed {
			missing++
		}
	}
	for id := range h.uuidToID {
		if _, exists := authoritative[id]; !exists {
			orphaned++
		}
	}
	return missing, orphaned
}

func (h *HNSWStore) getNextID() string {
	id := fmt.Sprintf("node_%d", h.nextID)
	h.nextID++
	return id
}

func floatsToEmbedding(v []float32) hnsw.Embedding {
	return v
}

// hnswNodeData represents a node to persist
type hnswNodeData struct {
	ID        string    // ID interne
	UUID      string    // UUID original
	Embedding []float32 // Vecteur
}

const hnswIndexFormatVersion = "1.0"

// hnswIndexData represents the complete data to persist
type hnswIndexData struct {
	Version   string            // Format version
	Dimension int               // Embedding dimension
	ModelHash string            // Embedding model hash
	NodeCount int               // Number of nodes
	Nodes     []hnswNodeData    // Node data
	UUIDToID  map[string]string // Mapping UUID -> internal ID
	NextID    int               // Next available ID
	SavedAt   time.Time         // Save timestamp
}

// Save persists the complete HNSW index to disk (mappings + all nodes with embeddings)
func (h *HNSWStore) Save() error {
	if h.indexPath == "" {
		return nil
	}

	h.mu.RLock()
	defer h.mu.RUnlock()
	if err := h.validateExistingIndexEncryption(); err != nil {
		return err
	}

	// Prepare mapping data
	uuidToID := make(map[string]string)

	// Collect all nodes from the graph
	nodes := make([]hnswNodeData, 0, h.graph.Len())
	for uuid, id := range h.uuidToID {
		if h.graph.Len() == 0 {
			break
		}
		// Retrieve node from graph
		n, ok := h.graph.Lookup(id)
		if !ok {
			continue // Node not found in graph
		}
		uuidToID[uuid.String()] = id

		// Copy embedding
		embedding := make([]float32, len(n.Embedding()))
		copy(embedding, n.Embedding())

		nodes = append(nodes, hnswNodeData{
			ID:        id,
			UUID:      uuid.String(),
			Embedding: embedding,
		})
	}
	sort.Slice(nodes, func(i, j int) bool { return hnswNodeIDLess(nodes[i].ID, nodes[j].ID) })

	// Build complete data structure
	data := hnswIndexData{
		Version:   hnswIndexFormatVersion,
		Dimension: h.dimension,
		ModelHash: h.modelHash,
		NodeCount: len(nodes),
		Nodes:     nodes,
		UUIDToID:  uuidToID,
		NextID:    h.nextID,
		SavedAt:   time.Now(),
	}

	// Encode in memory (required for optional encryption)
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(data); err != nil {
		return fmt.Errorf("failed to encode index: %w", err)
	}
	payload := buf.Bytes()

	// Optional AES-256-GCM encryption
	if len(h.encryptionKey) == 32 {
		encrypted, err := h.encryptAESGCM(payload)
		if err != nil {
			return fmt.Errorf("failed to encrypt index: %w", err)
		}
		payload = encrypted
		log.Printf("[Vector] HNSW index encrypted (AES-256-GCM)")
	}

	// Atomic save: write to .tmp then rename
	tmpPath := h.indexPath + ".tmp"
	if err := os.WriteFile(tmpPath, payload, 0o600); err != nil {
		return fmt.Errorf("failed to write temp index file: %w", err)
	}

	// Atomic replacement
	if err := os.Rename(tmpPath, h.indexPath); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("failed to rename index file: %w", err)
	}

	// Calculate and write checksum on the final file (encrypted or not)
	written, err := os.ReadFile(h.indexPath)
	if err != nil {
		return fmt.Errorf("failed to read saved index for checksum: %w", err)
	}
	hash := sha256.Sum256(written)
	checksumPath := h.indexPath + ".sha256"
	//nolint:gosec // G703: checksumPath is derived from the configured index path, matching the index file written above.
	if err := os.WriteFile(checksumPath, []byte(hex.EncodeToString(hash[:])), 0o600); err != nil {
		return fmt.Errorf("failed to write checksum file: %w", err)
	}

	encrypted := len(h.encryptionKey) == 32
	log.Printf("[Vector] HNSW index saved: %d vectors, %d mappings, encrypted=%v", data.NodeCount, len(data.UUIDToID), encrypted)
	return nil
}

// validateExistingIndexEncryption prevents replacing an encrypted or opaque
// index with plaintext (or with ciphertext from an unverified key).
func (h *HNSWStore) validateExistingIndexEncryption() error {
	raw, err := os.ReadFile(h.indexPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("failed to inspect existing index encryption: %w", err)
	}
	if len(h.encryptionKey) == 32 {
		if _, err := h.decryptAESGCM(raw); err == nil {
			return nil
		}
	}
	if isPlaintextHNSWIndex(raw) {
		return nil
	}
	return fmt.Errorf("refusing to overwrite an encrypted or unreadable HNSW index without its valid encryption key")
}

func isPlaintextHNSWIndex(raw []byte) bool {
	var data hnswIndexData
	if err := gob.NewDecoder(bytes.NewReader(raw)).Decode(&data); err == nil && data.Version == hnswIndexFormatVersion {
		return true
	}
	var legacy struct {
		UUIDToID map[string]string
		NextID   int
	}
	return gob.NewDecoder(bytes.NewReader(raw)).Decode(&legacy) == nil && legacy.UUIDToID != nil
}

// Load loads the complete HNSW index from disk (mappings + all nodes with embeddings)
func (h *HNSWStore) Load() error {
	if h.indexPath == "" {
		return nil
	}

	// Check if file exists
	if _, err := os.Stat(h.indexPath); os.IsNotExist(err) {
		log.Printf("[Vector] HNSW index file not found, will build from scratch")
		return nil
	}

	// Read raw bytes from file (encrypted or not)
	raw, err := os.ReadFile(h.indexPath)
	if err != nil {
		return fmt.Errorf("failed to read index file: %w", err)
	}

	// Verify checksum on raw bytes (before decryption)
	checksumPath := h.indexPath + ".sha256"
	if checksumData, err := os.ReadFile(checksumPath); err == nil {
		hash := sha256.Sum256(raw)
		expected := hex.EncodeToString(hash[:])
		if expected != string(checksumData) {
			log.Printf("[Vector] HNSW index checksum mismatch. Rebuild required.")
			return fmt.Errorf("index checksum mismatch")
		}
	}

	// Optional AES-256-GCM decryption
	payload := raw
	if len(h.encryptionKey) == 32 {
		decrypted, err := h.decryptAESGCM(raw)
		if err != nil {
			return fmt.Errorf("failed to decrypt index (wrong key?): %w", err)
		}
		payload = decrypted
		log.Printf("[Vector] HNSW index decrypted (AES-256-GCM)")
	}

	// Decode data
	var data hnswIndexData
	if err := gob.NewDecoder(bytes.NewReader(payload)).Decode(&data); err != nil {
		// Try loading old format (without Nodes) — only if not encrypted
		if len(h.encryptionKey) == 32 {
			return fmt.Errorf("failed to decode encrypted index: %w", err)
		}
		var oldData struct {
			UUIDToID map[string]string
			NextID   int
		}
		if err := gob.NewDecoder(bytes.NewReader(payload)).Decode(&oldData); err != nil {
			return fmt.Errorf("failed to decode index: %w", err)
		}
		// Migrate from old format
		data.Version = hnswIndexFormatVersion
		data.UUIDToID = oldData.UUIDToID
		data.NextID = oldData.NextID
		data.Dimension = h.dimension
		data.Nodes = nil
		log.Printf("[Vector] Loaded legacy index format, will rebuild graph from DB")
	}

	// Verify version
	if data.Version != hnswIndexFormatVersion {
		return fmt.Errorf("unsupported index version: %s", data.Version)
	}

	// Vérifier la dimension
	if data.Dimension != 0 && data.Dimension != h.dimension {
		return fmt.Errorf("dimension mismatch: saved=%d, expected=%d", data.Dimension, h.dimension)
	}

	// Verify model hash
	if data.ModelHash != "" && h.modelHash != "" && data.ModelHash != h.modelHash {
		return fmt.Errorf("model hash mismatch: saved=%s, expected=%s", data.ModelHash, h.modelHash)
	}
	if len(data.Nodes) > 0 {
		if err := h.validateLoadedIndex(data); err != nil {
			return err
		}
	}
	sort.Slice(data.Nodes, func(i, j int) bool { return hnswNodeIDLess(data.Nodes[i].ID, data.Nodes[j].ID) })

	h.mu.Lock()
	defer h.mu.Unlock()
	graph := h.newGraph()
	loadedIDToUUID := make(map[string]uuid.UUID, len(data.UUIDToID))
	loadedUUIDToID := make(map[uuid.UUID]string, len(data.UUIDToID))

	// Restore mappings
	for uuidStr, id := range data.UUIDToID {
		idUUID, err := uuid.Parse(uuidStr)
		if err != nil {
			log.Printf("[Vector] Warning: invalid UUID in index file: %s", uuidStr)
			continue
		}
		loadedUUIDToID[idUUID] = id
		loadedIDToUUID[id] = idUUID
	}

	// If we have saved nodes, rebuild the graph
	if len(data.Nodes) > 0 {
		for _, nodeData := range data.Nodes {
			// Verify vector dimension
			if len(nodeData.Embedding) != h.dimension {
				return fmt.Errorf("index node dimension mismatch: node=%s, got=%d, expected=%d",
					nodeData.ID, len(nodeData.Embedding), h.dimension)
			}

			n := node{
				id:        nodeData.ID,
				embedding: floatsToEmbedding(nodeData.Embedding),
			}
			graph.Add(n)
		}

		// A partially materialized graph must stay unavailable to searches.
		if graph.Len() != len(data.Nodes) {
			return fmt.Errorf("index node count mismatch: loaded=%d, saved=%d", graph.Len(), len(data.Nodes))
		}

		h.graph = graph
		h.uuidToID = loadedUUIDToID
		h.idToUUID = loadedIDToUUID
		h.nextID = data.NextID
		h.ready = true
		log.Printf("[Vector] HNSW index loaded: %d vectors, %d mappings (saved at %s)",
			graph.Len(), len(h.uuidToID), data.SavedAt.Format(time.RFC3339))
		return nil
	}

	h.graph = graph
	h.uuidToID = loadedUUIDToID
	h.idToUUID = loadedIDToUUID
	h.nextID = data.NextID
	h.ready = false
	log.Printf("[Vector] HNSW mappings loaded: %d mappings, nextID=%d (graph will be rebuilt)",
		len(h.uuidToID), h.nextID)
	return nil
}

func hnswNodeIDLess(left, right string) bool {
	leftIndex, leftErr := strconv.Atoi(strings.TrimPrefix(left, "node_"))
	rightIndex, rightErr := strconv.Atoi(strings.TrimPrefix(right, "node_"))
	if leftErr == nil && rightErr == nil {
		return leftIndex < rightIndex
	}
	return left < right
}

// ReplaceFrom installs a fully built graph after an embedding migration has
// promoted its authoritative vectors. The persisted index is rewritten only
// after the candidate graph passed its complete-build checks.
func (h *HNSWStore) ReplaceFrom(candidate *HNSWStore) error {
	if candidate == nil || candidate == h {
		return fmt.Errorf("candidate HNSW store is invalid")
	}
	candidate.mu.RLock()
	if !candidate.ready {
		candidate.mu.RUnlock()
		return fmt.Errorf("candidate HNSW index is not ready")
	}
	if candidate.dimension != h.dimension || candidate.modelHash != h.modelHash {
		candidate.mu.RUnlock()
		return fmt.Errorf("candidate HNSW model mismatch: got hash=%s dimension=%d, expected hash=%s dimension=%d", candidate.modelHash, candidate.dimension, h.modelHash, h.dimension)
	}
	graph := candidate.graph
	ids := make(map[string]uuid.UUID, len(candidate.idToUUID))
	for id, memoryID := range candidate.idToUUID {
		ids[id] = memoryID
	}
	uuidIDs := make(map[uuid.UUID]string, len(candidate.uuidToID))
	for memoryID, id := range candidate.uuidToID {
		uuidIDs[memoryID] = id
	}
	nextID := candidate.nextID
	candidate.mu.RUnlock()

	h.mu.Lock()
	h.graph = graph
	h.idToUUID = ids
	h.uuidToID = uuidIDs
	h.nextID = nextID
	h.ready = true
	h.mu.Unlock()

	return h.Save()
}

// validateLoadedIndex rejects persisted graphs that do not exactly cover the
// currently compatible authoritative embeddings. This also detects partial
// version-1 indexes written before completeness was enforced during builds.
func (h *HNSWStore) validateLoadedIndex(data hnswIndexData) error {
	embeddings, err := h.store.GetAllEmbeddings(context.Background())
	if err != nil {
		return fmt.Errorf("failed to validate persisted index against embeddings: %w", err)
	}
	if len(data.Nodes) != len(data.UUIDToID) {
		return fmt.Errorf("index node count mismatch: nodes=%d, mappings=%d", len(data.Nodes), len(data.UUIDToID))
	}

	expected := make(map[uuid.UUID][]float32, len(embeddings))
	for _, embedding := range embeddings {
		if embedding == nil {
			return fmt.Errorf("authoritative embedding mismatch: nil embedding")
		}
		if h.modelHash != "" && embedding.ModelHash != "" && embedding.ModelHash != h.modelHash {
			return fmt.Errorf("authoritative embedding model hash mismatch: embedding=%s, got=%s, expected=%s", embedding.ID, embedding.ModelHash, h.modelHash)
		}
		if len(embedding.Vector) != h.dimension {
			return fmt.Errorf("authoritative embedding dimension mismatch: embedding=%s, got=%d, expected=%d", embedding.ID, len(embedding.Vector), h.dimension)
		}
		expected[embedding.ID] = embedding.Vector
	}

	indexed := make(map[uuid.UUID]string, len(data.UUIDToID))
	nodeIDs := make(map[string]uuid.UUID, len(data.Nodes))
	for idString, nodeID := range data.UUIDToID {
		id, err := uuid.Parse(idString)
		if err != nil {
			return fmt.Errorf("invalid UUID in persisted index mapping: %s", idString)
		}
		if _, duplicate := indexed[id]; duplicate {
			return fmt.Errorf("duplicate UUID in persisted index mapping: %s", id)
		}
		indexed[id] = nodeID
	}
	for _, nodeData := range data.Nodes {
		id, err := uuid.Parse(nodeData.UUID)
		if err != nil {
			return fmt.Errorf("invalid UUID in persisted index node: %s", nodeData.UUID)
		}
		if previous, duplicate := nodeIDs[nodeData.ID]; duplicate {
			return fmt.Errorf("duplicate node ID in persisted index: %s maps to %s and %s", nodeData.ID, previous, id)
		}
		nodeIDs[nodeData.ID] = id
		if mappedID, ok := indexed[id]; !ok || mappedID != nodeData.ID {
			return fmt.Errorf("index mapping mismatch for embedding %s", id)
		}
		authoritative, ok := expected[id]
		if !ok {
			return fmt.Errorf("authoritative embedding count mismatch: index contains stale %s", id)
		}
		if len(nodeData.Embedding) != len(authoritative) {
			return fmt.Errorf("authoritative embedding vector mismatch: embedding=%s, indexed dimension=%d, authoritative dimension=%d", id, len(nodeData.Embedding), len(authoritative))
		}
		for i, value := range authoritative {
			if nodeData.Embedding[i] != value {
				return fmt.Errorf("authoritative embedding vector mismatch: embedding=%s, coordinate=%d", id, i)
			}
		}
	}

	for id := range expected {
		if _, ok := indexed[id]; !ok {
			return fmt.Errorf("authoritative embedding count mismatch: index is missing %s", id)
		}
	}
	for id := range indexed {
		if _, ok := expected[id]; !ok {
			return fmt.Errorf("authoritative embedding count mismatch: index contains stale %s", id)
		}
	}
	return nil
}

// timeUnix converts Unix timestamp (float64) to time.Time
func timeUnix(sec float64) time.Time {
	return time.Unix(int64(sec), 0)
}

var _ ports.VectorStore = (*HNSWStore)(nil)
