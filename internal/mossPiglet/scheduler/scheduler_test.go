package scheduler

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	nodetyp "github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/controller/node/typ"
	sandboxtyp "github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/controller/sandbox/typ"
	"github.com/tardigradeproj/sandbox-runtime/pkg/fault"
)

func newNode(id string, ready bool, labels map[string]string) *nodetyp.Node {
	n := &nodetyp.Node{}
	n.ID = id
	n.Labels = labels

	status := nodetyp.ConditionFalse
	if ready {
		status = nodetyp.ConditionTrue
	}
	n.Conditions = []nodetyp.Condition{{Type: nodetyp.ConditionReady, Status: status}}
	return n
}

func withImages(n *nodetyp.Node, images ...string) *nodetyp.Node {
	n.RootFS = append(n.RootFS, nodetyp.RootFSImage{Names: images})
	return n
}

func TestSchedule(t *testing.T) {
	tests := []struct {
		name     string
		nodes    []*nodetyp.Node
		affinity sandboxtyp.Affinity
		image    string
		check    func(t *testing.T, got *nodetyp.Node, err error)
	}{
		{
			name:  "no nodes at all",
			nodes: nil,
			check: func(t *testing.T, got *nodetyp.Node, err error) {
				require.ErrorIs(t, err, fault.ErrNoFeasibleNode)
				assert.Nil(t, got)
			},
		},
		{
			name: "no node is ready",
			nodes: []*nodetyp.Node{
				newNode("n1", false, nil),
				newNode("n2", false, nil),
			},
			check: func(t *testing.T, got *nodetyp.Node, err error) {
				require.ErrorIs(t, err, fault.ErrNoFeasibleNode)
				assert.Nil(t, got)
			},
		},
		{
			name: "no ready node satisfies the required labels",
			nodes: []*nodetyp.Node{
				newNode("n1", true, map[string]string{"zone": "a"}),
				newNode("n2", true, map[string]string{"zone": "b"}),
			},
			affinity: sandboxtyp.Affinity{RequiredNodeLabels: map[string]string{"zone": "c"}},
			check: func(t *testing.T, got *nodetyp.Node, err error) {
				require.ErrorIs(t, err, fault.ErrNoFeasibleNode)
				assert.Nil(t, got)
			},
		},
		{
			name: "the only ready node wins regardless of affinity",
			nodes: []*nodetyp.Node{
				newNode("n1", false, nil),
				newNode("n2", true, nil),
			},
			check: func(t *testing.T, got *nodetyp.Node, err error) {
				require.NoError(t, err)
				assert.Equal(t, "n2", got.ID)
			},
		},
		{
			name: "required labels filter out non-matching nodes",
			nodes: []*nodetyp.Node{
				newNode("n1", true, map[string]string{"zone": "a"}),
				newNode("n2", true, map[string]string{"zone": "b"}),
			},
			affinity: sandboxtyp.Affinity{RequiredNodeLabels: map[string]string{"zone": "b"}},
			check: func(t *testing.T, got *nodetyp.Node, err error) {
				require.NoError(t, err)
				assert.Equal(t, "n2", got.ID)
			},
		},
		{
			name: "node matching more preferred labels scores higher and wins",
			nodes: []*nodetyp.Node{
				newNode("n1", true, map[string]string{"gpu": "true"}),
				newNode("n2", true, map[string]string{"gpu": "true", "ssd": "true"}),
			},
			affinity: sandboxtyp.Affinity{
				PreferredNodeLabels: map[string]string{"gpu": "true", "ssd": "true"},
			},
			check: func(t *testing.T, got *nodetyp.Node, err error) {
				require.NoError(t, err)
				assert.Equal(t, "n2", got.ID)
			},
		},
		{
			name: "preferred labels are scored but never required to be feasible",
			nodes: []*nodetyp.Node{
				newNode("n1", true, nil),
			},
			affinity: sandboxtyp.Affinity{
				PreferredNodeLabels: map[string]string{"gpu": "true"},
			},
			check: func(t *testing.T, got *nodetyp.Node, err error) {
				require.NoError(t, err)
				assert.Equal(t, "n1", got.ID)
			},
		},
		{
			name: "node with the image already cached wins over one without it",
			nodes: []*nodetyp.Node{
				newNode("n1", true, nil),
				withImages(newNode("n2", true, nil), "alpine:3.19"),
			},
			image: "alpine:3.19",
			check: func(t *testing.T, got *nodetyp.Node, err error) {
				require.NoError(t, err)
				assert.Equal(t, "n2", got.ID)
			},
		},
		{
			name: "image locality is never required, only preferred",
			nodes: []*nodetyp.Node{
				newNode("n1", true, nil),
			},
			image: "alpine:3.19",
			check: func(t *testing.T, got *nodetyp.Node, err error) {
				require.NoError(t, err)
				assert.Equal(t, "n1", got.ID)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Schedule(tt.nodes, tt.affinity, tt.image)
			tt.check(t, got, err)
		})
	}
}

