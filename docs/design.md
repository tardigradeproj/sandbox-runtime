# Fleet — Distributed Orchestration for SRI — Design

"Fleet" is the working name for the layer described here (not
settled -- rename freely). It is the thing that runs *above*
backbone across many nodes: it decides which node runs which
sandbox, tracks node capacity, and reconciles desired state against
what's actually running. Backbone itself stays exactly what it is
today -- a per-node daemon with no idea any other node exists.

## Goals

- No node ever talks to another node directly. The only shared
  state is Postgres; the only way to cause something to happen on a
  node is to enqueue a command that node's own agent will later
  claim and execute.
- Every node runs the same binary. There is no dedicated scheduler
  process, no dedicated API process, no leader that must stay up for
  the fleet to make progress. Which Postgres rows and queues a given
  process happens to touch is the only thing that differs between
  "the node that answered this API call" and "the node that's about
  to run this sandbox."
- Declarative, JSON-defined resources with a spec/status split:
  callers submit desired state, the fleet continuously reconciles
  observed state toward it, the same way Kubernetes separates
  `spec` from `status`.
- Extensible without migrations: adding a new kind of orchestrated
  object (a volume, a network attachment, whatever comes later)
  should not require a new table, just a new `kind` string, a JSON
  schema, and a Go worker.
- Builds on [River](https://riverqueue.com) (Postgres-backed job
  queue) for all of this -- claiming, retrying, leader election for
  the few things that need a single owner.

## Non-goals

- Replacing backbone's own per-node API. `RuntimeService`/
  `RootFSService`/`NetworkService` are unchanged; Fleet is a client
  of them, exactly one layer up.
