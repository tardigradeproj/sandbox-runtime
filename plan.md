# Reader/Writer storage interface + Postgres backing for mossPiglet

## Context

`internal/mossPiglet/controller/node/node_status_controller.go` has a River
worker (`Controller`) meant to persist each `typ.Node` job it processes,
but `Work` is still a stub and the file doesn't compile as-is. This plan
settles on mirroring `sigs.k8s.io/controller-runtime`'s own
`client.Reader`/`client.Writer` split exactly, per the user's specified
signatures:

```go
type Reader interface {
	Get(ctx context.Context, key ObjectKey, obj Object, opts ...GetOption) error
	List(ctx context.Context, list ObjectList, opts ...ListOption) error
}

type Writer interface {
	Create(ctx context.Context, obj Object, opts ...CreateOption) error
	Update(ctx context.Context, obj Object, opts ...UpdateOption) error
	Delete(ctx context.Context, obj Object, opts ...DeleteOption) error
}
```

`Storage` composes both. Every persisted type implements `Object`
(`Kind() string`, `GetID() string`); `Kind()` also tells the Postgres
implementation which table to use, so every kind gets an identically
shaped table (`id`, `data` jsonb, `created_at`, `updated_at`) — this is
the same efficient, migration-free-per-field shape already settled earlier
in this conversation, just reached through the real controller-runtime
interface shape instead of a bespoke one.

`Create`/`Update` get real, distinct semantics (not a blanket upsert):
`Create` fails with `ErrAlreadyExists` if the row exists, `Update` fails
with `ErrNotFound` if it doesn't — matching actual Kubernetes/
controller-runtime behavior. `Controller.Work` doesn't know in advance
whether a node is new, so it uses a small `CreateOrUpdate` helper (the
same role `controllerutil.CreateOrUpdate` plays in real controller-runtime)
rather than a bespoke upsert method.

## Approach

### 1. `internal/mossPiglet/storage/storage.go` (new)

Interfaces and supporting types only — no Postgres import, so a future
fake/in-memory implementation costs nothing.

```go
package storage

type ObjectKey string

func ObjectKeyFromObject(obj Object) ObjectKey { return ObjectKey(obj.GetID()) }

type Object interface {
	Kind() string
	GetID() string
}

// ObjectList is populated in place by Reader.List -- callers pass a
// pointer to a concrete type like *typ.NodeList, which unmarshals the
// rows into its own Items field.
type ObjectList interface {
	Kind() string
	UnmarshalItems(items []json.RawMessage) error
}

var (
	ErrNotFound      = errors.New("storage: not found")
	ErrAlreadyExists = errors.New("storage: already exists")
)

type GetOptions struct{}
type GetOption interface{ ApplyToGet(*GetOptions) }

type ListOptions struct{}
type ListOption interface{ ApplyToList(*ListOptions) }

type CreateOptions struct{}
type CreateOption interface{ ApplyToCreate(*CreateOptions) }

type UpdateOptions struct{}
type UpdateOption interface{ ApplyToUpdate(*UpdateOptions) }

type DeleteOptions struct{}
type DeleteOption interface{ ApplyToDelete(*DeleteOptions) }

type Reader interface {
	Get(ctx context.Context, key ObjectKey, obj Object, opts ...GetOption) error
	List(ctx context.Context, list ObjectList, opts ...ListOption) error
}

type Writer interface {
	Create(ctx context.Context, obj Object, opts ...CreateOption) error
	Update(ctx context.Context, obj Object, opts ...UpdateOption) error
	Delete(ctx context.Context, obj Object, opts ...DeleteOption) error
}

type Storage interface {
	Reader
	Writer
}

// CreateOrUpdate tries Update first, falling back to Create if obj
// doesn't exist yet -- the same role controllerutil.CreateOrUpdate plays
// in real controller-runtime, simplified for callers (like Controller.Work)
// that already hold the full desired object rather than needing a
// fetch-then-mutate callback.
func CreateOrUpdate(ctx context.Context, w Writer, obj Object) error {
	err := w.Update(ctx, obj)
	if errors.Is(err, ErrNotFound) {
		return w.Create(ctx, obj)
	}
	return err
}
```

No filtering/pagination options exist yet (`GetOptions`/`ListOptions`/...
are empty structs) — the `opts ...XOption` parameters exist to match the
requested shape and leave room to grow; nothing currently needs them
populated.

### 2. `internal/mossPiglet/storage/postgres.go` (new)

