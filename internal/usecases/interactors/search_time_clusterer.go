package interactors

import (
	"sort"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/util"
)

// clusterCandidates groups candidates by cosine similarity >= threshold.
// Returns a slice of clusters, each cluster being a slice of candidates.
func clusterCandidates(candidates []*entities.Candidate, threshold float64) [][]*entities.Candidate {
	if len(candidates) == 0 {
		return nil
	}

	visited := make(map[int]bool)
	var clusters [][]*entities.Candidate

	for i := 0; i < len(candidates); i++ {
		if visited[i] {
			continue
		}
		cluster := []*entities.Candidate{candidates[i]}
		visited[i] = true

		for j := i + 1; j < len(candidates); j++ {
			if visited[j] {
				continue
			}
			// Compare with a stable representative to avoid single-link
			// transitive chains swallowing distant memories.
			similar := util.CosineSimilarity(cluster[0].Embedding, candidates[j].Embedding) >= threshold
			if similar {
				cluster = append(cluster, candidates[j])
				visited[j] = true
			}
		}
		clusters = append(clusters, cluster)
	}

	return clusters
}

// selectClusterRepresentatives keeps up to two representatives per cluster.
// A single representative discards near-duplicate conversation turns whose
// exact wording is the evidence for a question; keeping the runner-up preserves
// those turns without removing the clustering guard against redundant context.
func selectClusterRepresentatives(clusters [][]*entities.Candidate) []*entities.Candidate {
	var representatives []*entities.Candidate
	for _, cluster := range clusters {
		if len(cluster) == 0 {
			continue
		}
		if len(cluster) == 1 {
			representatives = append(representatives, cluster[0])
			continue
		}
		members := append([]*entities.Candidate(nil), cluster...)
		sort.SliceStable(members, func(i, j int) bool {
			left, right := clusterRepresentativeScore(members[i]), clusterRepresentativeScore(members[j])
			if left == right {
				return members[i].ID().String() < members[j].ID().String()
			}
			return left > right
		})
		keep := 2
		if keep > len(members) {
			keep = len(members)
		}
		representatives = append(representatives, members[:keep]...)
	}
	return representatives
}

func clusterRepresentativeScore(candidate *entities.Candidate) float64 {
	if candidate == nil {
		return 0
	}
	return candidate.Score
}