- Exec/PTY/file passthrough into a guest. That boundary already
  exists and holds here too,  Fleet orchestrates sandbox
  *lifecycle*, never reaches into a running guest. That stays
  sandboxd's job, reached directly over the network by whatever
  client needs it (the console's `ExecService` today).
- Cross-node sandbox networking, multi-tenancy/realms, or anything
  else already out of scope for `NetworkService` -- see
  `network-design.md`. Fleet schedules *onto* a node; what that node
  does for networking is still entirely its own concern.
- Hard real-time placement guarantees or optimal bin-packing. The
  scheduling section below is a reasonable heuristic, not a solver.
- Full Byzantine/power-fencing guarantees against a partitioned node
  that's still alive. See **Fencing & failure handling** for exactly
  where this design's guarantees end and why closing that gap fully
  needs an out-of-band mechanism this doc doesn't attempt to build.

## Core principle: everything is a queued command

Nothing calls backbone's gRPC API directly except a node agent
executing a command it claimed from its *own* queue. Nothing writes
to `nodes` or `resources` except from inside a command handler,
transactionally, in the same commit that marks the command done.
Concretely:

```
insert command -> claim command -> re-check fencing -> execute -> write result + mark done
```

This holds for everything -- a client asking for a new sandbox, a
node reporting its own heartbeat, a scheduler deciding placement, an
operator draining a node. There's exactly one path into the system,
which makes the whole thing auditable from the `resource_events`
table (the ledger, below) and keeps nodes from ever needing to know
about each other.

## Concepts

| Term        | Meaning |
|-------------|---------|
| Fleet       | The whole set of nodes and the Postgres database coordinating them. |
| Node        | A machine running backbone + the Fleet agent. Tracked by capacity, heartbeat, and status. |
| Resource    | Anything orchestrated: a Sandbox, eventually volumes/network attachments. Generic, extensible, keyed by `kind`. |
| Spec        | The caller-authored desired state of a resource. Opaque JSON, validated per-`kind`. |
| Status      | The system-written observed state of a resource, last reported by whichever node owns it. |
| Generation  | Monotonic counter on a resource, bumped on every spec change or reschedule. Commands carry the generation they were issued for; stale generations are discarded, not executed. |
| Command     | A River job. The only unit of causation in the system -- see the catalog below. |
| Reconciler  | The logic (scheduler worker, node agent) that compares spec vs. status and enqueues the commands needed to close the gap. |
| Ledger      | `resource_events`, an append-only audit trail of what happened to a resource and when. |

## Architecture

```mermaid
flowchart LR
    client[Client] -->|CreateResource JSON| anyNode[Any node's Fleet agent]
    anyNode -->|insert resource + enqueue ScheduleResource| pg[(Postgres\n+ River)]
    pg -->|fleet queue| scheduler[Scheduler worker\non some idle node]
    scheduler -->|filter+score+bind, bump generation| pg
    pg -->|node.&lt;id&gt; queue| agent[Node agent\non the chosen node]
    agent -->|CreateSandbox / StartSandbox / ...| backbone[backbone grpc daemon\nsame node]
    agent -->|write status, append event| pg
```

Every box on the right (scheduler worker, node agent, backbone) runs
on every node. A node's Fleet agent is a River client configured
with exactly two queues:

```go
river.Config{
    Queues: map[string]river.QueueConfig{
        "fleet":          {MaxWorkers: N},   // cluster-wide work, any node may claim it
        "node." + selfID: {MaxWorkers: M},   // only this node will ever claim these
    },
}
```

That configuration *is* the enforcement of "nodes never talk to
each other directly" -- a node's River client is physically never
subscribed to another node's queue, so it cannot claim its jobs even
if it wanted to. There's no separate access-control layer to get
right.

## Data model

Three tables beyond River's own (`river_job`, `river_leader`, etc.):

```sql
create table nodes (
    id                  text primary key,
    labels              jsonb not null default '{}',
    total_cpu           double precision not null,
    total_memory_bytes  bigint not null,
    total_storage_bytes bigint not null,
    status              text not null default 'pending', -- pending|ready|not_ready|draining|dead
    last_heartbeat_at   timestamptz,
    joined_at           timestamptz not null default now()
);

create table resources (
    id            uuid primary key default gen_random_uuid(),
    kind          text not null,           -- "Sandbox", "RootFSPull", ...
    name          text,
    spec          jsonb not null,          -- caller-authored, opaque per kind
    status        jsonb not null default '{}', -- system-written, opaque per kind
    phase         text not null default 'pending', -- coarse: pending|scheduled|running|stopping|stopped|removing|removed|failed
    generation    bigint not null default 1,
    node_id       text references nodes(id),
    deleted_at    timestamptz,             -- set on delete request; row removed once teardown confirms
    created_at    timestamptz not null default now(),
    updated_at    timestamptz not null default now()
);

create table resource_events (
    id          bigserial primary key,
    resource_id uuid not null references resources(id),
    node_id     text references nodes(id),
    type        text not null,             -- "Scheduled", "CommandFailed", "HeartbeatMissed", ...
    message     text not null default '',
    created_at  timestamptz not null default now()
);
```

`spec`/`status` being `jsonb` rather than per-kind columns is the
extensibility mechanism (see below) -- it costs some DB-level type
safety, which is recovered by validating each `kind`'s spec against
a JSON Schema at the API boundary before the row is ever written,
not by the column type.

Deletion goes through `deleted_at`, not a bare `DELETE` -- the same
reason Kubernetes has `deletionTimestamp`/finalizers: a resource
backed by a live microVM needs a teardown command to actually run
and succeed before the row disappears, otherwise a crash between
"delete requested" and "VM actually stopped" leaks the VM with
nothing left pointing at it.

## Command catalog

Each row is a River job kind. "Queue" says who's allowed to claim
it; "backbone call" is what the node agent actually does once it has.

| Command            | Queue           | Backbone call(s) |
|---------------------|-----------------|-------------------|
| `Heartbeat`         | `fleet`         | none -- upserts the reporting node's row in `nodes` |
| `ScheduleResource`  | `fleet`         | none -- filter+score+bind, sets `resources.node_id`, bumps generation, enqueues the next command onto `node.<chosen>` |
| `ProvisionSandbox`  | `node.<id>`     | `CreateSandbox`, `StartSandbox` |
| `StopSandbox`       | `node.<id>`     | `StopSandbox` |
| `RemoveSandbox`     | `node.<id>`     | `RemoveSandbox` |
| `CheckpointSandbox` | `node.<id>`     | `CheckpointSandbox` |
| `UpdateUserData`    | `node.<id>`     | `UpdateSandboxUserData` |
| `PullImage`         | `fleet`         | `PullRootFS` (any idle node pulls/caches; not node-pinned unless the image is meant to live only on one node) |
| `DrainNode`         | `node.<id>`     | none directly -- flips `nodes.status` to `draining`, re-enqueues `ScheduleResource` for everything currently on that node |

`AttachNetwork`/`DetachNetwork` deliberately aren't top-level
commands: they're steps the node agent performs itself while
handling `ProvisionSandbox`/`RemoveSandbox`, the same way backbone's
own `CreateSandbox` already calls into `NetworkService` internally.
Promote them to their own `kind` later if network attachments ever
need to be managed independently of a sandbox's lifecycle (e.g.
pre-warming an IP before scheduling) -- the catalog is additive, not
closed.

