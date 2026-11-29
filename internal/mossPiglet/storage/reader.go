package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/storage/api"
)

// Get reads obj back, setting its StateVersion from the dedicated
// column rather than anything embedded in the stored JSON.
func (p *Postgres) Get(ctx context.Context, key api.ObjectKey, obj api.Object, opts ...api.GetOption) error {
	table, err := tableFor(obj.Kind())
	if err != nil {
		return err
	}

	var data []byte
	var version int64
	err = p.pool.QueryRow(ctx, fmt.Sprintf(`select data, state_version from %s where id = $1`, table), string(key)).Scan(&data, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return api.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("storage: get %s/%s: %w", obj.Kind(), key, err)
	}
	if err := json.Unmarshal(data, obj); err != nil {
		return fmt.Errorf("storage: unmarshal %s/%s: %w", obj.Kind(), key, err)
	}
	obj.SetStateVersion(version)
	return nil
}

func (p *Postgres) List(ctx context.Context, list api.ObjectList, opts ...api.ListOption) error {
	table, err := tableFor(list.Kind())
	if err != nil {
		return err
	}

	rows, err := p.pool.Query(ctx, fmt.Sprintf(`select data, state_version from %s order by id`, table))
	if err != nil {
		return fmt.Errorf("storage: list %s: %w", list.Kind(), err)
	}
	defer rows.Close()

	var items []api.Row
	for rows.Next() {
		var data []byte
		var version int64
		if err := rows.Scan(&data, &version); err != nil {
			return fmt.Errorf("storage: list %s: %w", list.Kind(), err)
		}
		items = append(items, api.Row{Data: data, StateVersion: version})
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("storage: list %s: %w", list.Kind(), err)
	}
	return list.UnmarshalItems(items)
}