func TestIsReady(t *testing.T) {
	tests := []struct {
		name string
		node *nodetyp.Node
		want bool
	}{
		{
			name: "ready condition true",
			node: newNode("n1", true, nil),
			want: true,
		},
		{
			name: "ready condition false",
			node: newNode("n1", false, nil),
			want: false,
		},
		{
			name: "ready condition missing entirely",
			node: &nodetyp.Node{},
			want: false,
		},
		{
			name: "ready condition unknown",
			node: &nodetyp.Node{Conditions: []nodetyp.Condition{
				{Type: nodetyp.ConditionReady, Status: nodetyp.ConditionUnknown},
			}},
			want: false,
		},
		{
			name: "other conditions present but ready absent",
			node: &nodetyp.Node{Conditions: []nodetyp.Condition{
				{Type: nodetyp.ConditionMemoryPressure, Status: nodetyp.ConditionTrue},
			}},
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, isReady(tt.node))
		})
	}
}

func TestMatchesAll(t *testing.T) {
	tests := []struct {
		name     string
		labels   map[string]string
		required map[string]string
		want     bool
	}{
		{
			name: "no required labels always matches",
			want: true,
		},
		{
			name:     "no required labels matches even with nil labels",
			labels:   nil,
			required: nil,
			want:     true,
		},
		{
			name:     "every required key/value pair present",
			labels:   map[string]string{"zone": "a", "gpu": "true"},
			required: map[string]string{"zone": "a"},
			want:     true,
		},
		{
			name:     "missing required key",
			labels:   map[string]string{"zone": "a"},
			required: map[string]string{"gpu": "true"},
			want:     false,
		},
		{
			name:     "required key present but value differs",
			labels:   map[string]string{"zone": "a"},
			required: map[string]string{"zone": "b"},
			want:     false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, matchesAll(tt.labels, tt.required))
		})
	}
}

func TestScore(t *testing.T) {
	tests := []struct {
		name     string
		node     *nodetyp.Node
		affinity sandboxtyp.Affinity
		image    string
		want     int
	}{
		{
			name: "no preferred labels, no image scores zero",
			node: newNode("n1", true, map[string]string{"zone": "a"}),
			want: 0,
		},
		{
			name:     "matches every preferred label",
			node:     newNode("n1", true, map[string]string{"zone": "a", "gpu": "true"}),
			affinity: sandboxtyp.Affinity{PreferredNodeLabels: map[string]string{"zone": "a", "gpu": "true"}},
			want:     2,
		},
		{
			name:     "matches only some preferred labels",
			node:     newNode("n1", true, map[string]string{"zone": "a"}),
			affinity: sandboxtyp.Affinity{PreferredNodeLabels: map[string]string{"zone": "a", "gpu": "true"}},
			want:     1,
		},
		{
			name:     "preferred value mismatch doesn't count",
			node:     newNode("n1", true, map[string]string{"zone": "b"}),
			affinity: sandboxtyp.Affinity{PreferredNodeLabels: map[string]string{"zone": "a"}},
			want:     0,
		},
		{
			name:  "cached image adds to the score",
			node:  withImages(newNode("n1", true, nil), "alpine:3.19"),
			image: "alpine:3.19",
			want:  1,
		},
		{
			name:  "image not cached locally adds nothing",
			node:  withImages(newNode("n1", true, nil), "alpine:3.19"),
			image: "ubuntu:24.04",
			want:  0,
		},
		{
			name:  "empty image never scores, even if something happens to be cached",
			node:  withImages(newNode("n1", true, nil), "alpine:3.19"),
			image: "",
			want:  0,
		},
		{
			name:     "preferred labels and image locality both add up",
			node:     withImages(newNode("n1", true, map[string]string{"zone": "a"}), "alpine:3.19"),
			affinity: sandboxtyp.Affinity{PreferredNodeLabels: map[string]string{"zone": "a"}},
			image:    "alpine:3.19",
			want:     2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, score(tt.node, tt.affinity, tt.image))
		})
	}
}

