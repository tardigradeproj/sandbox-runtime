package storage

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/storage/api"
)

var errExecFailed = errors.New("exec failed")

// checkFunc asserts on one call's outcome: the error it returned, and the
// fakeDB it was run against (for inspecting what Exec was actually sent).
type checkFunc func(t *testing.T, db *fakeDB, err error)

func checkNoError(wantCalls int) checkFunc {
	return func(t *testing.T, db *fakeDB, err error) {
		require.NoError(t, err)
		assert.Len(t, db.calls, wantCalls)
	}
}

func checkErrorIs(target error, wantCalls int) checkFunc {
	return func(t *testing.T, db *fakeDB, err error) {
		require.Error(t, err)
		assert.ErrorIs(t, err, target)
		assert.Len(t, db.calls, wantCalls)
	}
}

func checkRejectedBeforeDB() checkFunc {
	return func(t *testing.T, db *fakeDB, err error) {
		require.Error(t, err)
		assert.Empty(t, db.calls)
	}
}

func TestPostgres_Create(t *testing.T) {
	tests := []struct {
		name    string
		obj     fakeObject
		results []execResult
		check   checkFunc
	}{
		{
			name:    "creates successfully",
			obj:     fakeObject{kind: "node", id: "n1"},
			results: []execResult{{tag: tagN(1)}},
			check:   checkNoError(1),
		},
		{
			name:    "unique violation becomes ErrAlreadyExists",
			obj:     fakeObject{kind: "node", id: "n1"},
			results: []execResult{{err: &pgconn.PgError{Code: "23505"}}},
			check:   checkErrorIs(api.ErrAlreadyExists, 1),
		},
		{
			name:    "other exec errors are wrapped, not swallowed",
			obj:     fakeObject{kind: "node", id: "n1"},
			results: []execResult{{err: errExecFailed}},
			check:   checkErrorIs(errExecFailed, 1),
		},
		{
			name:  "invalid kind is rejected before touching the db",
			obj:   fakeObject{kind: "node; drop table node", id: "n1"},
			check: checkRejectedBeforeDB(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := &fakeDB{results: tt.results}
			p := &Postgres{pool: db}

			err := p.Create(context.Background(), tt.obj)

			tt.check(t, db, err)
		})
	}
}

func TestPostgres_Update(t *testing.T) {
	tests := []struct {
		name     string
		obj      fakeObject
		results  []execResult
		queryRow pgx.Row // consulted only when results' Exec reports 0 rows affected
		check    checkFunc
	}{
		{
			name:    "updates successfully when state_version matches",
			obj:     fakeObject{kind: "node", id: "n1"},
			results: []execResult{{tag: tagN(1)}},
			check:   checkNoError(1),
		},
		{
			name:     "the row doesn't exist at all becomes ErrNotFound",
			obj:      fakeObject{kind: "node", id: "n1"},
			results:  []execResult{{tag: tagN(0)}},
			queryRow: fakeRow{data: false},
			check:    checkErrorIs(api.ErrNotFound, 1),
		},
		{
			name:     "the row exists but state_version moved on becomes ErrConflict",
			obj:      fakeObject{kind: "node", id: "n1"},
			results:  []execResult{{tag: tagN(0)}},
			queryRow: fakeRow{data: true},
			check:    checkErrorIs(api.ErrConflict, 1),
		},
		{
			name:     "the existence check itself failing is wrapped, not swallowed",
			obj:      fakeObject{kind: "node", id: "n1"},
			results:  []execResult{{tag: tagN(0)}},
			queryRow: fakeRow{err: errExecFailed},
			check:    checkErrorIs(errExecFailed, 1),
		},
		{
			name:    "exec errors are wrapped, not swallowed",
			obj:     fakeObject{kind: "node", id: "n1"},
			results: []execResult{{err: errExecFailed}},
			check:   checkErrorIs(errExecFailed, 1),
		},
		{
			name:  "invalid kind is rejected before touching the db",
			obj:   fakeObject{kind: "Node", id: "n1"},
			check: checkRejectedBeforeDB(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := &fakeDB{results: tt.results, queryRow: tt.queryRow}
			p := &Postgres{pool: db}

			err := p.Update(context.Background(), tt.obj)

			tt.check(t, db, err)
		})
	}
}