```go
package storage

type Postgres struct {
	pool *pgxpool.Pool
}

// Open creates a connection pool for dsn and applies any pending
// migrations before returning.
func Open(ctx context.Context, dsn string) (*Postgres, error) { ... }

func (p *Postgres) Close() { p.pool.Close() }

func (p *Postgres) Get(ctx context.Context, key ObjectKey, obj Object, opts ...GetOption) error {
	table, err := tableFor(obj.Kind())
	if err != nil { return err }
	var data []byte
	err = p.pool.QueryRow(ctx, fmt.Sprintf(`select data from %s where id = $1`, table), string(key)).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) { return ErrNotFound }
	if err != nil { return fmt.Errorf("storage: get %s/%s: %w", obj.Kind(), key, err) }
	return json.Unmarshal(data, obj)
}

func (p *Postgres) List(ctx context.Context, list ObjectList, opts ...ListOption) error {
	table, err := tableFor(list.Kind())
	if err != nil { return err }
	rows, err := p.pool.Query(ctx, fmt.Sprintf(`select data from %s order by id`, table))
	if err != nil { return fmt.Errorf("storage: list %s: %w", list.Kind(), err) }
	defer rows.Close()

	var items []json.RawMessage
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil { return err }
		items = append(items, data)
	}
	if err := rows.Err(); err != nil { return err }
	return list.UnmarshalItems(items)
}

func (p *Postgres) Create(ctx context.Context, obj Object, opts ...CreateOption) error {
	table, err := tableFor(obj.Kind())
	if err != nil { return err }
	data, err := json.Marshal(obj)
	if err != nil { return fmt.Errorf("storage: marshal %s/%s: %w", obj.Kind(), obj.GetID(), err) }

	_, err = p.pool.Exec(ctx, fmt.Sprintf(`insert into %s (id, data) values ($1, $2)`, table), obj.GetID(), data)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" { // unique_violation
		return ErrAlreadyExists
	}
	if err != nil { return fmt.Errorf("storage: create %s/%s: %w", obj.Kind(), obj.GetID(), err) }
	return nil
}

func (p *Postgres) Update(ctx context.Context, obj Object, opts ...UpdateOption) error {
	table, err := tableFor(obj.Kind())
	if err != nil { return err }
	data, err := json.Marshal(obj)
	if err != nil { return fmt.Errorf("storage: marshal %s/%s: %w", obj.Kind(), obj.GetID(), err) }

	tag, err := p.pool.Exec(ctx, fmt.Sprintf(`update %s set data = $2, updated_at = now() where id = $1`, table), obj.GetID(), data)
	if err != nil { return fmt.Errorf("storage: update %s/%s: %w", obj.Kind(), obj.GetID(), err) }
	if tag.RowsAffected() == 0 { return ErrNotFound }
	return nil
}

func (p *Postgres) Delete(ctx context.Context, obj Object, opts ...DeleteOption) error {
	table, err := tableFor(obj.Kind())
	if err != nil { return err }
	tag, err := p.pool.Exec(ctx, fmt.Sprintf(`delete from %s where id = $1`, table), obj.GetID())
	if err != nil { return fmt.Errorf("storage: delete %s/%s: %w", obj.Kind(), obj.GetID(), err) }
	if tag.RowsAffected() == 0 { return ErrNotFound }
	return nil
}

// tableFor validates kind against ^[a-z_][a-z0-9_]*$ -- Kind() is always
// a compile-time constant on some Go type, never external input, but
// this is the one place a string gets interpolated into SQL, so it's
// checked anyway -- and safely quotes it via pgx.Identifier.
func tableFor(kind string) (string, error) { ... }
```

`Create` never touches `created_at`/`updated_at` in its column list (both
take their column defaults on insert); `Update` never touches
`created_at` at all — preserved forever, for every kind, with no
kind-specific code anywhere.

### 3. `internal/mossPiglet/storage/migrate.go` + `migrations/0001_create_node.sql` (new)

Same hand-rolled embedded-SQL migration runner as earlier passes of this
plan (`schema_migrations` tracking table, filenames applied in sorted
order inside their own transaction, idempotent on restart). First
migration:

```sql
create table node (
    id         text primary key,
    data       jsonb not null,
    created_at timestamptz not null default now(),
    updated_at timestamptz not null default now()
);
```

A future kind (e.g. `resource`) just adds `0002_create_resource.sql` with
the identical shape under a different table name.

### 4. `internal/mossPiglet/controller/node/typ/status.go` (modify)

- Add `func (n Node) GetID() string { return n.ID }` — named `GetID`, not
  `ID`, since a method can't share a name with an exported field on the
  same struct (same reason Kubernetes' `ObjectMeta.Name` field and
  `GetName()` method are named differently).
