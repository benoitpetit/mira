package benchmark

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	mira "github.com/benoitpetit/mira/pkg/mira"
	"github.com/google/uuid"
)

func TestIngestQualityMemoriesPreservesGlobalDatasetOrder(t *testing.T) {
	store := newRecordingQualityMemoryStore()
	store.twoActive = make(chan struct{})
	store.release = make(chan struct{})
	dataset := Dataset{Memories: []Memory{
		{ID: "a-1", Content: "a-1", Wing: "wing-a", Room: "room"},
		{ID: "b-1", Content: "b-1", Wing: "wing-b", Room: "room"},
		{ID: "a-2", Content: "a-2", Wing: "wing-a", Room: "room"},
		{ID: "c-1", Content: "c-1", Wing: "wing-c", Room: "room"},
	}}
	type result struct {
		ids map[string]string
		err error
	}
	done := make(chan result, 1)
	go func() {
		ids, err := ingestQualityMemories(context.Background(), store, dataset)
		done <- result{ids: ids, err: err}
	}()

	select {
	case <-store.twoActive:
		close(store.release)
		<-done
		t.Fatal("quality ingestion stored memories concurrently and could change HNSW insertion order")
	case <-time.After(50 * time.Millisecond):
		close(store.release)
	}
	outcome := <-done
	if outcome.err != nil {
		t.Fatalf("ingestQualityMemories: %v", outcome.err)
	}
	if store.provenanceCalls != len(dataset.Memories) || store.regularCalls != 0 {
		t.Fatalf("store calls = provenance:%d regular:%d, want provenance:%d regular:0", store.provenanceCalls, store.regularCalls, len(dataset.Memories))
	}
	if store.maxActive != 1 {
		t.Fatalf("maximum active stores = %d, want sequential insertion", store.maxActive)
	}
	if got, want := store.calls, []string{"a-1", "b-1", "a-2", "c-1"}; !equalStrings(got, want) {
		t.Fatalf("global store order = %v, want %v", got, want)
	}
	for _, memory := range dataset.Memories {
		verbatimID := store.verbatimIDs[memory.Content]
		if got, want := outcome.ids[verbatimID], memory.ID; got != want {
			t.Errorf("stable ID mapping for %q = %q, want %q", memory.ID, got, want)
		}
	}
}

func TestIngestQualityMemoriesFallsBackWhenStatusIsUnavailableOrStorageIsNonEmpty(t *testing.T) {
	for _, tc := range []struct {
		name      string
		statusErr error
		stats     *valueobjects.Stats
	}{
		{name: "status error", statusErr: errors.New("status unavailable")},
		{name: "non-empty storage", stats: &valueobjects.Stats{VerbatimCount: 1, FingerprintCount: 1, EmbeddingCount: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newRecordingQualityMemoryStore()
			store.statusErr = tc.statusErr
			if tc.stats != nil {
				store.status = &mira.GetStatusOutput{Stats: tc.stats}
			}
			dataset := qualityMemoryDataset()

			if _, err := ingestQualityMemories(context.Background(), store, dataset); err != nil {
				t.Fatalf("ingestQualityMemories: %v", err)
			}
			if store.regularCalls != len(dataset.Memories) || store.provenanceCalls != 0 {
				t.Fatalf("store calls = regular:%d provenance:%d, want regular:%d provenance:0", store.regularCalls, store.provenanceCalls, len(dataset.Memories))
			}
		})
	}
}

func TestIngestQualityMemoriesFallsBackForDuplicateScopedContent(t *testing.T) {
	store := newRecordingQualityMemoryStore()
	dataset := Dataset{Memories: []Memory{
		{ID: "one", Content: "same memory", Wing: "wing", Room: "room"},
		{ID: "two", Content: "same memory", Wing: "wing", Room: "room"},
	}}

	if _, err := ingestQualityMemories(context.Background(), store, dataset); err != nil {
		t.Fatalf("ingestQualityMemories: %v", err)
	}
	if store.regularCalls != len(dataset.Memories) || store.provenanceCalls != 0 {
		t.Fatalf("store calls = regular:%d provenance:%d, want regular:%d provenance:0", store.regularCalls, store.provenanceCalls, len(dataset.Memories))
	}
}

