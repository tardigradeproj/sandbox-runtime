package gate

import (
	"context"
	"strings"

	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/storage/api"
)

type EnqueueOptions struct {
	Queue      string
	UniqueByID bool
}

type EnqueueOption interface{ ApplyToEnqueue(*EnqueueOptions) }

type withCustomQueue string

func (q withCustomQueue) ApplyToEnqueue(o *EnqueueOptions) { o.Queue = string(q) }

// WithCustomQueue routes the enqueued object onto queue instead of
// whatever queue it would otherwise default to.
func WithCustomQueue(queue string) EnqueueOption { return withCustomQueue(queue) }

type withUniqueByID struct{}

func (withUniqueByID) ApplyToEnqueue(o *EnqueueOptions) { o.UniqueByID = true }

// WithUniqueByID ensures at most one still-pending/running job for this
// exact (kind, id) pair can exist at a time -- a duplicate enqueue for an
// object already in flight is absorbed rather than queued again.
func WithUniqueByID() EnqueueOption { return withUniqueByID{} }

// QueueFor joins parts into a queue name, e.g. QueueFor("node", id) ->
// "node.<id>".
func QueueFor(parts ...string) string { return strings.Join(parts, ".") }

// Gate enqueues an Object to be processed asynchronously, elsewhere, by
// whatever worker claims it.
type Gate interface {
	Enqueue(ctx context.Context, obj api.Object, opts ...EnqueueOption) error
}

type queueNameKey struct{}

// WithQueueName returns a context carrying queueName, retrievable by
// whatever eventually calls QueueNameFromContext on it.
func WithQueueName(ctx context.Context, queueName string) context.Context {
	return context.WithValue(ctx, queueNameKey{}, queueName)
}

// QueueNameFromContext returns the queue name set by WithQueueName, or ""
// if none was.
func QueueNameFromContext(ctx context.Context) string {
	name, _ := ctx.Value(queueNameKey{}).(string)
	return name
}
