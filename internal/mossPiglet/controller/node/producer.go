//go:build linux

package node

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/cfg"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/controller/node/typ"
	"github.com/tardigradeproj/sandbox-runtime/internal/mossPiglet/storage/api"
	v1 "github.com/tardigradeproj/sandbox-runtime/pkg/api/runtime/v1"
	"golang.org/x/sys/unix"
)

// capacityStoragePath is statfs'd to learn total storage capacity: the
// root filesystem, not any one of backbone's own directories, since
// NodeStatus describes the machine, not one daemon's slice of it.
const capacityStoragePath = "/"

const (
	memoryPressureThresholdBytes = 100 * 1024 * 1024
	diskPressureThresholdRatio   = 0.10
)

// Producer gathers a NodeStatus for this machine: host-level facts (CPU,
// memory, storage, kernel/OS identity) combined with what the local
// backbone daemon reports about sandboxes already running on it, via
// runtime. Identity (ID, Labels) isn't observed -- it comes from cfg,
// this node's own config file.
type Producer struct {
	cfg     *cfg.Settings
	runtime v1.RuntimeServiceClient
	rootfs  v1.RootFSServiceClient
	reader  api.Reader
}

func NewProducer(settings *cfg.Settings, runtime v1.RuntimeServiceClient, rootfs v1.RootFSServiceClient, reader api.Reader) *Producer {
	return &Producer{cfg: settings, runtime: runtime, rootfs: rootfs, reader: reader}
}

// Produce gathers a fresh NodeStatus: identity from cfg, everything else
// from the host and from runtime. It's a stateless snapshot -- JoinedAt
// and condition transition times are left for whoever persists successive
// NodeStatus values to fill in by diffing against what's already stored.
//
// Each aspect of status has its own setter, so one failing (e.g. the
// backbone daemon being briefly unreachable for ListSandbox) doesn't
// prevent the others from being reported; setter errors are reflected in
// the Ready condition and also returned, joined, to the caller.
func (p *Producer) Produce(ctx context.Context) (typ.Node, error) {
	now := time.Now()
	var status typ.Node

	setters := []struct {
		name string
		fn   func(context.Context, *typ.Node) error
	}{
		{"identity", p.setIdentity},
		{"internal_address", p.setInternalAddress},
		{"capacity", p.setCapacity},
		{"allocatable", p.setAllocatable},
		{"root_fs", p.setRootFS},
		{"state_version", p.setStateVersion},
	}

	var errs []error
	for _, s := range setters {
		if err := s.fn(ctx, &status); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", s.name, err))
		}
	}

	setConditions(&status, now, errs)
	return status, errors.Join(errs...)
}

func (p *Producer) setIdentity(_ context.Context, status *typ.Node) error {
	status.ID = p.cfg.GetNodeID()
	status.Labels = p.cfg.Labels

	hostname, err := os.Hostname()
	if err != nil {
		return fmt.Errorf("hostname: %w", err)
	}
	status.Addresses = append(status.Addresses, typ.Address{Type: typ.AddressHostname, Address: hostname})

	var uts unix.Utsname
	if err := unix.Uname(&uts); err != nil {
		return fmt.Errorf("uname: %w", err)
	}

	status.NodeInfo = typ.SystemInfo{
		MachineID:       machineID(),
		KernelVersion:   unix.ByteSliceToString(uts.Release[:]),
		OperatingSystem: runtime.GOOS,
		Architecture:    runtime.GOARCH,
		KeeperVersion:   keeperVersion(),
	}
	return nil
}

// setInternalAddress finds the address this node would be reached at by
// asking the kernel's routing table which local address it would use to
// reach a public one -- no packet is actually sent.
func (p *Producer) setInternalAddress(_ context.Context, status *typ.Node) error {
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err != nil {
		return fmt.Errorf("determine internal address: %w", err)
	}
	defer conn.Close()

	udpAddr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		return fmt.Errorf("determine internal address: unexpected local addr type %T", conn.LocalAddr())
	}

	status.Addresses = append(status.Addresses, typ.Address{Type: typ.AddressInternalIP, Address: udpAddr.IP.String()})
	return nil
}

func (p *Producer) setCapacity(_ context.Context, status *typ.Node) error {
	var si unix.Sysinfo_t
	if err := unix.Sysinfo(&si); err != nil {
		return fmt.Errorf("sysinfo: %w", err)
	}
	memoryBytes := int64(si.Totalram) * int64(si.Unit)

	var sfs unix.Statfs_t
	if err := unix.Statfs(capacityStoragePath, &sfs); err != nil {
		return fmt.Errorf("statfs %s: %w", capacityStoragePath, err)
	}
	storageBytes := int64(sfs.Blocks) * sfs.Bsize

	status.Capacity = typ.Resources{
		Cpu:          float64(runtime.NumCPU()),
		MemoryBytes:  memoryBytes,
		StorageBytes: storageBytes,
	}
	return nil
}

