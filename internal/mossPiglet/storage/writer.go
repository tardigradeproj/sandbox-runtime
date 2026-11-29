package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/storage/api"
)

func (p *Postgres) Create(ctx context.Context, obj api.Object, opts ...api.CreateOption) error {
	table, err := tableFor(obj.Kind())
	if err != nil {
		return err
	}
	data, err := json.Marshal(obj)
	if err != nil {
		return fmt.Errorf("storage: marshal %s/%s: %w", obj.Kind(), obj.GetID(), err)
	}

	_, err = p.pool.Exec(ctx, fmt.Sprintf(`insert into %s (id, data) values ($1, $2)`, table), obj.GetID(), data)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" { // unique_violation
		return api.ErrAlreadyExists
	}
	if err != nil {
		return fmt.Errorf("storage: create %s/%s: %w", obj.Kind(), obj.GetID(), err)
	}
	return nil
}

func (p *Postgres) Update(ctx context.Context, obj api.Object, opts ...api.UpdateOption) error {
	table, err := tableFor(obj.Kind())
	if err != nil {
		return err
	}
	data, err := json.Marshal(obj)
	if err != nil {
		return fmt.Errorf("storage: marshal %s/%s: %w", obj.Kind(), obj.GetID(), err)
	}

	tag, err := p.pool.Exec(ctx,
		fmt.Sprintf(`update %s set data = $2, updated_at = now(), state_version = state_version + 1 where id = $1 and state_version = $3`, table),
		obj.GetID(), data, obj.GetStateVersion(),
	)
	if err != nil {
		return fmt.Errorf("storage: update %s/%s: %w", obj.Kind(), obj.GetID(), err)
	}
	if tag.RowsAffected() == 0 {
		return p.notFoundOrConflict(ctx, table, obj)
	}
	return nil
}

// notFoundOrConflict disambiguates why Update's conditional WHERE
// matched no rows: the id doesn't exist (ErrNotFound), or it exists but
// state_version moved on (ErrConflict).
func (p *Postgres) notFoundOrConflict(ctx context.Context, table string, obj api.Object) error {
	var exists bool
	err := p.pool.QueryRow(ctx, fmt.Sprintf(`select exists(select 1 from %s where id = $1)`, table), obj.GetID()).Scan(&exists)
	if err != nil {
		return fmt.Errorf("storage: check existence of %s/%s: %w", obj.Kind(), obj.GetID(), err)
	}
	if exists {
		return api.ErrConflict
	}
	return api.ErrNotFound
}

func (p *Postgres) Delete(ctx context.Context, obj api.Object, opts ...api.DeleteOption) error {
	table, err := tableFor(obj.Kind())
	if err != nil {
		return err
	}
	tag, err := p.pool.Exec(ctx, fmt.Sprintf(`delete from %s where id = $1`, table), obj.GetID())
	if err != nil {
		return fmt.Errorf("storage: delete %s/%s: %w", obj.Kind(), obj.GetID(), err)
	}
	if tag.RowsAffected() == 0 {
		return api.ErrNotFound
	}
	return nil
}

func (p *Postgres) DeleteAllOf(ctx context.Context, obj api.Object, opts ...api.DeleteAllOfOption) error {
	table, err := tableFor(obj.Kind())
	if err != nil {
		return err
	}
	if _, err := p.pool.Exec(ctx, fmt.Sprintf(`delete from %s`, table)); err != nil {
		return fmt.Errorf("storage: delete all of %s: %w", obj.Kind(), err)
	}
	return nil
}

func (p *Postgres) CreateOrUpdate(ctx context.Context, obj api.Object) error {
	err := p.Update(ctx, obj)
	if errors.Is(err, api.ErrNotFound) {
		return p.Create(ctx, obj)
	}
	return err
}