func TestHasImage(t *testing.T) {
	tests := []struct {
		name  string
		node  *nodetyp.Node
		image string
		want  bool
	}{
		{
			name:  "no rootfs at all",
			node:  newNode("n1", true, nil),
			image: "alpine:3.19",
			want:  false,
		},
		{
			name:  "image matches one of the cached rootfs's names",
			node:  withImages(newNode("n1", true, nil), "docker.io/library/alpine:3.19", "alpine:3.19"),
			image: "alpine:3.19",
			want:  true,
		},
		{
			name:  "image matches none of the cached rootfs's names",
			node:  withImages(newNode("n1", true, nil), "ubuntu:24.04"),
			image: "alpine:3.19",
			want:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, hasImage(tt.node, tt.image))
		})
	}
}

func TestSelectBest(t *testing.T) {
	t.Run("single node is always picked", func(t *testing.T) {
		n1 := newNode("n1", true, nil)
		got := selectBest([]*nodetyp.Node{n1}, sandboxtyp.Affinity{}, "")
		assert.Same(t, n1, got)
	})

	t.Run("strictly highest score always wins", func(t *testing.T) {
		n1 := newNode("n1", true, map[string]string{"gpu": "true"})
		n2 := newNode("n2", true, map[string]string{"gpu": "true", "ssd": "true"})
		affinity := sandboxtyp.Affinity{PreferredNodeLabels: map[string]string{"gpu": "true", "ssd": "true"}}

		for i := 0; i < 20; i++ {
			got := selectBest([]*nodetyp.Node{n1, n2}, affinity, "")
			assert.Same(t, n2, got)
		}
	})

	t.Run("image locality alone can break a label tie", func(t *testing.T) {
		n1 := newNode("n1", true, map[string]string{"zone": "a"})
		n2 := withImages(newNode("n2", true, map[string]string{"zone": "a"}), "alpine:3.19")
		affinity := sandboxtyp.Affinity{PreferredNodeLabels: map[string]string{"zone": "a"}}

		for i := 0; i < 20; i++ {
			got := selectBest([]*nodetyp.Node{n1, n2}, affinity, "alpine:3.19")
			assert.Same(t, n2, got)
		}
	})

	t.Run("ties are only ever broken among the tied top scorers", func(t *testing.T) {
		n1 := newNode("n1", true, map[string]string{"zone": "a"})
		n2 := newNode("n2", true, map[string]string{"zone": "a"})
		n3 := newNode("n3", true, nil) // scores lower, should never win
		affinity := sandboxtyp.Affinity{PreferredNodeLabels: map[string]string{"zone": "a"}}

		seen := map[string]bool{}
		for i := 0; i < 500; i++ {
			got := selectBest([]*nodetyp.Node{n1, n2, n3}, affinity, "")
			seen[got.ID] = true
			require.NotEqual(t, "n3", got.ID)
		}
		assert.True(t, seen["n1"], "n1 should win at least once across 500 tie-break draws")
		assert.True(t, seen["n2"], "n2 should win at least once across 500 tie-break draws")
	})
}
