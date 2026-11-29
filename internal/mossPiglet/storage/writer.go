package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/sirupsen/logrus"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/gate"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/storage/api"
)

func (p *Postgres) Create(ctx context.Context, obj api.Object, opts ...api.CreateOption) error {
	var options api.CreateOptions
	for _, opt := range opts {
		opt.ApplyToCreate(&options)
	}

	table, err := tableFor(obj.Kind())
	if err != nil {
		return err
	}
	data, err := json.Marshal(obj)
	if err != nil {
		return fmt.Errorf("storage: marshal %s/%s: %w", obj.Kind(), obj.GetID(), err)
	}

	var newVersion int64
	err = p.pool.QueryRow(ctx,
		fmt.Sprintf(`insert into %s (id, data) values ($1, $2) returning state_version`, table),
		obj.GetID(), data,
	).Scan(&newVersion)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" { // unique_violation
		return api.ErrAlreadyExists
	}
	if err != nil {
		return fmt.Errorf("storage: create %s/%s: %w", obj.Kind(), obj.GetID(), err)
	}

	obj.SetStateVersion(newVersion)
	p.enqueue(ctx, obj, options.EnqueueHint)
	return nil
}

// Update applies obj only if state_version still matches obj.GetStateVersion();
// the incremented value is then reflected back onto obj before it's enqueued.
func (p *Postgres) Update(ctx context.Context, obj api.Object, opts ...api.UpdateOption) error {
	var options api.UpdateOptions
	for _, opt := range opts {
		opt.ApplyToUpdate(&options)
	}

	table, err := tableFor(obj.Kind())
	if err != nil {
		return err
	}
	data, err := json.Marshal(obj)
	if err != nil {
		return fmt.Errorf("storage: marshal %s/%s: %w", obj.Kind(), obj.GetID(), err)
	}

	var newVersion int64
	err = p.pool.QueryRow(ctx,
		fmt.Sprintf(`update %s set data = $2, updated_at = now(), state_version = state_version + 1 where id = $1 and state_version = $3 returning state_version`, table),
		obj.GetID(), data, obj.GetStateVersion(),
	).Scan(&newVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		return p.notFoundOrConflict(ctx, table, obj)
	}
	if err != nil {
		return fmt.Errorf("storage: update %s/%s: %w", obj.Kind(), obj.GetID(), err)
	}

	obj.SetStateVersion(newVersion)
	p.enqueue(ctx, obj, options.EnqueueHint)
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

	p.enqueue(ctx, obj, api.EnqueueHint{})
	return nil
}

// DeleteAllOf doesn't enqueue anything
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

// enqueue is best-effort: the write above already succeeded, and failing
// it over an enqueue problem would make callers retry a Create/Update
// that already landed.
func (p *Postgres) enqueue(ctx context.Context, obj api.Object, hint api.EnqueueHint) {
	if p.gate == nil {
		return
	}

	var opts []gate.EnqueueOption
	if hint.Queue != "" {
		opts = append(opts, gate.WithCustomQueue(hint.Queue))
	}
	if hint.UniqueByID {
		opts = append(opts, gate.WithUniqueByID())
	}

	if err := p.gate.Enqueue(ctx, obj, opts...); err != nil {
		logrus.WithError(err).WithField("kind", obj.Kind()).Warn("storage: failed to enqueue")
	}
}
