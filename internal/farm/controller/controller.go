package controller

import (
	"context"

	"github.com/riverqueue/river"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/gate"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/storage/api"
)

// Controller syncs one object of type T toward its desired state.
type Controller interface {
	Sync(ctx context.Context, obj api.Object) error
}

type Provider struct {
	river.WorkerDefaults[api.Object]
	controller Controller
}

func NewProvider(c Controller) *Provider {
	return &Provider{controller: c}
}

func (c *Provider) Work(ctx context.Context, job *river.Job[api.Object]) error {
	ctx = gate.WithQueueName(ctx, job.Queue)
	return c.controller.Sync(ctx, job.Args)
}
