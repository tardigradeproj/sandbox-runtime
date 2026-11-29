package storage

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/gate"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/storage/api"
)

// execCall records one Exec invocation, so tests can assert on the SQL
// and arguments a method actually sent.
type execCall struct {
	sql  string
	args []any
}

// execResult is one canned Exec response.
type execResult struct {
	tag pgconn.CommandTag
	err error
}

// fakeDB is a dbtx backed by canned responses: Exec/results for
// writer.go, queryRows for Reader.Get/Writer's RETURNING queries (consumed
// in call order, same as results), and rows/queryErr for Reader.List.
// Begin is never used by anything under test here.
type fakeDB struct {
	calls   []execCall
	results []execResult

	queryRowCalls []execCall
	queryRows     []pgx.Row

	queryCalls []execCall
	rows       pgx.Rows
	queryErr   error
}

func (f *fakeDB) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	f.calls = append(f.calls, execCall{sql: sql, args: args})
	if i := len(f.calls) - 1; i < len(f.results) {
		return f.results[i].tag, f.results[i].err
	}
	return pgconn.NewCommandTag(""), nil
}

func (f *fakeDB) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	f.queryRowCalls = append(f.queryRowCalls, execCall{sql: sql, args: args})
	if i := len(f.queryRowCalls) - 1; i < len(f.queryRows) {
		return f.queryRows[i]
	}
	return fakeRow{}
}

func (f *fakeDB) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	f.queryCalls = append(f.queryCalls, execCall{sql: sql, args: args})
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	return f.rows, nil
}

func (f *fakeDB) Begin(context.Context) (pgx.Tx, error) {
	panic("fakeDB.Begin not configured for this test")
}

func (f *fakeDB) Close() {}

// tagN builds a CommandTag reporting n rows affected.
func tagN(n int64) pgconn.CommandTag {
	return pgconn.NewCommandTag(fmt.Sprintf("UPDATE %d", n))
}

// fakeObject is a minimal api.Object for exercising tableFor/SQL-building
// logic without depending on a specific domain type. Extra is exported so
// Get's json.Unmarshal into it is actually observable.
type fakeObject struct {
	kind         string
	id           string
	stateVersion int64
	Extra        string `json:"extra"`
}

func (o *fakeObject) Kind() string            { return o.kind }
func (o *fakeObject) GetID() string           { return o.id }
func (o *fakeObject) DeepCopy() api.Object    { c := *o; return &c }
func (o *fakeObject) GetStateVersion() int64  { return o.stateVersion }
func (o *fakeObject) SetStateVersion(v int64) { o.stateVersion = v }

// fakeRow is a pgx.Row returning either data or err from Scan. data
// fills the first scanned dest -- a []byte (a `select data from ...`
// row), a bool (an `exists(...)` row), or an int64 (a `returning
// state_version` row) -- and version, when a test sets it, fills a
// second dest (Get's `state_version` column).
type fakeRow struct {
	data    any
	version int64
	err     error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	for i, d := range dest {
		v := r.data
		if i == 1 {
			v = r.version
		}
		switch dp := d.(type) {
		case *[]byte:
			b, ok := v.([]byte)
			if !ok {
				return fmt.Errorf("fakeRow: data is %T, dest wants []byte", v)
			}
			*dp = b
		case *bool:
			b, ok := v.(bool)
			if !ok {
				return fmt.Errorf("fakeRow: data is %T, dest wants bool", v)
			}
			*dp = b
		case *int64:
			n, ok := v.(int64)
			if !ok {
				return fmt.Errorf("fakeRow: data is %T, dest wants int64", v)
			}
			*dp = n
		default:
			return fmt.Errorf("fakeRow: unsupported scan dest %T", d)
		}
	}
	return nil
}

// fakeRows is a pgx.Rows iterating over data (and, in parallel,
// versions -- defaulting to 0 for every row if left unset), optionally
// failing Scan at scanErrAt (row index, 0-based) or reporting rowsErr
// once exhausted -- enough to exercise List's three failure points
// (query, scan, Err).
type fakeRows struct {
	data     []json.RawMessage
	versions []int64
	pos      int

	scanErrAt int // -1 means never
	scanErr   error
	rowsErr   error
}

func newFakeRows(data ...json.RawMessage) *fakeRows {
	return &fakeRows{data: data, pos: -1, scanErrAt: -1}
}

func (r *fakeRows) Next() bool {
	r.pos++
	return r.pos < len(r.data)
}

func (r *fakeRows) Scan(dest ...any) error {
	if r.scanErrAt >= 0 && r.pos == r.scanErrAt {
		return r.scanErr
	}
	if len(dest) > 0 {
		ptr, ok := dest[0].(*[]byte)
		if !ok {
			return fmt.Errorf("fakeRows: unsupported scan dest %T", dest[0])
		}
		*ptr = r.data[r.pos]
	}
	if len(dest) > 1 {
		ptr, ok := dest[1].(*int64)
		if !ok {
			return fmt.Errorf("fakeRows: unsupported scan dest %T", dest[1])
		}
		var v int64
		if r.pos < len(r.versions) {
			v = r.versions[r.pos]
		}
		*ptr = v
	}
	return nil
}

func (r *fakeRows) Err() error                                   { return r.rowsErr }
func (r *fakeRows) Close()                                       {}
func (r *fakeRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *fakeRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *fakeRows) Values() ([]any, error)                       { return nil, nil }
func (r *fakeRows) RawValues() [][]byte                          { return nil }
func (r *fakeRows) Conn() *pgx.Conn                              { return nil }
func (r *fakeRows) TypeMap() *pgtype.Map                         { return nil }

// fakeObjectList is a minimal api.ObjectList: UnmarshalItems just records
// what it was given (or returns unmarshalErr), so tests can assert on it
// without depending on a specific domain list type.
type fakeObjectList struct {
	kind         string
	items        []api.Row
	unmarshalErr error
}

func (l *fakeObjectList) Kind() string { return l.kind }

func (l *fakeObjectList) UnmarshalItems(rows []api.Row) error {
	if l.unmarshalErr != nil {
		return l.unmarshalErr
	}
	l.items = rows
	return nil
}

// fakeGate is a gate.Gate recording every object it was asked to enqueue.
type fakeGate struct {
	objects []api.Object
	err     error
}

func (g *fakeGate) Enqueue(_ context.Context, obj api.Object, _ ...gate.EnqueueOption) error {
	g.objects = append(g.objects, obj)
	return g.err
}
