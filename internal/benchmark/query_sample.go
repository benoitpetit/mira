package benchmark

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"sort"
)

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
