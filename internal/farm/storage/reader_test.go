package storage

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/storage/api"
)

func TestPostgres_Get(t *testing.T) {
	tests := []struct {
		name  string
		obj   *fakeObject
		row   pgx.Row
		check func(t *testing.T, db *fakeDB, obj *fakeObject, err error)
	}{
		{
			name: "gets and unmarshals successfully",
			obj:  &fakeObject{kind: "node", id: "n1"},
			row:  fakeRow{data: []byte(`{"extra":"hello"}`), version: 7},
			check: func(t *testing.T, db *fakeDB, obj *fakeObject, err error) {
				require.NoError(t, err)
				assert.Equal(t, "hello", obj.Extra)
				assert.Equal(t, int64(7), obj.GetStateVersion())
				require.Len(t, db.queryRowCalls, 1)
				assert.Contains(t, db.queryRowCalls[0].sql, "node")
				assert.Equal(t, []any{"n1"}, db.queryRowCalls[0].args)
			},
		},
		{
			name: "the state_version column wins over anything embedded in data",
			obj:  &fakeObject{kind: "node", id: "n1", stateVersion: 1},
			row:  fakeRow{data: []byte(`{"extra":"stale write"}`), version: 9},
			check: func(t *testing.T, db *fakeDB, obj *fakeObject, err error) {
				require.NoError(t, err)
				assert.Equal(t, int64(9), obj.GetStateVersion())
			},
		},
		{
			name: "no rows becomes ErrNotFound",
			obj:  &fakeObject{kind: "node", id: "n1"},
			row:  fakeRow{err: pgx.ErrNoRows},
			check: func(t *testing.T, db *fakeDB, obj *fakeObject, err error) {
				require.Error(t, err)
				assert.ErrorIs(t, err, api.ErrNotFound)
			},
		},
		{
			name: "other query errors are wrapped, not swallowed",
			obj:  &fakeObject{kind: "node", id: "n1"},
			row:  fakeRow{err: errExecFailed},
			check: func(t *testing.T, db *fakeDB, obj *fakeObject, err error) {
				require.Error(t, err)
				assert.ErrorIs(t, err, errExecFailed)
			},
		},
		{
			name: "malformed data surfaces as an unmarshal error",
			obj:  &fakeObject{kind: "node", id: "n1"},
			row:  fakeRow{data: []byte(`not json`)},
			check: func(t *testing.T, db *fakeDB, obj *fakeObject, err error) {
				require.Error(t, err)
				assert.NotErrorIs(t, err, api.ErrNotFound)
			},
		},
		{
			name: "invalid kind is rejected before touching the db",
			obj:  &fakeObject{kind: "Node", id: "n1"},
			check: func(t *testing.T, db *fakeDB, obj *fakeObject, err error) {
				require.Error(t, err)
				assert.Empty(t, db.queryRowCalls)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := &fakeDB{queryRows: []pgx.Row{tt.row}}
			p := &Postgres{pool: db}

			err := p.Get(context.Background(), api.ObjectKey(tt.obj.id), tt.obj)

			tt.check(t, db, tt.obj, err)
		})
	}
}

func TestPostgres_List(t *testing.T) {
	tests := []struct {
		name     string
		list     *fakeObjectList
		rows     *fakeRows
		queryErr error
		check    func(t *testing.T, db *fakeDB, list *fakeObjectList, err error)
	}{
		{
			name: "lists every row for the kind",
			list: &fakeObjectList{kind: "node"},
			rows: &fakeRows{
				data:      []json.RawMessage{json.RawMessage(`{"a":1}`), json.RawMessage(`{"b":2}`)},
				versions:  []int64{3, 4},
				pos:       -1,
				scanErrAt: -1,
			},
			check: func(t *testing.T, db *fakeDB, list *fakeObjectList, err error) {
				require.NoError(t, err)
				require.Len(t, list.items, 2)
				assert.JSONEq(t, `{"a":1}`, string(list.items[0].Data))
				assert.Equal(t, int64(3), list.items[0].StateVersion)
				assert.JSONEq(t, `{"b":2}`, string(list.items[1].Data))
				assert.Equal(t, int64(4), list.items[1].StateVersion)
				require.Len(t, db.queryCalls, 1)
				assert.Contains(t, db.queryCalls[0].sql, "node")
			},
		},
		{
			name:     "a query error is wrapped, not swallowed",
			list:     &fakeObjectList{kind: "node"},
			queryErr: errExecFailed,
			check: func(t *testing.T, db *fakeDB, list *fakeObjectList, err error) {
				require.Error(t, err)
				assert.ErrorIs(t, err, errExecFailed)
			},
		},
		{
			name: "a scan error mid-iteration is wrapped, not swallowed",
			list: &fakeObjectList{kind: "node"},
			rows: &fakeRows{
				data:      []json.RawMessage{json.RawMessage(`{"a":1}`), json.RawMessage(`{"b":2}`)},
				pos:       -1,
				scanErrAt: 1,
				scanErr:   errExecFailed,
			},
			check: func(t *testing.T, db *fakeDB, list *fakeObjectList, err error) {
				require.Error(t, err)
				assert.ErrorIs(t, err, errExecFailed)
			},
		},
		{
			name: "rows.Err after iteration is wrapped, not swallowed",
			list: &fakeObjectList{kind: "node"},
			rows: &fakeRows{
				data:      []json.RawMessage{json.RawMessage(`{"a":1}`)},
				pos:       -1,
				scanErrAt: -1,
				rowsErr:   errExecFailed,
			},
			check: func(t *testing.T, db *fakeDB, list *fakeObjectList, err error) {
				require.Error(t, err)
				assert.ErrorIs(t, err, errExecFailed)
			},
		},
		{
			name: "UnmarshalItems failures are returned as-is, unwrapped",
			list: &fakeObjectList{kind: "node", unmarshalErr: errExecFailed},
			rows: newFakeRows(json.RawMessage(`{"a":1}`)),
			check: func(t *testing.T, db *fakeDB, list *fakeObjectList, err error) {
				require.Error(t, err)
				assert.ErrorIs(t, err, errExecFailed)
			},
		},
		{
			name: "invalid kind is rejected before touching the db",
			list: &fakeObjectList{kind: "123node"},
			check: func(t *testing.T, db *fakeDB, list *fakeObjectList, err error) {
				require.Error(t, err)
				assert.Empty(t, db.queryCalls)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := &fakeDB{rows: tt.rows, queryErr: tt.queryErr}
			p := &Postgres{pool: db}

			err := p.List(context.Background(), tt.list)

			tt.check(t, db, tt.list, err)
		})
	}
}
