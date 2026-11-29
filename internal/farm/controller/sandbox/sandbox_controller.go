package sandbox

import (
	"context"
	"errors"
	"fmt"

	"github.com/sirupsen/logrus"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/cfg"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/controller"
	nodetyp "github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/controller/node/typ"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/controller/sandbox/typ"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/gate"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/scheduler"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/storage/api"
	v1 "github.com/tardigradeproj/sandbox-runtime/pkg/api/runtime/v1"
	"github.com/tardigradeproj/sandbox-runtime/pkg/fault"
	obs "github.com/tardigradeproj/sandbox-runtime/pkg/observability"
)

var _ controller.Controller = (*Controller)(nil)

type Controller struct {
	api.Storage
	runtime v1.RuntimeServiceClient
	network v1.NetworkServiceClient
	rootfs  v1.RootFSServiceClient
	cfg     *cfg.Settings
}

func NewController(storage api.Storage, runtime v1.RuntimeServiceClient, network v1.NetworkServiceClient, rootfs v1.RootFSServiceClient, settings *cfg.Settings) *Controller {
	return &Controller{Storage: storage, runtime: runtime, network: network, rootfs: rootfs, cfg: settings}
}

// Sync drives one sandbox toward Status.Phase: a brand-new sandbox is
// persisted at Pending, a Pending one gets a node assigned, and once
// assigned, only the node it was assigned to provisions or removes it --
// every other node sees NodeID pointing elsewhere and does nothing.
//
// obj (the job payload) only ever triggers a sync; it's never acted on
// directly, since it can be stale by the time the job is actually
// worked. Once a row exists, every decision and every subsequent Update
// is based on a fresh Get instead, so a stale job can't silently
// overwrite a newer write -- Update's own version check will instead
// fail it with ErrConflict.
func (c *Controller) Sync(ctx context.Context, obj api.Object) error {
	key := api.ObjectKeyFromObject(obj)

	sb := new(typ.Sandbox)
	err := c.Get(ctx, key, sb)
	switch {
	case errors.Is(err, api.ErrNotFound):
		requested := obj.DeepCopy().(*typ.Sandbox)
		log := c.logFor(requested)
		if !requested.DeletionTimestamp.IsZero() {
			// Asked to delete something that was never persisted (or was
			// already removed): nothing to do.
			log.Debug("sandbox is being deleted as it's scheduled for deletion, but nothing is persisted")
			return nil
		}
		return c.create(ctx, log, requested)
	case err != nil:
		requested := obj.DeepCopy().(*typ.Sandbox)
		log := c.logFor(requested)
		log.WithError(err).Error("failed to retrieve sandbox")
		c.recordEvent(ctx, log, requested, "SandboxSyncFailed", err.Error())
		return fmt.Errorf("failed to retrieve sandbox: %w", err)
	}

	log := c.logFor(sb)
	if queue := gate.QueueNameFromContext(ctx); queue != "" {
		log = log.WithField(obs.Queue, queue)
	}
	log.Debug("sync sandbox")

	if !sb.DeletionTimestamp.IsZero() {
		if sb.NodeID != "" && sb.NodeID != c.cfg.GetNodeID() {
			log.Debug("sandbox assigned to a different node, leaving its removal to that node")
			return nil
		}
		return c.remove(ctx, log, sb)
	}

	if sb.NodeID == "" {
		return c.schedule(ctx, log, sb)
	}

	if sb.NodeID != c.cfg.GetNodeID() {
		log.Debug("sandbox assigned to a different node, ignoring")
		return nil
	}

	if queue := gate.QueueNameFromContext(ctx); queue != "" && queue != gate.QueueFor("node", sb.NodeID) {
		log.WithField(obs.Queue, queue).Warn("sandbox assigned to this node but claimed off an unexpected queue")
	}

	if sb.Status.Phase == typ.PhaseRunning {
		// Already provisioned; nothing else drives this yet (stop/checkpoint
		// aren't wired up).
		return nil
	}
	return c.provision(ctx, log, sb)
}

