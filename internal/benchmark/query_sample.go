package benchmark

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"sort"
)

const miniDiagnosticSampleMethod = "sha256-size-stratified-evidence-distractors-v1"

// sampleDatasetQueries picks a reproducible query sample and keeps each query's
// complete, wing-scoped haystack and judgments.
func sampleDatasetQueries(dataset Dataset, limit int, seed int64) (Dataset, error) {
	if limit < 1 {
		return Dataset{}, fmt.Errorf("query sample limit must be positive")
	}
	if limit >= len(dataset.Queries) {
		return dataset, nil
	}

	type rankedQuery struct {
		query Query
		hash  [sha256.Size]byte
	}
	ranked := make([]rankedQuery, len(dataset.Queries))
	for i, query := range dataset.Queries {
		ranked[i] = rankedQuery{
			query: query,
			hash:  sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s", seed, query.ID))),
		}
	}
	sort.Slice(ranked, func(i, j int) bool {
		return bytes.Compare(ranked[i].hash[:], ranked[j].hash[:]) < 0
	})

	selectedIDs := make(map[string]struct{}, limit)
	selectedWings := make(map[string]struct{}, limit)
	for _, item := range ranked[:limit] {
		selectedIDs[item.query.ID] = struct{}{}
		selectedWings[item.query.Wing] = struct{}{}
	}

	sampled := dataset
	sampled.Queries = make([]Query, 0, limit)
	for _, query := range dataset.Queries {
		if _, ok := selectedIDs[query.ID]; ok {
			sampled.Queries = append(sampled.Queries, query)
		}
	}
	sampled.Memories = make([]Memory, 0)
	for _, memory := range dataset.Memories {
		if _, ok := selectedWings[memory.Wing]; ok {
			sampled.Memories = append(sampled.Memories, memory)
		}
	}
	sampled.Judgments = make([]Judgment, 0)
	for _, judgment := range dataset.Judgments {
		if _, ok := selectedIDs[judgment.QueryID]; ok {
			sampled.Judgments = append(sampled.Judgments, judgment)
		}
	}
	if len(sampled.Memories) == 0 {
		return Dataset{}, fmt.Errorf("query sample did not select any memories")
	}
	if err := ValidateDataset(sampled); err != nil {
		return Dataset{}, fmt.Errorf("validate query sample: %w", err)
	}
	return sampled, nil
}

