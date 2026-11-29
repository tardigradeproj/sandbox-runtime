package api

import (
	"context"

	"github.com/tardigradeproj/sandbox-runtime/pkg/fault"
)

// ErrAlreadyExists, ErrNotFound, and ErrConflict are fault's own,
// re-exported so storage callers don't need a separate import for them.
var ErrAlreadyExists = fault.ErrAlreadyExists
var ErrNotFound = fault.ErrNotFound
var ErrConflict = fault.ErrConflict

type GetOptions struct{}
type GetOption interface{ ApplyToGet(*GetOptions) }

type ListOptions struct{}
type ListOption interface{ ApplyToList(*ListOptions) }

// EnqueueHint adjusts the gate.Enqueue call a successful Create/Update
// triggers: which queue it lands on, and whether it's deduped by id.
type EnqueueHint struct {
	Queue      string
	UniqueByID bool
}

type CreateOptions struct{ EnqueueHint }
type CreateOption interface{ ApplyToCreate(*CreateOptions) }

type UpdateOptions struct{ EnqueueHint }
type UpdateOption interface{ ApplyToUpdate(*UpdateOptions) }

// WriteOption applies to both Create and Update.
type WriteOption interface {
	CreateOption
	UpdateOption
}

type withQueue string

func (q withQueue) ApplyToCreate(o *CreateOptions) { o.Queue = string(q) }
func (q withQueue) ApplyToUpdate(o *UpdateOptions) { o.Queue = string(q) }

// WithQueue routes the enqueue this write triggers onto queue, instead
// of whatever queue it would otherwise default to.
func WithQueue(queue string) WriteOption { return withQueue(queue) }

type withUniqueByID struct{}

func (withUniqueByID) ApplyToCreate(o *CreateOptions) { o.UniqueByID = true }
func (withUniqueByID) ApplyToUpdate(o *UpdateOptions) { o.UniqueByID = true }

// WithUniqueByID dedupes the enqueue this write triggers by (kind, id):
// a duplicate for an object already in flight is absorbed rather than
// queued again.
func WithUniqueByID() WriteOption { return withUniqueByID{} }

type DeleteOptions struct{}
type DeleteOption interface{ ApplyToDelete(*DeleteOptions) }

type DeleteAllOfOptions struct{}
type DeleteAllOfOption interface{ ApplyToDeleteAllOf(*DeleteAllOfOptions) }

type RecordOptions struct{}
type RecordOption interface{ ApplyToRecord(*RecordOptions) }

// Event records something that happened to obj, separate from Storage's
// own CRUD -- an append-only audit trail rather than current state.
type Event interface {
	Record(ctx context.Context, obj Object, eventType, message string, opts ...RecordOption) error
}

type Reader interface {
	Get(ctx context.Context, key ObjectKey, obj Object, opts ...GetOption) error
	List(ctx context.Context, list ObjectList, opts ...ListOption) error
}

type Writer interface {
	Create(ctx context.Context, obj Object, opts ...CreateOption) error
	// Update applies obj only if its GetStateVersion still matches what's
	// stored: ErrConflict if it doesn't, ErrNotFound if obj doesn't exist
	// at all.
	Update(ctx context.Context, obj Object, opts ...UpdateOption) error
	Delete(ctx context.Context, obj Object, opts ...DeleteOption) error
	DeleteAllOf(ctx context.Context, obj Object, opts ...DeleteAllOfOption) error
	// CreateOrUpdate tries Update first, falling back to Create if obj
	// doesn't exist yet.
	CreateOrUpdate(ctx context.Context, obj Object) error
}

type Storage interface {
	Reader
	Writer
	Event
}
