package storage

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/gate"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/storage/api"
)

var _ api.Storage = (*Postgres)(nil)

// dbtx is the subset of *pgxpool.Pool's API Postgres needs, narrowed to
// an interface so tests can substitute a fake instead of a real
// connection.
type dbtx interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Begin(ctx context.Context) (pgx.Tx, error)
	Close()
}

// Postgres implements api.Storage. Every kind gets its own table (see
// tableFor), each shaped id/data/created_at/updated_at/state_version the
// same way, plus one shared events table for Record. Every successful
// write also enqueues the written object via gate, so other consumers
// learn about the change without having to poll for it.
type Postgres struct {
	pool dbtx
	gate gate.Gate
}

// Open creates a connection pool for dsn and applies any pending
// migrations -- this package's own, plus River's own schema via
// gate.MigrateRiver -- before returning. g is where every successful
// write gets enqueued to.
func Open(ctx context.Context, dsn string, g gate.Gate) (*Postgres, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("storage: open: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("storage: ping: %w", err)
	}

	p := &Postgres{pool: pool, gate: g}
	if err := p.migrate(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("storage: migrate: %w", err)
	}
	if err := gate.MigrateRiver(ctx, pool); err != nil {
		pool.Close()
		return nil, fmt.Errorf("storage: migrate river: %w", err)
	}
	return p, nil
}

func (p *Postgres) Close() { p.pool.Close() }
