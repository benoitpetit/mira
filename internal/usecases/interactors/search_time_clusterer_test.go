package interactors

import (
	"testing"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/google/uuid"
)

func TestClusterCandidates(t *testing.T) {
	v1 := entities.NewVerbatim("a", "w", nil)
	v2 := entities.NewVerbatim("b", "w", nil)
	v3 := entities.NewVerbatim("c", "w", nil)
	v4 := entities.NewVerbatim("d", "w", nil)

	fp1 := &entities.Fingerprint{ID: v1.ID, VerbatimID: v1.ID, Type: valueobjects.TypeFact}
	fp2 := &entities.Fingerprint{ID: v2.ID, VerbatimID: v2.ID, Type: valueobjects.TypeFact}
	fp3 := &entities.Fingerprint{ID: v3.ID, VerbatimID: v3.ID, Type: valueobjects.TypeFact}
	fp4 := &entities.Fingerprint{ID: v4.ID, VerbatimID: v4.ID, Type: valueobjects.TypeFact}

	// v1 and v2 are very similar, v3 and v4 are distinct
	candidates := []*entities.Candidate{
		entities.NewCandidate(fp1, v1, []float32{1, 0, 0, 0}),
		entities.NewCandidate(fp2, v2, []float32{0.99, 0.01, 0, 0}),
		entities.NewCandidate(fp3, v3, []float32{0, 1, 0, 0}),
		entities.NewCandidate(fp4, v4, []float32{0, 0, 1, 0}),
	}

	clusters := clusterCandidates(candidates, 0.95)
	if len(clusters) != 3 {
		t.Errorf("expected 3 clusters, got %d", len(clusters))
	}
}

func TestSelectClusterRepresentatives(t *testing.T) {
	v1 := entities.NewVerbatim("a", "w", nil)
	v2 := entities.NewVerbatim("b", "w", nil)
	v3 := entities.NewVerbatim("c", "w", nil)

	fp1 := &entities.Fingerprint{ID: v1.ID, VerbatimID: v1.ID, Type: valueobjects.TypeFact}
	fp2 := &entities.Fingerprint{ID: v2.ID, VerbatimID: v2.ID, Type: valueobjects.TypeFact}
	fp3 := &entities.Fingerprint{ID: v3.ID, VerbatimID: v3.ID, Type: valueobjects.TypeFact}

	c1 := entities.NewCandidate(fp1, v1, []float32{1, 0, 0})
	c1.Relevance = 0.5
	c1.Density = 0.5
	c1.Score = 0.25
	c2 := entities.NewCandidate(fp2, v2, []float32{1, 0, 0})
	c2.Relevance = 0.9
	c2.Density = 0.9
	c2.Score = 0.81
	c3 := entities.NewCandidate(fp3, v3, []float32{0, 1, 0})
	c3.Relevance = 0.6
	c3.Density = 0.6
	c3.Score = 0.36

	clusters := [][]*entities.Candidate{
		{c1, c2},
		{c3},
	}

	reps := selectClusterRepresentatives(clusters)
	if len(reps) != 3 {
		t.Fatalf("expected 3 representatives, got %d", len(reps))
	}
	if reps[0].ID() != v2.ID || reps[1].ID() != v1.ID || reps[2].ID() != v3.ID {
		t.Errorf("representatives = %s, %s, %s; want v2, v1, v3", reps[0].ID(), reps[1].ID(), reps[2].ID())
	}
}

func TestSelectClusterRepresentativesKeepsSecondBestForSimilarCluster(t *testing.T) {
	makeCandidate := func(label string, score float64) *entities.Candidate {
		verbatim := entities.NewVerbatim(label, "w", nil)
		candidate := entities.NewCandidate(&entities.Fingerprint{ID: verbatim.ID}, verbatim, []float32{1, 0, 0})
		candidate.Score = score
		return candidate
	}
	best := makeCandidate("best", 0.9)
	second := makeCandidate("second", 0.8)
	distinct := makeCandidate("distinct", 0.5)
	distinct.Embedding = []float32{0, 1, 0}

	reps := selectClusterRepresentatives([][]*entities.Candidate{{best, second}, {distinct}})
	if len(reps) != 3 {
		t.Fatalf("representatives = %d, want both similar candidates and the distinct one", len(reps))
	}
	if reps[0].ID() != best.ID() || reps[1].ID() != second.ID() {
		t.Fatalf("similar cluster order = %v, %v; want best then second best", reps[0].ID(), reps[1].ID())
	}
	if reps[2].ID() != distinct.ID() {
		t.Fatalf("singleton representative = %s, want %s", reps[2].ID(), distinct.ID())
	}
}

func TestSelectClusterRepresentativesUsesQueryScore(t *testing.T) {
	v1 := entities.NewVerbatim("low query score", "w", nil)
	v2 := entities.NewVerbatim("high query score", "w", nil)
	c1 := entities.NewCandidate(&entities.Fingerprint{ID: v1.ID}, v1, []float32{1, 0})
	c2 := entities.NewCandidate(&entities.Fingerprint{ID: v2.ID}, v2, []float32{1, 0})
	c1.Relevance, c1.Density, c1.Score = .95, .95, .10
	c2.Relevance, c2.Density, c2.Score = .60, .60, .90

	reps := selectClusterRepresentatives([][]*entities.Candidate{{c1, c2}})
	if len(reps) != 2 || reps[0].ID() != v2.ID || reps[1].ID() != v1.ID {
		t.Fatalf("expected both candidates ordered by query score, got %+v", reps)
	}
}

func TestClusterCandidatesAvoidsTransitiveChains(t *testing.T) {
	vectors := [][]float32{{1, 0}, {0.94, 0.342}, {0.766, 0.643}}
	candidates := make([]*entities.Candidate, 0, len(vectors))
	for i, vector := range vectors {
		v := entities.NewVerbatim(string(rune('a'+i)), "w", nil)
		candidates = append(candidates, entities.NewCandidate(&entities.Fingerprint{ID: v.ID}, v, vector))
	}

	clusters := clusterCandidates(candidates, .93)
	if len(clusters) != 2 {
		t.Fatalf("expected representative-based clustering to produce 2 clusters, got %d", len(clusters))
	}
}

func TestClusterRepresentativeUsesCompositeScoreForZeroScore(t *testing.T) {
	zero := &entities.Candidate{Memory: &entities.Fingerprint{ID: uuid.MustParse("00000000-0000-0000-0000-000000000001")}, Relevance: 1, Density: 1}
	bestHighID := &entities.Candidate{Memory: &entities.Fingerprint{ID: uuid.MustParse("33333333-3333-3333-3333-333333333333")}, Relevance: .4, Density: .2, Score: .5}
	bestLowID := &entities.Candidate{Memory: &entities.Fingerprint{ID: uuid.MustParse("22222222-2222-2222-2222-222222222222")}, Relevance: .3, Density: .1, Score: .5}

	representatives := selectClusterRepresentatives([][]*entities.Candidate{{zero, bestHighID, bestLowID}})
	if len(representatives) != 2 || representatives[0] != bestLowID || representatives[1] != bestHighID {
		t.Fatalf("representatives should use composite score and break ties by UUID, got %+v", representatives)
	}
}
