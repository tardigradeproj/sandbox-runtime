package node

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/sirupsen/logrus"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/controller"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/controller/node/typ"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/storage/api"
	obs "github.com/tardigradeproj/sandbox-runtime/pkg/observability"
)

var _ controller.Controller = (*Controller)(nil)

type Controller struct {
	api.Storage
}

func (c *Controller) Sync(ctx context.Context, obj api.Object) error {
	node := obj.DeepCopy().(*typ.Node)
	log := logrus.WithFields(logrus.Fields{
		obs.NodeID: node.ID,
	})
	if !node.DeletionTimestamp.IsZero() {
		if err := c.Delete(ctx, node); err != nil {
			if errors.Is(err, api.ErrNotFound) {
				return nil
			}
			log.WithError(err).Error("failed to delete node")
			return fmt.Errorf("failed to delete node: %w", err)
		}
		c.recordEvent(ctx, log, node, "NodeDeleted", "node removed from the fleet")
		return nil
	}

	existing := new(typ.Node)
	err := c.Get(ctx, api.ObjectKeyFromObject(node), existing)
	if err != nil {
		if !errors.Is(err, api.ErrNotFound) {
			log.WithError(err).Error("failed to retrieve node")
			return fmt.Errorf("failed to retrieve node: %w", err)
		}
		if err := c.Create(ctx, node); err != nil {
			log.WithError(err).Error("failed to create node")
			return fmt.Errorf("failed to create node: %w", err)
		}
		c.recordEvent(ctx, log, node, "NodeCreated", "node joined the fleet")
		return nil
	}

	if nodeChanged(node, existing) {
		if err := c.Update(ctx, node); err != nil {
			if errors.Is(err, api.ErrConflict) {
				log.WithError(err).Warn("node changed concurrently, will retry")
			} else {
				log.WithError(err).Error("failed to update node")
			}
			return fmt.Errorf("failed to update node: %w", err)
		}
		c.recordEvent(ctx, log, node, "NodeUpdated", "node status updated")
		log.Info("completed reconciliation, node updated")
		return nil
	}
	log.Info("completed reconciliation, node didn't change")
	return nil
}

// nodeChanged ignores StateVersion and each Condition's timestamps --
// LastHeartbeatTime and LastTransitionTime are both stamped fresh by
// Produce on every report, so comparing them would always report a
// change regardless of whether Type/Status/Reason/Message actually did.
func nodeChanged(a, b *typ.Node) bool {
	return !reflect.DeepEqual(sanitizeForDiff(a), sanitizeForDiff(b))
}

func sanitizeForDiff(n *typ.Node) typ.Node {
	out := *n
	out.StateVersion = 0
	out.Conditions = make([]typ.Condition, len(n.Conditions))
	for i, cond := range n.Conditions {
		cond.LastHeartbeatTime = time.Time{}
		cond.LastTransitionTime = time.Time{}
		out.Conditions[i] = cond
	}
	return out
}

// recordEvent logs rather than returns a Record failure, so an audit-log
// write can't make River retry a CRUD call that already succeeded.
func (c *Controller) recordEvent(ctx context.Context, log *logrus.Entry, node *typ.Node, eventType, message string) {
	if err := c.Record(ctx, node, eventType, message); err != nil {
		log.WithError(err).Warn("failed to record event")
	}
}