func (c *Controller) logFor(sb *typ.Sandbox) *logrus.Entry {
	return logrus.WithFields(logrus.Fields{
		obs.SandboxID:    sb.ID,
		obs.Realm:        sb.Realm,
		obs.SandboxPhase: sb.Status.Phase,
	})
}

// create persists a brand-new sandbox at Pending, so the write's own
// enqueue triggers scheduling on whichever node's agent claims it next.
func (c *Controller) create(ctx context.Context, log *logrus.Entry, sb *typ.Sandbox) error {
	sb.Status.Phase = typ.PhasePending
	if err := c.Create(ctx, sb); err != nil {
		log.WithError(err).Error("failed to persist new sandbox")
		c.recordEvent(ctx, log, sb, "SandboxCreateFailed", err.Error())
		return fmt.Errorf("failed to persist new sandbox: %w", err)
	}
	c.recordEvent(ctx, log, sb, "SandboxCreated", "sandbox submitted")
	return nil
}

// schedule assigns a node via scheduler.Schedule, then saves the result
// deduped by id (so a backlog of repeated enqueues for the same
// still-unscheduled sandbox can't start more than one scheduling attempt
// at a time) and routed onto the chosen node's own queue, so that node's
// agent is the next to claim it.
func (c *Controller) schedule(ctx context.Context, log *logrus.Entry, sb *typ.Sandbox) error {
	var nodes nodetyp.NodeList
	if err := c.List(ctx, &nodes); err != nil {
		log.WithError(err).Error("failed to list nodes for scheduling")
		return c.persistFailure(ctx, log, sb, typ.PhaseFailed, "SandboxScheduleFailed",
			fmt.Errorf("failed to list nodes for scheduling: %w", err))
	}

	candidates := make([]*nodetyp.Node, len(nodes.Items))
	for i := range nodes.Items {
		candidates[i] = &nodes.Items[i]
	}

	chosen, err := scheduler.Schedule(candidates, sb.Affinity, sb.Image)
	if err != nil {
		if errors.Is(err, fault.ErrNoFeasibleNode) {
			log.WithError(err).Warn("no feasible node for sandbox")
			return c.persistFailure(ctx, log, sb, typ.PhaseFailedToSchedule, "SandboxFailedToSchedule", err)
		}
		log.WithError(err).Error("failed to schedule sandbox")
		return c.persistFailure(ctx, log, sb, typ.PhaseFailed, "SandboxScheduleFailed",
			fmt.Errorf("failed to schedule sandbox: %w", err))
	}

	sb.NodeID = chosen.ID
	sb.Status.Phase = typ.PhaseScheduled

	if err := c.Update(ctx, sb, api.WithUniqueByID(), api.WithQueue(gate.QueueFor("node", chosen.ID))); err != nil {
		log.WithError(err).Error("failed to persist scheduled sandbox")
		c.recordEvent(ctx, log, sb, "SandboxScheduleFailed", err.Error())
		return fmt.Errorf("failed to persist scheduled sandbox: %w", err)
	}
	c.recordEvent(ctx, log, sb, "SandboxScheduled", fmt.Sprintf("scheduled onto node %s", chosen.ID))
	return nil
}