- Drop the `JoinedAt time.Time` field (confirmed) — redundant with the
  row's own `created_at`.
- `Kind()` stays as-is (`return "node"`) — already satisfies both
  `river.JobArgs` (job routing) and the new `storage.Object` interface
  (table routing) with the same method.
- Add a `NodeList` type for `Reader.List`:
  ```go
  type NodeList struct {
  	Items []Node
  }

  func (NodeList) Kind() string { return "node" }

  func (l *NodeList) UnmarshalItems(items []json.RawMessage) error {
  	l.Items = make([]Node, len(items))
  	for i, raw := range items {
  		if err := json.Unmarshal(raw, &l.Items[i]); err != nil { return err }
  	}
  	return nil
  }
  ```

`typ` does not import `storage` — `Node`/`NodeList` satisfy
`storage.Object`/`storage.ObjectList` structurally.

### 5. `internal/mossPiglet/controller/node/node_status_controller.go` (modify)

```go
type Controller struct {
	river.WorkerDefaults[typ.Node]
	Storage storage.Storage
}

func NewController(s storage.Storage) *Controller { return &Controller{Storage: s} }

func (c *Controller) Work(ctx context.Context, job *river.Job[typ.Node]) error {
	return storage.CreateOrUpdate(ctx, c.Storage, job.Args)
}
```

River registers pre-constructed worker instances, so `Storage` is a field
set before registration, not resolved inside `Work`.

### 6. `internal/mossPiglet/cfg/config.go` (modify)

Unchanged from earlier passes: add `DB string `toml:"db"`` (the Postgres
DSN), required (`"db must be set"` if empty), mirroring the existing `ID`
validation style. `internal/mossPiglet/storage` never imports `cfg`.

### 7. `go.mod`

Add `github.com/jackc/pgx/v5 v5.11.0` to the direct `require` block —
already fully resolved in `go.sum` and the local module cache via River's
own dependency graph (`go get github.com/jackc/pgx/v5@v5.11.0 && go mod tidy`).

### 8. `internal/mossPiglet/storage/postgres_integration_test.go` (new)

`//go:build integration`, package `storage_test`. Skips cleanly if
`MOSSPIGLET_TEST_DSN` is unset. Covers:

1. `Create` then `Get` round-trips a `typ.Node`; a second `Create` with
   the same id returns `storage.ErrAlreadyExists`.
2. `Update` on a not-yet-created id returns `storage.ErrNotFound`.
3. `CreateOrUpdate`: first call creates, second call (changed field)
   updates — `created_at` unchanged between the two, `updated_at`
   advances, changed data reflected.
4. `Get` on a missing id returns `storage.ErrNotFound`; `Delete` then
   `Get` also returns it.
5. `List` via `typ.NodeList` returns every row for the kind.

Run locally via:

```sh
docker run --rm -e POSTGRES_PASSWORD=postgres -p 5432:5432 postgres:17
export MOSSPIGLET_TEST_DSN="postgres://postgres:postgres@localhost:5432/postgres?sslmode=disable"
go test ./internal/mossPiglet/storage/... -tags=integration -v
```

Adding a `postgres` service to `.local/docker-compose.yaml` so `make
test-integration` covers this automatically remains flagged as optional
follow-up, not bundled here.

## Critical files

- `internal/mossPiglet/storage/storage.go` (new)
- `internal/mossPiglet/storage/postgres.go` (new)
- `internal/mossPiglet/storage/migrate.go` + `migrations/0001_create_node.sql` (new)
- `internal/mossPiglet/controller/node/typ/status.go` (modify: add `GetID`/`NodeList`, drop `JoinedAt`)
- `internal/mossPiglet/controller/node/node_status_controller.go` (modify)
- `internal/mossPiglet/cfg/config.go` (modify)
- `go.mod` / `go.sum` (modify)
- `internal/mossPiglet/storage/postgres_integration_test.go` (new)

## Verification

1. `go build ./...` and `GOOS=linux GOARCH=amd64 go build ./...` — confirms
   `node_status_controller.go` compiles; new files have no build tags
   (only `producer.go` stays linux-only).
2. `go vet ./...` (both targets).
3. `go mod tidy && git diff go.mod go.sum` — `pgx/v5` promoted to direct
   require, no new module versions introduced.
4. `docker run --rm -e POSTGRES_PASSWORD=postgres -p 5432:5432 postgres:17`,
   then the integration test above — confirms migrations apply and every
   Reader/Writer method, plus `CreateOrUpdate`, behaves per spec.
5. Re-run against the same already-migrated container to confirm `Open`'s
   migration step is a true no-op the second time.
