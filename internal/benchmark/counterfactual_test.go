package benchmark

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/benoitpetit/mira/internal/usecases/interactors"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/google/uuid"
)

const counterfactualRepetitions = 5

type counterfactualScenario struct {
	id         string
	query      string
	intent     string
	budget     int
	direct     []uuid.UUID
	candidates map[uuid.UUID]*entities.Candidate
	parents    map[uuid.UUID][]uuid.UUID
	edges      []*entities.CausalEdge
	at         *time.Time
	required   []string
	conflicts  [][2]string
}

type counterfactualVectorStore struct {
	direct  []*entities.Candidate
	all     map[uuid.UUID]*entities.Candidate
	hydrate bool
}

func (s *counterfactualVectorStore) Search(context.Context, []float32, int, *string, *string) ([]*entities.Candidate, error) {
	return append([]*entities.Candidate(nil), s.direct...), nil
}
func (*counterfactualVectorStore) SearchLexical(context.Context, string, int, *string, *string) ([]*entities.Candidate, error) {
	return nil, nil
}
func (*counterfactualVectorStore) AddCandidate(context.Context, *entities.Candidate) error {
	return nil
}
func (*counterfactualVectorStore) Delete(context.Context, uuid.UUID) error            { return nil }
func (*counterfactualVectorStore) ClearAll(context.Context) error                     { return nil }
func (*counterfactualVectorStore) ClearByRoom(context.Context, string, *string) error { return nil }
func (s *counterfactualVectorStore) GetCausalCandidates(_ context.Context, ids []uuid.UUID) ([]*entities.Candidate, error) {
	if !s.hydrate {
		return nil, nil
	}
	out := make([]*entities.Candidate, 0, len(ids))
	for _, id := range ids {
		if candidate := s.all[id]; candidate != nil {
			out = append(out, candidate)
		}
	}
	return out, nil
}

type counterfactualGraph struct {
	parents map[uuid.UUID][]uuid.UUID
	edges   []*entities.CausalEdge
}

func (g *counterfactualGraph) HasEdge(context.Context, uuid.UUID, uuid.UUID) bool { return false }
func (g *counterfactualGraph) GetParents(_ context.Context, id uuid.UUID, _ ...valueobjects.RelationType) ([]*entities.CausalNode, error) {
	nodes := make([]*entities.CausalNode, 0, len(g.parents[id]))
	for _, parentID := range g.parents[id] {
		nodes = append(nodes, &entities.CausalNode{ID: parentID})
	}
	return nodes, nil
}
func (*counterfactualGraph) GetChildren(context.Context, uuid.UUID, ...valueobjects.RelationType) ([]*entities.CausalNode, error) {
	return nil, nil
}
func (g *counterfactualGraph) GetRelationsBetween(_ context.Context, ids []uuid.UUID) ([]*entities.CausalEdge, error) {
	seen := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		seen[id] = true
	}
	out := make([]*entities.CausalEdge, 0)
	for _, edge := range g.edges {
		if seen[edge.FromID] && seen[edge.ToID] {
			out = append(out, edge)
		}
	}
	return out, nil
}

type counterfactualEmbedder struct{}

func (counterfactualEmbedder) Encode(context.Context, string) ([]float32, error) {
	vector := make([]float32, 384)
	vector[0] = 1
	return vector, nil
}

type counterfactualOverlapCache struct{}

func (counterfactualOverlapCache) Get(context.Context, uuid.UUID, uuid.UUID) (float64, bool) {
	return 0, false
}
func (counterfactualOverlapCache) Set(context.Context, uuid.UUID, uuid.UUID, float64) {}