// setAllocatable fills Allocatable as Capacity minus what every sandbox
// backbone currently reports as running has reserved, derived from
// ListSandbox rather than a separately tracked counter so it can't drift
// from what's actually running.
func (p *Producer) setAllocatable(ctx context.Context, status *typ.Node) error {
	resp, err := p.runtime.ListSandbox(ctx, &v1.ListSandboxRequest{})
	if err != nil {
		return fmt.Errorf("list sandbox: %w", err)
	}

	var reserved typ.Resources
	for _, sandbox := range resp.GetSandbox() {
		res := sandbox.GetConfig().GetResources()
		reserved.Cpu += res.GetCpu()
		reserved.MemoryBytes += res.GetMemoryBytes()
		reserved.StorageBytes += res.GetStorageBytes()
	}

	status.Allocatable = typ.Resources{
		Cpu:          max(0, status.Capacity.Cpu-reserved.Cpu),
		MemoryBytes:  max(0, status.Capacity.MemoryBytes-reserved.MemoryBytes),
		StorageBytes: max(0, status.Capacity.StorageBytes-reserved.StorageBytes),
	}
	return nil
}

// setRootFS reports every rootfs image backbone already has pulled
// locally, so scheduling can prefer this node for a sandbox whose image
// is already cached here.
func (p *Producer) setRootFS(ctx context.Context, status *typ.Node) error {
	resp, err := p.rootfs.ListRootFS(ctx, &v1.ListRootFSRequest{})
	if err != nil {
		return fmt.Errorf("list rootfs: %w", err)
	}

	status.RootFS = make([]typ.RootFSImage, len(resp.GetRootfs()))
	for i, r := range resp.GetRootfs() {
		status.RootFS[i] = typ.RootFSImage{
			Names:     r.GetRepoTags(),
			SizeBytes: int64(r.GetSize()),
		}
	}
	return nil
}

func (p *Producer) setStateVersion(ctx context.Context, status *typ.Node) error {
	existing := new(typ.Node)
	err := p.reader.Get(ctx, api.ObjectKey(p.cfg.GetNodeID()), existing)
	if errors.Is(err, api.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("get current state version: %w", err)
	}
	status.StateVersion = existing.StateVersion
	return nil
}

func machineID() string {
	for _, path := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id"} {
		if b, err := os.ReadFile(path); err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	return ""
}

func keeperVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	return info.Main.Version
}

func setConditions(status *typ.Node, now time.Time, errs []error) {
	readyStatus, readyReason, readyMessage := typ.ConditionTrue, "KeeperReady", "node status gathered successfully"
	if len(errs) > 0 {
		readyStatus, readyReason = typ.ConditionFalse, "StatusGatherFailed"
		readyMessage = errors.Join(errs...).Error()
	}

	memoryPressure, memoryReason := typ.ConditionFalse, "HasSufficientMemory"
	if status.Allocatable.MemoryBytes < memoryPressureThresholdBytes {
		memoryPressure, memoryReason = typ.ConditionTrue, "MemoryPressure"
	}

	diskPressure, diskReason := typ.ConditionFalse, "HasSufficientDisk"
	if status.Capacity.StorageBytes > 0 &&
		float64(status.Allocatable.StorageBytes) < diskPressureThresholdRatio*float64(status.Capacity.StorageBytes) {
		diskPressure, diskReason = typ.ConditionTrue, "DiskPressure"
	}

	networkUnavailable, networkReason := typ.ConditionTrue, "NoInternalAddress"
	for _, a := range status.Addresses {
		if a.Type == typ.AddressInternalIP {
			networkUnavailable, networkReason = typ.ConditionFalse, "RouteCreated"
			break
		}
	}

	status.Conditions = []typ.Condition{
		newCondition(typ.ConditionReady, readyStatus, readyReason, readyMessage, now),
		newCondition(typ.ConditionMemoryPressure, memoryPressure, memoryReason, "", now),
		newCondition(typ.ConditionDiskPressure, diskPressure, diskReason, "", now),
		newCondition(typ.ConditionNetworkUnavailable, networkUnavailable, networkReason, "", now),
	}
}

func newCondition(kind typ.ConditionType, status typ.ConditionStatus, reason, message string, now time.Time) typ.Condition {
	return typ.Condition{
		Type:               kind,
		Status:             status,
		Reason:             reason,
		Message:            message,
		LastHeartbeatTime:  now,
		LastTransitionTime: now,
	}
}
