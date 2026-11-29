package node

import (
	"context"
	"fmt"

	"github.com/riverqueue/river"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/controller/node/typ"
)

type NodeStatus struct {
	river.WorkerDefaults[typ.NodeStatus]
}

func (w *NodeStatus) Work(_ context.Context, job *river.Job[typ.NodeStatus]) error {
	fmt.Printf("processed job %d", job.ID)
	return nil
}
