package gate

import (
	"context"
	"fmt"

	"github.com/riverqueue/river"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/storage/api"
)

var _ Gate = (*River[any])(nil)

// River implements Gate on top of a river.Client.
type River[TTx any] struct {
	client *river.Client[TTx]
}

func NewRiver[TTx any](client *river.Client[TTx]) *River[TTx] {
	return &River[TTx]{client: client}
}

func (r *River[TTx]) Enqueue(ctx context.Context, obj api.Object, opts ...EnqueueOption) error {
	var options EnqueueOptions
	for _, opt := range opts {
		opt.ApplyToEnqueue(&options)
	}

	if _, err := r.client.Insert(ctx, obj, options.toRiverInsertOpts()); err != nil {
		return fmt.Errorf("gate: enqueue %s: %w", obj.Kind(), err)
	}
	return nil
}

// toRiverInsertOpts converts options to river's own equivalent.
func (o EnqueueOptions) toRiverInsertOpts() *river.InsertOpts {
	opts := &river.InsertOpts{Queue: o.Queue}
	if o.UniqueByID {
		opts.UniqueOpts = river.UniqueOpts{ByArgs: true}
	}
	return opts
}
