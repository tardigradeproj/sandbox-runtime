package local

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/sirupsen/logrus"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/cfg"
	sandboxtyp "github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/controller/sandbox/typ"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/storage/api"
	v1 "github.com/tardigradeproj/sandbox-runtime/pkg/api/runtime/v1"
	obs "github.com/tardigradeproj/sandbox-runtime/pkg/observability"
)

// SandboxHandler corrects two kinds of drift the event-driven sandbox
// controller can't see on its own, since nothing writes to storage when
// a sandbox's real state changes outside the normal flow:
//
//   - a sandbox this node claims is Running that backbone no longer
//     confirms -- corrected by updating its Phase, whose own enqueue
//     hands it back to the normal Sync path.
//   - an orphan: a sandbox backbone reports that storage has no record
//     of at all (e.g. created directly against backbone, or left behind
//     after its own record was deleted without this node ever being
//     asked to remove it) -- torn down directly, since there's no
//     stored object for the normal Sync path to act on.
type SandboxHandler struct {
	cfg      *cfg.Settings
	runtime  v1.RuntimeServiceClient
	network  v1.NetworkServiceClient
	storage  api.Storage
	interval time.Duration
}

func NewSandboxHandler(settings *cfg.Settings, runtime v1.RuntimeServiceClient, network v1.NetworkServiceClient, storage api.Storage) *SandboxHandler {
	return &SandboxHandler{cfg: settings, runtime: runtime, network: network, storage: storage, interval: settings.GetSandboxSyncInterval()}
}

func (h *SandboxHandler) Name() string { return "sandbox" }

func (h *SandboxHandler) Interval() time.Duration { return h.interval }

func (h *SandboxHandler) Sync(ctx context.Context) error {
	var sandboxes sandboxtyp.SandboxList
	if err := h.storage.List(ctx, &sandboxes); err != nil {
		return fmt.Errorf("local: list sandboxes: %w", err)
	}

	known := make(map[string]bool, len(sandboxes.Items))
	for i := range sandboxes.Items {
		known[sandboxes.Items[i].ID] = true
	}

	resp, err := h.runtime.ListSandbox(ctx, &v1.ListSandboxRequest{})
	if err != nil {
		return fmt.Errorf("local: list backbone sandboxes: %w", err)
	}

	running := make(map[string]bool, len(resp.GetSandbox()))
	for _, trait := range resp.GetSandbox() {
		if trait.GetState() == v1.SandboxStateValue_STATE_RUNNING {
			running[trait.GetConfig().GetMetadata().GetUid()] = true
		}
	}

	var errs []error
	for i := range sandboxes.Items {
		sb := &sandboxes.Items[i]
		if sb.NodeID != h.cfg.GetNodeID() || sb.Status.Phase != sandboxtyp.PhaseRunning || running[sb.ID] {
			continue
		}

		log := logrus.WithFields(logrus.Fields{obs.SandboxID: sb.ID, obs.Realm: sb.Realm})
		log.Warn("sandbox reported running in storage but not confirmed by backbone, correcting")

		sb.Status.Phase = sandboxtyp.PhaseFailed
		if err := h.storage.Update(ctx, sb); err != nil {
			log.WithError(err).Error("failed to correct drifted sandbox")
			errs = append(errs, fmt.Errorf("correct sandbox %s: %w", sb.ID, err))
			continue
		}
		if err := h.storage.Record(ctx, sb, "SandboxDrifted", "backbone no longer reports this sandbox as running"); err != nil {
			log.WithError(err).Warn("failed to record drift event")
		}
	}

	for _, trait := range resp.GetSandbox() {
		id := trait.GetConfig().GetMetadata().GetUid()
		if known[id] {
			continue
		}
		if err := h.removeOrphan(ctx, id); err != nil {
			errs = append(errs, fmt.Errorf("remove orphan sandbox %s: %w", id, err))
		}
	}

	return errors.Join(errs...)
}

// removeOrphan tears down a sandbox backbone reports that has no
// storage record at all. The rootfs image it booted from is left
// alone -- it's shared, cached storage, not something this one sandbox
// owns, so removing the sandbox is never a reason to remove it too.
func (h *SandboxHandler) removeOrphan(ctx context.Context, sandboxID string) error {
	log := logrus.WithField(obs.SandboxID, sandboxID)
	log.Warn("orphan sandbox found on backbone with no storage record, removing")

	if _, err := h.runtime.RemoveSandbox(ctx, &v1.RemoveSandboxRequest{SandboxId: sandboxID, Force: true, TimeoutSeconds: 30}); err != nil && status.Code(err) != codes.NotFound {
		log.WithError(err).Error("failed to remove orphan sandbox")
		return fmt.Errorf("failed to remove orphan sandbox: %w", err)
	}

	if _, err := h.network.DetachNetwork(ctx, &v1.DetachNetworkRequest{SandboxId: sandboxID}); err != nil {
		log.WithError(err).Error("failed to detach network for orphan sandbox")
		return fmt.Errorf("failed to detach network for orphan sandbox: %w", err)
	}

	orphan := &sandboxtyp.Sandbox{}
	orphan.ID = sandboxID
	if err := h.storage.Record(ctx, orphan, "SandboxOrphanRemoved", "removed orphan sandbox with no storage record"); err != nil {
		log.WithError(err).Warn("failed to record orphan removal event")
	}
	return nil
}
