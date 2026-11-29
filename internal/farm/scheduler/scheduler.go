package scheduler

import (
	"math/rand"
	"slices"

	nodetyp "github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/controller/node/typ"
	sandboxtyp "github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/controller/sandbox/typ"
	"github.com/tardigradeproj/sandbox-runtime/pkg/fault"
)

// Schedule picks which of nodes a sandbox with the given affinity should
// run on. Nodes are filtered down to ready ones matching every
// RequiredNodeLabels entry, then each survivor is scored by how many
// PreferredNodeLabels it also matches, plus whether it already has image
// cached locally (so starting the sandbox there avoids a pull); the
// highest-scoring node wins, ties broken uniformly at random among
// whichever nodes share the top score. image may be empty (e.g.
// resuming from a checkpoint instead of booting an image), in which case
// it contributes nothing to scoring. Returns fault.ErrNoFeasibleNode if
// no node survives filtering.
func Schedule(nodes []*nodetyp.Node, affinity sandboxtyp.Affinity, image string) (*nodetyp.Node, error) {
	feasible := filter(nodes, affinity)
	if len(feasible) == 0 {
		return nil, fault.ErrNoFeasibleNode
	}
	return selectBest(feasible, affinity, image), nil
}

func filter(nodes []*nodetyp.Node, affinity sandboxtyp.Affinity) []*nodetyp.Node {
	var feasible []*nodetyp.Node
	for _, n := range nodes {
		if isReady(n) && matchesAll(n.Labels, affinity.RequiredNodeLabels) {
			feasible = append(feasible, n)
		}
	}
	return feasible
}

func isReady(n *nodetyp.Node) bool {
	for _, cond := range n.Conditions {
		if cond.Type == nodetyp.ConditionReady {
			return cond.Status == nodetyp.ConditionTrue
		}
	}
	return false
}

func matchesAll(labels, required map[string]string) bool {
	for k, v := range required {
		if labels[k] != v {
			return false
		}
	}
	return true
}

func score(n *nodetyp.Node, affinity sandboxtyp.Affinity, image string) int {
	matched := 0
	for k, v := range affinity.PreferredNodeLabels {
		if n.Labels[k] == v {
			matched++
		}
	}
	if image != "" && hasImage(n, image) {
		matched++
	}
	return matched
}

func hasImage(n *nodetyp.Node, image string) bool {
	for _, rootfs := range n.RootFS {
		if slices.Contains(rootfs.Names, image) {
			return true
		}
	}
	return false
}

func selectBest(nodes []*nodetyp.Node, affinity sandboxtyp.Affinity, image string) *nodetyp.Node {
	best := nodes[0]
	bestScore := score(best, affinity, image)
	tied := 1

	for _, n := range nodes[1:] {
		s := score(n, affinity, image)
		switch {
		case s > bestScore:
			best, bestScore, tied = n, s, 1
		case s == bestScore:
			tied++
			if rand.Intn(tied) == 0 {
				best = n
			}
		}
	}
	return best
}
