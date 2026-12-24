# ADR 0032: a coding workspace that an agent reuses across turns

Status: Accepted as a design. Owner decision, 2026-12-10. Not scheduled and not on the roadmap. Amendment 1 (2026-12-19) at the end: the runtime's own coding-agent harness is the proposed default engine, to be confirmed by a spike. The owner asked for the design now; the build comes later, and only after an owner decision. Nothing here is built.
Note, 2026-12-10: written on 2026-12-09; the following has changed since: ADR 0020 (egress proxy) is accepted and its pull request #135 is merged, so the sentence below that calls it proposed and not merged is out of date (the proxy itself is still not built). Every behaviour below is *unverified* until a slice proves it on a cluster.
Date: 2026-12-09
Issue: none yet (a `kind/design` issue is opened when the owner decides to go on)
Replaces: none

A user can run a coding agent (Claude Code or a similar command line agent) on OpenAgentix with a workspace (a checked-out repository, files, tools) that is made from a declared template and kept for one conversation. Each turn of that conversation finds the files the last turn left. The proposal is a new kind `WorkspaceTemplate`, one optional field on `AgentDefinition` that names it, and one platform-written kind `Workspace` per conversation. The default engine is plain Kubernetes (a pod and a PersistentVolumeClaim per workspace, scaled to zero when idle) behind a new workspace adapter. Google AX and Agent Substrate stay candidates behind the same adapter after a time-boxed spike.

## Context

### What exists