func TestPairedNeedCounterfactualsFiveScenariosFiveRepetitions(t *testing.T) {
	scenarios := makeNeedCounterfactualScenarios()
	if len(scenarios) < 5 {
		t.Fatalf("counterfactual scenarios = %d, want at least five", len(scenarios))
	}
	baselineObservations := make([]NeedUtilityObservation, 0, len(scenarios)*counterfactualRepetitions)
	candidateObservations := make([]NeedUtilityObservation, 0, len(scenarios)*counterfactualRepetitions)
	for _, scenario := range scenarios {
		for repetition := 1; repetition <= counterfactualRepetitions; repetition++ {
			for _, variant := range []struct {
				name   string
				target *[]NeedUtilityObservation
			}{
				{name: "without-need", target: &baselineObservations},
				{name: "full", target: &candidateObservations},
			} {
				output, err := runNeedCounterfactual(scenario, variant.name)
				if err != nil {
					t.Fatalf("%s/%s repetition %d: %v", scenario.id, variant.name, repetition, err)
				}
				observation := observationFromRecall(scenario, repetition, output)
				*variant.target = append(*variant.target, observation)
			}
		}
	}

	track, err := EvaluatePairedNeedUtility(baselineObservations, candidateObservations)
	if err != nil {
		t.Fatal(err)
	}
	if track.UsefulHits < track.Baseline.UsefulHits {
		t.Fatalf("need-aware recall lost useful hits: baseline=%v full=%v", track.Baseline.UsefulHits, track.UsefulHits)
	}
	if track.MultiHopCompleteness != 1 || track.ContradictionVisibility != 1 {
		t.Fatalf("causal/conflict counterfactuals incomplete: %+v", track)
	}
	if track.Baseline.MultiHopCompleteness != 1 || track.Baseline.ContradictionVisibility != 1 {
		t.Fatalf("without-need must retain the causal graph and conflict rendering: %+v", track.Baseline)
	}
	if track.RenderedModeCounts["VERBATIM"] == 0 || track.UsefulHits == 0 || track.CostPerUsefulHit <= 0 {
		t.Fatalf("missing rendered-mode/useful-hit measurements: %+v", track)
	}
	if reportPath := os.Getenv("MIRA_NEED_UTILITY_REPORT"); reportPath != "" {
		writeCounterfactualReport(t, reportPath, track)
	}
}

func runNeedCounterfactual(scenario counterfactualScenario, variant string) (*interactors.RecallMemoryOutput, error) {
	candidates := make(map[uuid.UUID]*entities.Candidate, len(scenario.candidates))
	for id, candidate := range scenario.candidates {
		candidates[id] = cloneCounterfactualCandidate(candidate)
	}
	direct := make([]*entities.Candidate, 0, len(scenario.direct))
	for _, id := range scenario.direct {
		direct = append(direct, candidates[id])
	}
	store := &counterfactualVectorStore{direct: direct, all: candidates, hydrate: true}
	var graph ports.CausalGraph
	if len(scenario.parents) > 0 {
		graph = &counterfactualGraph{parents: scenario.parents, edges: scenario.edges}
	}
	config := interactors.DefaultRecallMemoryConfig()
	config.EnableFTS5 = false
	config.QueryExpansionEnabled = false
	config.SearchTimeClusteringEnabled = false
	config.BenchmarkAblation = "need"
	if variant == "full" {
		config.BenchmarkAblation = ""
	}
	uc := interactors.NewRecallMemory(
		store, counterfactualOverlapCache{}, graph, counterfactualEmbedder{},
		interactors.NewDefaultFingerprintRenderer(), config, nil, nil,
	)
	return uc.Execute(context.Background(), interactors.RecallMemoryInput{
		Query: scenario.query, Budget: scenario.budget, At: scenario.at, IncludeLowConfidence: true,
	})
}

func observationFromRecall(scenario counterfactualScenario, repetition int, output *interactors.RecallMemoryOutput) NeedUtilityObservation {
	observation := NeedUtilityObservation{
		ScenarioID: scenario.id, Repetition: repetition,
		ExpectedIntent: scenario.intent, ActualIntent: interactors.ClassifyQueryIntent(scenario.query).String(),
		RequiredMemoryIDs: append([]string(nil), scenario.required...),
		ConflictPairs:     append([][2]string(nil), scenario.conflicts...),
		RenderedModesByID: make(map[string]string), TokenCostsByMemoryID: make(map[string]int),
	}
	for _, selected := range output.Memories {
		id := selected.VerbatimID.String()
		observation.SelectedMemoryIDs = append(observation.SelectedMemoryIDs, id)
		observation.RenderedModesByID[id] = selected.Mode.String()
		observation.TokenCostsByMemoryID[id] = selected.TokenCost
		if strings.Contains(selected.Rendered, "CONFLICT") || strings.Contains(selected.Rendered, "CONTESTED") {
			observation.VisibleConflictIDs = append(observation.VisibleConflictIDs, id)
		}
	}
	return observation
}

