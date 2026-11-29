package storage

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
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
// tableFor), each shaped id/data/created_at/updated_at the same way, plus
// one shared events table for Record.
type Postgres struct {
	pool dbtx
}

// Open creates a connection pool for dsn and applies any pending
// migrations before returning.
func Open(ctx context.Context, dsn string) (*Postgres, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("storage: open: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("storage: ping: %w", err)
	}

	p := &Postgres{pool: pool}
	if err := p.migrate(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("storage: migrate: %w", err)
	}
	return p, nil
}

func (p *Postgres) Close() { p.pool.Close() }