// provision creates and starts the sandbox on this node, then persists
// the result. It first checks whether backbone already reports a
// sandbox with this id running -- e.g. from an attempt that created the
// sandbox but failed before this record could be saved as Running --
// since backbone's own CreateSandbox doesn't dedupe by id yet (see
// docs/design.md's fencing section), so calling it again for a sandbox
// that's already up isn't safe to assume away.
func (c *Controller) provision(ctx context.Context, log *logrus.Entry, sb *typ.Sandbox) error {
	if trait := c.findSandbox(ctx, log, sb.ID); trait != nil {
		log.Info("sandbox already exists on backbone, skipping create/start")
		sb.Status.Phase = typ.PhaseRunning
		sb.IPAddress = trait.GetNetwork().GetIpAddress()
		if err := c.Update(ctx, sb); err != nil {
			log.WithError(err).Error("failed to persist already-running sandbox")
			c.recordEvent(ctx, log, sb, "SandboxProvisionFailed", err.Error())
			return fmt.Errorf("failed to persist already-running sandbox: %w", err)
		}
		return nil
	}

	cfg := &v1.SandboxConfig{
		Metadata: &v1.SandboxMetadata{
			Name:   sb.Name,
			Uid:    sb.ID,
			Labels: sb.Labels,
		},
		Resources: &v1.SandboxResources{
			Cpu:          sb.Resources.Cpu,
			MemoryBytes:  sb.Resources.MemoryBytes,
			StorageBytes: sb.Resources.StorageBytes,
		},
	}
	if sb.CheckpointRef != "" {
		cfg.BootSource = &v1.SandboxConfig_CheckpointRef{CheckpointRef: sb.CheckpointRef}
	} else {
		cfg.BootSource = &v1.SandboxConfig_Rootfs{Rootfs: &v1.RootFSMount{
			Spec:         &v1.RootFSSpec{Image: sb.Image},
			IsRootDevice: true,
		}}
	}
	// PullRootFS is a separate step too, for the same reason: RootFSMount's
	// spec "must already be present locally" (see
	// RootFSService.PullRootFS) -- CreateSandbox doesn't pull it on
	// demand. Not needed when resuming from a checkpoint, which carries
	// its own captured disk state instead of booting Image fresh.
	if sb.CheckpointRef == "" {
		if err := c.ensureRootFS(ctx, log, sb); err != nil {
			log.WithError(err).Error("failed to ensure rootfs is present")
			return c.persistFailure(ctx, log, sb, typ.PhaseFailed, "SandboxProvisionFailed",
				fmt.Errorf("failed to pull rootfs: %w", err))
		}
	}

	// AttachNetwork is a separate step from CreateSandbox: backbone's own
	// services don't call into each other, so CreateSandbox assumes
	// networking (namespace, tap device) is already in place rather than
	// provisioning it itself. AlreadyExists means a prior attempt already
	// attached it -- not a failure.
	if _, err := c.network.AttachNetwork(ctx, &v1.AttachNetworkRequest{SandboxId: sb.ID}); err != nil && status.Code(err) != codes.AlreadyExists {
		log.WithError(err).Error("failed to attach network")
		return c.persistFailure(ctx, log, sb, typ.PhaseFailed, "SandboxProvisionFailed",
			fmt.Errorf("failed to attach network: %w", err))
	}

	if _, err := c.runtime.CreateSandbox(ctx, &v1.CreateSandboxRequest{Config: cfg}); err != nil {
		log.WithError(err).Error("failed to create sandbox")
		return c.persistFailure(ctx, log, sb, typ.PhaseFailed, "SandboxProvisionFailed",
			fmt.Errorf("failed to create sandbox: %w", err))
	}

	if _, err := c.runtime.StartSandbox(ctx, &v1.StartSandboxRequest{SandboxId: sb.ID}); err != nil {
		log.WithError(err).Error("failed to start sandbox")
		return c.persistFailure(ctx, log, sb, typ.PhaseFailed, "SandboxProvisionFailed",
			fmt.Errorf("failed to start sandbox: %w", err))
	}

	sb.Status.Phase = typ.PhaseRunning
	if trait := c.findSandbox(ctx, log, sb.ID); trait != nil {
		sb.IPAddress = trait.GetNetwork().GetIpAddress()
	}

	if err := c.Update(ctx, sb); err != nil {
		log.WithError(err).Error("failed to persist provisioned sandbox")
		c.recordEvent(ctx, log, sb, "SandboxProvisionFailed", err.Error())
		return fmt.Errorf("failed to persist provisioned sandbox: %w", err)
	}
	c.recordEvent(ctx, log, sb, "SandboxProvisioned", "sandbox created and started")
	return nil
}

// persistFailure records the sandbox at phase and emits eventType as an
// audit event, before returning origErr -- so a failure is visible on
// the object and in its event history, not just in logs. Note Sync will
// try again on any future call for this sandbox, since it only checks
// Status.Phase == Running to decide there's nothing left to do, not
// whether a prior attempt failed.
func (c *Controller) persistFailure(ctx context.Context, log *logrus.Entry, sb *typ.Sandbox, phase typ.Phase, eventType string, origErr error) error {
	sb.Status.Phase = phase
	if err := c.Update(ctx, sb); err != nil {
		log.WithError(err).Error("failed to persist failed sandbox")
	}
	c.recordEvent(ctx, log, sb, eventType, origErr.Error())
	return origErr
}