func makeNeedCounterfactualScenarios() []counterfactualScenario {
	now := time.Now().UTC()
	cause := counterfactualCandidate(2, now, "SQLite was easier to operate")
	cause.Memory.Data.Reason = []string{"operational simplicity"}
	decision := counterfactualCandidate(1, now, "SQLite was selected")
	decision.Memory.Data.Decision = "Use SQLite"
	trap := counterfactualCandidate(1, now, "SQLite and Redis were both mentioned")
	causeForParaphrase := counterfactualCandidate(2, now, "The migration reduced operational work")
	causeForParaphrase.Memory.Data.Reason = []string{"less operational work"}
	historical := counterfactualCandidate(1, now, "SQLite was the active database")
	from := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	until := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	historical.Verbatim.ValidFrom, historical.Verbatim.ValidUntil = &from, &until
	current := counterfactualCandidate(2, now, "Postgres is the active database")
	currentFrom := time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC)
	current.Verbatim.ValidFrom = &currentFrom
	causalRoot := counterfactualCandidate(10, now, "Why the database changed")
	causalOne := counterfactualCandidate(11, now, "The team needed reliable writes")
	causalOne.Memory.Data.Reason = []string{"reliable writes"}
	causalTwo := counterfactualCandidate(12, now, "SQLite reduced operational complexity")
	causalTwo.Memory.Data.Reason = []string{"operational complexity"}
	contested := counterfactualCandidate(13, now, "The earlier migration caused write failures")
	contested.Verbatim.LifecycleState = entities.LifecycleContested
	contested.Memory.Data.Reason = []string{"write failures"}
	ids := map[string]uuid.UUID{
		"cause": counterfactualID(2), "decision": counterfactualID(1),
		"trap": counterfactualID(1), "paraphrase-cause": counterfactualID(2),
		"historical": counterfactualID(1), "current": counterfactualID(2),
		"causal-root": counterfactualID(10), "causal-one": counterfactualID(11),
		"causal-two": counterfactualID(12), "contested": counterfactualID(13),
	}
	past := time.Date(2024, 12, 1, 0, 0, 0, 0, time.UTC)
	return []counterfactualScenario{
		{
			id: "same-terms-cause", query: "Why did Mira choose SQLite?", intent: (interactors.QueryIntentCause | interactors.QueryIntentDecision).String(),
			budget:     32,
			direct:     []uuid.UUID{ids["decision"], ids["cause"]},
			candidates: map[uuid.UUID]*entities.Candidate{ids["decision"]: decision, ids["cause"]: cause},
			required:   []string{ids["cause"].String()},
		},
		{
			id: "same-terms-decision", query: "What decision did Mira make about SQLite?", intent: interactors.QueryIntentDecision.String(),
			budget:     32,
			direct:     []uuid.UUID{ids["decision"], ids["cause"]},
			candidates: map[uuid.UUID]*entities.Candidate{ids["decision"]: decision, ids["cause"]: cause},
			required:   []string{ids["decision"].String()},
		},
		{
			id: "paraphrase-vs-lexical-trap", query: "Why did we adopt SQLite instead of Redis?", intent: interactors.QueryIntentCause.String(),
			budget:     32,
			direct:     []uuid.UUID{ids["trap"], ids["paraphrase-cause"]},
			candidates: map[uuid.UUID]*entities.Candidate{ids["trap"]: trap, ids["paraphrase-cause"]: causeForParaphrase},
			required:   []string{ids["paraphrase-cause"].String()},
		},
		{
			id: "temporal-supersession", query: "When was SQLite the active database?", intent: interactors.QueryIntentTemporal.String(),
			budget:     32,
			direct:     []uuid.UUID{ids["historical"], ids["current"]},
			candidates: map[uuid.UUID]*entities.Candidate{ids["historical"]: historical, ids["current"]: current},
			at:         &past, required: []string{ids["historical"].String()},
		},
		{
			id: "causal-multihop-conflict", query: "Why did the database change?", intent: interactors.QueryIntentCause.String(),
			budget: 96,
			direct: []uuid.UUID{ids["causal-root"]},
			candidates: map[uuid.UUID]*entities.Candidate{
				ids["causal-root"]: causalRoot, ids["causal-one"]: causalOne,
				ids["causal-two"]: causalTwo, ids["contested"]: contested,
			},
			parents: map[uuid.UUID][]uuid.UUID{
				ids["causal-root"]: {ids["causal-one"]},
				ids["causal-one"]:  {ids["causal-two"]},
				ids["causal-two"]:  {ids["contested"]},
			},
			edges: []*entities.CausalEdge{{
				FromID: ids["causal-two"], ToID: ids["contested"],
				Relation: valueobjects.RelContradicts, Status: "confirmed", Confidence: .95,
			}},
			required:  []string{ids["causal-one"].String(), ids["causal-two"].String()},
			conflicts: [][2]string{{ids["causal-two"].String(), ids["contested"].String()}},
		},
		{
			id: "decision-vs-generic-noise", query: "What decision did we make about SQLite?", intent: interactors.QueryIntentDecision.String(),
			budget:     32,
			direct:     []uuid.UUID{ids["decision"], ids["cause"]},
			candidates: map[uuid.UUID]*entities.Candidate{ids["decision"]: decision, ids["cause"]: cause},
			required:   []string{ids["decision"].String()},
		},
	}
}