## Lifecycle walkthrough

Creating a sandbox, end to end:

1. Client calls `CreateResource(kind: "Sandbox", spec: {...})` against
   whichever node's Fleet agent it happens to reach. That agent
   validates `spec` against the `Sandbox` kind's JSON Schema, inserts
   the `resources` row (`phase: pending`), and inserts a
   `ScheduleResource` job on the `fleet` queue -- all in one Postgres
   transaction, so a crash right after can never leave a resource
   with no corresponding scheduling job.
2. Some idle node's scheduler worker claims the `ScheduleResource`
   job (River's `SKIP LOCKED` guarantees exactly one does). It runs
   the filter+score+bind query against `nodes`, writes the winning
   `node_id` and bumps `generation` on the resource, appends a
   `Scheduled` event, and enqueues `ProvisionSandbox` onto
   `node.<winner>` -- still one transaction.
3. The winning node's agent, and only that node's agent, ever sees
   this job, because it's the only process subscribed to
   `node.<winner>`. Before executing, it re-reads the resource row
   and checks its claimed job's generation still matches -- see
   fencing below.
4. It calls backbone's `CreateSandbox` then `StartSandbox`, writes
   the resulting status (or failure) back to `resources.status`,
   sets `phase: running`, and appends an event.
5. The node's periodic `Heartbeat` command keeps `nodes` current;
   anyone computing available capacity for future scheduling joins
   `resources` against `nodes` rather than trusting a stored counter
   (see below).

Deletion is the same shape in reverse: set `deleted_at`, enqueue
`RemoveSandbox` onto the owning node, and only null out `node_id`/
actually delete the row once that command reports success.

## Scheduling

`available = total − sum(spec.resources of every resource currently
on that node)`, computed as a join, not a stored counter -- it can't
drift because it's always derived from the same rows that are the
source of truth. Placement is a plain filter + score + bind,
borrowed directly from kube-scheduler's own built-in scoring
(`NodeResourcesFit`, `MostAllocated`/`LeastAllocated`):

```sql
select id from nodes
where status = 'ready'
  and total_cpu - coalesce(reserved_cpu, 0)    >= :requested_cpu
  and total_memory_bytes - coalesce(reserved_mem, 0) >= :requested_memory
order by (reserved_cpu + reserved_mem_ratio) desc -- MostAllocated; swap asc for LeastAllocated
limit 1
for update skip locked;
```

No dedicated scheduler process runs this -- any node's `fleet`-queue
worker that happens to claim a `ScheduleResource` job runs it
inline. `FOR UPDATE SKIP LOCKED` on the chosen node's row prevents
two concurrent placement decisions from double-booking the same
capacity before either commits.

## Fencing & failure handling

The dangerous window: a node's agent claims `ProvisionSandbox`,
calls backbone's `CreateSandbox`, and is partitioned from Postgres
before it can write the result back. The rest of the fleet sees
missed heartbeats, marks the node `dead`, and reschedules the same
resource elsewhere -- which can now run `CreateSandbox` a second
time for what the first node still believes is its own sandbox.

Mitigations this design uses:

- **Generation checks.** Every node-scoped command carries the
  generation it was issued for. Before acting, the agent re-reads
  the resource row in the same transaction it uses to mark the job
  `running` and aborts (no-op, mark done) if the generation or
  `node_id` has since moved on. This closes the window *after* a
  node reconnects, not during the partition itself.
- **Idempotent backbone calls.** Deterministic sandbox IDs (derived
  from the resource ID, not generated fresh per attempt) mean a
  duplicate `CreateSandbox` from a zombie node is a conflict/no-op
  rather than a second live VM, *if* backbone's own idempotency is
  extended to cover it -- today `CreateSandbox` doesn't dedupe by ID
  the way `AttachNetwork`/`PullRootFS` already do, so this needs a
  small backbone-side change to actually hold.
- **What's explicitly not solved here:** a node that's alive but
  purely partitioned from Postgres (not crashed, not partitioned
  from the network it needs to keep its VM running) cannot be
  stopped by anything in this design while the partition lasts --
  software-only fencing can shrink the risk window but can't close
  it to zero. Actually closing it needs an out-of-band mechanism
  (e.g. power-fencing the node via its cloud provider's API once
  declared dead, STONITH-style) that is a deliberate non-goal here.
  Decide whether that's worth building before relying on this for
  anything where a brief double-execution is unacceptable.

## Extensibility

A new `kind` needs exactly three things, no migration:

1. A JSON Schema (validated at the API boundary before a `resources`
   row with that `kind` is ever written).
2. One or more Command kinds and their River workers.
3. A scheduler rule, if it needs placement at all -- not every kind
   will (a `RootFSPull` might just run on whichever node claims it,
   no capacity check needed).

This is deliberately the same shape Kubernetes gets from CRDs, at a
fraction of the machinery, because there's no separate API surface
per kind to generate -- the external API (below) is already generic
across kinds.

## External API

Generic verbs over typed kinds, not a bespoke RPC per resource type
-- unlike backbone's own API, which is a fixed, concrete set of VM
operations because it only ever deals in one kind of thing. Fleet's
job is managing arbitrary, extensible kinds uniformly:

```
CreateResource(kind, name, spec json)   returns (id, generation)
GetResource(id)                         returns (resource)
ListResources(kind?, label_selector?)   returns (resources[])
UpdateResource(id, spec json)           returns (generation)   // bumps generation, re-reconciles
DeleteResource(id)                      returns ()             // sets deleted_at
GetEvents(resource_id)                  returns (events[])     // the ledger

ListNodes(label_selector?)              returns (nodes[])
GetNode(id)                             returns (node)
DrainNode(id)                           returns ()             // cordon + reschedule everything on it
```

Suggest keeping this on the same stack as everything else in this
repo -- Connect, protobuf-described but JSON-codec-friendly on the
wire -- rather than introducing a second framework. `spec`/`status`
stay `google.protobuf.Struct` (or passed through as raw JSON) at the
proto layer precisely so new kinds never need a proto change, which
is the whole point of making this extensible.

No exec/file/PTY verbs here, on purpose -- see Non-goals.

## Node lifecycle

`pending` (joined, not yet heartbeated) → `ready` (heartbeating,
eligible for scheduling) → `not_ready` (heartbeat missed, not yet
declared dead, not eligible for *new* scheduling but not evicted
either) → `dead` (missed long enough that everything on it gets
rescheduled) or `draining` (operator-requested, same eviction
behavior as `dead` but intentional, e.g. for maintenance) → removed.

## Prior art

- **River** -- the claiming/retry/leader-election substrate this
  whole design sits on.
- **Kubernetes** -- spec/status split, generations, deletion via a
  timestamp + finalizer instead of a bare delete, CRD-style
  extensibility, `NodeResourcesFit` scoring, cordon/drain.
- **Nomad/Consul (E2B's stack)** and **NATS JetStream + custom
  runners (Daytona's stack)** -- both rejected a Kubernetes-shaped
  control plane but still ended up with *something* centrally
  deciding placement (Nomad; a Sandbox Manager API). Worth
  remembering if the all-Postgres, no-dedicated-process model here
  turns out to need a dedicated decision-maker once real bin-packing
  or geo-routing pressure shows up -- neither of the two real systems
  closest to this one avoided that.
- **CRI** -- `api.proto`'s own `RuntimeService`/`RootFSService` are
  already modeled on it; the command catalog above continues that by
  mapping close to 1:1 onto backbone's existing RPCs rather than
  inventing new verbs.

## Open questions

- Does `PullImage` need to be node-pinned (cache locally, reuse)
  rather than any node grabbing it fresh each time? Depends on
  whether image pulls are expensive enough to want placement-aware
  caching.
- Should `DrainNode` wait for in-flight commands on that node to
  finish, or reschedule immediately and let the stale generation
  checks on the draining node discard them when it catches up?
- Worth promoting `AttachNetwork`/`DetachNetwork` to first-class
  resources before the first real use case needs it, or wait?
- The backbone-side idempotency gap flagged under fencing
  (`CreateSandbox` doesn't dedupe by caller-supplied ID today) --
  worth its own issue regardless of when Fleet actually gets built.
