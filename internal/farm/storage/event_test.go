package storage

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPostgres_Record(t *testing.T) {
	tests := []struct {
		name      string
		obj       *fakeObject
		eventType string
		message   string
		results   []execResult
		check     checkFunc
	}{
		{
			name:      "records successfully",
			obj:       &fakeObject{kind: "node", id: "n1"},
			eventType: "NodeCreated",
			message:   "node joined the fleet",
			results:   []execResult{{tag: tagN(1)}},
			check: func(t *testing.T, db *fakeDB, g *fakeGate, err error) {
				require.NoError(t, err)
				require.Len(t, db.calls, 1)
				assert.Contains(t, db.calls[0].sql, "insert into events")
				assert.Equal(t, []any{"node", "n1", "NodeCreated", "node joined the fleet"}, db.calls[0].args)
			},
		},
		{
			name:      "exec errors are wrapped, not swallowed",
			obj:       &fakeObject{kind: "node", id: "n1"},
			eventType: "NodeCreated",
			message:   "node joined the fleet",
			results:   []execResult{{err: errExecFailed}},
			check:     checkErrorIs(errExecFailed, 1),
		},
		{
			// Unlike Create/Update/Delete, Record never interpolates Kind
			// into SQL -- it's a plain query argument against the fixed
			// events table -- so there's no tableFor validation to reject
			// an unusual kind string here.
			name:      "arbitrary kind strings are accepted, unlike the per-kind methods",
			obj:       &fakeObject{kind: "weird; kind", id: "n1"},
			eventType: "Whatever",
			message:   "",
			results:   []execResult{{tag: tagN(1)}},
			check:     checkNoError(1),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db := &fakeDB{results: tt.results}
			g := &fakeGate{}
			p := &Postgres{pool: db, gate: g}

			err := p.Record(context.Background(), tt.obj, tt.eventType, tt.message)

			tt.check(t, db, g, err)
		})
	}
}
