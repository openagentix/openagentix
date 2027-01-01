# ADR 0033: a governed registry of tool servers, tool profiles, knowledge sources and skills

Status: Accepted (2026-12-27), Amendment 1 (2026-12-28, from the spike of issue #431), Amendment 2 (2026-12-28, from building the kinds and the guard, issue #432), Amendment 3 (2026-12-28, hardening after review of the decision logic, issue #433), Amendment 4 (2026-12-28, the registry status controller, issue #433 part 2a), Amendment 5 (2026-12-28, one listed GitOps applier may publish and approve, issue #430), Amendment 6 (2026-12-28, inputs for resolution, issue #433 part 2b), Amendment 7 (2026-12-29, tool gateways rendered by the controller, issue #433 part 2b). The kinds, their schemas and their admission guard of slice 1 are built, and the controller writes their status (part 2a); the controller renders a tool gateway for each served team profile version (Amendment 7) but does not yet resolve a reference for an agent (part 2b), and the chart seeding and the console are not built. Slice 1 is planned for release 0.4 and slice 2 for 0.5. Every statement about behaviour of the controller is a design and is *unverified* until its slice is proven.
Date: 2026-12-27
Issue: https://github.com/openagentix/openagentix/issues/140 (design: should tool profiles be creatable from the console?); release tracking #67
Replaces: none. Fills in the `ToolServer`, `ToolProfile`, `KnowledgeCollection`, `KnowledgeSource` and `Skill` rows of the "Scope" table of [ADR 0007](0007-control-plane-and-agent-builder.md) and its "Skill registry" section, and changes ADR 0007, ADR 0010 and ADR 0031 in the points named under "Relation to other records".

The approved tool servers, tool profiles, knowledge sources and skills of an organisation become `openagentix.io` resources in the control plane. Each version is its own object and cannot change. A version is used only after a `RegistryApproval` resource approves it, and a later approval can deprecate or retire it. How a version gets approved is an **approval mode** that the platform team sets per namespace: `self` (the default: the author may approve) or `two-person` (the author may not); a third mode, `policy` (the controller approves when fixed checks pass), follows in release 0.5. Nothing that runs is stopped by a missing or late approval. A retire stops a version at the next controller pass and the publisher cannot undo it; the platform deny list stops a server under any version or name; both act on controller-built agents. The console shows the registry; Git, `kubectl` and the console write the same resources.

Accepted on 2026-12-27 after the maintainer's decisions and an independent design review, whose fixes are in this text. See "Decisions of the maintainer".

## Context

### Who this is for

OpenAgentix aims to be an open, self-hosted alternative to Amazon Bedrock AgentCore, Microsoft Foundry and Google's agent platform (`docs/roadmap.md`, "Aim"). The target is an organisation with thousands of agents, many teams and many clusters. Such an organisation asks three questions about tools before it lets agents use them: which tool servers, skills and knowledge sources are approved, who approved them and when, and which agents use each one. Today the platform cannot answer any of the three from a resource.

### What the platform does today

Read on `main` on 2026-12-27.

- **The catalog is an internal file.** The chart renders `openagentix-control-plane-catalog` (key `catalog.json`) from values: models, tool profiles with their tool names, skills with digests, and the adapter sections. The controller reads it once at start; a change replaces the pod. It is documented as an internal contract that products must not read ([platform catalog](https://github.com/openagentix/openagentix/blob/main/docs/diary/reference/platform-catalog.md)).
- **Approval means a Helm upgrade.** A tool server is an entry of `mcp.servers[]` (an image) or `mcp.endpoints[]` (an MCP endpoint that already runs, ADR 0026). A profile is an entry of `mcp.profiles[]`. A skill is a digest in the top-level `skills` map. Whoever can run the installer decides. There is no owner, no lifecycle state, no record of who approved what, and no way to retire one item without a full upgrade.
- **The policy allow-lists names.** `controlPlane.policy.allowedProfiles` and `allowedSkills` list names; `"*"` means all ([platform policy](https://github.com/openagentix/openagentix/blob/main/docs/diary/reference/platform-policy.md)). A name has no namespace. The policy is chart values rendered into a ConfigMap and loaded once at controller start.
- **`AgentDefinition` refers by bare name.** `spec.toolProfile` is a string (at most 20 characters), `spec.skills` is `[{name, version}]` where `version` is the catalog's digest, and `spec.knowledge.collections` is reserved: a value is refused with "not available yet".
- **A refused change keeps what runs.** When a new generation of a definition is refused and an earlier one was applied, the controller keeps the earlier one running and sets `Applied=True` with reason `PreviousGenerationRunning` (`keepPrevious` in `services/control-plane/internal/core/core.go`, reasons in `internal/api/reasons.go`). When the catalog or the policy changes so that what ran is no longer allowed, it removes the agent's objects and key (`PolicyRemoved`).
- **The chart renders the tool gateway objects.** `charts/openagentix/templates/mcp.yaml` renders one tool gateway per profile (ToolHive `VirtualMCPServer`) and the runtime's object that points at it. Endpoint credentials reach the tool gateway as environment values from Secret references, which the kubelet resolves (ADR 0026 A4, ADR 0031). With the defaults of ADR 0031 (`mcp.virtual.ownServiceAccounts: false`, `mcp.serversNamespace: ""`), every tool gateway pod in the tools namespace can read every Secret there. The controller never reads a Secret (ADR 0007) and writes nothing in the tools namespace (ADR 0031).
- **The controller** serves one agents namespace, uses namespaced Roles only, runs one replica, and is a small standard-library Go program with list and watch (ADR 0007, "Controller").
- **The console** has read-only Tools and Skills pages. Issue #140 asks whether a person may create a tool profile in the console. It names the blocker: creating one touches tool access, so it needs a resource kind and an ADR first.
- **Plans so far.** ADR 0007 planned `ToolServer`, `ToolProfile`, `KnowledgeCollection`, `KnowledgeSource` and `Skill`, and an organisation skill registry with the states `draft`, `approved`, `retired`. ADR 0013 postponed these kinds to the Backlog, by demand. The roadmap put "registries for agents, tools and MCP servers" in release 0.5.

### What the survey found

A survey of managed platforms and open projects was made on 2026-12-27. The sources and what each supports are in "Evidence" at the end; every vendor row is a summary of that survey, and the AWS and Microsoft items are previews. The common pattern:

1. A **thin metadata layer**: a pointer to the server or skill, its schema or tool list, and a lifecycle state. The registry does not run the tool.
2. **Private and scoped** to an organisation, with an **approval step** (AWS names publisher and curator roles) and **deprecation**. Whether an author-is-not-approver rule is enforced was not shown by the survey.
3. **Visibility follows identity**: what a team sees depends on who it is, not one global list.
4. **A gateway enforces it at run time**: AWS, Microsoft and Google each put a tool or agent gateway behind the registry.
5. **Credentials are held centrally** and injected by the gateway, not handed to the agent.
6. **Knowledge sources mostly get no catalog treatment** elsewhere. Tool servers, tools, agents and skills do.
7. Enterprises use such a registry **first for governance and allow-listing**, then for reuse. Public marketplaces are where candidates come from, not where approval happens. The official MCP Registry holds public metadata only and tells organisations to run their own registry with the same API.

Of the open projects, the ToolHive registry server (Apache-2.0) implements the MCP Registry API and can read from Kubernetes; its maturity is not stated. The open edition of Solo.io's agentregistry has a catalog and a command-line tool; approval and access control are in its Enterprise edition.

### The problem

An organisation that runs OpenAgentix cannot let a team propose a tool server, have it approved in the way that team needs, see who uses it, and retire it in one step. Without that, a platform team either keeps every tool decision to itself (a bottleneck at scale) or opens the chart to everyone (no governance).

## Options

| Option | What it gives | What it costs | Checked how |
|---|---|---|---|
| A. No catalog: keep chart values and the internal file | Nothing to build. One path, already tested | Every tool decision is an operator's Helm upgrade. No owner, state, history or per-team view. Issue #140 stays a dead end. Does not hold at thousands of agents and many teams | Read the chart, the catalog loader and the console on `main` |
| B. Resource kinds in the control plane are the source of truth | Same mechanism as `AgentDefinition` and `AgentAccess`: schema, admission guard, a narrow controller, status. Kubernetes RBAC, namespaces, quotas and the API audit log come for free. GitOps works per object. No new database or service. Fits rule 1 of the roadmap principles | The controller grows: caches for more kinds, rendering of tool gateway objects, more RBAC, writes in the tools namespace. The approval rules must be built and tested with care. Etcd holds the metadata, so object counts and sizes need limits | Read ADR 0007, 0016 and the guard tests. The admission features used are standard (the existing guard already reads `request.userInfo`), but the exact expressions are *unverified* until `make test-guard` and `make test-apiserver` run them |
| C. Adopt an open registry behind an adapter (ToolHive registry server, agentregistry) | An MCP Registry API from day one; search and a UI may come with it | A second store (PostgreSQL for the ToolHive server) and a second source of truth next to the resources, or a sync between them. Approval and access control are not in agentregistry's open edition. The ToolHive server's maturity is not stated, and adopting it before a spike breaks "adopt after proof". Upstream vocabulary would reach the spec unless wrapped | Read the projects' public pages (see "Evidence"); nothing run |
| D. A separate catalog service of our own, multi-cluster from the start | One registry for many clusters; free choice of store and API | A new service, store, backup, identity and API to secure and run before one team gets value. It duplicates Kubernetes RBAC and audit. Off the "less, finished" rule of the roadmap | Design reading only |

## Decision

### 1. Direction: resources in the control plane are the source of truth

**Option B.** The registry is a set of `openagentix.io` resource kinds, reconciled by the control plane, shown by the console. An open registry API (option C) and a multi-cluster service (option D) stay possible later, **behind an adapter, as readers or exporters of these resources, never as a second place where approval happens**. Many clusters share one registry through Git (section 7), not through a central service.

Why: it is the mechanism the platform already has and tests, it gives RBAC, namespaces, quotas and audit without new parts, and it keeps one source of truth. Its cost is a larger controller, which section 7 bounds.

### 2. Kinds and scope

#### Rules every registry kind follows

- Group `openagentix.io`, version `v1alpha1`, namespaced, and the rules of [the API conventions](https://github.com/openagentix/openagentix/blob/main/docs/api-conventions.md): platform words only in the spec, `status.observedGeneration`, `status.conditions` with a documented `Ready` promise and a reason table, private data under `status.controller`, and the explicit value `unknown` for a fact the platform cannot verify.
- **An item and its versions are separate objects.** The item (`ToolServer`, `ToolProfile`) holds what may change: description, owner, and the reserved sharing field. Each version is its own object (`ToolServerVersion`, `ToolProfileVersion`), named `<item>.<version>`, with the CRD rule `self == oldSelf` on its whole `spec`, so the API server itself refuses any change. A new version is a new object. Why not a list of versions inside the item: the object would grow with every version, an etcd value is limited to about 1.5 MiB by default, a cap on the list would force a team to remove a version that agents still pin, and comparing list entries with the old object in an admission rule is costly. One object per version has none of these problems.
- **Names.** An item name is a DNS label of at most 40 characters. A version string is 1 to 40 characters of lower case letters, digits, `.` and `-`, starting and ending with a letter or digit. A version object's name must equal `<item>.<version>` (a CRD rule on `metadata.name`), so the API server keeps a version string unique per item.
- **A version string is never reused.** Version objects and items cannot be deleted by any Role the chart renders, and the guard refuses their deletion by anyone except the namespace controller (when the namespace is deleted) and the break-glass identities of the policy. So the object stays, and its name stays taken. A version that is no longer wanted is retired, never removed.
- **No defaults** on any field of a version kind's spec. What is stored is what was written, so the hash (below) never changes after create.
- **The state of a version** (`Draft`, `Approved`, `Deprecated`, `Lapsed`, `Retired`) is in its status and comes from `RegistryApproval` objects (section 3), never from the version's own spec.
- **`spec.owner.team`** on the item: a team name, informational, like the reserved label `openagentix.io/team`. It never decides access.
- **`spec.sharing`** on the item is **reserved** in slice 1: a value is refused with "not available yet". In slice 1 visibility is the policy allow-list (section 5).
- **`status.usedBy`** holds counts, not lists. Lists of users are a paged console query (section 7).

**Why namespaced, not cluster scoped.** A namespace is how Kubernetes gives a team its own write rights, quotas (`count/toolserverversions.openagentix.io` in a ResourceQuota) and a folder in Git. Deleting a team's namespace removes its items. A cluster-scoped kind would be one global list that only cluster administrators write, which is the problem we have today.

#### Size limits, with the arithmetic

| Object | Largest content | Worst case |
|---|---|---|
| `ToolServerVersion` | URL at most 2,048 bytes; at most 256 tools, each a name of at most 64 characters and an `effect` | about 256 x 100 bytes + 2 KiB = about 28 KiB of spec; status adds conditions and a few short fields, under 8 KiB |
| `ToolProfileVersion` | at most 16 server references; at most 128 tools per reference; **at most 256 tools in total** (a CRD rule on the sum) | spec about 256 x 100 bytes + 16 x 200 bytes = about 29 KiB; status repeats the agent-side tool names, about 26 KiB; together under 64 KiB |
| `ToolServer`, `ToolProfile` (items) | description at most 512 bytes, owner, reserved sharing | under 4 KiB |
| `RegistryApproval` | subject, state, approver, reason at most 1,024 bytes | under 4 KiB |

Every object stays more than 20 times below the default etcd limit. There is no limit on the number of versions per item; an operator caps object counts per namespace with a ResourceQuota.

#### First slice (release 0.4): `ToolServer`, `ToolProfile`, their versions, `RegistryApproval`

**`ToolServer`** and **`ToolServerVersion`**: one MCP server and its versions. In slice 1 people create **remote** servers only (an MCP endpoint that already runs). An image server exists only as a chart-seeded item (section 6); team image servers come in slice 2.

```yaml
apiVersion: openagentix.io/v1alpha1
kind: ToolServer
metadata:
  name: vulndb
  namespace: security-tools              # a served registry namespace (section 5)
spec:
  description: Looks up known vulnerabilities in open-source packages   # at most 512 characters
  owner: {team: security-tools}
  # sharing: reserved in slice 1
status:
  observedGeneration: 1
  conditions: []                         # Ready, Synced
  versions: {approved: 1, draft: 1, deprecated: 0, lapsed: 0, retired: 1}   # counts
  usedBy: {profiles: 3, agents: 41}
---
apiVersion: openagentix.io/v1alpha1
kind: ToolServerVersion
metadata:
  name: vulndb.1.4.0                     # must equal <toolServer>.<version>
  namespace: security-tools
spec:                                    # immutable: CRD rule self == oldSelf
  toolServer: vulndb
  version: "1.4.0"
  publishedBy: "user:example-publisher"  # must equal the requesting user; checked by the guard
  source:                                # exactly one member
    remote:
      url: https://mcp.vulndb.example/mcp   # origin must match policy; https outside the cluster
      transport: streamable-http         # streamable-http | sse
      credential: {header: Authorization, key: value}   # section 4: the Secret name is derived, never written here
    # image:                             # only on chart-seeded items in slice 1 (section 6)
    #   reference: ghcr.io/example/osv-mcp@sha256:<64 hex>
    #   port: 8080
  tools:                                 # 1..256 names the version is expected to offer
    - name: query_vulnerability
      effect: read                       # read | write | unknown; a hint for reviewers, not enforced
status:
  observedGeneration: 1
  conditions: []                         # Accepted
  hash: "sha256:<64 hex>"                # see "The hash"; an approval and a profile pin it
  state: Approved                        # Draft | Approved | Deprecated | Lapsed | Retired
  approvals: [vulndb-1-4-0-ok]           # names of the RegistryApproval objects that apply
  credentialSecret: "toolserver.security-tools.vulndb.<16 hex>"   # opaque; section 4
  reachable: "unknown"                   # true | false | unknown, from the tool gateway's report
```

The image field is the **second stated exception** to the API convention "no image field in a spec" (the first is `spec.runtime.container.image`, ADR 0015), decided by the maintainer on 2026-12-27. It is pinned by digest only (the schema refuses a tag), and the repository must match an operator allow-list (`policy.registry.allowedImageRepositories`). In slice 1 the guard accepts `source.image` only from the platform approver identities in a platform namespace, so it is used only by chart seeding. The API conventions page and ADR 0007 get a pointer to this exception in the first build pull request.

What a version does not hold: environment values, Secret mounts and settings for an image server. ADR 0026 decision C left those out of `mcp.servers[]`, and this record keeps them out.

**`ToolProfile`** and **`ToolProfileVersion`**: a named set of tools drawn from approved tool server versions. The profile is what an agent names, and so the unit of fan-out.

```yaml
apiVersion: openagentix.io/v1alpha1
kind: ToolProfile
metadata:
  name: lookup
  namespace: security-tools
spec:
  description: Read-only vulnerability lookup
  owner: {team: security-tools}
status:
  conditions: []                         # Ready, Synced
  servedVersion: "3"                     # section 3, "Which profile version is served"
  usedBy: {agents: 41}
---
apiVersion: openagentix.io/v1alpha1
kind: ToolProfileVersion
metadata:
  name: lookup.3
  namespace: security-tools
spec:                                    # immutable
  toolProfile: lookup
  version: "3"
  publishedBy: "user:example-publisher"
  codeMode: false
  servers:                               # 1..16
    - toolServerVersion:
        namespace: security-tools        # slice 1: the profile's own namespace or a platform namespace
        name: vulndb.1.4.0
        hash: "sha256:<64 hex>"          # copied from that version's status; must match
      tools: [query_vulnerability]       # a subset of that version's tools
status:
  hash: "sha256:<64 hex>"
  state: Approved
  approvals: [lookup-3-ok]
  tools: [vulndb_query_vulnerability]    # agent-side names
  gateway: "tp-lookup-<16 hex>"           # opaque name of the rendered tool gateway
```

**In slice 1 a profile version may name server versions only in its own namespace or in a platform namespace.** While `sharing` is reserved, no team can build a profile on another team's server (which would send that team's credential). The guard checks the namespace field against the profile's own namespace and the platform namespaces, and the controller checks it again. Wider references come with sharing in slice 2.

A profile version names exact server versions **and their hash**. So even a server version re-created after its namespace was deleted and made again cannot change what an approved profile serves: the hash would not match, and the profile reference fails.

**`RegistryApproval`**: a decision about one version of one item. It is its own kind so that Kubernetes RBAC can give the right to decide to different people than the right to publish.

```yaml
apiVersion: openagentix.io/v1alpha1
kind: RegistryApproval
metadata:
  name: vulndb-1-4-0-ok
  namespace: security-tools              # the namespace of the version it decides on
spec:
  subject:
    kind: ToolServerVersion              # ToolServerVersion | ToolProfileVersion (later SkillVersion, KnowledgeSource)
    name: vulndb.1.4.0
    hash: "sha256:<64 hex>"              # required for Approved; not used for Deprecated and Retired
  state: Approved                        # Approved | Deprecated | Retired
  approver:                              # exactly one member
    user: "user:example-approver"        # must equal the requesting user; checked by the guard
    # platform: {}                       # only from the platform approver identities (section 3)
  reason: "Endpoint owner and tool list reviewed"   # at most 1024 characters; scanned for secret shapes
status:
  observedGeneration: 1
  conditions: []                         # Accepted
  evaluatedMode: self                    # the mode under which the controller first accepted it
```

**An `Approved` decision binds the content; `Deprecated` and `Retired` bind the version.** An `Approved` approval counts only if its `hash` equals the version's hash. A `Deprecated` or `Retired` approval names the version object and applies whatever its content, so a retirement can never be escaped by changing content.

#### The hash

The hash identifies the exact content of a version. It must be the same in the controller, in the chart (for seeded items), in a Git repository before apply, and across clusters on different controller versions. So it is specified, not left to the code:

- Input: the text `openagentix.io/registry-hash/v1` followed by one newline byte, then the JSON encoding of the version object's `spec`.
- JSON: object keys sorted by their bytes, no whitespace outside strings, strings as stored (no Unicode normalisation) and escaped exactly as Go's `encoding/json` escapes them (so `<`, `>` and `&` become `\u003c`, `\u003e` and `\u0026`; other JSON tools that do not do this give another hash), lists in stored order. This is what Go's `encoding/json` gives for a decoded map and what Helm's `toJson` gives.
- Numbers: integers only, below 2^53, in plain decimal. The version kinds have no float field, and the schema refuses a float.
- Fields: the whole `spec` and nothing else. No metadata, no status. There are no defaults on version kinds, so the stored `spec` is the written one.
- Output: `sha256:` followed by 64 lower-case hex characters.
- The hash is of the `v1alpha1` form of the spec. A new API version of a version kind, or a new field whose absence has a meaning, is a new prefix, never a change of `v1`.
- Every mismatch fails closed: an `Approved` approval whose hash does not match the version counts as no approval, and a profile reference whose hash does not match does not resolve. A wrong hash can stop a use; it can never let other content pass as approved.

Slice 1 ships one Go function for it, a small command (`tools/oa-registry`, `oa-registry hash version.yaml`) for people and Git repositories, which hashes what the API server will store: it drops `null` values (the API server drops them) and refuses a field the schema does not know (the API server would prune it), and a test that the chart's template computes the same value as the Go function for the seeded items. 
#### Conditions

The full reason tables are written with the build. Their promises are fixed here.

| Kind | Promise | Reasons that make it False or Unknown |
|---|---|---|
| `ToolServer` | `Ready=True`: at least one version is `Approved`, `Deprecated` or `Lapsed`, and, where the tool gateway can report on it, the gateway reports it reachable | `AwaitingApproval`, `AllRetired`, `Blocked`, `NotReachable`, `ReachabilityUnknown` (Unknown) |
| `ToolServerVersion`, `ToolProfileVersion` | `Accepted=True`: the version passes the schema, the policy and its reference checks | `PolicyViolation`, `ReferenceNotFound`, `HashMismatch`, `Blocked` |
| `ToolProfile` | `Ready=True`: `status.servedVersion` is rendered on the tool gateway, no server version it names is `Retired` or blocked, and the gateway reports it ready | `AwaitingApproval`, `ServerRetired`, `Blocked`, `NotRendered`, `GatewayNotReady`, `GatewayUnknown` (Unknown) |
| `RegistryApproval` | `Accepted=True`: the approval is valid and counts | `SubjectNotFound`, `HashMismatch`, `SelfApproval`, `SharedIdentity`, `PlatformApprovalNotAllowed` |

#### Second slice (release 0.5): `KnowledgeSource` and `Skill`

**`Skill`** and **`SkillVersion`** follow ADR 0007's skill registry with the lifecycle of this record: one object per version with an OCI reference pinned by digest (the existing skill rule), a source (Git URL and commit, or upload), `publishedBy`, and approvals. It replaces the top-level `skills` map as the source of what an agent may name. A skill runs code in the agent's sandbox, so it never resolves without an approval.

**`KnowledgeSource`** is the registry entry for one knowledge base collection: name, description, owner, a data class label (informational), and the collection it stands for. It is what `AgentDefinition.spec.knowledge.collections` resolves to, and what the controller turns into the per-caller collection lists of ADR 0030. Knowledge content changes all the time, so a `KnowledgeSource` has **no versions**: an approval names the hash of its spec, and a spec change that changes the collection needs a new approval before it applies (until then the last approved spec keeps applying). Ingest connectors are a reserved field `spec.sync`, refused with "not available yet".

ADR 0007 planned two kinds, `KnowledgeCollection` and `KnowledgeSource`. This record plans one, `KnowledgeSource` (decided by the maintainer on 2026-12-27), because a collection and its registry entry have one owner and one lifecycle. The exact fields of both kinds of this slice come in an amendment before the slice starts.

#### Left out, and why

| Left out | Why |
|---|---|
| Prompts | Instructions live in `AgentDefinition.spec.instructions` and will be versioned with agent versions (roadmap 0.5, "immutable agent versions"). No user asks for a prompt registry here |
| Models | Model providers, routes and budgets belong to the model gateway (ADR 0008, `ModelProvider` and `ModelRoute`). A model is reached through the gateway's key, not through a tool profile, so the approval point is different |
| An agent registry beyond `AgentDefinition` | In one cluster, `AgentDefinition` and its status already are the agent registry: owner labels, endpoint, revision, effective tools. Registering agents that run elsewhere is a later question with identity (0.4) and fleets (0.9) |
| A public marketplace | Approval and reuse happen inside the organisation. Public registries are a source of candidates, which the import path covers (section 8) |

### 3. Lifecycle and approval

#### States

| State | Meaning |
|---|---|
| `Draft` | published, no approval counts |
| `Approved` | an `Approved` approval counts and nothing more restrictive applies |
| `Deprecated` | a `Deprecated` approval applies: what runs keeps it, a new reference to it is refused |
| `Lapsed` | it was approved, its approval no longer counts, and it is not retired (for example a break-glass identity deleted the approval, or, in slice 2, a provisional approval expired). What runs keeps it; a new reference is refused, with reason `Lapsed` |
| `Retired` | a `Retired` approval applies: it stops at the next pass, everywhere, and stays stopped |

A version reaches `Retired` only through an approval. Approval objects are **append-only**: the guard refuses any change of `spec` after create. To deprecate, someone creates a second object with `state: Deprecated`. When several valid objects name one version, **the most restrictive state wins** (Retired, then Deprecated, then Approved). So a record can never be edited into a weaker state, and the set of objects is the history.

**The platform deny list wins over every approval.** `policy.registry.blocked` lists image digests and remote origins. A version whose image digest or origin is on it is `Blocked`, whatever its approvals, in every namespace, under every version string and item name; it stops like a retired version. So a harmful artefact cannot come back as `1.4.1` or under another item's name.

#### Approval modes

Decided by the maintainer on 2026-12-27: approval is part of the open project, and how strict it is can be configured. The platform team sets an **approval mode per namespace**. Teams cannot set their own.

| Mode | Who approves | For whom | Slice |
|---|---|---|---|
| `self` | any person with the approver Role, the author included. Still a deliberate, recorded act: an approval object with the person's name | a one-person install, a small team, namespaces where speed matters more than a second pair of eyes | 1 (0.4) |
| `two-person` | a person with the approver Role who is not the author of the version | teams that need separation of author and approver. Opt-in | 1 (0.4) |
| `policy` | the controller, with no person, when a fixed set of checks passes (section 3c) | namespaces with many routine items | 2 (0.5) |

**Where the mode is set.** In the platform policy (chart values, rendered into the policy ConfigMap, as `allowedProfiles` already is; nobody edits that ConfigMap by hand):

```yaml
controlPlane:
  policy:
    registry:
      approval:
        defaultMode: self                # self | two-person (policy from release 0.5)
        namespaces:
          payments-tools:
            mode: two-person
            approverContact: "payments platform team"   # a team or group name shown in status; never a person
      platformApproverIdentities: []     # identities that may write approver.platform (the Helm or GitOps applier)
      breakGlassIdentities: []           # identities that may delete registry objects and write platform approvals anywhere
      gitOpsIdentities: []               # section 3, "GitOps"
      blocked: {digests: [], origins: []}
```

The cost of this place: a mode change is a Helm upgrade and a controller restart, because the controller loads the policy once at start. That is against the aim that a tool change needs no restart, and it is accepted for a setting that changes rarely. The guard gets the modes rendered in literally, as ADR 0016 does with caller namespaces. When the reserved `PlatformPolicy` kind is built, the guard reads it through a parameter resource (`paramKind` and `paramRef`) instead, so this is not a dead end.

**The default is `self`**, in the chart, the quick start and a fresh install. Why: the goal is adoption, and the first person who tries the registry is usually alone. With `two-person` as the default, a one-person install could never approve anything, and the registry would look broken. `self` still makes every approval a recorded act by a named person, and the platform team raises a namespace to `two-person` with one line of policy. The registry itself is off by default (`controlPlane.registry.enabled: false`), so the default render does not change; the mode matters only once it is on. **The full demo** uses `self` as its default and sets one team namespace to `two-person`, so a person can see both.

**How a mode applies.** The controller evaluates a new approval under the mode in force at that moment, and records it in `status.evaluatedMode`. Once it has accepted an approval, a later mode change never revokes it; a stricter mode applies to new approvals only. A platform team that wants items approved again under a stricter mode deprecates or retires them. Two windows follow from the restart: between a Helm upgrade and the controller's restart, the guard already knows the new mode and the controller still the old one; and if an approval's status is lost (a restore from a backup), it is evaluated again under the current mode, and if it no longer passes, the version becomes `Lapsed` (nothing that runs stops).

#### Who may do what

Three Roles, rendered without bindings, as ADR 0007 does for agents; the operator binds them per namespace. They carry no aggregation labels, so they are never folded into the built-in `admin` or `edit` roles.

| Role | May | May not |
|---|---|---|
| `openagentix-registry-publisher` | create items and version objects; update items | create `RegistryApproval`; write status; delete anything |
| `openagentix-registry-approver` | create `RegistryApproval`; read the registry | write items or versions; delete anything |
| `openagentix-registry-viewer` | read all registry kinds | write anything |

In mode `self` one person usually holds both the publisher and the approver Role.

**Deletion.** The guard refuses DELETE of items, version objects and approvals for everyone, except when the namespace itself is being deleted (`namespaceObject.metadata.deletionTimestamp` is set) and except for `breakGlassIdentities`. The namespace rule works whatever identity the cluster's namespace controller uses. Registry objects carry **no finalizers and no owner references**, so nothing waits on them and no garbage collector tries to delete them. A wildcard Role in a team namespace (many organisations give team owners every verb on every resource there) therefore still cannot delete a retirement. GitOps users mark registry objects as not pruned, so a removed file never tries a delete that the guard refuses: in Argo CD the annotation `argocd.argoproj.io/sync-options: Prune=false`, in Flux `kustomize.toolkit.fluxcd.io/prune: disabled` (see "Evidence"). If a break-glass identity deletes an approval, the version becomes `Lapsed` (it never springs back to Approved, and a deleted Retired approval is logged and shown in the console).

What a delete of the whole does: deleting a namespace removes all its registry objects (the guard allows it, and the version strings of that namespace become free again, a stated limit). `helm uninstall` leaves the chart-seeded objects in place, because they carry `helm.sh/resource-policy: keep` (section 6); `uninstall.sh` deletes the platform namespace, which removes them.

**Platform approvals.** `approver: {platform: {}}` is accepted only from `platformApproverIdentities` (the Helm or GitOps applier of the platform namespaces) and from `breakGlassIdentities`. The first may write it only in the platform namespaces; a break-glass identity may write it in any namespace. That is the break-glass path when the approvers of a `two-person` namespace are gone.

#### What enforces the modes

1. **RBAC**: the publisher Role cannot create approvals; the approver Role cannot write items or versions; no rendered Role deletes registry objects.
2. **The admission guard** (a ValidatingAdmissionPolicy for all users, an allowlist of keys, executed in `make test-guard` and on a real API server in `make test-apiserver`):
   - a version object must have `publishedBy` equal to `request.userInfo.username` on create; its spec cannot change (the CRD rule, checked again here);
   - a `RegistryApproval` with `approver.user` must have it equal to `request.userInfo.username`; `approver.platform` only from the identities above; `spec` may not change after create; `subject.hash` is required for `Approved`;
   - DELETE of registry objects as above;
   - `source.image` only from `platformApproverIdentities` in a platform namespace (slice 1);
   - the status of every registry kind may be written only by the controller's ServiceAccount, and the controller may create no `RegistryApproval` in slice 1.
3. **The controller**, which is the authority: an approval counts only when its subject exists in the same namespace and, for `Approved`, its `hash` equals the version's. In mode `two-person` it also refuses, **for `Approved` only**:
   - `SelfApproval`: `approver.user` equals the version's `publishedBy`, unless that one identity is a listed GitOps identity whose name starts with `system:` (see Amendment 5);
   - `SharedIdentity`: either `publishedBy` or `approver.user` is a ServiceAccount (`system:serviceaccount:...`), unless both are listed in `gitOpsIdentities` (the same listed identity on both sides is the case of Amendment 5). Without this rule one person could publish through a GitOps applier (or a ServiceAccount they can mint a token for) and approve with their own account, and the cluster would see two names.

`Deprecated` and `Retired` may be written by any person with the approver Role, the author included, in every mode: an author must be able to stop their own tool in an emergency, and a stop never needs a second person.

The guard compares only the username. Groups and extra fields of the user are not used. The username is set by the API server from authentication; impersonation needs the `impersonate` right, and the audit log keeps the impersonator.

**What `two-person` assumes.** One human per username, and nobody who holds the approver Role also holding the publisher Role under a second account. A shared human account, or an identity provider that mints a new name for the same person, defeats the rule; the cluster cannot see that. An install check (slice 1) lists the subjects bound to both Roles in each `two-person` namespace. It reports; it does not refuse.

**GitOps.** When Argo CD or Flux apply objects, the requesting user is the applier's ServiceAccount, for publish and for approve.

- In a **platform namespace**, the chart's items and any approval in Git use `approver: {platform: {}}`, from a listed applier. The separation of duties then lives in the Git review.
- In a **team namespace in mode `two-person`**, the operator may list applier identities in `gitOpsIdentities` (empty by default; opt-in, decided by the maintainer on 2026-12-27). For a version whose publisher and approver are both listed, the controller accepts the approval and the status says `approvedVia: GitOps`, which means the cluster did not see two people. One listed applier that both publishes and approves counts as well (see Amendment 5).

#### Audit

- The `RegistryApproval` objects themselves: who (a person, checked against the request, or the platform), when (`creationTimestamp`), what (`subject`, with `hash` for an approval), why (`reason`), and under which mode. They stay until the namespace is deleted. The controller never deletes an approval.
- The Kubernetes API audit log, where the operator has turned it on, records the request.
- The controller writes one log line per state change it acts on: kind, namespace, name, new state, approval object name, mode. Never the approver's username in the log (it is in the object), never a credential.
- The console shows the history of each version from the approval objects.
- What it is not: a tamper-evident record with retention and export for auditors. That stays commercial (see "Relation to other records").

**What cannot be pinned.** An image and a skill are pinned by digest. **A remote server cannot be pinned**: whoever runs it can change its behaviour behind the same URL. The registry pins the URL, the transport, the credential declaration and the expected tool names, and the tool gateway's report shows which backends are ready (ADR 0007 Amendment 5). Whether tool definitions (descriptions and input schemas) changed since approval is **not detected**; a check of a schema hash is open work.

### 3b. Never stuck

Decided by the maintainer on 2026-12-27: an agent must never be stuck waiting for an approval. **What it means here** (a reading by the project coordinator on 2026-12-27, which the maintainer can change): nothing that runs is stopped by an approval that is missing or late, and nothing waits without a stated reason and a named way forward. In the default mode `self` there is no waiting at all: the author can approve at once.

The rules, each one a test:

1. **A running agent keeps what it resolved.** The resolved versions are part of the agent's applied revision. A new version changes nothing for the agent until it is approved and served; a pinned agent never moves on its own.
2. **A new draft never interrupts anyone.** Publishing `lookup.4` while `lookup.3` is approved changes nothing until `lookup.4` is approved.
3. **A changed definition that names an unapproved version keeps the old one running.** The controller refuses the new generation and keeps the previous one, as it already does for any refused change: `Applied=True`, reason `PreviousGenerationRunning`, and `status.violations` says which version waits, under which mode, the Role that can approve (`openagentix-registry-approver` in that namespace) and the `approverContact`.
4. **A new agent whose only choice is a draft is not Ready**, with reason `AwaitingApproval` and the same message. It never starts with tools missing, because an agent that starts without the tools it was built for can do the wrong thing. This is a wait with a named reason and a way forward, not a hang.
5. **Deprecated refuses only a change of the reference itself**, or a new definition that names it. Editing the instructions of an agent on a deprecated profile is allowed.
6. **Narrowing never hard-stops.** When the policy allow-list stops admitting an item an agent already uses (section 5), or a break-glass delete removes an approval, the agent keeps what runs and new use is refused (`Lapsed`). For registry references the controller does not use `PolicyRemoved`.
7. **Only `Retired` and the deny list stop a tool** (for controller-built agents; chart agents stop with a chart change, see Limits). Two more causes were added later: the origin allow-list (Amendment 6, point 3) and a namespace that is being deleted (Amendment 6, point 8). A `Retired` approval takes effect at the next pass, with no grace period, because it is the emergency stop. The controller never renders a retired or blocked version again, even if the gateway object is missing or was removed by hand.

**What happens to agents.**

| Version state | Agents and profiles that already use it | A new definition, or a changed reference |
|---|---|---|
| `Draft` | nothing uses a draft | new definition: `Ready=False`, `AwaitingApproval`. Changed definition: `PreviousGenerationRunning` |
| `Approved` | works | allowed |
| `Deprecated` | keeps working. Each user gets `RegistryCurrent=False`, reason `Deprecated`, naming the version, and the console lists them | refused |
| `Lapsed` | keeps working, with `RegistryCurrent=False`, reason `Lapsed` | refused |
| `Retired` or blocked | **stops**. A retired server version is removed from every profile that names it at the next pass. A retired profile version is no longer served; agents fall back to the newest version that is still `Approved`, `Deprecated` or `Lapsed`, or keep no profile tools if there is none. Agents show `ToolsAvailable=False` with the new reason `ToolRetired` (or `ToolBlocked`) and `RegistryCurrent=False` | refused |

**Which profile version is served.** The newest version (by creation time) that is `Approved`, `Deprecated` or `Lapsed` **and is rendered on a gateway**. `servedVersion` moves to a new version only after its gateway is rendered and reports ready; a version held back by a gateway cap (section 7) is never served, so unpinned agents keep the version they have. An agent may pin one with `toolProfileRef.version`; a pinned version that is retired gives the agent no profile tools and `ToolsAvailable=False`.

If the controller is down, a retirement waits for it. An operator can remove the tool gateway object by hand, and the controller will not render it again. Running the controller with two replicas is its own work (issue #426, a change to ADR 0024), not part of this record's slices.

### 3c. Mode `policy` (slice 2, release 0.5)

The controller approves a version with no person when every check of a **fixed minimum set** passes. The set is not configurable downwards and never empty; an operator may add optional checks.

| Check | Passes when | Applies to |
|---|---|---|
| `schemaValid` | the version is `Accepted=True` | all |
| `notBlocked` | no digest or origin of the version is on the deny list | all |
| `digestPinned` | the image or skill reference ends in `@sha256:` and 64 hex characters | image `ToolServerVersion`, `SkillVersion` |
| `imageRepositoryAllowed` | the reference's registry host and path equal an entry of `allowedImageRepositories` or start with it followed by `/` (exact match on a path boundary: `ghcr.io/example` does not match `ghcr.io/example-evil`) | image `ToolServerVersion`, `SkillVersion` |
| `remoteOriginAllowed` | the origin equals an entry of `allowedRemoteOrigins`, and is `https` outside the cluster | remote `ToolServerVersion` |
| `serverVersionsApproved` | every server version the profile version names is `Approved` | `ToolProfileVersion` |
| `noCodeMode` (optional) | the profile version has `codeMode: false` | `ToolProfileVersion` |

Each check gives `pass`, `fail` or `unknown`; **`unknown` counts as a fail**. A check that does not apply passes and says why. The checks run **once, when the version is created**; a version is immutable, so the result does not change, and a later policy change does not revoke an automatic approval (the deny list stops a harmful one). The controller then creates a `RegistryApproval` with `approver: {automatic: {checks: [...]}}`, every check and its result, and `reason: "automatic"`, named by `generateName` so nobody can take its name first. The guard accepts `approver.automatic` only from the controller's ServiceAccount and only in a namespace in mode `policy`. An item that fails a check can still be approved by a person under the namespace's `fallback` mode (`self` or `two-person`, default `two-person`).

What the checks do not show: that a tool is safe, that its descriptions are honest, or that a remote server behaves as before. A namespace in mode `policy` accepts that the checks stand in for a person.

### 3d. Other ways to run safely without waiting for a person

| Way | What it promises | What it does not promise | Slice |
|---|---|---|---|
| **Mode `self`** (the default) | the author approves at once, and the record names them | a second pair of eyes | 1 (0.4) |
| **Automatic policy approval** (mode `policy`) | versions that pass every check are usable at once, with a record of the checks | that a checked version is safe; checks see form and source, not behaviour | 2 (0.5) |
| **Scoped approval**: `spec.scope.namespaces` on a `RegistryApproval` | an approver can say yes for named namespaces only. The scope applies to the **direct referrer** (the agent of a profile, the profile of a server version). A `Retired` approval ignores any scope: it stops everywhere | that the item is visible there: the policy allow-list and, later, sharing still apply on top | 2 (0.5) |
| **Deprecation with a date**: `retireAfter` on a `Deprecated` approval, at least a grace period (default 14 days) after it | users see the date from the first day and have time to move | that nothing stops: at the date the version is retired | 2 (0.5) |
| **Trial lane**: draft versions usable in sandbox namespaces (`policy.registry.trialNamespaces`) | people can try a draft before approval. The policy refuses a trial namespace whose agents have egress beyond the platform, a budget class without a low cap (ADR 0029), a knowledge source outside trial namespaces, or an `AgentAccess` caller from outside. Trial gateways are rendered apart. **A draft resolves there only without a credential, or with a separate trial Secret name**, because the tool gateway, not the agent, sends the credential: agent egress limits would not stop a draft remote server with a real credential from writing to production | that the sandbox holds no production data: the platform cannot see what a person types into a conversation | 2 (0.5) |
| **Provisional approval**: `expiresAt` on an `Approved` approval | an approver can let a version be used now, with a date by which someone must confirm it with a normal approval | a stop at expiry: an expired provisional approval makes the version `Lapsed` (users keep it, new use is refused) | 2 (0.5) |

In every way above, retire and the deny list stay available and stop use at once.

### 4. Credentials

- **The controller never reads a Secret** (ADR 0007). This does not change.
- **The registry needs both switches of ADR 0031.** The chart refuses `controlPlane.registry.enabled: true` unless `mcp.virtual.ownServiceAccounts: true` (no tool gateway account can read Secrets) and `mcp.serversNamespace` is set (image servers and their runners live apart from the tool gateways' Secrets). With the defaults of ADR 0031, every tool gateway pod could read every team's credential Secret, and a derived name would isolate nothing.
- A remote version names only the **header name and the key** of its credential: `credential: {header: Authorization, key: value}`. The Secret's name is **derived, not written**: `toolserver.<namespace>.<name>.<first 16 hex of sha256 of the origin>`, in the tools namespace. Namespaces and item names cannot hold dots, so the name parses one way. It is bound to the origin: a later version that points at another origin needs another Secret, so a team cannot move an operator-provisioned credential to a new host by publishing a version. `status.credentialSecret` shows the derived name (an opaque string). Seeded items keep the Secret names of their chart values, and their status says so.
- **How the credential reaches the tool gateway.** The tools adapter writes the gateway objects for the server: an entry with a header from a Secret reference (ADR 0026 A4) and its auth config. The kubelet resolves the reference into an environment value of the gateway pod, as today. No process of the platform reads the value through the API.
- **What the controller writes in the tools namespace, and the RBAC it needs.** This changes ADR 0031's statement that the control plane writes nothing there. In the tools namespace: the tool gateway object per served profile version, its entries and auth configs, a ServiceAccount per gateway, and a RoleBinding per gateway to **one Role the chart renders** (`openagentix-registry-gateway`, the tool gateway rights of ADR 0031 with no rule on Secrets). The controller gets create, patch and delete on those kinds, create and delete on ServiceAccounts and RoleBindings, and `bind` on the one Role by `resourceNames`. It gets no `escalate` and no right on Secrets. The output guard limits each object to derived names: a gateway object's service account, each ServiceAccount the controller creates and each RoleBinding subject must carry the derived `tp-` name of that gateway, in the tools namespace; each RoleBinding's `roleRef` must be the one Role `openagentix-registry-gateway`. So the controller cannot run a gateway as another account, or bind the Role to an account it did not make. Team image servers (an `MCPServer` in `mcp.serversNamespace`) come with slice 2 and add that kind there. Limit of the shared Role: each gateway can update the status of other gateway objects in the namespace (status only); a Role per gateway with `resourceNames` would need the controller to hold those rights itself, and the spike of section 6 decides.
- **Who creates the Secret.** The operator, or a secret sync tool the operator runs (for example External Secrets), in the tools namespace. Teams cannot write that namespace. This is a bottleneck for many teams and a stated limit: a tools namespace per team comes with tenancy (0.7), and short-lived credentials with `CredentialGrant` (issue #14, 0.4).
- **What the controller can say.** Whether the Secret exists is `unknown`: the controller cannot get a Secret without reading its data. Whether the backend works is the tool gateway's report, shown in `reachable`.
- Header names follow ADR 0026 A4. No credential value appears in any spec, status, log, event or console answer.

### 5. Visibility and references

**Slice 1: one agents namespace, visibility by the policy allow-list.** The controller serves registry objects in the namespaces the operator lists in `controlPlane.registry.namespaces` (default: the controller's namespace), with one namespaced Role each; objects elsewhere are ignored. Agents stay in the one agents namespace of ADR 0007. Which items an agent may use is the policy allow-list, in the form `namespace/name` or `namespace/*`. `spec.sharing` is reserved.

**References carry a namespace.** `AgentDefinition` keeps `spec.toolProfile` (a string) unchanged and gains a separate field, `spec.toolProfileRef: {namespace, name, version}` (`version` optional). This is additive, so with the registry off nothing changes for existing values, use cases, the console builder or the docs; with the registry off, `toolProfileRef` is refused with "not available yet". The schema allows only one of the two to be set, so neither ever wins silently. With the registry on, `toolProfile: <name>` names **only a chart-managed profile** of that name in the platform namespace, never a team item of the same name, so the quick start and chart agents work as written. Both fields resolve through the same steps below: the allow-list, the deny list and the state of the version. `spec.skills` and `spec.knowledge.collections` get the same kind of reference field in slice 2.

A reference resolves when all of these hold, in this order, and the first failure is the reason in `violations`: the target exists; it is in a served namespace; the policy allow-list admits it; it is not blocked; the version is in a state that allows the use (section 3b).

**How today's policy maps onto it.**

| Policy key today | With the registry |
|---|---|
| `allowedProfiles` (names, `"*"`) | entries `namespace/name` or `namespace/*`; `"*"` keeps meaning every served profile. Default `[]`: none. A bare name means the platform namespace |
| `allowedSkills` | the same form, slice 2 |
| `requireToolProfile` | unchanged |
| (new) `registry.allowedRemoteOrigins` | origins a remote server may name, with the rules of `mcp.egress.allow` (ADR 0026 A7). Default `[]` |
| (new) `registry.allowedImageRepositories` | registry hosts and paths an image server may use, matched on a path boundary. Default `[]` |
| (new) `registry.approval.*`, `platformApproverIdentities`, `breakGlassIdentities`, `gitOpsIdentities`, `blocked` | section 3 |
| (new, slice 2) `registry.trialNamespaces`, `registry.sharingNamespaces` | section 3d and below |

Removing an entry from an allow-list does not stop agents that use the item; it refuses new use (section 3b, rule 6). An operator who wants a stop uses the deny list or asks for a retirement.

**Slice 2: sharing across namespaces.** With tenancy and more than one consumer namespace, `spec.sharing` (`namespaces`, or a `namespaceSelector`) opens. Only items in `sharingNamespaces` may share outside their own namespace. **Widening** the sharing of an item in a `two-person` or `policy` namespace needs an approval of the new sharing set before it applies. **Narrowing** acts like a deprecation for the consumers it drops: what runs keeps running, new use is refused. The mode that applies is the item's namespace's; a consumer namespace that wants more can set a minimum mode for what it uses (`registry.approval.consumers.<namespace>.minimumMode`), and until that is built the limit is stated: an item approved under `self` can be used by a consumer whose own namespace is `two-person`. With more namespaces than namespaced Roles can serve, the served list becomes a selector with a read-only ClusterRole on the registry kinds only (with tenancy, 0.7).

### 6. The catalog file, chart seeding and the quick start

- With `controlPlane.registry.enabled: false` (the default), nothing changes and the chart's default render is byte-identical. The chart tests check this.
- With it on, the catalog file keeps only the platform level: adapters, namespaces, gateway URL, models, the knowledge, notify and memory sections, reserved names. `tools.<adapter>.profiles`, `chartProfiles` and `skills` leave the file. The controller builds that part of its catalog in memory from its caches, and no longer needs a restart when a tool changes.
- **The chart seeds the registry by content hash.** It renders each `mcp.servers[]`, `mcp.endpoints[]` and `mcp.profiles[]` entry as an item in the platform namespace with one version object whose version string is `chart-<first 8 hex of its hash>`, and a `RegistryApproval` named after that hash with `approver: {platform: {}}`. The chart computes the hash with the same algorithm as the Go function (a test checks this), and writes the list of current seed hashes into the catalog. Every seeded object carries `helm.sh/resource-policy: keep`, so Helm never tries to delete one (the guard would refuse it).
- **What a changed value does on the next install run**, step by step: (1) the chart renders the new entry with a new hash, so a new version object and a new approval appear next to the old ones; (2) Helm no longer renders the old version and its approval, and because of `keep` it leaves them in the cluster instead of deleting them, so the upgrade succeeds; (3) the catalog's seed list holds only the new hash; (4) the controller treats a chart-seeded version whose hash is not in the current seed list as `Retired`, so it is never served again and its version string is never reused; (5) a second run with the same values renders the same objects and changes nothing.
- Seeded items carry `app.kubernetes.io/managed-by: Helm`. The controller validates them, shows their status and resolves references to them, and does not render tool gateway objects for them: the chart still does, so chart agents keep working without the controller. The label means this only in a platform namespace; elsewhere it is ignored. The console marks them chart-managed and read-only.
- Items created by people get their tool gateway objects from the controller's tools adapter (section 4). Gateway object names carry a hash, `tp-<profile name, cut to 20 characters>-<first 16 hex of the sha256 of the length-prefixed namespace, name and version>` (Amendment 7, point 2 has the arithmetic and why it is 16 and not 8), so two profiles of one name in two registry namespaces get two names, and the controller reads the identity of an object before it writes, adopts or deletes it, so that a chance or forced collision ends with the second profile not rendered and the first gateway untouched.
- **Spike before slice 1 code (done, see Amendment 1):** how a controller-rendered profile gateway combines backends that the chart rendered in the shared tool group with team remote servers in a group of its own (ToolHive groups, ADR 0026 A3). This adapter behaviour has not been read. If the spike shows they cannot be combined safely, slice 1 refuses a profile version that mixes seeded and team servers, with a sentence.
- **No migration.** There are no installs to move (owner, 2026-12-27).
- **The quick start** (`PROFILE=quickstart`) keeps working with no key, no chat token and no extra step. With the registry on, its tool server and profile are seeded items with platform approvals, and `hack/ci/smoke.sh` gains a check that the quick start agent's profile resolves. Its mode is `self`, so a person who adds a tool can approve it alone. Whether the quick start turns the registry on by default is decided after slice 1 is proven.

### 7. Enterprise scale

**Design targets per cluster.** These are targets to measure against, not claims.

| Object | Target per cluster |
|---|---|
| `AgentDefinition` | 10,000 |
| `ToolServerVersion` | 10,000 (1,000 servers with about 10 versions each) |
| `ToolProfileVersion` | 10,000 (2,000 profiles) |
| `RegistryApproval` | 50,000 |
| Tool gateways (pods) | one per served or pinned profile version in use; capped per namespace (`registry.maxGatewaysPerNamespace`, default 20) and per cluster (`registry.maxGateways`, default 200) |
| Served namespaces | 50 in slice 1 (one Role each) |

**The tool gateway pods are the largest cost**, not the objects. Each served profile version is one gateway Deployment, and a pinned old version that is still in use is one more, because its tool filter differs. At a measured 64 MiB per pod (to be measured, not assumed), 200 gateways need about 12.5 GiB, and 2,000 would need about 125 GiB. Hence the caps: a version past the cap is not rendered, and its profile shows `NotRendered` with the cap in the message. A retirement of one server version rewrites every gateway that uses it, each a rollout.

**How it holds.**

- **Caches, not calls.** The controller keeps list-and-watch caches of the registry kinds and of definitions (paged lists of 500, watch with re-list on 410, as ADR 0007 does). Resolving a reference reads only the cache. There is **no API read per agent** and no API read on any request path of an agent.
- **Reverse indexes in memory**: server version to profile versions, profile to definitions. A change finds its users without a scan.
- **Fan-out through profiles.** A change of one server version's state rewrites the gateways of the profiles that name it, not one object per agent. Agent status follows, batched and rate-limited (default 20 patches per second, a chart value), so 10,000 agents get their status in about eight minutes while their tools already changed.
- **Small objects**: section 2 gives the arithmetic. One object per version also keeps watch events small.
- **Console API.** Every list route takes `limit` (default 50, at most 500) and `continue`, and filters by namespace on the server. Users of an item are a paged route; an item's answer carries counts only.

**Many clusters through Git.** A hub repository holds the registry objects of the organisation, reviewed by pull request, and a GitOps tool applies it to each cluster with an overlay per cluster. Each cluster's controller resolves locally. Said plainly: through one hub repository, the per-namespace modes are decided in the Git review, because the cluster sees the applier, not the people (section 3, "GitOps"). An overlay that leaves out a `Retired` approval keeps the tool live on that cluster. The mitigation: `Retired` approvals and the deny list live in the base, never in an overlay, and the hub repository's CI runs a drift check that every rendered overlay contains every `Retired` approval and every deny entry of the base. The hash is the same on every cluster because it is specified (section 2).

**What slice 1 measures.** A generator creates a stated fraction of the targets, **10 percent** (1,000 definitions, 1,000 server versions, 1,000 profile versions, 5,000 approvals), against a real API server in a throwaway kind cluster in CI (the `oa-ci-test` pattern of `make test-apiserver`), with a fake tool gateway adapter; and separately runs 10 real tool gateway pods to measure memory per pod. It records controller memory, API requests while nothing changes (list and watch only, from the API server's request metrics), the time from a `Retired` approval to the rewritten gateway objects, the time to the last agent status, and the console list time for one page of 500. The numbers are written down as measured, with no extrapolation. The full 10,000-agent proof is later work.

### 8. Import and export (slice 2 and later)

- **Import** (slice 2). A small command (in `tools/oa-registry`) reads a public registry entry (`server.json` in the MCP Registry schema) and writes YAML for an item and one version, for Git or `kubectl apply`. It never writes an approval: an imported version is a `Draft`. It requires a digest for an image package (it refuses a tag, or resolves the digest only when asked to), maps a remote entry to `source.remote`, and refuses package types the platform cannot run as an image (for example an npm or PyPI package started by a command), with a sentence. It runs on the person's machine.
- **Export, optional** (later). A read-only view of the approved items in the shape of the MCP Registry API (`/v0.1/servers`), served by the console API, after per-user console login (0.4), because what a caller may see depends on who they are. One use: developer tools that can be pointed at an organisation's registry URL (GitHub documents such a setting for Copilot, see "Evidence") would see the same approved list as the agents. Compatibility with any client is *unverified*.
- **Open work, not decided:** a spike on the ToolHive registry server as that export, or as the reader behind it: can it read our resources, does it need PostgreSQL for this use, how mature is it, and does its identity filter map onto namespaces.

### 9. Run-time discovery and tool search

Left to the tool gateway (ToolHive vMCP behind the `Tools` adapter).

- **Promised:** the registry decides which tools a profile version holds; its gateway offers those tools and no others; an agent cannot add tools to itself at run time. If a tool search feature of the gateway is turned on later, it searches only within the profile's tools.
- **Not promised:** a search over the whole registry for agents, an MCP endpoint of the registry that agents call, semantic search quality, or that a tool is found by a search. ADR 0026 A6 keeps the gateway's tool optimizer off on profiles that list endpoint tools; this record does not change that.

## Security

This change decides who may let agents use which tools, so it is security-relevant. Each built slice needs an independent review before merge.

| Threat | Mitigation | What remains |
|---|---|---|
| A team lowers its own approval mode | The mode is in the platform policy, which only the platform team writes; the guard has the modes rendered in | Whoever controls the chart values or the policy repository decides the modes |
| One person approves their own version in mode `two-person` | RBAC (two Roles); guard (identity fields equal the requesting user); controller (`SelfApproval`, and `SharedIdentity` for any ServiceAccount side unless both sides are listed GitOps identities; one listed applier on both sides counts, Amendment 5) | A shared human account, a second account of the same person, or an identity provider that mints names. The install check reports subjects bound to both Roles |
| Self-approval in mode `self` | By design: allowed and recorded with the person's name. It is the default, so a platform team must raise a namespace that needs more | A careless approval; the record shows who made it |
| An approved version is changed afterwards | One object per version with the CRD rule `self == oldSelf`; an `Approved` decision binds the hash; profiles pin server versions by hash | A remote server can change behind its URL; tool definition changes are not detected |
| A retired tool comes back | `Retired` binds the version, not the hash; version objects cannot be deleted, so a version string is never reused; the deny list blocks a digest or origin under any version or name; the controller never renders a retired or blocked version again | In mode `self` a team can approve the same content again under a new version or item name; only the deny list stops content (for a remote server, the whole origin). A namespace deleted and made again frees its names |
| A retirement is undone | Approvals are append-only; nobody but the namespace controller and break-glass identities may delete them; a deleted approval makes a version `Lapsed`, never Approved again; most restrictive state wins | A break-glass identity, which is logged |
| A forged approver or publisher | The guard compares with `request.userInfo.username`, which the API server sets from authentication | Usernames are only as good as the cluster's authentication |
| A forged platform approval | `approver.platform` only from listed identities | Whoever holds a listed identity |
| One team uses another team's credential | The registry requires both ADR 0031 switches; derived, origin-bound Secret names; the output guard allows only the derived name for each gateway entry | Every gateway pod that serves a server holds its header value (ADR 0026 A3) |
| A compromised controller | Output guard bound to its ServiceAccount, an allowlist of keys: gateway objects only in the tools namespace and only with derived names; ServiceAccounts and RoleBindings only to the one chart Role; no Secret references but derived names; no inline credential fields; no image but from seeded items; status writes on registry kinds only; no `RegistryApproval` in slice 1 | It can render any approved, allowed item into any gateway it writes, within those rules. The guard cannot see other objects |
| A team image server runs code in a shared namespace | Not offered to teams in slice 1. In slice 2 it needs `mcp.serversNamespace` and an image allow-list; even then an image approved under `self` runs code chosen by one person, without an egress policy of its own (ADR 0031 Amendment 1 adds none) | The reason team images wait for slice 2 |
| A wildcard Role in a team namespace | Such a Role can publish and approve, but cannot delete registry objects (guard) | It satisfies both Roles: `two-person` then depends on the install check and on the operator not binding wildcards |
| An overlay drops a retirement on one cluster | Retirements and the deny list in the base; a drift check in the hub repository's CI | A cluster applied by hand |
| A malicious public entry (slice 2) | Import writes a draft only; digest required; approval under the namespace's mode | The reviewer's judgement, or the checks in mode `policy` |
| Text in descriptions or reasons | Length limits; secret-shape scan on `reason`; the console escapes all text | Tool descriptions the server sends at run time can carry prompt injection, as today |
| Very large or very many objects | One object per version, size limits with the arithmetic of section 2, ResourceQuota per namespace, gateway caps | Etcd load at the targets is measured, not assumed |
| The console as a relay | The console writes only registry kinds, through fixed routes (ADR 0007 rules). It may not create approvals while every console user is one identity; console approval waits for per-user login (0.4) | |

Defaults: the registry is off; with it on, the mode is `self`; every new policy list is empty; no remote origin or image repository is allowed; nothing is shared. Nothing new leaves the cluster: the registry makes no outbound call, and import runs on a person's machine.

## Consequences

- An organisation can let teams propose tools, approve them in the way each namespace needs, see who uses them and retire them in one step, with Kubernetes RBAC and Git.
- Issue #140 gets its answer: yes, a tool profile becomes a resource that a person with the publisher Role may create, in the console too once the console writes it (slice 2). It does nothing until it is approved under the namespace's mode.
- A one-person install is not blocked: mode `self` lets the author approve, and seeded items need no step.
- The controller becomes larger and writes in the tools namespace. Its output guard and tests grow with it.
- Turning the registry on requires both ADR 0031 switches.
- `AgentDefinition` gains `toolProfileRef` (additive) and the condition `RegistryCurrent`; `toolProfile` is unchanged.
- Registry objects are never deleted in normal use; a namespace keeps its history until it is deleted.
- Compatibility: none needed; there are no installs (owner, 2026-12-27).

## Relation to other records

- **ADR 0007.** Fills in the planned kinds and the skill registry. Changes: one object per version; one `KnowledgeSource` instead of `KnowledgeCollection` and `KnowledgeSource`; the skill states become the states here, set by `RegistryApproval`. The ADR 0015 amendment in ADR 0007 says "no other image field is added"; this record narrows that again with the `ToolServerVersion` image field. A short note in ADR 0007 points here.
- **ADR 0010.** Decided by the maintainer on 2026-12-27: approval, in every mode, is part of the open project. That is wider than ADR 0010's line "skill approval by one approver" in community and narrower than its line "separation of duties" in the commercial product. What stays commercial: signed provenance that is enforced, a private marketplace across tenants, approval policies with routing, escalation and response times, a quorum of several approvers, policy packs mapped to regulations, and a tamper-evident approval history with retention. A short note in ADR 0010 points here.
- **ADR 0013.** It postponed these kinds by demand. The maintainer scheduled slice 1 for 0.4 and slice 2 for 0.5; the roadmap says so.
- **ADR 0016.** Same mechanism (a kind, a controller, a guard executed in tests); `AgentAccess` decides who calls an agent, this record decides what an agent may use.
- **ADR 0024.** A second controller replica with leader election is its own change (issue #426), not part of this record.
- **ADR 0026, 0029, 0030.** `mcp.endpoints[]` becomes a seeded `ToolServer` (ADR 0026 A9). The trial lane uses the budget classes of ADR 0029. `KnowledgeSource` feeds the per-caller collection lists of ADR 0030.
- **ADR 0031.** Its statement "the control plane ... writes nothing in `mcp.namespace`" changes when the registry is on: the controller writes the objects listed in section 4, with no right on Secrets. The registry requires both ADR 0031 switches. A short note in ADR 0031 points here.

## Slices

Each slice: tests first, chart tests (default render unchanged), Go tests with `-race`, guard cases executed, an independent security review, a live proof, a diary entry and a `what-works.md` row.

1. **Release 0.4.** Before code: the spike of section 6. Then: `ToolServer` with remote sources for teams (image servers only as seeded items); `ToolProfile` with server references pinned by hash; their version kinds with `self == oldSelf`; `RegistryApproval` with `Approved`, `Deprecated` and `Retired`; version strings never reused; the platform deny list; modes `self` (default) and `two-person` with the shared-identity rule; platform and break-glass identities; the never-stuck rules with `PreviousGenerationRunning`, `AwaitingApproval`, `Lapsed` and `RegistryCurrent`; one agents namespace with visibility through the allow-list (`namespace/name`) and `spec.sharing` reserved; `toolProfileRef`; the hash algorithm and the `oa-registry hash` command; chart seeding by content hash; the ADR 0031 switches required; the install check for subjects bound to both Roles; a read-only console page with the approval history; the live proof on kind in CI with the stub model; the scale run at 10 percent of the targets, reported as measured. Off by default.
   The claim slice 1 may make, once proven: **"Tool servers and profiles have immutable versions and are used only after a recorded approval under a per-namespace mode. A retire stops a version at the next controller pass and the publisher cannot undo it. The platform deny list stops a server under any version or name. Both act on controller-built agents."**
2. **Release 0.5.** Mode `policy` with its fixed minimum checks; scoped approval; `retireAfter`; sharing across namespaces with the widening and narrowing rules; team image servers; import; provisional approval; the trial lane; `Skill` and `KnowledgeSource` (after an amendment with their exact fields); console writes (drafts under the publisher Role, approval in the console once per-user login of 0.4 exists).
3. **Later.** The export and the ToolHive registry server spike; the full 10,000-agent proof; served namespaces by selector with tenancy (0.7).

Order: tools first, because they carry the most risk (a tool acts) and the most requests (#140); skills next, because they run code; knowledge last, because ADR 0030 already isolates it per caller.

Why slice 1 is in 0.4 (decided by the maintainer on 2026-12-27): the goal is adoption, and the platforms OpenAgentix is compared with offer a governed registry, in preview (see "Evidence"). A platform team that evaluates OpenAgentix asks for it early.

## Proof plan

Before slice 1 is called done:

- **Offline, schema and guard** (`make test-guard`, then `make test-apiserver`): a version spec change refused by the CRD rule; a version object whose name is not `<item>.<version>`; a second object with a used version string; a forged `publishedBy`; a forged `approver.user`; a change of an approval's `spec`; `Approved` without `hash`; `approver.platform` from an identity that is not listed, and in a team namespace from a listed applier; DELETE of an item, a version and an approval by a publisher, an approver and a wildcard Role (all refused), and by the namespace controller and a break-glass identity (allowed); `source.image` from a team; a profile version that names a server version in another team's namespace (refused; a platform namespace is allowed); DELETE of each registry kind while the namespace has a `deletionTimestamp` (allowed); any `RegistryApproval` from the controller's ServiceAccount; status writes by anyone but the controller.
- **Offline, controller**: resolution order and the allow-list; `self` accepts the author's approval; `two-person` refuses it (`SelfApproval`) and refuses a ServiceAccount on either side (`SharedIdentity`) unless both are listed (or it is one listed `system:` identity on both sides, Amendment 5), then marks `approvedVia: GitOps`; in `two-person` the author's own `Retired` and `Deprecated` approvals count; a profile reference to another team's namespace is refused; `toolProfile` (string) and `toolProfileRef` both go through the allow-list, the deny list and the state, and the string never resolves to a team item; `servedVersion` does not move to a version held back by a gateway cap; a mode change keeps accepted approvals and judges new ones under the new mode; `Retired` applies whatever the hash; a blocked digest or origin stops a version under another version string and another item name; a profile reference with a wrong hash fails; the never-stuck rules (a running agent keeps its revision with `PreviousGenerationRunning` when its changed definition names a draft; a new agent with only a draft is `Ready=False`, `AwaitingApproval`, with mode, Role and contact; a new draft does not change the served version; an edit of instructions on a deprecated profile is allowed; an allow-list entry removed keeps the agent and refuses new use, never `PolicyRemoved`; a deleted approval makes `Lapsed`); a retired version is not rendered again after its gateway object is deleted by hand; fan-out counts; gateway caps; `unknown` values. The hash function against fixed vectors. The vocabulary test.
- **Chart**: the byte-identical default render; the registry refused without both ADR 0031 switches; the default mode `self`; seeded items and approvals by hash, and the hash equal to the Go function's; a second install run with a changed seed value succeeds, the old seeded version stays in the cluster and is treated as `Retired`, and a third run with the same values changes nothing (in `make test-apiserver`); the modes rendered into the guard; the exact RBAC, including `bind` on the one Role only; the output guard refusing a gateway service account, a ServiceAccount or a RoleBinding subject without the derived name, and a `roleRef` to any other Role; the hash command against fixed vectors with `&`, `<` and `>` in a URL, a `null` value and an unknown field.
- **Scale**: the 10 percent run of section 7, with the numbers recorded as measured.
- **Live on kind with the stub model** (no paid calls): the quick start with the registry on and no approval step. In `self`: the author publishes a remote server and a profile, approves both, and the agent becomes Ready and calls the tool. In `two-person`: a new definition that names a draft shows `Ready=False`, `AwaitingApproval`; the author's own approval is refused; an approval by a person whose publisher was a GitOps applier is refused (`SharedIdentity`); a second person approves and the agent becomes Ready. A running agent keeps working while a new draft version waits. A deprecation keeps the agent and refuses a new reference. A retirement removes the tool within the measured time, the agent shows `ToolsAvailable=False`, reason `ToolRetired`, and re-publishing the same content as a new version on the deny list does not bring it back. The remote server reaches its endpoint with the derived Secret. A canary credential is absent from every log, status and event.
- **Before slice 2 is done**, in addition: an item cannot be approved automatically when any check is `unknown` (one test per check with the input that makes it unknown); a `policy` namespace without the minimum checks is refused by the chart; `ghcr.io/example` does not match `ghcr.io/example-evil`; a definition in a namespace that is not a trial namespace cannot resolve a draft, and the policy refuses a trial namespace without its limits or with a real credential on a draft; widening sharing in a `two-person` namespace waits for an approval and narrowing keeps running users; an expired provisional approval keeps running users and refuses new use.
- **A managed cloud run** (GKE or another) before any claim beyond kind.

## Limits

- Not built. No claim in the README or `what-works.md` until the proof above.
- One agents namespace until tenancy (0.7); sharing across namespaces is slice 2.
- In the default mode `self`, nobody but the author looks at an item. The platform team must raise namespaces that need more.
- `two-person` assumes one human per username; it cannot see shared accounts or minted names.
- An item's namespace sets the mode, not the consumer's (until the consumer minimum of slice 2).
- A mode change needs a Helm upgrade and a controller restart.
- Remote servers cannot be pinned; tool definition changes are not detected.
- **A retire stops a version, not content.** In mode `self` a team can publish the same content again as a new version or under a new item name and approve it itself. Only the platform deny list stops content, and for a remote server it blocks the whole origin.
- **For chart-seeded items, retire and the deny list stop controller-built agents only.** Chart agents and the chart's gateways stop with a chart change (remove or change the value and run the installer).
- Credentials for team servers need the operator or a secret sync in the tools namespace.
- The approval history is not tamper-evident.
- Through a Git hub repository, the cluster sees the applier, not the people; the modes then live in the Git review.
- A retirement needs a running controller to take effect; an operator can remove the gateway object by hand meanwhile.
- Tool gateway pods cost memory per served profile version; the caps bound it, and a capped version is not rendered.
- **The guard alone protects registry objects against a delete** (Amendment 2, point 5). With the registry switch off or the chart removed, the kept objects can be deleted by whoever has the rights, and deleting a registry CRD (a cluster administrator) removes its objects. A change of a version or an approval stays refused, because that rule is in the schema.

## Decisions of the maintainer

Decided on 2026-12-27, on the seven open questions of the first draft. Each is written into the text above.

1. Approval is in the open project and configurable per namespace, and an agent is never stuck waiting for an approval (section 3b). Release 0.4 delivers this with `self` as the default and `two-person` as the opt-in; the third mode, `policy`, follows in 0.5. Moving `policy` to 0.5 is a scoping call by the project coordinator after the design review, with the maintainer's delegation. Other ways to run safely without a person are in section 3d. What stays commercial is named under "Relation to other records".
2. One-person self-approval: yes, as mode `self`, which is the default.
3. GitOps applier identities for team namespaces: yes, opt-in (`gitOpsIdentities`, empty by default).
4. One `KnowledgeSource` kind instead of two: yes.
5. Release: slice 1 in 0.4; slice 2 in 0.5. The roadmap is updated.
6. The image field in the `ToolServerVersion` spec: yes, digest-pinned only, recorded as the second stated exception.
7. The kind name `RegistryApproval`: kept.

The independent design review of 2026-12-27 asked for fixes before acceptance; they are in this text: the shared-identity rule, a retire that binds the version, version strings never reused, profiles pinned by hash, the deny list, narrowing that never hard-stops, the ADR 0031 switches, one object per version with the size arithmetic, the `Lapsed` state, a specified hash, gateway costs, the limits of one Git hub repository, and a smaller slice 1.

## Evidence

Read for the survey of 2026-12-27. Every row is a summary of that survey and was not read again for this record. Vendor products change often and the AWS and Microsoft items are previews; read the page again before quoting a line.

| Source | What it supports |
|---|---|
| AWS Agent Registry in Bedrock AgentCore, <https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/registry.html> | A private catalog of MCP servers, tools, agents and skills; an approval workflow with publisher and curator roles; deprecation; hybrid search; its own MCP endpoint; visibility by IAM or JWT. Preview since April 2026. Not shown: whether an author-is-not-approver rule is enforced |
| AWS Well-Architected agentic AI lens, <https://docs.aws.amazon.com/wellarchitected/latest/agentic-ai-lens/agentops04-bp01.html> | A tool registry named as a best practice |
| AgentCore Gateway (same documentation set) | One MCP endpoint with semantic tool search |
| Microsoft Foundry toolbox, <https://learn.microsoft.com/azure/foundry/agents/concepts/toolbox-overview> | A curated, versioned tool set behind one MCP endpoint; central credential injection; a `tool_search` tool |
| Microsoft Foundry private tool catalog, <https://learn.microsoft.com/azure/foundry/agents/how-to/private-tool-catalog> | A private tool catalog backed by Azure API Center; preview |
| Entra Agent ID registry convergence, <https://learn.microsoft.com/entra/agent-id/agent-registry-convergence> | Microsoft's agent registry is converging under Agent 365 and Entra Agent ID |
| Google Agent Registry, <https://docs.cloud.google.com/agent-registry/overview> | Agents, MCP servers, tools and skills; auto-registration; the Agent Gateway reads the registry at run time. Release status not recorded by the survey |
| Databricks managed MCP, <https://docs.databricks.com/aws/en/agents/mcp-tools/managed-mcp> | External MCP servers as Unity Catalog securables |
| Official MCP Registry, <https://modelcontextprotocol.io/registry/about> | Public metadata only, no private servers; organisations are told to run their own registry with the same API |
| ToolHive registry server, <https://github.com/stacklok/toolhive-registry-server> | Apache-2.0; MCP Registry API v0.1; sources include Kubernetes; visibility by OIDC claims; PostgreSQL. Maturity not stated |
| agentregistry editions, <https://docs.solo.io/agentregistry/latest/about/oss-enterprise/> | The open edition has a catalog and a command-line tool; approval and access control are Enterprise only |
| Docker MCP Catalog, <https://docs.docker.com/ai/mcp-catalog-and-toolkit/catalog/> and <https://www.docker.com/blog/private-mcp-catalogs-oci-composable-enterprise-ai/> | An organisation builds or forks a catalog and ships it as an OCI artifact; the gateway can be limited to that catalog. Custom catalogs are marked Beta |
| GitHub Copilot MCP policy, <https://docs.github.com/en/copilot/how-tos/administer-copilot/manage-mcp-usage/restrict-based-on-registry> and <https://docs.github.com/en/copilot/how-tos/administer-copilot/manage-mcp-usage/configure-enterprise-allowlist> | An enterprise registry URL setting (public preview, not the recommended method) and an allowlist of MCP servers in managed settings (recommended) |

Two GitOps settings named in section 3, read on 2026-12-28: Argo CD's per-resource annotation `argocd.argoproj.io/sync-options: Prune=false` (<https://argo-cd.readthedocs.io/en/stable/user-guide/sync-options/>), and Flux's label or annotation `kustomize.toolkit.fluxcd.io/prune: disabled` (<https://fluxcd.io/flux/components/kustomize/kustomizations/>).

What these sources do not show: how any of these products performs at scale, how their approval is enforced inside their gateways, or whether their registry APIs are compatible with each other. No claim about those is made here.

## Not checked

- The CRD rules (`self == oldSelf` on a version's spec, the name rule, the sum of tools) and the guard expressions are standard Kubernetes features, but their cost and behaviour on our CRDs are *unverified* until `make test-guard` and `make test-apiserver` run them.
- Whether Helm's `toJson` and Go's `encoding/json` give the same bytes for every seeded spec (numbers and escaping in particular) is *unverified* until the chart test runs.
- Whether `helm.sh/resource-policy: keep` and the guard together let every upgrade and `helm uninstall` finish on the Helm version we pin is *unverified* until the chart test runs.
- Mixing chart-seeded and team servers in one gateway: the spike of Amendment 1 did not try it (see the amendment, point 5).
- Whether the tool gateway reloads its objects quickly enough for a retirement to reach every gateway in the measured time, and its memory per pod.
- Whether a ResourceQuota object count on these kinds works as expected on the clusters we target.
- The MCP Registry API version and the `server.json` schema must be read again before the import tool is built.
- The default grace period of 14 days (slice 2) is a choice, not a measured need.
- All vendor facts in "Evidence" must be read again before they are quoted.

## Amendment 1 (2026-12-28), the tool gateway objects, from the spike of issue #431

The spike ran on a kind cluster in CI (run 52161735687, 76 checks, 0 failed; the first run, 52160171466, failed three checks because the spike had not made the signing keys readable, which is a fault of the spike). The record is [registry-slice1-gateway-spike](https://github.com/openagentix/openagentix/blob/main/docs/diary/features/registry-slice1-gateway-spike.md). It confirms sections 4 and 6 and changes five points. Everything below is for ToolHive operator 0.67.1 and one remote server; it is *unverified* beyond that.

1. **The controller needs rights on NetworkPolicies.** The tools namespace denies ingress by default, so each controller-made gateway needs a NetworkPolicy of its own, named like the gateway and selecting only its pods. The controller gets create, patch and delete on `networkpolicies` in the tools namespace, and the output guard allows only ingress, the derived name and a pod selector of exactly that gateway's labels. Section 4's list of kinds gains this one. Whom the policy admits is decided in the slice (the agent runtime and the A2A gate, as the chart does for its own gateways).
2. **Seven objects come from the controller, four from the operator.** Group, auth config (`type: unauthenticated`), entry, gateway, ServiceAccount, RoleBinding and NetworkPolicy; the operator makes the Deployment, Service, ConfigMap and a session Secret. The controller makes one group for each gateway, never the chart's group. It sets the gateway object as owner of its other objects, so a retirement is one delete. The gateway must set `spec.serviceAccount`; without it the operator makes a Role of its own that reads Secrets. The output guard refuses a gateway without it, a `podTemplateSpec`, and an account that is not its own.
3. **One shared Role stays.** A Role per gateway with `resourceNames` is refused for the controller, as section 4 said. `bind` on the one Role by `resourceNames` works, and a RoleBinding to any other Role is refused.
4. **The guard checks the shape of a credential Secret's name, not its hash.** CEL cannot compute `sha256`, so the binding of the name to the origin is a rule of the controller and its tests. The sentence in "Security" that the guard allows only the derived name for each entry means: only a name that matches the pattern.
5. **Tool names carry the entry's name.** With the chart's prefix format the agent sees `<entry name>_<tool>`, and the entry name has a hash. A clean name needs `conflictResolution: manual` with renames, which the spike did not try. The slice must decide this before a console page shows tool names. Mixed profiles: the spike did not combine chart-seeded and team servers in one gateway. An entry can point at a seeded server's proxy, but the policy of a proxy in `mcp.serversNamespace` names its allowed gateways one by one. The fallback stays: slice 1 refuses a profile version that mixes seeded and team servers, with a sentence.

The chart's own gateways, their backends, uids, restarts and group were unchanged while the controller's objects existed and after their delete. The signing keys of the API server must be readable by the gateway (the chart's `anonymousKeys` setting does this for container agents); the registry's install check must name it.

## Amendment 2 (2026-12-28), what building the kinds and the guard decided, issue #432

The five kinds, their schemas, the admission guard, the Roles and the chart switch of slice 1 are built (pull request #439), with the controller not yet acting on them. These points record what the build decided where this record left a choice. Where a point differs from an earlier sentence, this amendment is the one that holds.

1. **One platform namespace.** In slice 1 the platform namespace is the controller's namespace. More than one platform namespace is a later value.
2. **`subject.hash` is refused, not only unused, on a `Deprecated` or `Retired` approval.** Those decisions name the version object, whatever its content. An `Approved` decision must carry the hash.
3. **Items have required fields.** A `ToolServer` and a `ToolProfile` require `description` and `owner.team`. `spec.sharing` is refused, even when it is empty.
4. **The guard holds no approval-mode logic.** It cannot read the author of another object, so the modes `self` and `two-person` are checks of the controller (issue #433). The chart refuses the mode `policy` until release 0.5. This replaces the sentence in section 3 that says the guard gets the modes rendered in. The guard still checks what one object says about itself: the user in `publishedBy` and `approver.user`, who may write `approver.platform` and `source.image`, the key lists, and the delete rule.
5. **Append-only, and what protects the delete.** A version and an approval cannot be changed, by a rule of the schema and by the guard. The schema rule stays when the registry switch is turned off or the chart is removed, because the CRDs and the objects are kept. Protection against a delete is the guard's alone: with the switch off or the chart removed, whoever has the rights can delete the kept objects, and deleting a registry CRD (a cluster administrator) removes its objects. The Limits section names this.
6. **`toolProfileRef` is a field of `AgentDefinition` whenever the control plane is on.** The CRD gains the optional field and one rule (set at most one of `toolProfile` and `toolProfileRef`). The default render, with the control plane off, is unchanged. Until the controller acts on the field, every runtime refuses it with the sentence "not available yet".
7. **`status.controller` is an open object of at most 32 keys** until the controller work (issue #433) defines its fields.
8. **Three Roles for people:** publisher, approver and viewer, per served namespace, bound to nobody and carrying no aggregation label.
9. **The registry needs both tool namespace switches** of ADR 0031 (`mcp.virtual.ownServiceAccounts` and `mcp.serversNamespace`). The chart refuses it otherwise.
10. **Version strings that start with `chart-` are reserved** to the platform approver identities of the policy, in the platform namespace, for the seeding of section 6. The guard refuses them from anyone else.
11. **A secret shape in an approval's `reason` is refused by the guard.** It uses the same shapes the platform already scans for in definitions (`secretShapes` in `policy.go`, from `memory-expiry.sh`), as RE2 patterns. A cheap check for a literal that starts a shape comes before each pattern, so a pattern runs only when its literal is present. A test compares the rendered patterns with the ones in `policy.go`. Measured on the Kubernetes CEL code, an approval with an ordinary reason of the longest allowed length costs under 5,000 units, and the costliest reason found (every literal present) under 15,000; the API server allows 10,000,000. The checks are linear in the length of the reason, and the reason is at most 1,024 characters. The controller still checks the reason fields it writes.
12. **Hand-over to the controller work (issue #433) and the seeding work (issue #434):**
    - Labels and annotations on registry objects carry no trust. Anyone who may write the object may set them.
    - Seeding checks that the hash suffix of a `chart-` version equals the hash of the content.
    - While a namespace is terminating, no version in it is served, gets new use or is kept running (Amendment 6, point 8).
    - A version's item must exist in the same namespace; if not, the condition says `ReferenceNotFound`.
    - The controller acts only on status values it wrote itself in the current run of its checks; a status value it finds is recomputed, never trusted.
    - `generateName` is allowed on a `RegistryApproval` only (not on items or versions, whose names carry meaning). Approvals the controller makes arrive with the mode `policy`.

Limits added: the delete protection is the guard's alone (point 5); a namespace deleted and made again frees its names; the cost figures above are measured on the Kubernetes CEL code offline, on objects at the schema maximum, not on an API server and not on a cluster under load (the API server test in CI shows only that the policies are accepted and refuse what they should).

## Amendment 3 (2026-12-28), hardening after review of the decision logic, issue #433

The decision logic of slice 1 (pull request #445) was reviewed by a separate reader before merge. These points record what it decided. Where a point replaces an earlier sentence, it names the section.

1. **Nothing remembered is ever a reason for a yes.** The caller may pass what it counted as approved before (`Known`), keyed by kind, name and content hash. It changes only the name of a state (`Lapsed` instead of `Draft`) and its sentence. No decision reads it.
   - A `Deprecated` version needs a counting `Approved` approval of the matching hash now. A `Deprecated` approval on a version without one leaves it `Draft` or `Lapsed`.
   - The served version is the newest one with a counting approval now (`Approved` or `Deprecated`). A `Lapsed` version is never served, never the fallback after a retirement and never an acceptable pin for a new use.
   - A new use of a `Lapsed` version has the same outcome as a new use of a `Draft` one (`AwaitingApproval`, with the way forward named); the reason code may say `Lapsed`. What the caller remembers changes names and sentences, never an outcome; a test compares the outcomes with and without it.
   - A `Lapsed` or `Draft` version can only be kept: an agent that already runs exactly that version (name and hash) keeps it unless it is `Retired` or blocked. The same holds for a profile version that pins a server version without a counting approval: agents that run it keep it, and a new agent gets `AwaitingApproval` with the way forward named.
   - This updates the state table in section 4 for `Lapsed`, and the fallback after a `Retired` version in section 5: the fallback is the newest version with a counting approval now.
   - Hand-over to the controller work: what an agent runs must come from objects the controller itself rendered, never from a status field. Keep never creates a gateway from nothing; it only refrains from removing one.
2. **Forward only, and a stop first.** While the reference is unchanged, an unpinned agent moves only to a newer version that can be newly used. It moves back only when its own version must stop (`Retired` or blocked); then it moves to the version the profile serves now, or stops. Otherwise it keeps what it runs. A changed reference that may be used gets what a new agent with that reference would get, which can be an older version (for example a change from a pin on 5 to no pin, when the profile serves 4). A changed reference that may not be used keeps the previous version (`PreviousGenerationRunning`) while what runs need not stop. A stop that is known from the running version itself is decided before anything else, and nothing else can delay it: not another version, not the running hash, not what the caller remembers, not the namespaces of another version. When the running version's own pins cannot be read (their namespace is not loaded) and no stop is known from what can be read, the answer is `Unknown` and nothing is changed. `Resolve` has three steps for this: whether what runs must stop, what a new use or a move would get, and one place that combines the two.
3. **Unknown is not a refusal.** A missing cache entry gives the outcome `Unknown` (do nothing, try again), not `Refused`. A missing item object keeps what runs and refuses new use with `ReferenceNotFound`. A profile version that pins a server version in a namespace that is not loaded is `Unknown` too: the input says which namespaces are loaded, and an absent object in a loaded namespace stays `ReferenceNotFound`. A stop never waits for a hash: a version that is retired or blocked stops whatever hash the caller gives, and only a version that need not stop is compared by hash (a missing hash is `Unknown`, a wrong one is `HashMismatch`).
4. **Caps.** The cap of 500 versions counts only versions with a counting approval, so drafts never push an approved version out. The search for `Retired` approvals and deny list hits looks at all approvals of a version, and a malformed approval never takes a place. The cap of 64 applies to judging `Approved` approvals only.
5. **Origins in normal form.** A deny list entry and a source origin are compared as lower case, no trailing dot, no userinfo, IP addresses in canonical form (a part with a leading zero is refused, not rewritten; IPv4-mapped IPv6 is read as IPv4), the port as a number with the scheme default removed. A source whose origin cannot be put in normal form is blocked (fail closed). The package has its own normaliser, because the catalog's egress code answers a different question (whether a name is inside a platform namespace). It adds no dependency, so a host with a non-ASCII letter or a `%` is refused in slice 1. Every byte is checked for ASCII before the name is lower-cased. A deny list entry that has no normal form can never match, so `InvalidDenyEntries` returns such entries with a reason each, and the evaluation result carries them: such an entry must be refused when the policy is loaded. That is a duty of the controller work and the chart. Until then the evaluation reports the entries (`PolicyProblems`) and keeps working with the valid ones.
6. **A change of mode.** This replaces the sentence in section 4, "How a mode applies", that an accepted approval is never revoked by a later mode change. The logic always judges by the mode it is given. A namespace's mode entry may carry a date: an approval is judged under `self` instead of the stricter mode only when both the approval and the version it names have a creation time and were created before that date (a zero time means the stricter mode). A date in the future means `self` until that date. Without a date, the stricter mode applies to every approval: versions become `Lapsed`, what runs keeps running, and new use waits with the reason and the way forward. `status.evaluatedMode` is information only. The chart value for the date arrives with the controller work.
7. **Seeded versions.** This replaces the line in Amendment 2, point 12, that seeding checks the suffix. Trust comes from the seed list of full hashes and from `chart-` being reserved to platform identities. An empty or missing seed list fails closed: no `chart-` version is served. The suffix is a name only (the first 8 hex digits of the v1 hash of the spec without its top-level `version`); the logic does not check it.
8. **Identities.** In `two-person`, any name that starts with `system:` is a shared identity, as well as the listed ones. An empty platform namespace name matches no namespace. A platform approval counts only in the platform namespace; a break-glass approval in a team namespace does not count in slice 1.
9. **Kept as before.** Deprecating a never-approved version leaves it a draft. Ties are broken by creation time, then natural version order, then name (and for duplicate names, by content, so the output never depends on input order). An unknown mode is read as `two-person`.

10. **A version that cannot be judged is neither a wait nor a target.** When what runs must stop and the reference is unchanged and unpinned, the agent moves to the version the profile serves now: the newest one that counts and whose server pins are all fine. A deprecated one is allowed and is marked not current, with the code `Deprecated`. If there is none, the agent stops. A pinned agent never moves: it stops. A version that cannot be judged (it pins a server version in a namespace that is not loaded) is not that version. With a changed reference the agent gets what a new agent with that reference would get, and otherwise stops. For a new agent the rule of point 3 stays: no older version while a newer one cannot be judged (`Unknown`).

Two more points. A spec is read strictly: keys are case sensitive and an unknown key is refused, so the fields the logic reads are the fields the hash covers; a spec that fails this is blocked. The tool set of a server version is built once per version, not once per pin, so the cost of a profile grows with its size and not with the square of it.

Limit: the date in point 6 is an input of the logic only. No chart value sets it yet.

Duties of the controller work (issue #433 part 2):
- What an agent runs (the profile, the version and the content hash) is read only from objects the controller wrote and the output guard protects, never from a status field. If there is no such object, the agent is new.
- An object that is gone is passed as absent (`Exists` false). A cache that is not ready is passed as not loaded. The two are different answers.
- No resolution runs before the cache of approvals and the cache of the platform namespace are in sync: a missing `Retired` approval cannot be seen by the logic.
- Deny list entries without a normal form are refused at load. The refusal is a hard refusal of the whole policy, not a warning, because an invalid entry blocks nothing.
- The strict spec shapes stay equal to the CRD schemas (a test compares them).
- The decision input cannot say "this version object is gone", only "not in the cache", so an agent whose version object was deleted stays `Unknown`. The controller work must tell the two apart.
- The evaluation runs for the items that changed, not for the whole namespace on every pass.

## Amendment 4 (2026-12-28), the registry status controller, issue #433 part 2a

Part 2a makes the controller call the decision logic for the registry objects themselves and write their status. It has no effect on agents: it does not resolve `toolProfileRef` (it stays refused as "not available yet"), it does not call `Resolve` and it renders no tool gateway object. Part 2b does that. These points record what part 2a decided where this record left a choice or a name open.

1. **Chart values, and the policy file.** `controlPlane.policy.registry` gains the values section 3 already named and the chart lacked, and one new one:
   - `gitOpsIdentities` (a list of user names, empty by default).
   - `blocked.digests` and `blocked.origins` (lists, empty by default): the platform deny list of section 3.
   - `approval.namespaces.<namespace>.strictFrom`: the date of Amendment 3, point 6. It is a date such as `"2027-01-15"` (UTC) or an RFC 3339 time, optional.
   With the registry on, the policy file the controller reads has a `registry` block: `platformNamespace`, `namespaces`, `approval`, the three identity lists and `blocked`. With the registry off the block is absent and the file, and so the whole default render, is what it was. The controller starts no registry watch without the block.
2. **An invalid deny list entry is a hard refusal.** This is the duty of Amendment 3, point 5. Only `http` and `https` origins can match a source (a remote URL is `http` or `https` by its schema, and an image source has no origin), so an origin with another scheme is refused too. The chart refuses at render, naming the entry: an origin must be `http://` or `https://`, a plain ASCII host, an optional port from 1 to 65535, no wildcard, no path and no user name, and an IPv4 host must be four plain parts from 0 to 255 with no leading zero; a digest is `sha256:` and 64 lower case hex characters. The controller is the authority: when it loads the policy it runs `InvalidDenyEntries` on the origins, the scheme rule and the same digest rule, and it exits with a message that names the list and the entry (`registry.blocked.origins entry "..."`), as it does for `inClusterDestinations`. It also refuses an origin with a path, query, fragment or user name, which the logic would read down to its origin and so widen without saying so, and what only it can see: a host name with a bad label and an impossible `strictFrom` date. It is never a warning, because an entry that cannot match blocks nothing. A controller built by hand is held to the same checks. If the evaluation still reports a policy problem at run time, that is a bug: the controller logs it and writes no status for that item. `http://host` does not block `https://host`: list both.
3. **The platform namespace is always served.** The controller reads it before it judges any other namespace, so it gets its Role there whether or not `controlPlane.registry.namespaces` lists it. This replaces "the controller's namespace only" for an empty list: an empty list still means that namespace, a non-empty list gets it added.
4. **The date compares creation times.** Under Amendment 3, point 6, an approval is judged under `self` if both it and its version were created before the date. Each object has its own creation time, so nothing changes when the date passes and the controller needs no timer for it.
5. **What status shows.** Per kind:
   - `ToolServerVersion` and `ToolProfileVersion`: `Accepted`, `hash`, `state`, `approvals` (the approvals that apply), and for a server version `reachable: unknown`. The reason a version is in its state goes under `status.controller` (`stateCode`, `stateMessage`, `decidedBy`): it is private, not a contract.
   - `ToolServer`: `Ready`, the counts per state and `usedBy.profiles`. `ToolProfile`: `Ready` and `servedVersion` (what the logic would serve).
   - `RegistryApproval`: `Accepted`, and `evaluatedMode` and `approvedVia` when it counts. `evaluatedMode` is the mode of the last evaluation that counted the approval, information only (Amendment 3, point 6).
   - A `ToolServer` is `Ready=True` when a version can be served: its promise asks for a gateway report only where the gateway can report, and it cannot yet. A `ToolProfile`'s promise needs a rendered tool gateway that reports ready, so while nothing renders one, a profile with a version to serve is `Ready=Unknown` with reason `GatewayUnknown`. It is never `True` in part 2a.
   - Not set in part 2a: the `Synced` conditions, `credentialSecret`, `gateway`, the agent-side `tools`, and a count of agents (`usedBy.agents` is 0 because no agent can name a registry item yet).
   - The reason tables of the API gained the reasons the logic can return for these conditions (`PolicyViolation` and `NotConsidered` for an approval; `AllRetired`, `ReferenceNotFound`, `HashMismatch`, `PolicyViolation`, `Lapsed` and `Unknown` for a profile). A reason that is not in the table is logged as a bug and replaced by the kind's catch-all reason.
6. **Per item, not per namespace.** The unit of evaluation is one item with its versions and the approvals that name them. An approval names the item of its subject, a version names its item, and a change of a server version names the profiles whose versions pin it (an index kept in memory). A policy change is a restart, so it evaluates everything once. The cost of one event is one evaluation of one item plus the profiles that pin a changed server version. No evaluation runs for a namespace before its five caches and the five caches of the platform namespace are in sync. Its evaluation passes a namespace that is not ready as not loaded, and an object that is gone from a loaded namespace is a different answer (the duty of Amendment 3 about "this version object is gone"). `Lookup` gives the same two answers for part 2b to call; part 2a itself does not call it.
7. **What it does not know.** In part 2a it does not read Namespace objects (no cluster-wide right), so it cannot see that a namespace is terminating: `NamespaceTerminating` is not reported in part 2a (see Amendment 6, point 6, which adds one read of one Namespace by name and the first cluster-scoped rule). The decision logic is given no seed list, so no `chart-` version is served until the seeding work (issue #434) passes one.

8. **A status valid by construction.** Every status the controller builds is valid against the CRD schema, because the API server refuses a whole patch for one field over a limit and a refused patch hides every later change. `status.approvals` is cut to the 64 of the schema: the approval that decided the state, every `Retired`, every `Deprecated`, then the newest `Approved`; the number left out is in `status.controller.approvalsLeftOut` (private, no new schema field). A condition message is cut to 1,024 characters. When the API server refuses a status as invalid anyway, the controller does not send it again: it writes the smallest valid status (one condition of status `Unknown` and reason `Unknown`, no state, hash, approval, version or served value), logs once with the name only, and tries the full status again when the object is evaluated next. The reason `Unknown` was added to the tables of `ToolServer` Ready and of the Accepted condition of the three other kinds for this. A failed write is retried after the backoff with one pending retry for each object.
9. **A cache that cannot be refilled, or whose watch does not deliver, is not in sync.** A failed list or re-list, and a failed watch (a start that fails, an error event, a broken stream, a `410`), mark the caches of that kind in that namespace not in sync at once, and nothing is evaluated from the namespace until a list has succeeded and the watch after it is open; a watch that ends cleanly (the server's timeout) keeps the namespace in sync and starts again from the last version; the wait before the next list after a failed watch is the backoff, then twice and three times the backoff for failures in a row, also after a `410` (only a `410` on a watch that worked for longer than one backoff is followed by a list at once); a watch that has been open for five minutes is closed and opened again from the last version without a list, so a stream that delivers nothing is bounded; a failure in the platform namespace stops every namespace, as before its first pass. A later good list drops what was deleted meanwhile and starts a full pass. Lists are paged by 500 (section 7). The bound of a list is the quota of the kind and a tenth and 100 more, not the 10,000 of the shared list helper, so a namespace within its quota can always be listed. A namespace that is not in sync is shown in the `/readyz` text (a line for each namespace, status stays 200: one team namespace does not take the controller out), and in the log once for each change of state. There is no metrics endpoint in the controller to hold a gauge.
10. **A quota for each served namespace.** With the registry on, the chart renders a `ResourceQuota` named `openagentix-registry` in every served namespace with `count/toolservers.openagentix.io`, `count/toolserverversions.openagentix.io`, `count/toolprofiles.openagentix.io`, `count/toolprofileversions.openagentix.io` and `count/registryapprovals.openagentix.io`. The values are `controlPlane.registry.quota.toolServers` (1,000), `toolServerVersions` (10,000), `toolProfiles` (2,000), `toolProfileVersions` (10,000) and `registryApprovals` (50,000): the targets of section 7 (the item counts follow from "1,000 servers" and "2,000 profiles"; the quota applies to each namespace, so one namespace may hold the cluster's whole target). They reach the controller in the policy file under `registry.quota`. A full quota means no new object of that kind can be created, a `Retired` approval included: the operator raises the number, or a break-glass identity deletes what is not needed. The platform deny list still works. With the registry off no quota is rendered. A quota that was just created refuses a create of a counted kind for up to a few minutes ("status unknown for quota") until the API server has counted; the apiserver job of CI refused the first creates after the quota was applied in this way, and it now waits for the count (up to 400 seconds).
11. **Modes.** Only `self` and `two-person` are accepted in the chart and in the controller, an empty value included, and `policy` is refused with its own message.
12. **Limits.** (Changed by Amendment 6, point 6: the controller now reads one Namespace by name.) In part 2a the controller does not read Namespace objects, so it does not know that a namespace is being deleted: a version whose approvals are deleted with the namespace shows `Lapsed`, not `Draft` with `NamespaceTerminating`. Part 2b must handle this before any state can go from a stop back to a yes (a `Retired` approval deleted first would otherwise let a version return to `Approved` for a moment). A namespace taken out of `controlPlane.registry.namespaces` keeps its last status, because the controller has no rights there any more. A namespace that is not in sync is not evaluated and keeps its last status until the lists work again; it is shown in `/readyz` and in the log. `gitOpsIdentities` did what a test pinned in mode `two-person`: the same listed identity on both sides was `SelfApproval`, two different listed identities counted (`approvedVia: GitOps`), and one listed with one that is not was `SharedIdentity`. Amendment 5 changes the first case: one listed `system:` applier on both sides now counts.

Limits: the memory of the caches at the targets of section 7 is not measured; the cache keeps the spec and the status of every object as bytes, and the chart's memory limit for the controller may need to grow. There is one watch per kind per served namespace (250 at 50 namespaces). Status writes are paced at 50 a second. The offline tests show the logic, the caches and the writes against a fake API server; nothing is proven on a cluster.

## Amendment 5 (2026-12-28), one listed GitOps applier may publish and approve, issue #430

Status: Accepted (2026-12-28). Decided by the coordinator under the maintainer's delegation. The maintainer can overturn it.

**The rule.** In mode `two-person`, an `Approved` approval whose `approver.user` equals the version's `publishedBy` is accepted, with `approvedVia: GitOps`, only when that identity is listed in `gitOpsIdentities` and its name starts with `system:`. In every other case it stays `SelfApproval`. A person listed on both sides is `SelfApproval`. A `system:` identity that is not listed is `SelfApproval`. Nothing else changes: two different identities keep the rules of section 3 (`SharedIdentity` unless both are listed, `approvedVia: GitOps` when two listed identities count, no `approvedVia` for two persons). Mode `self`, `Deprecated` and `Retired` decisions, platform approvals and the admission guard are as before.

**Why.** Section 3, "GitOps", says: "When Argo CD or Flux apply objects, the requesting user is the applier's ServiceAccount, for publish and for approve." It also says that for a version whose publisher and approver are both listed, the controller accepts the approval and the status says `approvedVia: GitOps`, "which means the cluster did not see two people". One applier ServiceAccount on both sides is the normal GitOps case (the Argo CD application controller, Flux by default). Amendment 4, point 12, recorded that the code refused it as `SelfApproval`, so the opt-in did nothing for a team with one applier, and its agents would wait for an approval that can never count. An agent must not be stuck waiting for an approval that cannot come. The code now follows section 3.

**What the operator accepts by listing an applier.** Anyone who can act as that ServiceAccount, or who can merge into the Git source it applies, can publish and approve a version. The separation of duties then lives in the Git review, as it does for platform approvals. The status says `approvedVia: GitOps`, so a reader can see that the cluster did not see two people. The accepted approval carries the message "the cluster saw one applier identity, not two people". The message for two listed appliers still says "the cluster saw two applier identities, not two people". The list is empty by default and the opt-in is the operator's.

**Which appliers can be listed.** An entry of the form `system:serviceaccount:<namespace>:<name>` whose namespace is a served registry namespace (the platform namespace included) is refused, by the chart at render and by the controller at start. A person can act as a ServiceAccount in several ways, for example: run a pod with it, change a workload that runs with it, open a shell in a pod that runs with it, make a token for it (`create` on `serviceaccounts/token`), read a token Secret of it, or impersonate it (a right that is often given for the whole cluster). In a team namespace that is often the whole team, so such an entry would let one team member publish and approve alone. The check knows only the served registry namespaces. A ServiceAccount in another namespace that a team controls, such as its application namespace, passes the check and is as unsafe: list only an applier in a namespace the platform team alone controls (the Argo CD or Flux namespace). A limit follows: a Flux setup whose reconciler ServiceAccount lives in the team's own namespace, and an Argo CD setup whose sync impersonates a ServiceAccount of the team's namespace, cannot use this path.

**What stays refused.** A person, listed or not, approving their own version. A `system:` identity that is not listed approving what it published. A listed identity on one side and an unlisted one on the other (`SharedIdentity`). The admission guard is unchanged: it still requires `publishedBy` and `approver.user` to equal the requesting user.

Limits: tested offline only (the decision logic and the controller against a fake API server). Not proven on a cluster with Argo CD or Flux.

## Amendment 6 (2026-12-28), inputs for resolution, issue #433 part 2b, first pull request

Status: Accepted (2026-12-28). Decided by the coordinator under the maintainer's delegation. The maintainer can overturn it.

Part 2b lets agents get their tools through the registry. This is its first pull request. It adds what resolution needs as input and hardens the decision logic. It has no effect on agents: `toolProfileRef` is still refused as "not available yet", `Resolve` is still called by no controller, and nothing is rendered. These points record what it decided where this record left a choice open or named a value that no code had.

1. **The order of checks in `Resolve`.** A reference is checked in this order, and the first failure is the answer: the namespace is a served registry namespace; the policy allow-list admits it; the profile is in the cache; the item exists; and then the version rules of section 3b. The first two need only the reference, never the item. So for a reference to a namespace that is not served, or that the allow-list does not admit, the outcome, the code and the message are the same whether the item exists or not and whether it is in the cache or not. An agent can then not learn from an answer whether an item exists in a namespace it may not use. This replaces the order in section 5 ("the target exists; it is in a served namespace; ...") for the code and for the order of the sentences, and it fixes a case that never got an answer: a namespace that is not served has no cache, so its profile stayed `Unknown` for ever instead of being refused. The property holds for a new agent and for a changed reference. For an unchanged reference the version an agent runs is read from the item, so the item must be loaded (`Unknown` otherwise), as before.

2. **A running version whose object is gone.** `ResolveInput.RunningGone` is set by the caller when the version object an agent runs is gone from a cache that is loaded (`Lookup` says `Absent`). It is not set for "not in the cache": that stays `Unknown`, as Amendment 3 says. When it is set, the running version is one that must stop, because it can no longer be checked for a retirement. The reason code is `ReferenceNotFound` (no new code: the object it names does not exist). Decision D10 of Amendment 3 then applies, unchanged: an unchanged, unpinned reference moves to the version the profile serves now, if a new agent could use it; otherwise the agent's profile tools stop. A pinned agent never moves. A changed reference gets what a new agent with that reference gets. The stop is decided from the flag alone, before anything else, as every stop is.

3. **The origin allow-list for remote servers.** Section 5 named the value and section 3c the check; no code had either. Now:
   - **Value:** `controlPlane.policy.registry.allowedRemoteOrigins`, a list, default `[]`. It reaches the policy file as `registry.allowedRemoteOrigins`. Each entry is an origin in the normal form of the deny list: the same function checks both lists, so they cannot differ. The chart refuses at render the entries that a simple shape rule can check (a scheme, a host, a port, a plain IPv4 form, an empty label, a last label that looks like a number) and names them. The controller is the authority: it refuses to start on any entry that has no normal form (a hard refusal, as for the deny list), also one that the chart's shape rule lets through.
   - **Rule:** a remote `ToolServerVersion` counts only when its normalised origin equals an entry. A source whose origin has no normal form is already blocked (Amendment 3, point 5). `https` is accepted anywhere. `http` is accepted only for a host inside the cluster. ADR 0026 A7 and `mcp.egress.allow` decide "inside" for endpoints by a render check on the URL of an endpoint and name no rule for a general host, so this record defines it narrowly: a host that has at least one label and ends in `.svc` or `.svc.cluster.local`. An `http` entry for any other host is refused when the policy is loaded, because it could never count.
   - **Effect:** a version whose origin is not listed cannot count as approved, whatever its approvals, under every version string and item name. It is shown the way the deny list is shown: the version is blocked (`blocked`, `BlockedBy` says `origin allow-list`), it is not served, it is not a valid pin, and the item and profile reasons follow `Blocked`. Its own reason on the `Accepted` condition of a `ToolServerVersion` is the new code `OriginNotAllowed`, and the message names the origin and the value to set (`controlPlane.policy.registry.allowedRemoteOrigins`). The deny list wins: a version on both lists says `Blocked`.
   - **Default:** `[]` means no remote server counts until the operator lists its origin. With the registry off nothing changes.
   - **Image-sourced versions** are not touched.
   - **Consequence, stated:** like the deny list, this stops use, so removing an origin from the list stops what already uses that origin. Section 3b, rule 7 names only `Retired` and the deny list as causes of a stop; the origin allow-list is a third one, because a remote origin is outside the platform and the operator's list is the only record that it may be reached. An operator who wants to refuse only new use does not have a way in this slice.
   - **Seeded items:** a seeded remote item (section 6) is a remote source like any other here. How the chart's own endpoints relate to this list is for the seeding work (issue #434) to decide; this pull request gives them no exception.

4. **A profile that mixes seeded and team servers.** Amendment 1, point 5 kept the fallback: slice 1 refuses a profile version that mixes seeded and team servers. Now a `ToolProfileVersion` in a team namespace that pins a server version whose version string starts with `chart-` cannot be used by a new agent. The answer is a refusal (`PolicyViolation`) whose sentence says that a profile in a team namespace cannot pin a chart-managed server version and that this is not available yet. It is a refusal of new use, not a stop: a retired, blocked or hash-mismatched pin still stops first, as before, and nothing that runs is changed. A profile in the platform namespace is not affected. The guard is not changed: the check is the logic's.

5. **Three calls on the status controller.** They exist for the callers of part 2b and have no caller yet.
   - `Profile(ns, name)` evaluates one profile item on demand from the caches and answers with the result and a presence (`NotLoaded`, `Present`, `Absent`). It answers `NotLoaded` unless the caches of that namespace and of the platform namespace are in sync. It evaluates the profile and, fresh from the caches, the server versions the profile pins; it reads no result that waits in the queue, so it is never staler than the caches. Within one state of the caches the same item gives the same pointer, so a caller whose referenced profile and running profile are the same item passes one result to both inputs of `Resolve` (duty 2 of Amendment 3 and the sentence of Amendment 4, point 6). A cache change anywhere makes the next call evaluate again. Cost: one item and the server versions it pins.
   - `OnChange(f)` registers a function that is called with the key of a profile item after the evaluated result of that item has changed, not on every event. The first evaluation after the start counts as a change. The functions run on the evaluation goroutine and must not block.
   - `Served(ns)` says whether a namespace is served.
   - Nothing about seeds or held versions is passed into the evaluation yet.

6. **The Namespace phase, and the first cluster-scoped rule.** Amendment 4, points 7 and 12, left open that the controller cannot see that a namespace is terminating, so that a version whose approvals are deleted with the namespace shows `Lapsed`, and a `Retired` approval deleted first could let a version go back to `Approved`.
   - **The read.** `Terminating(ctx, ns)` makes one `GET /api/v1/namespaces/<ns>` by name, with no resource version. It never lists and never watches Namespaces. A namespace that is gone (`404`) counts as terminating. An error is unknown, never "not terminating".
   - **When an answer counts.** The controller keeps, for each served namespace, a count of the objects its caches lose: a deletion event, an object that a new list no longer has, and an object that begins to be deleted. The count goes up under the same lock that guards the caches. An answer is stamped with the count as it was just before its `GET` began, and a copy of the caches is stamped with the count at the moment it is made. An answer "not terminating" counts for an evaluation only when it was read after the last deletion in that copy: its stamp is not lower than the stamp of the copy. The reason: the deletion of a namespace sets its deletion timestamp before any object in it is deleted, and a `GET` by name without a resource version is a consistent read, so a read made after a deletion was seen cannot miss that the namespace is terminating. No clock takes part in an answer "not terminating". An answer "terminating" and an error are kept for 10 seconds for each namespace (the clock is injected for tests), because they only ever say no.
   - **Every evaluation knows the phase.** An evaluation takes the answer that counts for its copy of the caches, with no request when one is kept, and else one `GET` (callers that arrive during a read share it only if it counts for their own copy). It then runs the logic once. The cost: one `GET` for each served namespace after a start, then none until a deletion is seen in that namespace; after a deletion, one `GET` for each run of deletions that evaluations fall between (at most one for each deletion); while a namespace is terminating or cannot be read, at most one in 10 seconds.
   - **A namespace whose phase was never read is not evaluated.** Until the phase of a served namespace has been read with success once in this process, the namespace is not ready, as when its caches are not in sync: nothing is evaluated from it and no status is written, `Profile` and `Lookup` answer "not loaded", and `/readyz` names it with the words "phase not read" (not as a cache problem, so a missing ClusterRole shows). The first read is made after the lists of that namespace and is tried again after the backoff. If it is the platform namespace, no namespace is evaluated, as for its caches. After the first good read, a phase that cannot be read is passed to the logic as unknown and evaluations go on (a new `Retired` approval is still written, and the memory holds).
   - **What the logic does with it.** Two inputs of the logic hold a stop: `ItemInput.Stopped` (versions the caller saw `Retired` or `Deprecated` in this run, by kind, name and hash, with the state) and `Namespace.TerminatingUnknown` (the phase could not be read). The memory only ever says no: the result with it permits no more than the result without it (served version, new use, keep running). While the namespace is terminating or its phase is unknown, a version seen `Retired` whose `Retired` approval is gone stays `Retired` (code `Retired`, no approval named). A version seen `Deprecated` is held only when the approvals alone would make it `Approved`: it is then `Deprecated` again, which gives no new use. In every other case the decision without the memory stands (a version with no counting approval is not made `Deprecated` by the memory). When the answer counts and the namespace is not terminating, the logic follows the approvals: a break-glass deletion of a `Retired` approval is an authority (section 3) and a logged act, so the state may go back to what the approvals say. When the namespace is known to be terminating, point 8 applies first.
   - **The same rule in `Profile`.** It uses the same evaluation. It makes no request. It uses a kept answer only when that answer counts for its own copy of the caches by the rule above, and else the phase is unknown for that call, which can only hold a stop. So it never returns a result that the status path would hold back for the same state of the caches, and the status path never lifts a stop that it holds. A test runs both on the same state for a set of scenes and compares the states.
   - **When the memory is dropped.** A version leaves the memory of stops (or goes down from `Retired` to `Deprecated`) only in an evaluation that had an answer "not terminating" that counts for its own copy of the caches: the approvals that are left then decide. A deleted version object leaves it too. The memory is lost on a restart; point 8 covers a namespace that is being deleted, and the memory matters only while the phase is unknown.
   - **RBAC, and why a ClusterRole.** A Namespace is cluster-scoped, and a Role cannot grant a right on it. The chart renders, only with the registry on, one ClusterRole `openagentix-registry-namespaces` with the verb `get` on `namespaces` and `resourceNames` set to the served list (the platform namespace included), and one ClusterRoleBinding to the controller's ServiceAccount. No `list`, no `watch`, no other resource, no Secret. This is the first cluster-scoped rule of the registry. Amendment 4 and the chart so far had namespaced Roles only; this replaces that for this one rule. The apiserver job of CI checks it with `kubectl auth can-i`: `get` on a served namespace yes, on another no, `list` no.

7. **`allowedProfiles` with the registry on.** Section 5 gave the form `namespace/name` and `namespace/*`. The chart check of `controlPlane.policy.allowedProfiles` accepted only names of `mcp.profiles` and `*`. With the registry on it also accepts `namespace/name` and `namespace/*` where `namespace` is a served registry namespace and `name` is an item name (a DNS label of at most 40 characters). The item need not exist: a team publishes it later. A bare name still has to be an `mcp.profiles` name, and it means the platform namespace, as section 5 says. With the registry off the check is what it was, and a `namespace/name` entry is refused as before.

8. **A namespace that is known to be terminating serves nothing.** When the phase of a served namespace is known to be terminating (a read that counts says so, or `404`), no version in it is served, gets new use, or is kept running by an agent. The state is `Draft` with the reason `NamespaceTerminating` (the state and reason of section 3 for a terminating namespace; no new state), and the message says the namespace is being deleted. A `Retired` version stays `Retired` (it is a stop already, and is not relabelled). Reason: the objects of a namespace that is being deleted are going away, what is left of its approvals is not a full record, and the deletion of a namespace cannot be undone. This also covers a restart on a namespace whose `Retired` approval is already gone, because the memory of stops is empty after a restart. `Resolve` gives a running agent in such a namespace a stop (`Refused`, code `NamespaceTerminating`), never a move to another version of the same item. A profile version never permits more than a server version it pins: when a pinned server version does not permit keep running (it is retired, blocked by the deny list or the origin allow-list, or in a namespace that is being deleted), the profile version is stopped too, with the reason of the server version, and a pinned server version that only waits (a draft or a lapsed one) is not a stop. A pin to a server version that is not loaded stays unknown. A pin counts for new use when the server version is `Approved` or `Deprecated` (Amendment 3, point 1). For pins this stands in place of rule 5 of section 3b, which refuses a new reference to a deprecated version: a profile version that pins a deprecated server version can still be used by a new agent. When the phase is unknown (a read failed after the first good one), evaluation goes on and the memory of point 6 holds. If the platform namespace is the one being deleted, the same rule applies to it (the install is being removed): nothing in it is served, and the team namespaces are judged by their own phase.

Reason codes added: `OriginNotAllowed` (the `Accepted` condition of a `ToolServerVersion`, and the version states of the logic). No status field and no condition type is added. The `ToolProfileVersion` and `ToolProfile` reasons for a server version blocked by the origin allow-list stay `Blocked`; their texts say "platform policy" and not only "deny list".

Public contracts that change: the value `controlPlane.policy.registry.allowedRemoteOrigins` (new, default `[]`); the form of `controlPlane.policy.allowedProfiles` entries with the registry on; one ClusterRole and one ClusterRoleBinding with the registry on; the reason `OriginNotAllowed`; the policy file key `registry.allowedRemoteOrigins`; the states of the versions of a terminating namespace (point 8).

Limits:
- Tested offline only (the decision logic, the controller against a fake API server, the chart render, the guard). The cluster rule is checked in CI by the apiserver job and not on a cluster here.
- A proxy that ends every watch cleanly and sends no event keeps a namespace reported in sync, as Amendment 4 says; nothing here bounds it.
- The memory of the caches at the targets of section 7 is not measured. This pull request adds, for each profile item the controller has evaluated, a hash of its result for the change hook, and kept `Profile` answers for the present state of the caches only, at most 512 and at most 10 seconds each.
- The 422 fallback of Amendment 4, point 8, is not proven on a real API server.
- The memory of a seen stop does not survive a restart. A namespace is not evaluated until its phase has been read, and a namespace known to be terminating serves nothing (point 8), so a restart on a namespace that is being deleted shows no version as approved. A restart in the time a phase cannot be read is covered by the first-read rule only.
- Whoever can delete the registry's resource definitions, or holds a break-glass identity, can remove approvals without a namespace being deleted. That is an authority of the cluster administrator and is outside this rule.
- A hostname written in a way the normaliser refuses (a non-ASCII letter, a `%`) cannot be listed in `allowedRemoteOrigins`; write it as punycode.

## Amendment 7 (2026-12-29), tool gateways rendered by the controller, issue #433 part 2b, second pull request

Status: Accepted (2026-12-29). Decided by the coordinator under the maintainer's delegation. The maintainer can overturn it.

This pull request makes the controller render one tool gateway for each served team `ToolProfileVersion` in the tools namespace, behind the tools adapter. No agent uses them yet: `toolProfileRef` is still refused as "not available yet" and the third pull request changes that. With the registry off nothing changes and the default render is byte-identical. These points record what was decided where section 4, section 7 and Amendment 1 left a choice open.

1. **Which versions get a gateway.** For each profile item of a served team namespace the controller renders:
   - the version the profile would serve if no cap or wait held anything back (the newest version that has a counting approval, is accepted, is not blocked and whose pins all hold), and
   - the version the profile serves now, while it is a different version (make before break: the old gateway stays until the new one reports ready), and
   - later, the versions that agents keep (none in this pull request; the set is defined so that the third pull request only adds to it).
   No other version has a gateway. A version that is retired, blocked, lapsed, a draft, gone, or in a namespace that is being deleted has none, and none is made again. The set is recomputed from the decision logic at every pass, never from what exists: a gateway that an operator removed by hand for a retired version stays removed, because nothing asks for it. Versions whose string starts with `chart-` and items of the platform namespace that come from the chart are not rendered here (the chart renders their gateways, section 6). A profile version with `codeMode: true` is not rendered yet: it is held with the sentence that says so (a limit).
2. **The seven objects, and their names.** Amendment 1, point 2 stands. Names are derived and fit a DNS label:
   - gateway, group, ServiceAccount, RoleBinding and NetworkPolicy: `tp-<profile name cut to 20 characters>-<first 16 hex of the sha256 of the namespace, the profile and the version>`;
   - entry: `ts-<server item name cut to 20>-<first 16 hex of the sha256 of the gateway name, the server namespace and the server version object name>`, and its auth config `<entry>-noauth`;
   - the credential Secret name is `toolserver.<namespace>.<name>.<16 hex of sha256 of the origin>` (section 4; it had 8 hex before this pull request), where the origin is the normal form of Amendment 3, point 5, so the name is the same in the status and in the entry. A short hash here would let a team choose a URL whose Secret name is the name of a credential that the operator made for another origin.
   - **The hash.** Each part is written as its length, a colon, the part and a semicolon, so no two lists of parts give the same input, whatever characters the parts hold (a test checks pairs that a plain join with a slash would merge). The name has 16 hex (64 bits). The first version had 8 hex (32 bits): an independent review found two version strings that gave two teams one gateway name in seconds, and the controller wrote over the first team's gateway. The limit comes from the longest derived name. The gateway is `tp-` (3) + the profile cut to 20 + `-` (1) + 16 hex = 40 characters at most. The Service that the upstream makes for a gateway is `vmcp-` and the name: 45. An entry is `ts-` + 20 + `-` + 16 = 40 and its auth config `-noauth` 47. All are under 63, the limit of a label value and a host name. With 20 hex they would be 44, 49 and 51, which still fit; 16 was kept because the pod name is the deployment name with two suffixes of 10 and 5 characters and a dash each, 17 in all, and 45 + 17 = 62 is the last value under 63 (this assumes that the upstream names its deployment `vmcp-<name>`; it is unverified). With 64 bits a collision needs about 4 billion names, far above the caps; the name is still never trusted (point 10).
   Every object carries the labels `app.kubernetes.io/managed-by: openagentix-control-plane` and `openagentix.io/registry-gateway: <gateway name>`. The gateway carries the annotations `openagentix.io/registry-namespace`, `openagentix.io/registry-profile`, `openagentix.io/registry-version` (the version string) and `openagentix.io/registry-hash` (the hash of the profile version), and one more, `openagentix.io/registry-render`, the seal: the first 16 hex of the hash of the rendered objects. The controller writes the seal last, after the six other objects were written, so the seal says that all seven exist as rendered. It compares it with a fresh render at each pass and writes again only when it differs or is missing, so an unchanged, complete gateway costs no write. The six other objects carry the three annotations of the registry namespace, profile and version too, so that every object says which profile version it was made for (point 10). The third pull request reads the four registry annotations from the rendered runtime object's link; they carry no trust for anyone else (Amendment 2, point 12). The other six objects have the gateway as owner (set after the gateway exists, with its uid), so one delete of the gateway removes all seven.
3. **What a gateway says.**
   - The audience of its incoming token is the gateway name. The names of two identities differ unless 64 bits of a hash are equal, so a token for one gateway is useless at another. If two identities ever did get one name, the second is not rendered (point 10), so the two never share a gateway and a token.
   - Its incoming auth uses the chart's shared identity settings (`mcp.virtual.incomingAuth.oidc.name`); the registry needs `mcp.virtual.incomingAuth.type: oidc` and the chart refuses it otherwise. Its authorization is an allow list: `call_tool` for each tool of the version and `list_tools`.
   - Tool names stay `<entry name>_<tool>` in this slice (Amendment 1, point 5; the maintainer's call). Clean names come before a console page shows them. `status.tools` on the profile version lists these agent-side names.
   - `allowPrivateEndpoint` is set on an entry only when the URL's host is inside the cluster (ends in `.svc` or `.svc.cluster.local`, Amendment 6, point 3) and its origin is in `allowedRemoteOrigins`. Any wider use would open the cluster network to a team's URL. The guard checks the host part of the URL.
   - Audit is on with request and response data off, whatever the observability values say.
4. **Served moves only after ready.** The controller passes `Held` (an input of the decision logic) for a version that must not be served yet:
   - by a cap: a version that has no gateway, when the count in its namespace is `controlPlane.registry.maxGatewaysPerNamespace` (default 20) or the count in the cluster is `controlPlane.registry.maxGateways` (default 200). The count is of the controller's own gateways, read from the cache of its label selector. A gateway that exists is never removed by a cap. The profile shows `NotRendered` and the message names the cap and the value;
   - by readiness: a version is served only when the gateway controller has said that its gateway is ready, except the version that is served already. A first version waits too: the profile says `NotRendered` with the sentence that the version is served once its gateway is ready. So a new version never replaces a working one before it works, and nothing is served on a guess.
   Ready is read from the gateway's own status (Ready is True, the status is not older than the spec, and every entry is a discovered backend that is ready), from the object the controller already has in its cache. No request is made to read it. A status older than the spec, or one the code cannot read, is `Unknown`, never a guess. `ToolProfile` `Ready` is `True` when the served version's gateway is ready, `False` with `GatewayNotReady` (the served version's gateway stopped being ready) or `NotRendered` (a cap, a name collision, a render that is refused, or a version that waits for its gateway), and `Unknown` with `GatewayUnknown` otherwise. `status.reachable` of a server version is `true` when every gateway that holds it reports its entry ready, `false` when one reports it not ready, and `unknown` otherwise (no gateway, or no report). `ToolServer` `Ready` does not use it yet (a limit).
   How the hold is built (as implemented): the status controller has a switch (`GatewayGate`, on when the catalog has the gateway settings). With it on, a profile version other than the version served now is held unless the gateway facts say its gateway is ready. The version served now is the one the profile served when it was last evaluated in this process, and, in a process that has not evaluated it yet (a restart), the one its stored `status.servedVersion` says. So the hold does not depend on the order of two loops or on what the process remembers: the status controller never serves a new version before the reconciler has reported it ready, and after a restart, while the caches of gateways are not in sync, every other version is held and the served version and its gateway stay. The reconciler keeps the gateway of the served version until the new one is ready and served (it is in the wanted set as long as it is served). Unverified on a cluster: the order of events after a restart of a real controller (the offline test restarts both loops over a fake API server).
   When a gateway is removed or a cap is raised, up to 20 profile items that were held back by a cap are queued again, so a freed place is used without a scan of all profiles. More than 20 waiting items are picked up by their own next event or at the next start.
5. **Status fields.** The controller fills `status.gateway` and `status.tools` of a profile version that has a gateway, and `credentialSecret` of a server version that declares a credential (always, from its spec, not from any gateway). The Secret is the operator's: the controller cannot tell whether it exists (`unknown`), as section 4 says.
6. **RBAC.** Rendered only with the registry on.
   - The controller's Role in the tools namespace: `create`, `patch` and `delete` on the four ToolHive kinds the controller writes, on ServiceAccounts, RoleBindings and NetworkPolicies; `get` on `virtualmcpservers` (it reads the uid of the gateway it wrote), and `list` and `watch` on the seven kinds (its caches). Every list and watch in the code carries the label selector of the controller, so the code keeps its own objects and no other in memory. RBAC cannot say that: it cannot limit a list by label, so the Role lets the controller list and watch all seven kinds in the tools namespace, the chart's own ServiceAccounts, RoleBindings and auth configs included (there is still no Secret); `bind` on `roles` with `resourceNames` set to the one Role. No `escalate`, no other verb, and nothing on Secrets. Its code has no type that can name a Secret: the only resources it can write are the seven, and a test sends it a Secret and a request for it never leaves the process.
   - The Role `openagentix-registry-gateway`: the rules of `oa.toolServerAccount` (ADR 0031) with no rule on Secrets, shared by every gateway (Amendment 1, point 3). Limit of the Role: it grants `update` and `patch` on `virtualmcpservers/status` without `resourceNames`, so the Role alone lets each gateway account write the status of every other gateway, and the controller reads readiness from that status. A Role for each gateway would close it, and the controller must not create Roles. Point 12 closes it with an admission policy.
7. **The output guard.** A new policy `openagentix-control-plane-guard-registry-gateway`, with its binding, judges the controller's writes of the seven kinds. It is a closed allowlist at every level: each map of each object lists the keys it may hold, each list of maps does the same for its items, and a key that is not listed is refused, whatever its value. A test walks a valid object of each kind and adds one unlisted key at every map and every list item, so a level added later cannot be left open. Values that could do harm are pinned. It refuses:
   - a gateway with no `spec.serviceAccount`, or one that is not its own name, a `podTemplateSpec`, a key that is not listed at any depth of `spec` (the only keys under `config` are `aggregation` and `audit`: no `compositeTools`, no `codeMode`, no second `incomingAuth`), a group that is not its own name (and a `groupRef` with any key but `name`), auth other than the chart's shared config with the gateway name as audience (`oidcConfigRef` holds `name` and `audience` only, `authzConfig` holds `type` and `inline` only, `inline` holds `policies` only), outgoing auth other than `source: discovered` (no `backends`, no `default`), a `serviceType` other than `ClusterIP`, a `telemetryConfigRef`, an `aggregation` with a conflict resolution other than `prefix`, a tool visibility other than `deny`, a tool filter whose name is not a plain tool name, and an `audit` that copies request or response data;
   - a name that does not match its kind's pattern, anywhere, and an object in another namespace;
   - an entry with a plaintext header, a key that is not listed at any depth, a group that is not a gateway name, an auth config that is not its own `-noauth`, a header Secret whose name does not match the pattern `toolserver.<namespace>.<name>.<16 hex>`, and `allowPrivateEndpoint` on a URL whose host is not inside the cluster;
   - an auth config that is not `unauthenticated`;
   - a ServiceAccount with a field of its own (secrets, pull secrets, token settings);
   - a RoleBinding with a subject other than the ServiceAccount of its own name in the tools namespace, a key that is not listed in the subject or the `roleRef`, or a `roleRef` other than the Role `openagentix-registry-gateway`;
   - a NetworkPolicy that is not ingress only on the pods of its own gateway, or that admits more than the two peers of the chart's own gateway policy (the egress proxy of the agent sandboxes and the kagent controller; the chart renders them into the policy and into the catalog);
   - an owner reference that is not the gateway of the same name;
   - a finalizer that is not the upstream's own (`toolhive.stacklok.dev/...`, on its own kinds only) and an annotation that is not one of the registry ones (the upstream's own `toolhive.stacklok.dev/...` on its kinds are allowed, so that the next write of the controller is not refused after the upstream added one);
   - an update that changes a label or the registry namespace, profile or version of an object, or that takes an object that does not carry the two labels already (so an object of someone else cannot be adopted, and an object cannot be given to another profile version);
   - a delete of an object that does not carry the registry label, or whose name does not match.
   Values are pinned and required keys must be present (round 2): the audit block is required, `enabled` must be true and the two copy switches false, the upstream defaults `detectApplicationErrors` (true), `maxDataSize` (1024) and `maxDelegationDepth` (10) are allowed with those values only, the aggregation needs at least one tool entry with at least one filter name, an allow statement for `call_tool` must name one tool and only `list_tools` may be unscoped (a blanket permit is refused), the group description is exactly the sentence the renderer writes from the identity annotations, the `apiGroup` of a RoleBinding subject is absent or empty and that of the `roleRef` is `rbac.authorization.k8s.io`, and every scalar has its type checked. A generated test takes every leaf of the renderer's own output (a golden file of the control plane) and checks that removing it, changing its type or changing its value is refused, unless the leaf is on a short list in the test: the fields the API server sets, the values a team chooses (URL, header name, secret key, tool names) and the identity values that CEL cannot bind to the name.
   The guard checks the shape of the Secret name and not its hash (Amendment 1, point 4): the binding of the name to the origin is the controller's rule and its tests. The guard cannot compare the annotations of a child with those of its gateway (it reads one object): the controller does (point 10), and an update cannot change them.
   The two other guards step aside, by a match condition, only for a request that the gateway guard judges: the exact resource (never a subresource), in the tools namespace, on an object that carries the controller's two labels. Every other request stays under the other guards, so `serviceaccounts/token` and `virtualmcpservers/status` by the controller, and an object without the labels, are still judged there (a guard test checks each of them). The first version of this pull request stepped aside by resource name alone, which left those two subresources judged by nobody. The step-aside and the gateway guard's `resourceRules` are made from one template list of (API group, resource) pairs (`oa.regGatewayKinds`), so they cannot drift. In the first round the step-aside named resources without their groups, and a labelled `networkpolicies` of `crd.projectcalico.org` was judged by no policy. A generated test now asks, for each of the seven names in eight groups and for create, update and delete, that some guard matches and that another group's resource is refused, and a second test asks that everything the others release is matched by the gateway guard.
8. **Scale.** The design holds at thousands of agents and many namespaces because nothing here grows with the number of agents:
   - The work queue is keyed by profile item `(namespace, profile)`, each key at most once, and one worker serves it. A change of one server version costs the profiles that pin it (the reverse index of part 2a), not a scan, and not an agent.
   - The controller keeps one list and watch for each of the seven kinds, all with the same label selector (`app.kubernetes.io/managed-by` and `openagentix.io/registry-gateway`, on the list and on the watch alike), so no object that is not the controller's is read into its caches. At the default caps the gateways are at most 200 objects, and the six other kinds about 6 to 40 times that (one entry and one auth config for each server of a gateway, at most 16 servers). That is a few thousand small objects and seven watches. A gateway's readiness and the presence of its children come from these caches, so a pass makes no read request. An event for an object that is not exactly the controller's (no labels, no identity annotations, or a name that is not the derived name of the identity it names) is ignored: never adopted, never written over, never deleted, and logged once.
   - A pass renders and compares. It makes a write only when the render differs from what exists, the seal is missing, a child is missing from the cache, or a gateway has to be made or removed. A pass that changes nothing makes no request, also right after a restart (a test checks it).
   - Status follows through the existing paced status writer.
   Unmeasured: the memory of the caches at the targets of section 7, the time of a rollout of 200 gateways, and the pod memory of a gateway (to be measured at 64 MiB as section 7 says).
9. **Limits.**
   - The NetworkPolicy of a gateway is rendered by the controller for each gateway (its peers come from the catalog, which the chart fills with the two peers of the chart's own gateway policy). The chart renders no NetworkPolicy for the registry gateways.
   - Cost of the guard: two numbers, measured with the Kubernetes CEL code (`hack/ci/guardtest`, which bisects to the unit). The largest object that the renderer makes (257 statements in the allow list, 16 servers with 16 tools each in the aggregation, the longest names) costs 208,935 units, the largest entry 4,250 and a network policy 750. The largest object that the guard admits is larger, because a hand-made object may use every limit at once (300 statements of 130 characters, 16 servers of 256 filters of 64 characters, annotations at their longest): it costs about 456,847 units. The test checks that one more statement or one more filter is refused, so that the object it measures is the largest. Both are inside the limit of one expression (1,000,000) and the API server's budget of 10,000,000; the bound in the test for the admitted object is 550,000, a margin of about half under the expression limit. The first version, with the closed top level only, was measured in steps and passed at 200,000. The closed guard was refused at first on a real cluster: the upstream CRD (v0.67.1, read from its source) defaults three fields of the audit block (`detectApplicationErrors` true, `maxDataSize` 1024, `maxDelegationDepth` 10) and the API server adds them before admission. The guard now allows those three with exactly those values, and a test judges the renderer's own output (a golden file of the control plane) so that the two cannot drift apart again. That bound is a measurement, not a proof for every API server version; `make test-apiserver` runs the policy on a real one in CI.
   - Nothing here is proven on a cluster until the `registry-live` job of CI is green. The offline tests run against a fake API server. The job's steps and what it did not show are in `what-works.md`.
   - Updating an existing gateway in place (a changed render) is tried only offline (the fake API server keeps the uid over a second apply, and a test checks that the children keep their owner); it was never tried on a cluster.
   - The ingress to a gateway is the union of two policies, not the two peers alone. The NetworkPolicy of the gateway lists two peers on one port. The chart's default policy of the tools namespace (`openagentix-mcp-tools-default`) admits the other pods of the tools namespaces (and `toolhive-system`) on every port, and a NetworkPolicy adds up. So a pod in the tools namespace can reach a registry gateway. What stands in its way is the gateway's own auth: it demands a token with its own name as audience. This pull request does not change the namespace default policy.
   - An object that an operator changes by hand (not deletes) in one of the six children, or in the gateway's spec, is not noticed until the render changes: the controller compares the seal, and the presence of each child, not their content. A child that is deleted by hand, or was not written when the pass failed, is written again at the next pass, also after a restart.
   - A remote credential Secret must exist in the tools namespace before the gateway can reach the server; the gateway then reports the backend not ready.
   - A remote server inside the cluster may sit behind a default-deny ingress policy. The chart's own policy for the servers namespace (ADR 0031 Amendment 1) names only the chart's gateways, so a registry gateway cannot reach such a server, and its backend is reported unhealthy. The registry adds no allowance on purpose: a team's gateway must not reach a platform server by accident. The operator adds a policy for each case. The first live run showed this, and the live script adds one for its own gateway.
   - The egress policy of the tools namespace to remote origins is not verified (ADR 0026 A7).
   - The signing keys of the API server must be readable by the gateways (the chart's `anonymousKeys` setting); the install check must name it. The live job sets it.
   - The controller acts only on the cache it has: a profile whose namespace is not loaded keeps its gateways until the caches load. A retire that arrives while the caches of that namespace are not in sync waits for them (the controller's first duty stays the same as in section 3b).
   - A gateway whose profile namespace is no longer served is removed at the next start. While the controller is down nothing is removed.
   - After a restart the served version is read from the stored status as a hint (point 13). Until the reconciler has made one full pass it keeps its place, and its gateway is kept only if it exists, so the gateway of a version that no longer exists is not made again on the strength of the hint. After a restart, a served gateway that is deleted before that first pass is not made again until the next event of the profile. A served version whose gateway is not ready or is gone stays served, and the profile says so (`GatewayNotReady`, `GatewayUnknown`).
   - A step-aside of the other guards is paired with the operations that the gateway guard matches (CREATE, UPDATE, DELETE), from one list in the chart, so an operation that the gateway guard does not judge is not released.
   - `codeMode` profile versions, chart-seeded items, agents and container agents are not part of this pull request.

10. **Identity before every write (hardening after review).** A controller that writes objects under derived names must prove whose an object is before it writes, adopts or deletes it. The rules:
    - Every object carries the registry namespace, profile and version as annotations, and the two labels. The controller takes an object into its cache only if it carries both labels, all four annotations (three on a child), and, for a gateway, a name that is the derived name of the identity it names. Anything else is ignored. In particular the controller no longer deletes a gateway that carries its label and no readable identity: nothing shows that it is the controller's.
    - Before it writes a gateway, it reads the names (point 13: the cache first, then the API server by name). If an object of the name (or of the name of any child) exists and does not carry the identity of this profile version, the controller writes nothing for the version, does not touch that object, and sets the profile version to not rendered. The profile says `NotRendered`, and the message starts with `NameCollision` and does not name the other version, so one team's status does not tell another who holds a name. It logs the collision once (`gateway_name_collision`), not at every pass. The other team's gateway, its status and its cache entry stay as they were; the cache does not let a second identity take the slot of the first.
    - The guard refuses an update that changes an identity annotation or a label, or that takes an object without the labels, so a race between the check and the write cannot give an object to another profile version either.
    - A delete goes only to a name that the cache knows as the controller's own, or (the rollback of point 13) to an object that this very pass made, by the uid the API server returned for it. A refused or failed delete is logged once and tried once: it is not retried (the rollback log line says so).
    - The same rules hold for the six other kinds, and for the Secret name of a credential (16 hex and the origin).
11. **Complete or written again (hardening after review).** A gateway is written in this order: the gateway without its seal, then the six objects it owns, then the seal. A write of a child that fails does not stop the others (a refusal does: point 13); the pass fails, the seal is not written, and the next pass (after the backoff of 10 seconds) writes the gateway again. An update writes the children first and the gateway with its seal last, so a failure leaves the old seal. The controller lists and watches the six kinds as well as the gateway, so that a child that is missing (deleted by hand, or never written) is seen at once and, after a restart, at the first list; only the missing children are written. The work of one gateway is at most seven writes, and a pass that finds nothing to do makes no request.

12. **A gateway account writes the status of its own object only (hardening after review).** The policy `openagentix-registry-gateway-status` (rendered with the registry on; the default render is unchanged) judges an update of `virtualmcpservers/status` in the tools namespace by a ServiceAccount of that namespace whose name starts with `tp-`. It refuses the write unless the account name is the name of the object. The renderer gives each gateway a ServiceAccount of the gateway's own name, so the rule is "own object only". It does not judge the controller, the operator, the chart's own gateways (their accounts have other names) or a person, so the operator and a cluster admin can still write any status, and a chart gateway's account can still write its own. What it closes is this: the status of a gateway is the readiness that the status controller reads, and before this policy one gateway pod with a leaked token could mark another team's new version ready, and so move the served version to a gateway that is not ready. Measured cost: 17 units (guard test). Executed in `hack/ci/guardtest`; a case in `hack/ci/apiserver-test.sh` runs it on a real API server in CI.
13. **Read every name first, then apply; the stored served version is a hint (hardening after review, round 3).** The label-selected cache cannot show an object that sits at a derived name without the controller's labels. A create first, as an earlier version of this point said, did not close that: the gateway and the children written before the one that failed stayed, and they referred to the foreign object (a binding to a foreign account, an entry with a foreign auth config). Also, a field that a create wrote is never removed by a later apply, so a key that a later render drops would stay for good. The rule now is one: **nothing is written for a profile version until all of its derived names are known to be free or the controller's own.**
    - *Preflight.* Before the first write of a version, and before a child that the cache does not know is written again, the controller reads each such name from the API server: a list of that kind with a `metadata.name` field selector and no label selector. This needs `list`, which the controller's Role already holds on the seven kinds, so the RBAC is not widened (`get` is granted for the gateway kind only), and no Secret is read. An object at a name that does not carry both labels and the three identity annotations of this version, for this gateway, ends the pass at once. Nothing is written for the version. The profile says `NotRendered` with `NameCollision` (no foreign name in the message), the collision is logged once, and the read is repeated at the backoff only. A try costs at most 5 + 2 x servers small reads (the gateway, group, account, binding and policy, and an auth config and an entry for each server: 37 for 16 servers) and no write. The only limit on their rate is the backoff of 10 seconds; the client has no other rate limit. A name that the cache knows as the controller's is not read again: a pass that has nothing to do still makes no request.
    - *Apply.* If all names are free or the controller's own, each object is written with server-side apply under the controller's field manager, never with a create. A field that an apply wrote goes when a later apply leaves it out; a field that a create wrote stays (`hack/ci/guardtest`, with the field manager of the Kubernetes libraries).
    - *The race.* The read and the apply are not one step. If a name is taken between them, the API server answers 409, or the guard refuses the apply: an apply over an object that does not carry the identity is an update that changes the identity (tested for each of the seven kinds in `hack/ci/guardtest`). The pass then stops, deletes what it made in this attempt (newest first, each by the uid the API server returned, with the uid as a precondition of the delete, so an object with another uid at the name is not deleted), and holds the version with `NameCollision`. Limits, with the premise that a principal other than the controller can write in the tools namespace (teams cannot): (a) an object that carries this version's labels and annotations and appears between the read and the apply is taken as the controller's own, and a rollback can delete it by the uid the apply returned; (b) a rollback delete is tried once, and if it fails the object stays (the unsealed gateway, for one) and refers to the other objects of the attempt: the log says `rollback_failed`; (c) in steady state, if a child is deleted and another object is made at its name, nothing is written over it, but the sealed gateway, its binding and its entries stay and refer to that name; (d) a 409, 403 or 422 that the controller's own render causes (a schema refusal, a guard refusing a render) is also reported as `NameCollision`, so the status wording can name a collision that is not one, and the attempt is made and removed again at each backoff. The log line carries the code.
    - *Repair reads the name and never writes over it.* A sealed gateway whose child is gone: the missing name is read first and written only if it is free or the controller's own. If the name holds an object of someone else, repair writes nothing and the version is held with `NameCollision`. Repair does not remove the rest of the gateway, and it does not roll back (limit (c) above). A child that the cache knows is applied without a read. A gateway that is relabelled by hand leaves the cache and is then an object of someone else: no write goes to it.
    - *The served version is a hint after a restart.* The served version that a restarted controller reads from the stored status is a hint. Until the reconciler has made one full pass over the profile in this process, the gateway of that version is kept only when it exists. That is all that `settled` means: one pass was made, not that the version is right. From the second pass a stale stored served version is trusted, and its gateway is made again if it is gone. Nothing is reported ready without a ready gateway, and the version must still be approved: the approvals are read by the decision logic, not by this rule. So after a restart a stale stored served version is trusted from the second pass, and its gateway is made again.
    - *What is reported while the served version's gateway is not ready or is gone.* The version stays served. The status controller holds other versions only, never the served one. While the gateway reports that it is not ready, the profile is `Ready` `False` with `GatewayNotReady`. While the gateway is gone or has not reported, the profile is `Ready` `Unknown` with `GatewayUnknown` until the gateway is made again and reports. (An earlier text said that a served version stays served only when its gateway is ready. The code never did that, and this is what it does.)
    - *Scale.* Reads happen only for a version that is written for the first time or repaired, at most seven for each try, and a taken name is tried once for each backoff (10 seconds). Nothing is scanned for each event.

Public contracts that change: the values `controlPlane.registry.maxGatewaysPerNamespace` and `controlPlane.registry.maxGateways`; the Role `openagentix-registry-gateway`; the controller's Role in the tools namespace; the policy `openagentix-control-plane-guard-registry-gateway`; the label key `openagentix.io/registry-gateway` and the annotation keys `openagentix.io/registry-{namespace,profile,version,hash,render}` (the first three on every object, the other two on the gateway); the gateway name and the credential Secret name with 16 hex; the requirement `mcp.virtual.incomingAuth.type: oidc` with the registry on; and the meaning of `status.gateway`, `status.tools` and `status.reachable`.
