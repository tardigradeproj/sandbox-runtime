// Package local runs this node's own periodic sync loops, reconciling
// what's actually true on the host and on backbone against what's
// stored.
package local

import (
	"context"
	"sync"
	"time"

	"github.com/sirupsen/logrus"
)

// Handler is one local producer's unit of work: gather what this node
// knows about one kind of object, and reconcile drift against storage,
// on its own Interval.
type Handler interface {
	Name() string
	Interval() time.Duration
	Sync(ctx context.Context) error
}

// Run starts every handler on its own ticker, at its own Interval, until
// ctx is canceled; it blocks until then. One handler's failure doesn't
// stop the others, or its own future ticks.
func Run(ctx context.Context, handlers ...Handler) {
	var wg sync.WaitGroup
	for _, h := range handlers {
		wg.Add(1)
		go func(h Handler) {
			defer wg.Done()
			runHandler(ctx, h)
		}(h)
	}
	wg.Wait()
}

func runHandler(ctx context.Context, h Handler) {
	syncOnce(ctx, h)

	ticker := time.NewTicker(h.Interval())
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			syncOnce(ctx, h)
		}
	}
}

func syncOnce(ctx context.Context, h Handler) {
	if err := h.Sync(ctx); err != nil {
		logrus.WithError(err).WithField("handler", h.Name()).Error("local producer: sync failed")
	}
}
