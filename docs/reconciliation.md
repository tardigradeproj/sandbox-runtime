# Fleet — Reconciliation Model

How the fleet keeps desired and observed state in sync, now that
scheduling, provisioning, and self-healing are actually built.

## Two loops, not one

**Event-driven.** A write to a resource's desired or observed state
triggers a reconciliation pass for that resource: a brand-new
resource gets scheduled onto a node, once scheduled the owning node
provisions it, and a deletion request tears it down. Every pass
re-reads the resource fresh before acting, so a reconciliation
triggered by a now-stale event can't clobber a newer write — it's
rejected and retried instead.

**Periodic.** Not every change announces itself. A sandbox can die on
its own, or exist on a node without ever having been recorded. Nothing
writes to trigger a reconciliation for either case, so each node also
runs its own periodic check, independent of the event-driven path and
on its own schedule per resource kind:

- a resource a node still claims is running, but the node's own
  runtime no longer confirms, is corrected back into the normal
  reconciliation path;
- a resource the node's runtime reports that was never recorded at
  all is torn down directly, network included, with its underlying
  disk image left alone, since that's shared and not owned by any one
  resource.

## Scheduling

Placing a new resource is a two-step filter-then-score: nodes missing
a hard requirement (an explicit label match) are dropped entirely;
every remaining node is then scored by how many soft preferences it
also matches, plus whether it already has the resource's boot image
cached locally, so placement favors a node that won't need to fetch it
first. Ties are broken at random rather than always favoring the same
node.

## Ownership and concurrency

Once a resource is assigned to a node, only that node acts on it —
every other node sees the assignment and does nothing. Every write
carries the version it expects to still be current; a write based on
an outdated version is rejected rather than silently applied, so two
conflicting writes can't both believe they won.