- An agent today is either a kagent agent or a user's own A2A container ([ADR 0015](0015-bring-your-own-agent.md)). A container agent has no persistent files: `/tmp` is an `emptyDir` and is lost on restart. Its status says `workspace persistence: none`. It is one long-lived process for all conversations.
- Every turn enters through the A2A gate: caller rules, header stripping, audit lines without message text ([ADR 0006](0006-governance.md), [ADR 0027](0027-event-triggers-through-the-gate.md)). The gate runs two replicas by default ([ADR 0024](0024-availability-defaults.md)).
- Model calls go through the one model gateway with a per-agent key and a per-agent budget ([ADR 0029](0029-per-agent-token-budgets.md)). The controller creates the key Secret and never reads it.
- Live progress of a turn reaches the console as a small closed event set (`started`, `model`, `tool`, `text`, `final`, `error`) with no upstream words ([ADR 0007](0007-control-plane-and-agent-builder.md) Amendment 3).
- Outbound access for container agents through an egress proxy is proposed in [ADR 0020 (open pull request #135, issue #105)](https://github.com/openagentix/openagentix/pull/135). It is not merged.
- Our runtime, kagent 1.0.1, installs Agent Substrate (`components/runtime/substrate-helm.sh`, `components/runtime/values/substrate.yaml`). kagent runs each session in a gVisor sandbox (ADR 0015, "Isolation"). Whether Substrate's snapshot and suspend API can be used directly from our own layer, beside kagent, is *not verified*.

### Why a workspace is a new thing

A coding agent works on files. It clones a repository, edits, runs tests, and is asked for the next change in the next turn. Three things are missing today: files that survive between turns, a setup step that runs once (clone, install, copy skills), and a safe place to run code the model wrote. Running such an agent as an ADR 0015 container agent would share one file system between every conversation and lose it on restart.

### What prompted this record: Google AX

Read in the AX source at v0.4.0 (github.com/google/ax, tag v0.4.0, read 2026-12-07), not run:

- An AX Workspace is an immutable template. Its setup (git clone, files, skills, commands) runs once in a temporary sandbox and is snapshotted. Each Task starts from its own copy of the snapshot. Its `/workspace` and its process state survive suspend and resume (a checkpoint by Agent Substrate, in a gVisor sandbox). Sharing one live workspace between tasks, and forking, are roadmap items only.
- The model key never enters the sandbox. An AX Gateway injects the credential header. Egress is deny by default per task; the rules are copied at task creation.
- The API is `v1alpha1`, "developer preview, no SLA". The ax-server API has no authentication or authorization, and its namespaces are not a tenant boundary (its `SECURITY.md`).
- It ships one server replica and one PostgreSQL. High availability is not tested. There is no queue: a resume with no free worker fails with `ResourceExhausted` (seen in `internal/substrate/client_test.go` and `cmd/ax/promote_test.go`: the error is not retried). There is no scale test in the repository.
- It needs Kubernetes 1.36 or newer with `ClusterTrustBundle` and `PodCertificateRequest`.
- It has no A2A. The task result and the completed and failed states were removed from the API between 2026-11-21 and v0.4.0, so there is no output contract. There is no token usage report and no audit hook.
- It pins Substrate v1.0.0. kagent 1.0.1 installs Substrate 1.0.1. Whether the two can run in one cluster is *not verified*.

The AX shape (template, a copy per task, key outside the sandbox, egress copied at creation) is a good shape. The AX engine does not meet the rule below today. [ADR 0001](0001-agent-runtime-kagent-vs-ax.md) and [ADR 0005](0005-runtime-speed-kagent-vs-ax.md) already chose kagent over AX as the runtime; this record does not reopen that choice.

### The owner's rule (binding)

Only build what works at enterprise scale: thousands of agents, several replicas of every platform service, more than one cluster. No state held in one process. No per-agent polling from one central place. Bounded memory. Backpressure. Works behind load balancers. "How the design meets the rule" below answers each part.

## Options

### Where the user declares it

| Option | What it gives | What it costs |
|---|---|---|
| A. Fields on `AgentDefinition` (`spec.workspace.setup`, `repos`, `files`, ...) | One object to write | A template is shared by many agents and changes on its own schedule. Inside each definition it is copied N times, and a change to the setup rolls every agent. The definition's guard allowlist grows by a whole tree |
| B. A new kind `WorkspaceTemplate`, and `AgentDefinition.spec.workspace.templateRef` | One template, many agents. Its own version, status (`Ready` when the base snapshot exists), Roles and guard. A platform team can own templates and let teams only reference them | One more kind, one more ADR-level contract |

**Chosen: B.** A new kind needs an ADR, which is this record. The definition gains one optional object, so existing definitions are unchanged.

### The per-conversation instance

| Option | What it gives | What it costs |
|---|---|---|
| Hidden state in the engine only | Nothing new in the API | Nobody can list, quota, delete or audit workspaces through Kubernetes. Lifecycle lives in one engine |
| A platform-written kind `Workspace`, one per conversation | Visible, quota-able, deletable with `kubectl`; level-triggered reconcile by any controller replica; status follows the conventions | One object per conversation in etcd. Thousands are fine for etcd in general; the tested number is *unverified* and must be measured (spike S5) |

**Chosen: a platform-written `Workspace`.** Users do not create it. Users with the viewer Role may read and delete their namespace's workspaces.

### The engine

| Engine | Isolation | Files kept | Process state kept | High availability and scale | Queue or backpressure | Contract gaps | Proven today |
|---|---|---|---|---|---|---|---|
| (a) Google AX v0.4.0 | gVisor through Substrate | yes | yes (checkpoint) | one server, one PostgreSQL, no HA test, no scale test | none: `ResourceExhausted` | no auth on its API, no tenant boundary, no A2A, no output contract, no usage, needs Kubernetes 1.36+, Substrate version clash | read only, not run |
| (b) Agent Substrate directly | gVisor | yes (as AX uses it) | yes | Substrate runs under kagent in our installs; its HA and scale beyond that are *not verified* | *not verified* | Its API is consumed by kagent today; use from our layer, its auth model for a second client, and its stability are *not verified* | installed by us; the snapshot API is not used by us |
| (c) Plain Kubernetes: a pod per workspace with a PVC, `VolumeSnapshot` for the template, scale to zero when idle, optional RuntimeClass (gVisor or Kata) | container by default; a sandbox when the operator sets a RuntimeClass | yes (the PVC) | **no**: a resumed workspace restarts its processes; files survive | all parts are standard and run with many replicas; the scheduler, the CSI driver and etcd do the work | the controller refuses or waits with a clear status, see "Scale" | `VolumeSnapshot` needs a CSI driver that supports it; not all do | each part is standard Kubernetes; the whole is *not built* |
| (d) kubernetes-sigs agent-sandbox | a `Sandbox` kind for one stateful pod with a stable name and storage, with a warm pool (as far as known) | as described upstream | *not verified* | *not verified* | *not verified* | young project; API and maturity *not verified*. Not read for this record | no |
| (e) The runtime's own coding harness (kagent `Harness` kinds `claude` and `codex`, on Agent Substrate; see Amendment 1) | gVisor or a microVM through the Substrate worker pool | yes, under `/data/workspace` (volume snapshots) | **no** (volume snapshots only; a dev server or build is gone after a suspend) | kagent and Substrate scale as the runtime already does; Sessions and Sandboxes at scale *not verified* | no queue found; behaviour with no free worker *not verified* | no usage report from these harnesses; the idle expiry is one cluster-wide value; the Claude harness cannot select single tools of an MCP server | claude: run with a synthetic model server only (by a course author, not by us); codex: documented only; not run by us |

Facts in row (d) come from general knowledge of the project, not from reading its source for this record. They must be read again before they are quoted.

**Chosen default: (c).** It is the only engine whose parts are proven today at large scale, which run with several replicas, which hold no state in one process, and which need nothing past a CSI driver with snapshots. What it loses is process state across a suspend: a long-running build or a dev server is gone after a resume, and only the files are kept. For a coding agent that runs turn by turn, files are what matters (the agent's own session files live on the volume, see below). (a), (b) and (d) sit behind the same adapter. Each may replace (c) as default only after its spike passes. The prior "only (c) meets the rule with parts proven today" holds on the evidence read: (a) fails on HA, auth, tenancy and the output contract, which are design gaps and not bugs; (b) and (d) are unknown, not failing.

## Decision

### 1. What a user declares

```yaml
apiVersion: openagentix.io/v1alpha1
kind: WorkspaceTemplate
metadata: {name: payments-repo, namespace: team-a}
spec:
  description: Payments service, main branch, with test tools
  image: registry.example.com/coding-base@sha256:<64 hex>   # digest, matched against the operator allowlist, as in ADR 0015
  sources:
    - git: {url: https://git.example.com/org/payments.git, ref: main, path: repo}
      credential: {name: payments-read}                      # a platform credential grant by name; see "Git"
  files:
    - {path: .agent/instructions.md, configMapRef: {name: payments-agent-notes, key: instructions.md}}
  setup:
    - {name: deps, run: "make deps"}                         # runs once, at template build, never per conversation
  storage: {size: 10Gi}                                      # at most the policy ceiling
  egress: {allow: [{host: proxy.golang.org}]}                # same shape as AgentDefinition egress; empty means none
```

```yaml
kind: AgentDefinition
spec:
  model: ...
  runtime: {type: container, container: {image: ...}}       # the coding agent image (ADR 0015)
  workspace:
    templateRef: {name: payments-repo}                       # same namespace only
    idleAfter: 30m                                           # default and ceiling from policy
    expireAfter: 72h                                         # from the last turn; default and ceiling from policy
```

- `spec.workspace` is accepted only with `runtime.type: container` in the first slices. The kagent adapter has its own per-session sandbox; joining it is a later question.
- `setup.run` is a command string inside the sandbox at template build, never on the controller. It passes the same secret scan as `env` values. No secret goes in it.
- Field names above are a proposal. They become a contract only when the first slice ships, following [the API conventions](https://github.com/openagentix/openagentix/blob/main/docs/api-conventions.md): fields not built are **reserved** and refused with "not available yet".

### 2. Lifecycle of a `Workspace`

One `Workspace` per (agent, conversation). Its name is a hash of the agent's namespace and name and the A2A `contextId`, so every gate replica computes the same name without shared state.

| Phase | What happens |
|---|---|
| `Building` (template) | The adapter runs `sources`, `files` and `setup` in a sandbox pod once, then takes a `VolumeSnapshot`. Template `Ready=True` when the snapshot is ready |
| `Pending` | The first turn of a conversation has asked for a workspace. The controller creates a PVC from the template snapshot, then the pod |
| `Running` | The pod is Ready; turns are served |
| `Idle` | No turn for `idleAfter`. The pod is deleted; the PVC stays. Cost is storage only |
| `Resuming` | A turn arrives for an idle workspace. The pod is created again on the same PVC. Processes start fresh |
| `Expired` | No turn for `expireAfter`, or the template or the agent was deleted. The pod and the PVC are deleted. The object goes away after a short grace |
| `Failed` | Build or start failed; reason in the condition. A new turn for this conversation is refused with that reason |

A template change does not touch running workspaces. They keep the snapshot they were made from (`status.templateRevision`). New conversations get the new snapshot. This is the AX rule (copy at creation) and it keeps a conversation stable.

### 3. Status

Following [the API conventions](https://github.com/openagentix/openagentix/blob/main/docs/api-conventions.md):

- `WorkspaceTemplate.status`: `conditions` (`Ready`; reasons `Building`, `SourceFailed`, `SetupFailed`, `SnapshotFailed`, `SnapshotUnsupported`, `ImageNotAllowed`, `Built`), `observedGeneration`, `revision` (hash of the spec that was built), `size` (bytes of the snapshot, or `unknown`).
- `Workspace.status`: `conditions` (`Ready` means a turn can be served now; reasons `Pending`, `Running`, `Idle`, `Resuming`, `Expired`, `Failed`, `QuotaExceeded`, `NoCapacity`), `phase`, `agentRef`, `templateRevision`, `lastTurnAt`, `expiresAt`, `isolation` (`container` or `sandboxed-pod`, as in ADR 0015), `processState` (`kept` or `not-kept`; `not-kept` for engine (c)).
- Everything else (PVC name, snapshot name, pod name, engine handles) is under `status.controller`.
- `AgentDefinition.status.capabilities` gains `workspacePersistence: per-conversation` when the field is set and the template is Ready. Today it is `none` for container agents.

### 4. Security model

- **Sandbox.** The workspace runs code the model wrote. A policy key `workspaces.requireIsolation` (default true) refuses a template unless the operator has named a sandbox RuntimeClass (gVisor or Kata). An operator may set it to false, and status then says `isolation: container`. All ADR 0015 pod rules apply (non-root, no service account token, read-only root file system with the PVC and `/tmp` writable, all capabilities dropped, limits always set).
- **The model key never enters the workspace.** The workspace pod talks to a per-namespace egress proxy (ADR 0020 shape). The proxy adds the agent's gateway key on requests to the model gateway. The key Secret is mounted into the proxy by the kubelet, not into the workspace. The controller still never reads it. Budgets stay per agent at the gateway. Until ADR 0020 is accepted this point is a dependency, and slice 1 must not ship with the key in the workspace. *Not verified*: that the coding agent CLIs accept a base URL with no key or a dummy key; spike S4.
- **Git.** No long-lived token in the workspace or in the snapshot. The template names a credential by grant (the planned credential grant of ADR 0015, "A secret belongs in a credential grant (0.4)"). The egress proxy adds a short-lived token for the named git host on the way out, minted by a broker that holds the long-lived secret (for example a GitHub App key). Push is a separate, later grant, refused in the first slices. The `.git/config` in the snapshot holds the URL only. *Not verified* for every git host; spike S4.
- **Egress.** Deny by default. The workspace may reach only the proxy and DNS. The template's `egress.allow` and the agent's `egress.allow` are intersected with the policy, and the result is copied into the workspace at creation (as AX does), so a later loosening needs a new conversation. Depends on ADR 0020 and on a network plugin that enforces egress (kindnet does not).
- **Data at rest.** A snapshot and a PVC may contain source code, build output, anything the agent wrote, and the agent's own session files (which hold message text). They are tenant data. Rules: one PVC per workspace, never shared; the PVC and its pod live in the agent's own namespace; deletion at `expireAfter` and at agent deletion (finalizer); a template snapshot is deleted when the template is deleted or replaced and no workspace still uses it. Encryption at rest is the storage class's job; the platform reports `unknown` because it cannot check it. Audit lines never hold file contents or message text.
- **Tenant isolation.** A workspace is in one namespace, mounted by one pod, reached only through the gate route of its own agent and conversation. The NetworkPolicy admits ingress only from the gate pods. One conversation cannot name another's workspace: the name is derived by the gate from the authenticated caller's route and the `contextId`, and the `contextId` alone never selects a workspace in another agent.
- **Controller and Secrets.** The controller creates PVCs, snapshots, pods, Services and NetworkPolicies in agent namespaces. It never gets, lists or watches Secrets. It gets no `pods/exec` and no `pods/log`.
- **Admission guard.** Key allowlists at every level for `WorkspaceTemplate`, the new `spec.workspace` object, `Workspace` (only the controller's identity may write it), and the objects the adapter writes (PVC: one storage class from policy, size within ceiling, `dataSource` only a snapshot of the same namespace's template; pod: the ADR 0015 rules plus the one PVC mount). Executed in tests with the Kubernetes CEL code, as every guard is.
- **Independent review.** This is security-relevant. Each slice gets a review by a person or a separate agent before merge.

### 5. How turns reach it

- **In.** Through the A2A gate, like every agent. Caller rules, header stripping, body limits and audit without message text are unchanged. For an agent with `spec.workspace`, the gate computes the workspace name from (agent, `contextId`). A first message with no `contextId` gets a new one from the gate.
- **Waking.** The gate does not create objects. A small stateless **workspace router** (its own Deployment, two replicas, behind a Service) receives the turn from the gate, creates or patches the `Workspace` to ask for `Running`, waits a bounded time (default 60 s) for `Ready`, then forwards. If it is not Ready in time, or quota or capacity refuse it, the router answers a JSON-RPC error with a stable code and a reason (`QuotaExceeded`, `NoCapacity`, `Starting`), and the HTTP response carries `Retry-After`. Never a silent wait, never an unbounded one.
- **Out: an explicit output contract.** A turn ends in an A2A task in a terminal state (`completed`, `failed`, `canceled`) or `input-required`, with one text artifact. The task metadata carries `openagentix.io/workspace` (name, `templateRevision`) and `openagentix.io/changes` (files changed count, and a commit id when the agent committed locally). Token usage is **not** trusted from the agent: the gateway records it per key, and the console and cost reports read it there by trace id ([ADR 0009](0009-finops-and-agent-tracing.md)). A container agent may add its own usage figures, marked as reported by the agent.
- **Live progress.** The workspace's agent streams A2A events. The console maps them to the existing closed event set (`model`, `tool`, `text`, ...). No new event type. Shell commands the agent runs appear as `tool` events with the tool name only, never the command text.
- **The conformance contract** of ADR 0015 applies, plus: the agent must keep its own conversation state under the workspace volume (so a resumed pod continues), and must not need its process to survive between turns.

### 6. Scale

- **How many.** A workspace costs a PVC always, and a pod only while `Running`. With `idleAfter: 30m` the number of pods is the number of conversations active in the last half hour, not the number of agents. Thousands of agents with few active conversations cost storage, not CPU.
- **Storage cost.** Template size plus what each conversation writes. The CSI driver decides whether a PVC from a snapshot is a copy or copy-on-write; that is *not verified* per driver and is spike S2. The policy sets `workspaces.maxStoragePerWorkspace` and the template's `storage.size` is checked against it.
- **Quotas.** Per namespace through the policy: `workspaces.maxWorkspaces` (all phases) and `workspaces.maxRunning`. Kubernetes `ResourceQuota` on PVC count and requested storage is a second, independent layer. Over quota, a new conversation is refused with `QuotaExceeded`; existing ones continue.
- **Warm capacity and backpressure.** No pre-started pods in the first slices: start time is measured first (spike S2). If it is too slow, a small warm pool per template is a later slice with a hard cap. When the cluster has no room (a pod stays unschedulable past the bound), the router answers `NoCapacity` with `Retry-After`. There is no queue in the platform. The caller retries. This is the honest choice: a queue in the router would be state in one process. A durable queue would need its own ADR.
- **Node loss.** The pod is recreated on another node if the storage allows it. A zonal volume cannot leave its zone, so a lost zone means the workspace is unavailable until it returns, and status says so. A turn running at the moment of loss is lost; the conversation continues from the last written files. A retried `SendMessage` runs the turn again, as today (ADR 0024).
- **Several controller replicas.** Reconcile is level-triggered from watches. Idle and expiry use per-object delayed requeue (`requeueAfter` to `lastTurnAt + idleAfter`), not a scan. Leader election as today; sharding by namespace hash is a later step if one leader cannot keep up (spike S5 measures it). The router is stateless and any replica serves any turn; it holds at most a bounded number of waiting turns (`maxWaiting`, default 64 per replica) and refuses past that with `NoCapacity`.
- **`lastTurnAt` without polling.** The router updates `Workspace.status.lastTurnAt` at most once a minute per workspace on the turn's path. No component polls workspaces.
- **Bounded memory.** Router: per waiting turn one request and one watch handle; capped by `maxWaiting`. Controller: informers on `Workspace`, PVCs and pods filtered by a label, so memory grows with workspaces, which quota bounds.
- **Load balancers.** The router and the gate are plain HTTP behind Services; no sticky sessions; any replica serves any turn because the workspace name is computed from the request.
- **Many clusters.** A workspace lives in one cluster. Nothing is shared across clusters. A conversation is pinned to the cluster that holds its workspace; a fleet router that sends a conversation to its cluster is out of scope here and must not hold state centrally if built.

### 7. How the design meets the owner's rule

| Rule | How |
|---|---|
| Thousands of agents | Cost grows with active conversations; idle workspaces are a PVC only; quotas bound each namespace |
| Several replicas of every service | Controller (leader election), router (stateless, 2+), gate (2+). No in-process state needed for correctness |
| More than one cluster | Each cluster is independent; no cross-cluster state |
| No state in one process | Workspace state is in the `Workspace` object and its PVC. The workspace name is derived, not stored |
| No per-agent polling | Watches and per-object delayed requeue only |
| Bounded memory | `maxWaiting` in the router, quota on workspaces, informers filtered by label |
| Backpressure | `QuotaExceeded` and `NoCapacity` with `Retry-After`; never a silent wait |
| Behind load balancers | Plain HTTP, no stickiness |

### 8. Out of scope

- One live workspace shared by several conversations.
- Forking a workspace from another conversation's state.
- IDE integration (a person attaching an editor or a terminal to a workspace).
- Process state across a suspend on the default engine.
- Push to a git remote, and pull request creation, in the first slices.
- Building any of this in 0.3 or 0.4 without an owner decision.

### 9. Spikes, each time-boxed, with pass criteria

| Spike | Question | Pass |
|---|---|---|
| S1 Substrate from our layer | Can our adapter create, snapshot, suspend and resume a sandbox through the Substrate that kagent 1.0.1 installs, with its own identity, without disturbing kagent? | All four calls work from a separate service account; kagent smoke test still 100%; the auth scope of that identity is limited to its own sandboxes. Two days |
| S2 Engine (c) cost | Time and storage of PVC-from-snapshot on two CSI drivers (one cloud, one local) | Resume to Ready under 30 s at p95 with a 2 GiB template; 100 workspaces from one snapshot use well under 100 times the template, or the cost is written down |
| S3 AX coexistence | Can AX v0.4.0 run beside kagent's Substrate 1.0.1? | Both install, both pass their own smoke; otherwise (a) is parked until AX pins a matching Substrate |
| S4 Key and git outside | Do Claude Code and one other CLI agent work through the proxy with no real key in the pod, and does git clone work with a token added by the proxy? | A turn runs with the stub model; the pod's environment and files hold no key or token (canary search) |
| S5 Scale | 2,000 `Workspace` objects, 200 running, two controller replicas, two routers | Reconcile lag p95 under 5 s; controller memory written down; no `Workspace` stuck; refusals carry the right reason |
| S6 agent-sandbox | Read the upstream project at a pinned tag; does it fit behind the adapter? | A written comparison; no build |

### 10. Slices for a later build, smallest first

Each slice is off by default (`controlPlane.workspaces.enabled: false`; the default chart render is byte-identical), test first, with a live proof on a named throwaway cluster, a review, a diary entry, a changelog line and an update of `what-works.md`.

1. `WorkspaceTemplate` with `sources` (public git only) and `files`, engine (c), build and snapshot, `Ready`. Proof: a template is built on kind with a CSI driver that supports snapshots; deleting it deletes the snapshot.
2. `spec.workspace` on a container agent, `Workspace` created on the first turn through the gate and router, files kept between two turns of one conversation, separate between two conversations. Stub model only. Proof: turn 2 reads a file turn 1 wrote; the other conversation does not see it.
3. Idle and resume, expiry and deletion. Proof: pod gone after `idleAfter`, back on the next turn with the files; PVC gone after `expireAfter`.
4. Key outside the workspace through the egress proxy (needs ADR 0020 accepted). Proof: canary search finds no key in the pod.
5. Quotas, `NoCapacity`, `Retry-After`, router bound. Proof: over-quota and full-cluster cases answer the right reason.
6. Git credentials through the proxy, read only. Proof: a private repository clones; no token in the snapshot.
7. A real coding agent image (Claude Code or another) under the conformance contract, with a sandbox RuntimeClass. Proof on a cluster that enforces egress.
8. Scale proof (S5 numbers on a real cluster) before any public claim.

## Consequences

- Possible: a coding agent that keeps its repository and its own session across turns, under the same gate, gateway key, budget and audit as every agent.
- Harder: a new kind and a new service (the router), a storage dependency (a CSI driver with snapshots), and more data at rest to delete on time.
- Ruled out by this record: AX or Substrate as the default engine before a spike passes; any queue held in one process; per-agent polling.
- Security impact: new data at rest per conversation; code the model wrote runs in the cluster, so the sandbox default is on; a new component (router) on the turn path with the right to write `Workspace` objects only. Needs an independent review per slice.
- Compatibility: none. All new fields are optional; with the feature off the render is unchanged.
- Proof needed before this counts as done: the slices above, each live.

## Not checked / open points

- All AX facts are from reading the source at v0.4.0, not from running it. Substrate's API as a second client: *not verified*. agent-sandbox: *not read*.
- Whether Claude Code and similar CLIs keep resumable session state on disk under `HOME` in a form that survives a new process: *not verified* (S4).
- Copy-on-write cost of PVC from snapshot per CSI driver: *not verified* (S2).
- etcd and controller cost at thousands of `Workspace` objects: *not verified* (S5).

Questions for the owner:

1. Is process state across suspend needed (long builds, dev servers), or are files enough? If needed, (c) cannot be the long-term default and (b) or (a) must pass their spike.
2. Should a workspace serve kagent agents too, or only container agents?
3. Is push to git (and opening pull requests) in scope for the first build, or only read?
4. What default `idleAfter` and `expireAfter` fit the users you expect (cost against convenience)?
5. Is a refusal with `Retry-After` acceptable as the only backpressure, or is a durable queue wanted (its own ADR)?
6. Does this wait for the credential grant (0.4) and ADR 0020, or should slices 1 to 3 go first with public repositories and the stub model only?

## Amendment 1 (2026-12-19), the runtime's own coding-agent harness becomes the proposed default engine

Status: Accepted. Owner delegated the decision, 2026-12-10 rule. The build is still not scheduled. The default engine is confirmed only after the spike below.
Refs: issue #348 (the egress proxy and the model key).

This amendment changes the engine order. It does not change the rest of the record (the user-facing design, the security model, the scale rules). Nothing here is built.

### What the runtime already offers

The sources are the kagent repository at tag v1.0.2 (docs under `docs/architecture/` and `go/harness/claude/README.md`) and the kagent chart and CRD packages 1.0.2. Our pin is kagent 1.0.1. The 1.0.2 files were read, and the 1.0.1 files were not (*not verified* for 1.0.1). Evidence levels: **run, synthetic** means a recorded run on a real cluster against a scripted model server, made by someone else, not by us. **Documented only** means upstream docs or code, with no run seen. Every row is **not run by us**.

| Offer | Version | Evidence |
|---|---|---|
| `Harness` kinds `claude`, `codex` and `byo` (one adapter per object); the Claude harness runs Claude Code as the runtime, each turn in a Substrate Actor | CRD in the 1.0.2 chart | claude: run, synthetic. codex: documented only. byo: documented only |
| Durable Claude session resume between turns (README "Working" list, `claude -p --resume`) | 1.0.2 README | run, synthetic |
| Files under `/data/workspace` survive suspend, resume and fork; running processes do not (`runtime-and-lifecycle.md`) | 1.0.2 | run, synthetic for files; documented only for the process loss in a Session |
| Idle suspend with a volume snapshot, and wake on the next turn | 1.0.2 | documented only; a suspended state was seen in the synthetic run |
| Checkpoint and fork of a Session (`persistence-checkpoints-and-forks.md`; volume snapshots only, terminal tasks only) | 1.0.2 | run, synthetic |
| Model key and Secret-backed credentials injected by the gateway path, not placed in the sandbox (`credential-injection.md`; README: "Anthropic API keys and Amazon Bedrock bearer tokens, injected by the gateway") | 1.0.2 | documented only |
| A tool call that waits for a person and survives a restart (README: "Human-in-the-loop MCP tool approval across DATA-only restart"; `human-in-the-loop.md`; CRD field `requireApproval`) | 1.0.2 | documented only for the Claude harness; a continuation of a waiting task was run with a synthetic ADK fixture |

### What it does not offer

- Processes do not survive a suspend. The runtime keeps volume snapshots only; Substrate's own memory snapshots are not used by kagent (`runtime-and-lifecycle.md`, snapshot fidelity). "Files are enough" is the only option on this engine.
- A Session is deleted after `config.sessions.idleTtl` of no task activity. The chart default is `604800s` (7 days). There is one value for the cluster: "There is no per-agent override or maximum TTL" (`runtime-and-lifecycle.md`).
- A standalone `Sandbox` has a default lifetime of one hour and a maximum of 24 hours, and "Activity does not extend expiration" (`sandboxes.md`). It is not a long-lived workspace.
- The Claude and Codex harnesses give no usage report. The usage extension is emitted by the Go and Python ADK runtimes only: "Other harnesses do not emit usage" (`usage-extension.md`).
- The Claude harness cannot select single tools of an MCP server. The README lists "Enforced selection of individual tools from an MCP server" under planned work.
- The prepared git workspace (a repository checked out into `/data/workspace` before the first turn) exists from kagent v1.1.0 only. `workspace-sources.md` exists at v1.1.0 and is absent at v1.0.2, and the 1.0.2 CRDs have no `workspace` field. Its documented limits: one repository, no submodules, no LFS, no dependency install, no setup scripts, no SSH, a three minute checkout. We know of no run of it, and v1.1.0 is days old. It is unproven.
- Not verified at all: a real model turn through the Claude harness (anyone's record), whether the model gateway can serve the Messages API that the Claude harness speaks, how long one turn may run, behaviour when no worker is free, and the scale of Sessions.

### Decision

1. The engine order changes. First: the runtime harness (kagent `Harness` kind `claude`, later `codex`) behind the workspace adapter. Second, as fallback for clusters without gVisor or Substrate: the plain Kubernetes pod and volume engine (c). AX stays not adopted ([ADR 0001](0001-agent-runtime-kagent-vs-ax.md) and [ADR 0005](0005-runtime-speed-kagent-vs-ax.md) stand).
2. The `WorkspaceTemplate` and `Workspace` kinds are put on hold. The runtime already keeps the per-conversation state (the Session) and a prepared revision of the agent. The spike shows what the runtime cannot express. The likely result is a much smaller surface: a few optional fields on `AgentDefinition` (a runtime type for coding agents, the harness, a repository and ref, a credential reference) and no new kind. A shared template kind returns only if teams need to share one.
3. "Files are enough" is the stated scope. Question 1 of this record is answered. A long build or a dev server that must survive a suspend is out of scope on this engine.
4. The workspace router of section 5 is not built for runtime Sessions. A Session wakes when a turn reaches it, and the A2A gate is already in front. The router stays part of engine (c) only.
5. The per-agent expiry (`expireAfter`) cannot be enforced by the runtime, because the idle expiry is one cluster value. The choice is one cluster value, or a sweep of our own that deletes the Session. This is decided after the spike.
6. The default engine is **confirmed only after the spike** below. Until then this is a proposal with an owner decision behind it, and the build is not scheduled.

### What OpenAgentix still adds

The runtime gives the sandbox, the files and the session. It does not give these. They stay the reason to put coding agents under OpenAgentix:

- Gate and caller rules: who may start and continue a session, and audit lines without message text.
- Admission policy and quotas: which repository, image, harness and egress are allowed, and how many sessions and how much storage a namespace may use.
- A per-agent key and token budget at the model gateway, if the spike shows the gateway can serve the Claude harness.
- Usage and cost per agent from the gateway, because the harnesses report none.
- Tool profiles as the tool control for coding agents. The Claude harness cannot enforce a partial tool list, so the tool server must enforce it.
- The console: a page for coding sessions, with the same event set as the Playground.

### Spike, with pass criteria

On a named throwaway kind cluster, with the scripted model first. Start on the current pin (kagent 1.0.1), then repeat on 1.0.2, and on 1.1.0 for the prepared workspace. Each step has a written result, pass or fail.

| Step | Pass |
|---|---|
| 1. Enable the Claude harness. Create an agent with it. One turn through the A2A gate | The agent is Ready and the turn is answered through the gate |
| 2. A real model turn through the model gateway with a per-agent key and budget, on the Anthropic route | The request reaches the provider; 401 without the key; 429 when the budget is spent; tokens appear in the gateway log. Or a written result that the gateway cannot serve the Messages API, and the exception is recorded |
| 3. Turn 1 writes a file. Wait for the suspended state. Turn 2 on the same `contextId` reads it | The file and the Claude session resume across the suspend |
| 4. Two `contextId` values on one agent | The second does not see the first's file |
| 5. Checkpoint, then fork, on a finished task | The fork sees the baseline file, then diverges; the source is unchanged |
| 6. Expiry: set a short `idleTtl` on the test cluster. Restart the controller and a worker during a session | The session survives the restart; it is deleted after the TTL; a later turn gets a clear task-not-found answer |
| 7. Canary search for the provider key, a git token and the virtual key in the pod's environment, files and snapshot | None found |
| 8. Git: an allowed git host with a credential held by the gateway path; a second host refused; clone a private repository | The clone works; the token is not in `.git/config` or the snapshot |
| 9. Is the controller's MCP route (sandbox, session and checkpoint tools) reachable around the A2A gate? | Blocked or authenticated, or the gap is written down as a direct route |
| 10. On kagent 1.1.0, a prepared repository at a commit | The repository is there at turn 1 with no clone in the turn; each Session has its own copy |

### Relation to issue #348

Issue #348 records that this ADR and [ADR 0020](0020-container-agent-egress-proxy.md) disagree: a `CONNECT` tunnel cannot add a key. On this engine the model key is added outside the sandbox by the gateway path the harness already uses (the runtime's credential injection), so the conflict does not arise for runtime sessions. This holds only if spike steps 2 and 7 pass. Engine (c) still has the conflict and still needs its own answer before it is built.

### Spike result, 2026-12-19

Status: a first run of the spike, on a real cluster (GKE Standard 1.37.3, three Spot nodes, a real model through the model gateway, kagent 1.0.1). The decision above is not changed. The spike was run once, by hand, and it bypassed our controller and our gate: the objects were applied to the runtime directly (not through an `AgentDefinition`), and the turns were sent to the runtime directly (not through the A2A gate). It used the quick start's template, which has no tools. Live record: [what works](/what-works), row "Coding agent on the runtime's Claude harness". Issue #373.

What we saw:

1. An Agent with `harnessRef: claude-default` and our OpenAI-style `ModelConfig` was blocked: "Claude does not support ModelConfig provider OpenAI".
2. The model gateway serves the Anthropic Messages route with a per-agent virtual key: 200 with `Authorization: Bearer`, 401 with `x-api-key`.
3. An Anthropic-provider `ModelConfig` with only `baseUrl` set to the gateway, and the agent's own key Secret, was accepted. With `maxTokens` set it said "Claude does not support Anthropic provider options beyond baseUrl yet". The Agent became Ready in 15 s on the claude-harness image.
4. The first two turns failed after 174 s and 186 s with "401 authentication failed". Claude Code sends the key in `x-api-key`, and the gateway read only the Bearer header.
5. With the gateway's key location changed to a CEL expression that reads `x-api-key` when it is present and the Bearer value otherwise, `x-api-key` gave 200, Bearer gave 200 and no key gave 401. This was done by hand on the cluster. It is not in the chart.
6. Then it worked. Turn 1 created a file under `/data/workspace` and listed it (6 s). Turn 2 in the same conversation appended a line and repeated what the first message asked (5 s). The runtime suspended the session's actor right after the turn (a `SuspendActor` call in the runtime log). After 6 minutes with no traffic, turn 3 printed both lines of the file and counted the earlier messages (5 s). A new conversation of another user saw an empty `/data/workspace`. Another user who sent the first user's conversation id got "task not found". The gateway logged 7 requests on the Messages route.

Spike steps, against the pass criteria above:

| Step | State after this run |
|---|---|
| 1. Enable the harness, one turn through the A2A gate | **Partly met.** The agent was Ready and a turn was answered. The turn went to the runtime directly, not through the gate |
| 2. A real model turn on the Anthropic route with a per-agent key and budget | **Partly met.** The request reached the provider through the gateway, and without a key it got 401. Not run: the 429 when a budget is spent, and tokens read back from the gateway log (only the count of requests was read) |
| 3. A file written in turn 1 is read in a later turn after the suspend | **Met once.** The file and the Claude session were there after the suspend and a 6 minute idle wait. Processes across a suspend were not tested |
| 4. Two `contextId` values on one agent | **Met once** for two users: the second conversation saw an empty directory. Two conversations of the same user were not tried |
| 5. Checkpoint, then fork | Open |
| 6. Expiry, and a restart of the controller and a worker | Open |
| 7. Canary search for keys in the sandbox | Open. Whether the virtual key reached the sandbox as an environment value: **not checked** |
| 8. Git with a credential held by the gateway path | Open |
| 9. The controller's MCP route around the A2A gate | Not part of this spike. A separate check on the quick start cluster of the same day showed a pod in namespace `default` got no answer from the runtime controller on four URLs, `/mcp` included. The route from a sandbox was not checked |
| 10. A prepared repository on kagent 1.1.0 | Open (this run used kagent 1.0.1) |

What follows for the design:

- The gateway's key rule must accept `x-api-key` as well as `Authorization: Bearer`. This is a chart change to the model gateway policy and a change to a public contract (how a key may be presented), so it needs its own decision line before it is built. The rule used in the spike is one way to do it. Whether it weakens anything else was not examined.
- The controller must issue an Anthropic-style model config, with `baseUrl` only and no extra provider options, for an agent on this harness. Our current model config is OpenAI-style and the harness refuses it.
- The turn that failed took about three minutes before it said why. A wrong key location is a silent cost, so the controller or the gate should report it early. How is not decided.
- Step 7 must run before the claim "the model key never enters the sandbox" is made for this engine. Until then it is not claimed.
- The decision in this amendment (the runtime's harness as the proposed default engine) is not yet confirmed. Steps 1, 2 and 7 still need a run through our gate and controller.