func counterfactualID(n byte) uuid.UUID {
	id, err := uuid.Parse(fmt.Sprintf("00000000-0000-0000-0000-%012x", n))
	if err != nil {
		panic(err)
	}
	return id
}

func counterfactualCandidate(id byte, createdAt time.Time, content string) *entities.Candidate {
	memoryID := counterfactualID(id)
	embedding := make([]float32, 384)
	embedding[0] = .3
	embedding[int(id)+1] = .9539392
	return &entities.Candidate{
		Memory: &entities.Fingerprint{
			ID: memoryID, VerbatimID: memoryID, Type: valueobjects.TypeSessionNote,
			FactCount: 1, TokenEstimate: 10,
		},
		Verbatim: &entities.Verbatim{
			ID: memoryID, Content: content, TokenCount: 20, CreatedAt: createdAt,
			Kind: valueobjects.KindKnowledge, Wing: "counterfactual",
			LifecycleState: entities.LifecycleActive,
		},
		Embedding: embedding,
	}
}

func cloneCounterfactualCandidate(candidate *entities.Candidate) *entities.Candidate {
	cloned := *candidate
	memoryCopy := *candidate.Memory
	verbatimCopy := *candidate.Verbatim
	cloned.Memory, cloned.Verbatim = &memoryCopy, &verbatimCopy
	cloned.Embedding = append([]float32(nil), candidate.Embedding...)
	cloned.Memory.Data.Subject = append([]string(nil), candidate.Memory.Data.Subject...)
	cloned.Memory.Data.Reason = append([]string(nil), candidate.Memory.Data.Reason...)
	cloned.Memory.Data.Rejected = append([]string(nil), candidate.Memory.Data.Rejected...)
	return &cloned
}

func writeCounterfactualReport(t *testing.T, path string, track NeedUtilityTrack) {
	t.Helper()
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatal(err)
	}
	repoRoot, err := repositoryRoot()
	if err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(repoRoot, abs)
	if err != nil || rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		t.Fatalf("counterfactual report must be outside the repository: %s", abs)
	}
	if !strings.HasPrefix(abs, filepath.Join("/tmp", "opencode")+string(filepath.Separator)) {
		t.Fatalf("counterfactual report must be under /tmp/opencode: %s", abs)
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o700); err != nil {
		t.Fatal(err)
	}
	realDir, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		t.Fatal(err)
	}
	realPath := filepath.Join(realDir, filepath.Base(abs))
	if !strings.HasPrefix(realPath, filepath.Join("/tmp", "opencode")+string(filepath.Separator)) {
		t.Fatalf("counterfactual report resolves outside /tmp/opencode: %s", realPath)
	}
	realRel, err := filepath.Rel(repoRoot, realPath)
	if err != nil || realRel == "." || !strings.HasPrefix(realRel, ".."+string(filepath.Separator)) {
		t.Fatalf("counterfactual report resolves inside the repository: %s", realPath)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(binary)
	commit, dirty := sourceState(context.Background(), repoRoot)
	if commit == "" {
		t.Fatal("cannot determine source commit for counterfactual report")
	}
	payload := struct {
		ScenarioSet  string           `json:"scenario_set"`
		GeneratedAt  time.Time        `json:"generated_at_utc"`
		SourceCommit string           `json:"source_commit"`
		SourceDirty  bool             `json:"source_dirty"`
		BinarySHA256 string           `json:"binary_sha256"`
		Track        NeedUtilityTrack `json:"need_utility"`
	}{
		ScenarioSet: "mira-need-counterfactual-v1", GeneratedAt: time.Now().UTC(),
		SourceCommit: commit, SourceDirty: dirty,
		BinarySHA256: hex.EncodeToString(sum[:]), Track: track,
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(realPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(append(data, '\n')); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}