func TestIngestQualityMemoriesDetectsDuplicatesAfterSecretRedaction(t *testing.T) {
	store := newRecordingQualityMemoryStore()
	dataset := Dataset{Memories: []Memory{
		{ID: "one", Content: `api_key="first-secret"`, Wing: "wing", Room: "room"},
		{ID: "two", Content: `api_key="second-secret"`, Wing: "wing", Room: "room"},
	}}

	if _, err := ingestQualityMemories(context.Background(), store, dataset); err != nil {
		t.Fatalf("ingestQualityMemories: %v", err)
	}
	if store.regularCalls != len(dataset.Memories) || store.provenanceCalls != 0 {
		t.Fatalf("store calls = regular:%d provenance:%d, want regular:%d provenance:0", store.regularCalls, store.provenanceCalls, len(dataset.Memories))
	}
}

func qualityMemoryDataset() Dataset {
	return Dataset{Memories: []Memory{
		{ID: "one", Content: "memory one", Wing: "wing-a", Room: "room"},
		{ID: "two", Content: "memory two", Wing: "wing-b", Room: "room"},
	}}
}

type recordingQualityMemoryStore struct {
	mu              sync.Mutex
	status          *mira.GetStatusOutput
	statusErr       error
	regularCalls    int
	provenanceCalls int
	active          int
	maxActive       int
	calls           []string
	verbatimIDs     map[string]string
	twoActive       chan struct{}
	release         chan struct{}
}

func newRecordingQualityMemoryStore() *recordingQualityMemoryStore {
	return &recordingQualityMemoryStore{
		status:      &mira.GetStatusOutput{Stats: valueobjects.NewStats()},
		verbatimIDs: make(map[string]string),
	}
}

func (s *recordingQualityMemoryStore) GetStatus(context.Context) (*mira.GetStatusOutput, error) {
	return s.status, s.statusErr
}

func (s *recordingQualityMemoryStore) Store(_ context.Context, content, wing string, _ *string, _ *mira.MemoryType) (*mira.StoreMemoryOutput, error) {
	s.mu.Lock()
	s.regularCalls++
	s.mu.Unlock()
	return s.qualityStoreOutput(content), nil
}

func (s *recordingQualityMemoryStore) StoreWithProvenance(_ context.Context, content, wing string, _ *string, _ *mira.MemoryType, _ *mira.MemoryProvenance) (*mira.StoreMemoryOutput, error) {
	s.mu.Lock()
	s.provenanceCalls++
	s.active++
	if s.active > s.maxActive {
		s.maxActive = s.active
	}
	if s.twoActive != nil && s.active >= 2 {
		select {
		case <-s.twoActive:
		default:
			close(s.twoActive)
		}
	}
	s.calls = append(s.calls, content)
	s.mu.Unlock()

	if s.release != nil {
		<-s.release
	}

	s.mu.Lock()
	s.active--
	s.verbatimIDs[content] = uuid.NewString()
	verbatimID := s.verbatimIDs[content]
	s.mu.Unlock()
	return &mira.StoreMemoryOutput{FingerprintID: uuid.NewString(), VerbatimID: verbatimID}, nil
}

func (s *recordingQualityMemoryStore) qualityStoreOutput(content string) *mira.StoreMemoryOutput {
	s.mu.Lock()
	s.verbatimIDs[content] = uuid.NewString()
	verbatimID := s.verbatimIDs[content]
	s.mu.Unlock()
	return &mira.StoreMemoryOutput{FingerprintID: uuid.NewString(), VerbatimID: verbatimID}
}

func equalStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range want {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