func TestPostgres_Delete(t *testing.T) {
	tests := []struct {
		name    string
		obj     fakeObject
		results []execResult
		check   checkFunc
	}{
		{
			name:    "deletes successfully when the row exists",
			obj:     fakeObject{kind: "node", id: "n1"},
			results: []execResult{{tag: tagN(1)}},
			check:   checkNoError(1),
		},
		{
			name:    "no rows affected becomes ErrNotFound",
			obj:     fakeObject{kind: "node", id: "n1"},
			results: []execResult{{tag: tagN(0)}},
			check:   checkErrorIs(api.ErrNotFound, 1),
		},
		{
			name:    "exec errors are wrapped, not swallowed",
			obj:     fakeObject{kind: "node", id: "n1"},
			results: []execResult{{err: errExecFailed}},
			check:   checkErrorIs(errExecFailed, 1),
		},
		{
			name:  "invalid kind is rejected before touching the db",
			obj:   fakeObject{kind: "", id: "n1"},
			check: checkRejectedBeforeDB(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := &fakeDB{results: tt.results}
			p := &Postgres{pool: db}

			err := p.Delete(context.Background(), tt.obj)

			tt.check(t, db, err)
		})
	}
}

func TestPostgres_DeleteAllOf(t *testing.T) {
	tests := []struct {
		name    string
		obj     fakeObject
		results []execResult
		check   checkFunc
	}{
		{
			// DeleteAllOf doesn't look at RowsAffected -- zero matches is
			// a valid outcome, not a failure.
			name:    "succeeds even when nothing matched",
			obj:     fakeObject{kind: "node", id: "n1"},
			results: []execResult{{tag: tagN(0)}},
			check:   checkNoError(1),
		},
		{
			name:    "exec errors are wrapped, not swallowed",
			obj:     fakeObject{kind: "node", id: "n1"},
			results: []execResult{{err: errExecFailed}},
			check:   checkErrorIs(errExecFailed, 1),
		},
		{
			name:  "invalid kind is rejected before touching the db",
			obj:   fakeObject{kind: "123node", id: "n1"},
			check: checkRejectedBeforeDB(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := &fakeDB{results: tt.results}
			p := &Postgres{pool: db}

			err := p.DeleteAllOf(context.Background(), tt.obj)

			tt.check(t, db, err)
		})
	}
}

func TestPostgres_CreateOrUpdate(t *testing.T) {
	tests := []struct {
		name     string
		results  []execResult
		queryRow pgx.Row
		check    checkFunc
	}{
		{
			name:    "updates when the object already exists",
			results: []execResult{{tag: tagN(1)}},
			check: func(t *testing.T, db *fakeDB, err error) {
				require.NoError(t, err)
				require.Len(t, db.calls, 1)
				assert.Contains(t, db.calls[0].sql, "update")
			},
		},
		{
			name: "falls back to create when the row doesn't exist yet",
			results: []execResult{
				{tag: tagN(0)}, // Update: no rows affected
				{tag: tagN(1)}, // Create: succeeds
			},
			queryRow: fakeRow{data: false}, // existence check: not found -> ErrNotFound -> fall back to Create
			check: func(t *testing.T, db *fakeDB, err error) {
				require.NoError(t, err)
				require.Len(t, db.calls, 2)
				assert.Contains(t, db.calls[0].sql, "update")
				assert.Contains(t, db.calls[1].sql, "insert")
			},
		},
		{
			name:     "a conflict is not masked by a create attempt",
			results:  []execResult{{tag: tagN(0)}},
			queryRow: fakeRow{data: true}, // existence check: found -> ErrConflict, not ErrNotFound
			check: func(t *testing.T, db *fakeDB, err error) {
				require.Error(t, err)
				assert.ErrorIs(t, err, api.ErrConflict)
				require.Len(t, db.calls, 1)
				assert.Contains(t, db.calls[0].sql, "update")
			},
		},
		{
			name:    "a real update failure is not masked by a create attempt",
			results: []execResult{{err: errExecFailed}},
			check: func(t *testing.T, db *fakeDB, err error) {
				require.Error(t, err)
				assert.ErrorIs(t, err, errExecFailed)
				require.Len(t, db.calls, 1)
				assert.Contains(t, db.calls[0].sql, "update")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := &fakeDB{results: tt.results, queryRow: tt.queryRow}
			p := &Postgres{pool: db}
			obj := fakeObject{kind: "node", id: "n1"}

			err := p.CreateOrUpdate(context.Background(), obj)

			tt.check(t, db, err)
		})
	}
}
