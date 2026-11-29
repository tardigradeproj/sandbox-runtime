package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/storage/api"
)

func (p *Postgres) Get(ctx context.Context, key api.ObjectKey, obj api.Object, opts ...api.GetOption) error {
	table, err := tableFor(obj.Kind())
	if err != nil {
		return err
	}

	var data []byte
	err = p.pool.QueryRow(ctx, fmt.Sprintf(`select data from %s where id = $1`, table), string(key)).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		return api.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("storage: get %s/%s: %w", obj.Kind(), key, err)
	}
	return json.Unmarshal(data, obj)
}

func (p *Postgres) List(ctx context.Context, list api.ObjectList, opts ...api.ListOption) error {
	table, err := tableFor(list.Kind())
	if err != nil {
		return err
	}

	rows, err := p.pool.Query(ctx, fmt.Sprintf(`select data from %s order by id`, table))
	if err != nil {
		return fmt.Errorf("storage: list %s: %w", list.Kind(), err)
	}
	defer rows.Close()

	var items []json.RawMessage
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return fmt.Errorf("storage: list %s: %w", list.Kind(), err)
		}
		items = append(items, data)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("storage: list %s: %w", list.Kind(), err)
	}
	return list.UnmarshalItems(items)
}