// sampleLongMemEvalMini builds a smaller LongMemEval diagnostic corpus. Every
// selected query keeps its complete judged evidence sessions plus a stable
// sample of unrelated sessions from that query's original haystack.
func sampleLongMemEvalMini(dataset Dataset, queryLimit, distractorsPerQuery int, seed int64) (Dataset, DatasetSample, error) {
	if dataset.Name != datasetLongMemEval {
		return Dataset{}, DatasetSample{}, fmt.Errorf("mini diagnostic profile requires the LongMemEval dataset")
	}
	if queryLimit < 1 {
		return Dataset{}, DatasetSample{}, fmt.Errorf("mini query sample limit must be positive")
	}
	if distractorsPerQuery < 0 {
		return Dataset{}, DatasetSample{}, fmt.Errorf("distractors per query cannot be negative")
	}
	if seed < 0 {
		return Dataset{}, DatasetSample{}, fmt.Errorf("mini sample seed cannot be negative")
	}
	if len(dataset.Queries) == 0 {
		return Dataset{}, DatasetSample{}, fmt.Errorf("mini diagnostic profile requires eligible queries")
	}

	memoryByWing := make(map[string][]Memory)
	for _, memory := range dataset.Memories {
		memoryByWing[memory.Wing] = append(memoryByWing[memory.Wing], memory)
	}
	judgmentsByQuery := make(map[string][]Judgment)
	for _, judgment := range dataset.Judgments {
		judgmentsByQuery[judgment.QueryID] = append(judgmentsByQuery[judgment.QueryID], judgment)
	}
	type rankedQuery struct {
		query Query
		size  int
		tie   [sha256.Size]byte
	}
	ranked := make([]rankedQuery, 0, len(dataset.Queries))
	for _, query := range dataset.Queries {
		memories := memoryByWing[query.Wing]
		if len(memories) == 0 {
			return Dataset{}, DatasetSample{}, fmt.Errorf("LongMemEval query %q has no haystack memories", query.ID)
		}
		ranked = append(ranked, rankedQuery{
			query: query,
			size:  len(memories),
			tie:   sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s", seed, query.ID))),
		})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].size != ranked[j].size {
			return ranked[i].size < ranked[j].size
		}
		return bytes.Compare(ranked[i].tie[:], ranked[j].tie[:]) < 0
	})
	selectedCount := queryLimit
	if selectedCount > len(ranked) {
		selectedCount = len(ranked)
	}
	selectedQueries := make(map[string]struct{}, selectedCount)
	for i := 0; i < selectedCount; i++ {
		position := len(ranked) / 2
		if selectedCount > 1 {
			position = i * (len(ranked) - 1) / (selectedCount - 1)
		}
		selectedQueries[ranked[position].query.ID] = struct{}{}
	}

	keepMemoryIDs := make(map[string]struct{})
	evidenceMemoryIDs := make(map[string]struct{})
	distractorMemoryIDs := make(map[string]struct{})
	for _, query := range dataset.Queries {
		if _, selected := selectedQueries[query.ID]; !selected {
			continue
		}
		evidenceIDs := make(map[string]struct{})
		for _, judgment := range judgmentsByQuery[query.ID] {
			evidenceIDs[judgment.MemoryID] = struct{}{}
			keepMemoryIDs[judgment.MemoryID] = struct{}{}
			evidenceMemoryIDs[judgment.MemoryID] = struct{}{}
		}
		if len(evidenceIDs) == 0 {
			return Dataset{}, DatasetSample{}, fmt.Errorf("LongMemEval query %q has no judged evidence", query.ID)
		}
		candidates := make([]Memory, 0, len(memoryByWing[query.Wing]))
		for _, memory := range memoryByWing[query.Wing] {
			if _, evidence := evidenceIDs[memory.ID]; evidence {
				continue
			}
			candidates = append(candidates, memory)
		}
		sort.Slice(candidates, func(i, j int) bool {
			left := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s\x00%s", seed, query.ID, candidates[i].ID)))
			right := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s\x00%s", seed, query.ID, candidates[j].ID)))
			return bytes.Compare(left[:], right[:]) < 0
		})
		if len(candidates) > distractorsPerQuery {
			candidates = candidates[:distractorsPerQuery]
		}
		for _, memory := range candidates {
			keepMemoryIDs[memory.ID] = struct{}{}
			distractorMemoryIDs[memory.ID] = struct{}{}
		}
	}

	sampled := dataset
	sampled.Queries = make([]Query, 0, selectedCount)
	for _, query := range dataset.Queries {
		if _, selected := selectedQueries[query.ID]; selected {
			sampled.Queries = append(sampled.Queries, query)
		}
	}
	sampled.Memories = make([]Memory, 0, len(keepMemoryIDs))
	for _, memory := range dataset.Memories {
		if _, keep := keepMemoryIDs[memory.ID]; keep {
			sampled.Memories = append(sampled.Memories, memory)
		}
	}
	sampled.Judgments = make([]Judgment, 0)
	for _, judgment := range dataset.Judgments {
		if _, selected := selectedQueries[judgment.QueryID]; selected {
			sampled.Judgments = append(sampled.Judgments, judgment)
		}
	}
	if err := ValidateDataset(sampled); err != nil {
		return Dataset{}, DatasetSample{}, fmt.Errorf("validate LongMemEval mini sample: %w", err)
	}
	sample := DatasetSample{
		Method:                miniDiagnosticSampleMethod,
		Seed:                  seed,
		PopulationQueryCount:  len(dataset.Queries),
		SelectedQueryCount:    len(sampled.Queries),
		PopulationMemoryCount: len(dataset.Memories),
		EvidenceMemoryCount:   len(evidenceMemoryIDs),
		DistractorMemoryCount: len(distractorMemoryIDs),
		DistractorsPerQuery:   distractorsPerQuery,
	}
	return sampled, sample, nil
}
