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
// fakeDB/fakeGate it was run against.
type checkFunc func(t *testing.T, db *fakeDB, g *fakeGate, err error)

func checkNoError(wantCalls int) checkFunc {
	return func(t *testing.T, db *fakeDB, g *fakeGate, err error) {
		require.NoError(t, err)
		assert.Len(t, db.calls, wantCalls)
	}
}

func checkErrorIs(target error, wantCalls int) checkFunc {
	return func(t *testing.T, db *fakeDB, g *fakeGate, err error) {
		require.Error(t, err)
		assert.ErrorIs(t, err, target)
		assert.Len(t, db.calls, wantCalls)
		assert.Empty(t, g.objects, "a failed write must not enqueue anything")
	}
}

func checkRejectedBeforeDB() checkFunc {
	return func(t *testing.T, db *fakeDB, g *fakeGate, err error) {
		require.Error(t, err)
		assert.Empty(t, db.calls)
		assert.Empty(t, g.objects)
	}
}

func TestPostgres_Create(t *testing.T) {
	tests := []struct {
		name      string
		obj       *fakeObject
		queryRows []pgx.Row
		gateErr   error
		check     checkFunc
	}{
		{
			name:      "creates successfully and enqueues the written object",
			obj:       &fakeObject{kind: "node", id: "n1"},
			queryRows: []pgx.Row{fakeRow{data: int64(1)}},
			check: func(t *testing.T, db *fakeDB, g *fakeGate, err error) {
				require.NoError(t, err)
				require.Len(t, g.objects, 1)
				assert.EqualValues(t, 1, g.objects[0].GetStateVersion())
			},
		},
		{
			name:      "unique violation becomes ErrAlreadyExists",
			obj:       &fakeObject{kind: "node", id: "n1"},
			queryRows: []pgx.Row{fakeRow{err: &pgconn.PgError{Code: "23505"}}},
			check:     checkErrorIs(api.ErrAlreadyExists, 0),
		},
		{
			name:      "other exec errors are wrapped, not swallowed",
			obj:       &fakeObject{kind: "node", id: "n1"},
			queryRows: []pgx.Row{fakeRow{err: errExecFailed}},
			check:     checkErrorIs(errExecFailed, 0),
		},
		{
			name:  "invalid kind is rejected before touching the db",
			obj:   &fakeObject{kind: "node; drop table node", id: "n1"},
			check: checkRejectedBeforeDB(),
		},
		{
			name:      "an enqueue failure is logged, not returned to the caller",
			obj:       &fakeObject{kind: "node", id: "n1"},
			queryRows: []pgx.Row{fakeRow{data: int64(1)}},
			gateErr:   errExecFailed,
			check: func(t *testing.T, db *fakeDB, g *fakeGate, err error) {
				require.NoError(t, err)
				require.Len(t, g.objects, 1, "enqueue is still attempted even though it fails")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := &fakeDB{queryRows: tt.queryRows}
			g := &fakeGate{err: tt.gateErr}
			p := &Postgres{pool: db, gate: g}

			err := p.Create(context.Background(), tt.obj)

			tt.check(t, db, g, err)
		})
	}
}

func TestPostgres_Update(t *testing.T) {
	tests := []struct {
		name      string
		obj       *fakeObject
		queryRows []pgx.Row // first is the UPDATE...RETURNING; a second, if present, is the existence-check fallback
		check     checkFunc
	}{
		{
			name:      "updates successfully, reflects the new state_version, and enqueues",
			obj:       &fakeObject{kind: "node", id: "n1", stateVersion: 4},
			queryRows: []pgx.Row{fakeRow{data: int64(5)}},
			check: func(t *testing.T, db *fakeDB, g *fakeGate, err error) {
				require.NoError(t, err)
				assert.Len(t, db.queryRowCalls, 1)
				require.Len(t, g.objects, 1)
				assert.EqualValues(t, 5, g.objects[0].GetStateVersion())
			},
		},
		{
			name: "the row doesn't exist at all becomes ErrNotFound",
			obj:  &fakeObject{kind: "node", id: "n1"},
			queryRows: []pgx.Row{
				fakeRow{err: pgx.ErrNoRows},
				fakeRow{data: false},
			},
			check: checkErrorIs(api.ErrNotFound, 0),
		},
		{
			name: "the row exists but state_version moved on becomes ErrConflict",
			obj:  &fakeObject{kind: "node", id: "n1"},
			queryRows: []pgx.Row{
				fakeRow{err: pgx.ErrNoRows},
				fakeRow{data: true},
			},
			check: checkErrorIs(api.ErrConflict, 0),
		},
		{
			name: "the existence check itself failing is wrapped, not swallowed",
			obj:  &fakeObject{kind: "node", id: "n1"},
			queryRows: []pgx.Row{
				fakeRow{err: pgx.ErrNoRows},
				fakeRow{err: errExecFailed},
			},
			check: checkErrorIs(errExecFailed, 0),
		},
		{
			name:      "exec errors are wrapped, not swallowed",
			obj:       &fakeObject{kind: "node", id: "n1"},
			queryRows: []pgx.Row{fakeRow{err: errExecFailed}},
			check:     checkErrorIs(errExecFailed, 0),
		},
		{
			name:  "invalid kind is rejected before touching the db",
			obj:   &fakeObject{kind: "Node", id: "n1"},
			check: checkRejectedBeforeDB(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := &fakeDB{queryRows: tt.queryRows}
			g := &fakeGate{}
			p := &Postgres{pool: db, gate: g}

			err := p.Update(context.Background(), tt.obj)

			tt.check(t, db, g, err)
		})
	}
}

