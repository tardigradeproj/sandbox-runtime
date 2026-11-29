package storage

import (
	"context"
	"fmt"

	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/storage/api"
)

func (p *Postgres) Record(ctx context.Context, obj api.Object, eventType, message string, opts ...api.RecordOption) error {
	_, err := p.pool.Exec(ctx,
		`insert into events (kind, object_id, type, message) values ($1, $2, $3, $4)`,
		obj.Kind(), obj.GetID(), eventType, message,
	)
	if err != nil {
		return fmt.Errorf("storage: record %s/%s: %w", obj.Kind(), obj.GetID(), err)
	}
	return nil
}