// ensureRootFS makes sure image is already pulled locally, pulling it
// if not. The local-presence check is a pure local lookup (no registry
// round trip); if it fails, that's treated as inconclusive rather than
// fatal, and a pull is attempted anyway -- PullRootFS is itself safe to
// call for an image already present, so this can't duplicate work, only
// possibly do a redundant one.
func (c *Controller) ensureRootFS(ctx context.Context, log *logrus.Entry, sb *typ.Sandbox) error {
	spec := &v1.RootFSSpec{Image: sb.Image}

	resp, err := c.rootfs.ListRootFS(ctx, &v1.ListRootFSRequest{Filter: &v1.RootFSFilter{Spec: spec}})
	if err != nil {
		log.WithError(err).Warn("failed to check for a locally cached rootfs, attempting to pull anyway")
	} else if len(resp.GetRootfs()) > 0 {
		return nil
	}

	if _, err := c.rootfs.PullRootFS(ctx, &v1.PullRootFSRequest{Spec: spec}); err != nil {
		return err
	}
	c.recordEvent(ctx, log, sb, "SandboxRootFSPulled", fmt.Sprintf("pulled rootfs %s", sb.Image))
	return nil
}

// findSandbox looks up backbone's own record of sandboxID, if any.
func (c *Controller) findSandbox(ctx context.Context, log *logrus.Entry, sandboxID string) *v1.SandboxTrait {
	resp, err := c.runtime.ListSandbox(ctx, &v1.ListSandboxRequest{Filter: &v1.SandboxFilter{Uid: sandboxID}})
	if err != nil {
		log.WithError(err).Warn("failed to look up sandbox on backbone")
		return nil
	}
	for _, trait := range resp.GetSandbox() {
		if trait.GetConfig().GetMetadata().GetUid() == sandboxID {
			return trait
		}
	}
	return nil
}

// remove asks backbone to tear the sandbox down, tolerating one that's
// already gone (or never provisioned at all, if NodeID was never set),
// then deletes the record.
func (c *Controller) remove(ctx context.Context, log *logrus.Entry, sb *typ.Sandbox) error {
	if sb.NodeID != "" {
		_, err := c.runtime.RemoveSandbox(ctx, &v1.RemoveSandboxRequest{SandboxId: sb.ID, Force: true, TimeoutSeconds: 30})
		if err != nil && status.Code(err) != codes.NotFound {
			log.WithError(err).Error("failed to remove sandbox")
			c.recordEvent(ctx, log, sb, "SandboxRemoveFailed", err.Error())
			return fmt.Errorf("failed to remove sandbox: %w", err)
		}

		// RemoveSandbox deliberately leaves the network namespace/tap
		// device alone (see docs/design.md); DetachNetwork is the
		// separate step that releases them, and is safe to call even if
		// attach never happened or already ran.
		if _, err := c.network.DetachNetwork(ctx, &v1.DetachNetworkRequest{SandboxId: sb.ID}); err != nil {
			log.WithError(err).Error("failed to detach network")
			c.recordEvent(ctx, log, sb, "SandboxRemoveFailed", err.Error())
			return fmt.Errorf("failed to detach network: %w", err)
		}
	}

	if err := c.Delete(ctx, sb); err != nil {
		if errors.Is(err, api.ErrNotFound) {
			return nil
		}
		log.WithError(err).Error("failed to delete sandbox")
		c.recordEvent(ctx, log, sb, "SandboxRemoveFailed", err.Error())
		return fmt.Errorf("failed to delete sandbox: %w", err)
	}
	c.recordEvent(ctx, log, sb, "SandboxRemoved", "sandbox removed")
	return nil
}

// recordEvent logs rather than returns a Record failure, so an audit-log
// write can't make River retry a CRUD call that already succeeded.
func (c *Controller) recordEvent(ctx context.Context, log *logrus.Entry, obj api.Object, eventType, message string) {
	if err := c.Record(ctx, obj, eventType, message); err != nil {
		log.WithError(err).Warn("failed to record event")
	}
}