func TestPostgres_Delete(t *testing.T) {
	tests := []struct {
		name    string
		obj     *fakeObject
		results []execResult
		check   checkFunc
	}{
		{
			name:    "deletes successfully and enqueues the deleted object",
			obj:     &fakeObject{kind: "node", id: "n1"},
			results: []execResult{{tag: tagN(1)}},
			check: func(t *testing.T, db *fakeDB, g *fakeGate, err error) {
				require.NoError(t, err)
				assert.Len(t, g.objects, 1)
			},
		},
		{
			name:    "no rows affected becomes ErrNotFound",
			obj:     &fakeObject{kind: "node", id: "n1"},
			results: []execResult{{tag: tagN(0)}},
			check:   checkErrorIs(api.ErrNotFound, 1),
		},
		{
			name:    "exec errors are wrapped, not swallowed",
			obj:     &fakeObject{kind: "node", id: "n1"},
			results: []execResult{{err: errExecFailed}},
			check:   checkErrorIs(errExecFailed, 1),
		},
		{
			name:  "invalid kind is rejected before touching the db",
			obj:   &fakeObject{kind: "", id: "n1"},
			check: checkRejectedBeforeDB(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := &fakeDB{results: tt.results}
			g := &fakeGate{}
			p := &Postgres{pool: db, gate: g}

			err := p.Delete(context.Background(), tt.obj)

			tt.check(t, db, g, err)
		})
	}
}

func TestPostgres_DeleteAllOf(t *testing.T) {
	tests := []struct {
		name    string
		obj     *fakeObject
		results []execResult
		check   checkFunc
	}{
		{
			// DeleteAllOf doesn't look at RowsAffected -- zero matches is
			// a valid outcome, not a failure. It also never enqueues:
			// there's no single object to notify about.
			name:    "succeeds even when nothing matched, and never enqueues",
			obj:     &fakeObject{kind: "node", id: "n1"},
			results: []execResult{{tag: tagN(0)}},
			check:   checkNoError(1),
		},
		{
			name:    "exec errors are wrapped, not swallowed",
			obj:     &fakeObject{kind: "node", id: "n1"},
			results: []execResult{{err: errExecFailed}},
			check:   checkErrorIs(errExecFailed, 1),
		},
		{
			name:  "invalid kind is rejected before touching the db",
			obj:   &fakeObject{kind: "123node", id: "n1"},
			check: checkRejectedBeforeDB(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := &fakeDB{results: tt.results}
			g := &fakeGate{}
			p := &Postgres{pool: db, gate: g}

			err := p.DeleteAllOf(context.Background(), tt.obj)

			tt.check(t, db, g, err)
			assert.Empty(t, g.objects)
		})
	}
}

func TestPostgres_CreateOrUpdate(t *testing.T) {
	tests := []struct {
		name      string
		queryRows []pgx.Row
		check     func(t *testing.T, db *fakeDB, g *fakeGate, err error)
	}{
		{
			name:      "updates when the object already exists",
			queryRows: []pgx.Row{fakeRow{data: int64(1)}},
			check: func(t *testing.T, db *fakeDB, g *fakeGate, err error) {
				require.NoError(t, err)
				require.Len(t, db.queryRowCalls, 1)
				assert.Contains(t, db.queryRowCalls[0].sql, "update")
				assert.Len(t, g.objects, 1)
			},
		},
		{
			name: "falls back to create when the row doesn't exist yet",
			queryRows: []pgx.Row{
				fakeRow{err: pgx.ErrNoRows}, // Update's RETURNING finds no row
				fakeRow{data: false},        // existence check: not found
				fakeRow{data: int64(1)},     // Create's RETURNING
			},
			check: func(t *testing.T, db *fakeDB, g *fakeGate, err error) {
				require.NoError(t, err)
				require.Len(t, db.queryRowCalls, 3)
				assert.Contains(t, db.queryRowCalls[0].sql, "update")
				assert.Contains(t, db.queryRowCalls[2].sql, "insert")
				// Only Create's success enqueues -- Update's own ErrNotFound
				// path never does.
				require.Len(t, g.objects, 1)
			},
		},
		{
			name: "a conflict is not masked by a create attempt",
			queryRows: []pgx.Row{
				fakeRow{err: pgx.ErrNoRows},
				fakeRow{data: true}, // existence check: found -> ErrConflict, not ErrNotFound
			},
			check: func(t *testing.T, db *fakeDB, g *fakeGate, err error) {
				require.Error(t, err)
				assert.ErrorIs(t, err, api.ErrConflict)
				require.Len(t, db.queryRowCalls, 2)
				assert.Empty(t, g.objects)
			},
		},
		{
			name:      "a real update failure is not masked by a create attempt",
			queryRows: []pgx.Row{fakeRow{err: errExecFailed}},
			check: func(t *testing.T, db *fakeDB, g *fakeGate, err error) {
				require.Error(t, err)
				assert.ErrorIs(t, err, errExecFailed)
				require.Len(t, db.queryRowCalls, 1)
				assert.Empty(t, g.objects)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := &fakeDB{queryRows: tt.queryRows}
			g := &fakeGate{}
			p := &Postgres{pool: db, gate: g}
			obj := &fakeObject{kind: "node", id: "n1"}

			err := p.CreateOrUpdate(context.Background(), obj)

			tt.check(t, db, g, err)
		})
	}
}
