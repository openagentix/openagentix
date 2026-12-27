# ADR 0033: a governed registry of tool servers, tool profiles, knowledge sources and skills

Status: Proposed
Date: 2026-12-27
Issue: https://github.com/openagentix/openagentix/issues/140 (design: should tool profiles be creatable from the console?); release tracking #67
Replaces: none. Fills in the `ToolServer`, `ToolProfile`, `KnowledgeCollection`, `KnowledgeSource` and `Skill` rows of the "Scope" table of [ADR 0007](0007-control-plane-and-agent-builder.md) and its "Skill registry" section, and changes them in the points named under "Relation to other records".

The approved tool servers, tool profiles, knowledge sources and skills of an organisation become `openagentix.io` resources in the control plane. Each version is immutable. A version is usable once a `RegistryApproval` resource approves it, and a later approval can deprecate or retire it. How a version gets approved is an **approval mode** that the platform team sets per namespace: `self` (the author may approve), `two-person` (the author may not) or `policy` (the controller approves when stated checks pass). An agent is never stuck waiting for an approval: it keeps what it resolved, and a missing approval is a clear status reason. Items are namespaced and shared to other namespaces only on purpose. The console shows the registry; Git, `kubectl` and the console write the same resources. **Nothing in this record is built.** Every statement about behaviour is a design and is *unverified* until the slices below are done.

Decided by the maintainer on 2026-12-27: the seven open questions of the first draft. The answers are written into the decision text and listed under "Decisions of the maintainer". The status stays Proposed until the pull request is merged.

## Context

### Who this is for

OpenAgentix aims to be an open, self-hosted alternative to Amazon Bedrock AgentCore, Microsoft Foundry and Google's agent platform (`docs/roadmap.md`, "Aim"). The target is an organisation with thousands of agents, many teams and many clusters. Such an organisation asks three questions about tools before it lets agents use them: which tool servers, skills and knowledge sources are approved, who approved them and when, and which agents use each one. Today the platform cannot answer any of the three from a resource.

### What the platform does today

Read on `main` on 2026-12-27.

- **The catalog is an internal file.** The chart renders `openagentix-control-plane-catalog` (key `catalog.json`) from values: models, tool profiles with their tool names, skills with digests, and the adapter sections. The controller reads it once at start; a change replaces the pod. It is documented as an internal contract that products must not read ([platform catalog](https://github.com/openagentix/openagentix/blob/main/docs/diary/reference/platform-catalog.md)).
- **Approval means a Helm upgrade.** A tool server is an entry of `mcp.servers[]` (an image) or `mcp.endpoints[]` (an MCP endpoint that already runs, ADR 0026). A profile is an entry of `mcp.profiles[]`. A skill is a digest in the top-level `skills` map. Whoever can run the installer decides. There is no owner, no lifecycle state, no record of who approved what, and no way to retire one item without a full upgrade.
- **The policy allow-lists names.** `controlPlane.policy.allowedProfiles` and `allowedSkills` list names; `"*"` means all ([platform policy](https://github.com/openagentix/openagentix/blob/main/docs/diary/reference/platform-policy.md)). A name has no namespace.
- **`AgentDefinition` refers by bare name.** `spec.toolProfile` is a string, `spec.skills` is `[{name, version}]` where `version` is the catalog's digest, and `spec.knowledge.collections` is reserved: a value is refused with "not available yet".
- **The chart renders the tool gateway objects.** `charts/openagentix/templates/mcp.yaml` renders one tool gateway per profile (ToolHive `VirtualMCPServer`) and the runtime's object that points at it. Endpoint credentials reach the tool gateway as environment values from Secret references, which the kubelet resolves (ADR 0026 A4, ADR 0031). The controller never reads a Secret (ADR 0007).
- **The controller** serves one agents namespace, uses namespaced Roles only, and is a small standard-library Go program with list and watch (ADR 0007, "Controller").
- **The console** has read-only Tools and Skills pages. Issue #140 asks whether a person may create a tool profile in the console. It names the blocker: creating one touches tool access, so it needs a resource kind and an ADR first.
- **Plans so far.** ADR 0007 planned `ToolServer`, `ToolProfile`, `KnowledgeCollection`, `KnowledgeSource` and `Skill`, and an organisation skill registry with the states `draft`, `approved`, `retired`. ADR 0013 postponed these kinds to the Backlog, by demand. The roadmap puts "registries for agents, tools and MCP servers" in release 0.5.

### What the survey found

A survey of managed platforms and open projects was made on 2026-12-27. The sources and what each supports are in "Evidence" at the end. The common pattern:

1. A **thin metadata layer**: a pointer to the server or skill, its schema or tool list, and a lifecycle state. The registry does not run the tool.
2. **Private and scoped** to an organisation, with an **approval step** (AWS names publisher and curator roles) and **deprecation**.
3. **Visibility follows identity**: what a team sees depends on who it is, not one global list.
4. **A gateway enforces it at run time**: AWS, Azure and Google each put a tool or agent gateway behind the registry.
5. **Credentials are held centrally** and injected by the gateway, not handed to the agent.
6. **Knowledge sources mostly get no catalog treatment** elsewhere. Tool servers, tools, agents and skills do.
7. Enterprises use such a registry **first for governance and allow-listing**, then for reuse. Public marketplaces are where candidates come from, not where approval happens. The official MCP Registry holds public metadata only and tells organisations to run their own registry with the same API.

Of the open projects, the ToolHive registry server (Apache-2.0) implements the MCP Registry API and can read from Kubernetes; its maturity is not stated. The open edition of Solo.io's agentregistry has a catalog and a command-line tool; approval and access control are in its Enterprise edition.

### The problem

An organisation that runs OpenAgentix cannot let a team propose a tool server, have someone else approve it, share it with some teams and not others, see who uses it, and retire it in one step. Without that, a platform team either keeps every tool decision to itself (a bottleneck at scale) or opens the chart to everyone (no governance).

## Options

| Option | What it gives | What it costs | Checked how |
|---|---|---|---|
| A. No catalog: keep chart values and the internal file | Nothing to build. One path, already tested | Every tool decision is an operator's Helm upgrade. No owner, state, history or per-team view. Issue #140 stays a dead end. Does not hold at thousands of agents and many teams | Read the chart, the catalog loader and the console on `main` |
| B. Resource kinds in the control plane are the source of truth | Same mechanism as `AgentDefinition` and `AgentAccess`: schema, admission guard, a narrow controller, status. Kubernetes RBAC, namespaces, quotas and the API audit log come for free. GitOps works per object. No new database or service. Fits rule 1 of the roadmap principles | The controller grows: caches for four more kinds, rendering of tool gateway objects, more RBAC. The approval rules must be built and tested with care. Etcd holds the metadata, so object counts and sizes need limits | Read ADR 0007, 0016 and the guard tests; the Kubernetes admission features named are standard, but the exact guard expressions are *unverified* until `make test-guard` and `make test-apiserver` run them |
| C. Adopt an open registry behind an adapter (ToolHive registry server, agentregistry) | An MCP Registry API from day one; search and a UI may come with it | A second store (PostgreSQL for the ToolHive server) and a second source of truth next to the resources, or a sync between them. Approval and access control are not in agentregistry's open edition. The ToolHive server's maturity is not stated, and adopting it before a spike breaks "adopt after proof". Upstream vocabulary would reach the spec unless wrapped | Read the projects' public pages (see "Evidence"); nothing run |
| D. A separate catalog service of our own, multi-cluster from the start | One registry for many clusters; free choice of store and API | A new service, store, backup, identity and API to secure and run before one team gets value. It duplicates Kubernetes RBAC and audit. Off the "less, finished" rule of the roadmap | Design reading only |

## Decision

### 1. Direction: resources in the control plane are the source of truth

**Option B.** The registry is a set of `openagentix.io` resource kinds, reconciled by the control plane, shown by the console. An open registry API (option C) and a multi-cluster service (option D) stay possible later, **behind an adapter, as readers or exporters of these resources, never as a second place where approval happens**. Many clusters share one registry through Git (section 7), not through a central service.

Why: it is the mechanism the platform already has and tests, it gives RBAC, namespaces, quotas and audit without new parts, and it keeps one source of truth. Its cost is a larger controller, which section 7 bounds.

### 2. Kinds and scope

#### What every registry kind has in common

- Group `openagentix.io`, version `v1alpha1`, namespaced, and the rules of [the API conventions](https://github.com/openagentix/openagentix/blob/main/docs/api-conventions.md): platform words only in the spec, `status.observedGeneration`, `status.conditions` with a documented `Ready` promise and a reason table, private data under `status.controller`, and the explicit value `unknown` for a fact the platform cannot verify.
- **Versions are immutable entries** in `spec.versions[]` (except `KnowledgeSource`, see below). An entry, once written, cannot change; a new version is a new entry. Removal rules are in section 3.
- **A lifecycle state per version**, shown in `status.versions[].state`: `Draft`, `Approved`, `Deprecated`, `Retired`. The state comes from `RegistryApproval` objects (section 3), never from the item's own spec. So the person who writes the item cannot approve it by editing it.
- **`spec.owner.team`**: a team name, informational, like the reserved label `openagentix.io/team`. It never decides access.
- **`spec.sharing`**: which other namespaces may refer to the item. Empty means only its own namespace (section 5).
- **`status.usedBy`**: counts, not lists (`profiles`, `agents`). Lists of users are a paged console query (section 7).

**Why namespaced, not cluster scoped.** A namespace is how Kubernetes gives a team its own write rights, quotas (`count/toolservers.openagentix.io` in a ResourceQuota) and a folder in Git. Deleting a team's namespace removes its items. A cluster-scoped kind would be one global list that only cluster administrators write, which is the problem we have today. The cost: a reference across namespaces needs an opt-in on both sides (section 5).

#### First slice (release 0.4): `ToolServer`, `ToolProfile`, `RegistryApproval`

**`ToolServer`**: one MCP server, either an image the platform runs or a remote endpoint that already runs.

```yaml
apiVersion: openagentix.io/v1alpha1
kind: ToolServer
metadata:
  name: osv
  namespace: openagentix-registry        # a served registry namespace (section 5)
spec:
  description: Looks up known vulnerabilities in open-source packages   # at most 512 characters
  owner: {team: security-tools}
  versions:                              # 1..16 entries; each is immutable once written
    - version: "0.2.1"                   # 1..64 characters, letters, digits, '.', '-', '+'
      publishedBy: "user:example-publisher"   # must equal the requesting user; checked by the guard
      source:                            # exactly one member
        image:
          reference: ghcr.io/example/osv-mcp@sha256:<64 hex>   # digest required; repository must match policy
          port: 8080
        # remote:
        #   url: https://mcp.example.com/mcp        # origin must match policy; https outside the cluster
        #   transport: streamable-http              # streamable-http | sse
        #   credential: {header: Authorization, key: value}   # section 4: the Secret name is derived, never written here
      tools:                             # 1..256 names the version is expected to offer
        - name: query_vulnerability
          effect: read                   # read | write | unknown; a hint for reviewers, not enforced
        - name: get_vulnerability
          effect: read
  sharing:
    namespaces: [team-a]                 # or namespaceSelector; empty = own namespace only
status:
  observedGeneration: 4
  conditions: []                         # Accepted, Ready, Synced
  versions:
    - version: "0.2.1"
      hash: "sha256:<64 hex>"            # hash of the canonical form of the entry; an approval names it
      state: Approved
      approvals: [osv-0-2-1]             # names of the RegistryApproval objects that apply
      reachable: "unknown"               # true | false | unknown, from the tool gateway's report
  usedBy: {profiles: 3, agents: 41}
  controller: {}
```

The image field is the **second stated exception** to the API convention "no image field in a spec" (the first is `spec.runtime.container.image`, ADR 0015), decided by the maintainer on 2026-12-27. It is held to the same rules: pinned by digest only (a tag is refused by the schema), and the repository must match an operator allow-list (`policy.registry.allowedImageRepositories`, empty by default). ADR 0007 already called a new server image "a supply-chain decision: digest required, operator approval". The API conventions page gains this exception in the first build pull request.

What a version does not hold: environment values, Secret mounts and settings for an image server. ADR 0026 decision C left those out of `mcp.servers[]`, and this record keeps them out. A server that needs a credential of its own waits for the per-server identity work (ADR 0031 option D, identity in 0.4).

**`ToolProfile`**: a named, versioned set of tools drawn from approved tool server versions. It is what an agent names, and so the unit of fan-out: a thousand agents on one profile are one tool gateway, not a thousand.

```yaml
apiVersion: openagentix.io/v1alpha1
kind: ToolProfile
metadata:
  name: lookup
  namespace: openagentix-registry
spec:
  description: Read-only vulnerability lookup
  owner: {team: platform}
  versions:                              # 1..32 entries; immutable
    - version: "3"
      publishedBy: "user:example-publisher"
      codeMode: false
      servers:                           # 1..16
        - toolServer: {name: osv, namespace: openagentix-registry}
          version: "0.2.1"               # an exact version; no ranges
          tools: [query_vulnerability, get_vulnerability]   # a subset of that version's tools
  sharing:
    namespaceSelector: {matchLabels: {openagentix.io/registry-consumer: "true"}}
status:
  observedGeneration: 7
  conditions: []                         # Accepted, Ready, Synced
  servedVersion: "3"                     # the newest Approved or Deprecated version, see section 3
  versions:
    - version: "3"
      hash: "sha256:<64 hex>"
      state: Approved
      approvals: [lookup-3]
      tools: [osv_query_vulnerability, osv_get_vulnerability]   # agent-side names
  usedBy: {agents: 41}
```

Exact server versions, no ranges: a range would change the tools under running agents without a review. A newer server version reaches agents only through a new profile version, which is approved like anything else.

**`RegistryApproval`**: a decision by a person about one version of one item. It is its own kind so that Kubernetes RBAC can give the right to decide to different people than the right to publish (section 3).

```yaml
apiVersion: openagentix.io/v1alpha1
kind: RegistryApproval
metadata:
  name: osv-0-2-1
  namespace: openagentix-registry        # the namespace of the item it decides on
spec:
  subject:
    kind: ToolServer                     # ToolServer | ToolProfile | Skill | KnowledgeSource
    name: osv
    version: "0.2.1"
    hash: "sha256:<64 hex>"              # copied from the item's status; binds the exact content
  state: Approved                        # Approved | Deprecated | Retired
  approver:                              # exactly one member
    user: "user:example-approver"        # must equal the requesting user; checked by the guard
    # platform: {}                       # only in a platform namespace, see section 3
    # automatic: {checks: [digestPinned, imageRepositoryAllowed, schemaValid]}   # only the controller, only in mode policy
  scope:                                 # optional: the approval counts only for referrers in these namespaces (section 3a)
    namespaces: [team-a]
  retireAfter: "2027-02-01T00:00:00Z"    # only with state Deprecated; at least the grace period after create (section 3)
  reason: "Source and image scan reviewed"   # at most 1024 characters; scanned for secret shapes
status:
  observedGeneration: 1
  conditions: []                         # Accepted
```

**Conditions.** The full table is written with the build; its promises are fixed here.

| Kind | `Ready=True` means | Reasons that make it False or Unknown |
|---|---|---|
| `ToolServer` | at least one version is `Approved` or `Deprecated`, and, where the tool gateway can report on it, the gateway reports it reachable | `AwaitingApproval` (no version approved yet; the message names the mode and who can approve), `AllRetired`, `PolicyViolation`, `NotReachable`, `ReachabilityUnknown` (Unknown) |
| `ToolProfile` | `status.servedVersion` is rendered on the tool gateway, every server version it names is `Approved` or `Deprecated`, and the gateway reports it ready | `AwaitingApproval`, `ServerNotApproved`, `ServerRetired`, `ReferenceNotShared`, `NotRendered`, `GatewayNotReady`, `GatewayUnknown` (Unknown) |
| `RegistryApproval` | (no `Ready`) `Accepted=True`: the approval is valid and counts | `SubjectNotFound`, `HashMismatch`, `SelfApproval` (mode `two-person` only), `PlatformApprovalNotAllowed`, `AutomaticNotAllowed`, `CheckFailed`, `Expired` |

Each item version also shows `status.versions[].approvalMode` (the mode of its namespace when it was evaluated) and, in mode `policy`, `status.versions[].checks[]` with `name` and `result` (`pass`, `fail` or `unknown`).

#### Second slice (release 0.5): `KnowledgeSource` and `Skill`

**`Skill`** follows ADR 0007's skill registry with the lifecycle of this record: `spec.versions[]` with an OCI reference pinned by digest (the existing skill rule), a source (Git URL and commit, or upload), `publishedBy`, and approvals. It replaces the top-level `skills` map as the source of what an agent may name. A skill runs code in the agent's sandbox, so it never resolves without an approval. Signing is a later step (ADR 0010 puts enforced provenance in the commercial line).

**`KnowledgeSource`** is the registry entry for one knowledge base collection: name, description, owner, sharing, a data class label (informational), and the collection it stands for. It is what `AgentDefinition.spec.knowledge.collections` resolves to, and what the controller turns into the per-caller collection lists of ADR 0030. Knowledge content changes all the time, so a `KnowledgeSource` has **no version list**: an approval names the hash of the spec, and a spec change that widens sharing or changes the collection needs a new approval before it applies. Ingest connectors (Git, web, object storage) are a reserved field `spec.sync`, refused with "not available yet".

ADR 0007 planned two kinds, `KnowledgeCollection` and `KnowledgeSource`. This record plans one, `KnowledgeSource`, for the registry use, because a collection and its registry entry have one owner and one lifecycle. If sync connectors later need their own lifecycle, a second kind can follow. The exact fields of both kinds of this slice come in an amendment before the slice starts; the shapes above are fixed.

#### Left out, and why

| Left out | Why |
|---|---|
| Prompts | Instructions live in `AgentDefinition.spec.instructions` and will be versioned with agent versions (roadmap 0.5, "immutable agent versions"). A prompt registry has no user asking for it here, and no managed platform in the survey makes it the core of its registry |
| Models | Model providers, routes and budgets belong to the model gateway (ADR 0008, `ModelProvider` and `ModelRoute`). A model is reached through the gateway's key, not through a tool profile, so the approval point is different |
| An agent registry beyond `AgentDefinition` | In one cluster, `AgentDefinition` and its status already are the agent registry: owner labels, endpoint, revision, effective tools. Registering agents that run elsewhere, and agent cards for discovery, are a later question with identity (0.4) and fleets (0.9) |
| A public marketplace | Approval and reuse happen inside the organisation. Public registries are a source of candidates, which the import path covers (section 8) |

### 3. Lifecycle and approval

**States.** `Draft` (published, no valid approval), `Approved`, `Deprecated` (keeps working, no new use), `Retired` (stops working). A state only moves forward: Draft, then Approved, then Deprecated, then Retired. Deprecated may be skipped.

**How a state is set.** By a `RegistryApproval` with that `state` for that subject. Approval objects are **append-only**: the guard refuses any change of `spec` after create. To deprecate, someone creates a second object with `state: Deprecated`. When several valid objects name one subject, **the most restrictive state wins** (Retired over Deprecated over Approved). So a record can never be edited into a weaker state, and the set of objects is the history.

#### Approval modes

Decided by the maintainer on 2026-12-27: approval is part of the open project, and how strict it is can be configured. The platform team sets an **approval mode per namespace**. Teams cannot set their own.

| Mode | Who approves | For whom |
|---|---|---|
| `self` | any person with the approver Role, the author included. Still a deliberate, recorded act: an approval object with the person's name | a one-person install, a small team, named namespaces where speed matters more than a second pair of eyes |
| `two-person` | a person with the approver Role who is not the author of the version | teams that need separation of author and approver. This is what the registries of the managed platforms offer (AWS names publisher and curator roles). Opt-in |
| `policy` | the controller, with no person, when every required check passes. A person may still approve an item that fails a check, under the namespace's `fallback` mode (`self` or `two-person`, default `two-person`) | namespaces with many routine items, where the checks say what a reviewer would check |

**Where the mode is set.** In the platform policy, which the platform team owns (chart values today, written into the policy ConfigMap that the chart renders; nobody edits that ConfigMap by hand; it moves into the reserved `PlatformPolicy` kind when that kind exists):

```yaml
controlPlane:
  policy:
    registry:
      approval:
        defaultMode: self                # self | two-person | policy
        gracePeriodDays: 14              # least time between a deprecation and its retireAfter
        namespaces:                      # per-namespace overrides
          payments-tools:
            mode: two-person
            approverContact: "payments platform team"   # a team or group name shown in status; never a person
          shared-tools:
            mode: policy
            fallback: two-person
            checks: [digestPinned, imageRepositoryAllowed, remoteOriginAllowed, credentialDeclared, schemaValid, serverVersionsApproved]
```

**The default is `self`**, in the chart, the quick start and a fresh install. Why: the goal is adoption, and the first person who tries the registry is usually alone. With `two-person` as the default, a one-person install could never approve anything and the registry would look broken. `self` still keeps every approval a recorded act by a named person, and the platform team raises a namespace to `two-person` or `policy` with one line of policy. The registry itself stays off by default (`controlPlane.registry.enabled: false`), so the default render does not change; the mode matters only once it is on. The chart's own seeded items use platform approvals in every mode (below). **The full demo** uses `self` as its default and sets one team namespace to `two-person` and one to `policy`, so a person can see all three.

**Changing a mode** never revokes an approval. An approval counts if it was valid under the mode in force when it was created; a stricter mode applies to new approvals only. A platform team that wants items approved again under a stricter mode deprecates or retires them. So raising a mode never stops a running agent.

**The checks of mode `policy`.** Each check reads only the item, the policy and the tool gateway's report, so each can be tested. Each gives `pass`, `fail` or `unknown`. **`unknown` counts as a fail.** A check that does not apply to the item (for example `remoteOriginAllowed` on an image server) is `pass` and says why.

| Check | Passes when | Applies to |
|---|---|---|
| `schemaValid` | the item is `Accepted=True` (schema, policy and reference checks of the controller) | all |
| `digestPinned` | the image or skill reference ends in `@sha256:` and 64 hex characters | image `ToolServer`, `Skill` |
| `imageRepositoryAllowed` | the repository matches `allowedImageRepositories` | image `ToolServer`, `Skill` |
| `remoteOriginAllowed` | the origin matches `allowedRemoteOrigins`, and is `https` outside the cluster | remote `ToolServer` |
| `credentialDeclared` | the version declares a credential (header and key). The Secret itself cannot be checked by the controller, so this check is about the declaration only | remote `ToolServer` |
| `serverVersionsApproved` | every server version the profile version names is `Approved` | `ToolProfile` |
| `noCodeMode` | the profile version has `codeMode: false` | `ToolProfile` |
| `notShared` | the item's `sharing` is empty | all, optional |
| `gatewayReportsTools` | the tool gateway reports the backend ready and lists every declared tool. Today it can report only after the item is rendered, which needs an approval or the trial lane (section 3a), so outside the trial lane it is `unknown` and fails | `ToolServer`, optional |

What the checks do not show: that a tool is safe, that its descriptions are honest, or that a remote server behaves as before. A namespace in mode `policy` accepts that the checks stand in for a person. The approval record says so: the controller creates a `RegistryApproval` with `approver: {automatic: {checks: [...]}}`, listing every check and its result, and `reason: "automatic"`. It never creates an approval when one required check is not `pass`.

**Who may do what.** Three Roles, rendered without bindings, as ADR 0007 does for agents; the operator binds them per namespace.

| Role | May | May not |
|---|---|---|
| `openagentix-registry-publisher` | create and update `ToolServer`, `ToolProfile`, later `Skill`, `KnowledgeSource` | create `RegistryApproval`; write status |
| `openagentix-registry-approver` | create `RegistryApproval`; read the items | write the items |
| `openagentix-registry-viewer` | read all registry kinds | write anything |

In mode `self` one person usually holds both the publisher and the approver Role. No Role the chart renders has `update` or `delete` on `registryapprovals`. A delete would silently undo a retirement, so it is left to cluster administrators, and deleting the namespace removes everything.

**What enforces the modes.**

1. **RBAC**: the publisher Role cannot create approvals; the approver Role cannot write items. The controller's ServiceAccount may create approvals, and the guard limits it to automatic ones.
2. **The admission guard** (a ValidatingAdmissionPolicy for all users, an allowlist of keys, executed in `make test-guard` and on a real API server in `make test-apiserver`). The modes of the namespaces are rendered into the guard literally, as ADR 0016 does with caller namespaces. In every mode:
   - a new `spec.versions[]` entry must have `publishedBy` equal to `request.userInfo.username`; an existing entry may not change (compared with `oldObject`); an entry may be removed only when `oldObject.status.versions[]` shows it `Draft` or `Retired`;
   - a `RegistryApproval` with `approver.user` must have it equal to `request.userInfo.username`, and may not be created by the controller's ServiceAccount;
   - `approver.platform` is refused outside the namespaces in `policy.registry.platformNamespaces`;
   - `approver.automatic` is accepted only from the controller's ServiceAccount and only in a namespace whose mode is `policy`;
   - `spec` may not change after create; `retireAfter` only with `state: Deprecated`;
   - the status of every registry kind may be written only by the controller's ServiceAccount.
3. **The controller**, which is the authority: an approval counts only when its subject exists in the same namespace and its `hash` equals the version's current hash. In mode `two-person` it also requires that `approver.user` is not the version's `publishedBy` (`SelfApproval`), because the guard cannot see the item while it checks the approval. In mode `policy` it re-runs the checks of an automatic approval at each pass and stops counting it if a check now fails; agents that already use the version keep it (see "Never stuck").

The guard compares only the username. Groups and extra fields of the user are not used, because the guard cannot tell how they were set.

**GitOps.** When Argo CD or Flux apply objects, the requesting user is the applier's ServiceAccount, for publish and for approve. Decided as follows:

- In a **platform namespace** (`policy.registry.platformNamespaces`, default: the controller's own namespace only), an approval may use `approver: {platform: {}}`. Only identities that may write that namespace can create it, and the operator keeps that list short. The separation of duties then lives in the Git review of the hub repository (section 7). The chart's own items use this too.
- In a **team namespace in mode `two-person`**, the operator may list applier identities in `policy.registry.gitOpsIdentities` (default empty; opt-in, decided by the maintainer on 2026-12-27). For a version whose publisher and approver are both one of those identities, the controller accepts the approval and the status says `approvedVia: GitOps`, which means the cluster did not see two people. In modes `self` and `policy` no list is needed.

**Audit of approvals.**

- The `RegistryApproval` objects themselves: who (a person as written and checked against the request, the platform, or the controller with its checks), when (`creationTimestamp`), what (`subject` with `hash`), why (`reason`). They stay until the namespace is deleted.
- The Kubernetes API audit log, where the operator has turned it on, records the request.
- The controller writes one log line per state change it acts on: kind, namespace, name, version, new state, approval object name, mode. Never the approver's username in the log (it is in the object), never a credential.
- The console shows the history of each item from the approval objects, with the mode and, for automatic approvals, the checks.
- What it is not: a tamper-evident record with retention and export for auditors. That stays in the commercial line of ADR 0010 (see "Relation to other records").

**Immutability.** A version entry cannot change after create (guard), and an approval binds the hash of the entry (controller). An image is pinned by digest. A skill is pinned by digest. **A remote server cannot be pinned**: whoever runs it can change its behaviour behind the same URL. The registry pins the URL, the transport, the credential declaration and the expected tool names, and the tool gateway's report shows which backends are ready (ADR 0007 Amendment 5). Whether tool definitions (descriptions and input schemas) changed since approval is **not detected** in this record; a check of a schema hash is open work.

#### Never stuck

Decided by the maintainer on 2026-12-27: **an agent must never be stuck waiting for an approval.** In this design that means five things, each a rule the controller follows and a test checks:

1. **A running agent keeps the version it resolved.** The controller records the resolved versions in the agent's applied revision. A new version of an item changes nothing for the agent until that version is approved and is newer than what the agent uses; a pinned agent (`toolProfile.version`) never moves on its own.
2. **A new draft never interrupts anyone.** Publishing version 4 of a profile while version 3 is approved changes nothing: version 3 stays served until version 4 is approved.
3. **A missing approval is a clear reason, never a silent wait.** A new definition that names an item with no approved version gets `Ready=False`, reason `AwaitingApproval`. The message names the item and version, the namespace's mode, the Role that can approve (`openagentix-registry-approver` in that namespace) and the `approverContact` of the policy, a team or group name, never a person. A changed definition of a running agent that now names an unapproved item keeps running its last applied revision: `Ready` stays True for `status.revision`, and a new condition `UpdatePending=True`, reason `AwaitingApproval`, says why the change is not applied. (Whether today's controller keeps the old revision when a change is refused must be read in the code before slice 1; if it does not, slice 1 makes it so.)
4. **Deprecation has a grace period.** `Deprecated` stops new use only. A deprecation may set `retireAfter`, which must be at least `gracePeriodDays` (default 14) after the deprecation is created; the controller treats the version as retired from that time on, and the users see the date in `RegistryCurrent=False`, reason `Deprecated`, from the first day.
5. **Retire is the only hard stop.** A `Retired` approval takes effect at the next pass, with no grace period, because it is the emergency stop for a tool that turns out to be harmful. Nothing else (a draft, a stricter mode, an automatic approval that no longer passes, an expired provisional approval) stops an agent that already uses a version.

**What happens to agents.**

| Item state | Agents and profiles that already use it | A new use, or a changed `AgentDefinition` or profile version |
|---|---|---|
| `Draft` | nothing resolves to a draft, except in the trial lane (section 3a) | `Ready=False` (new agent) or `UpdatePending=True` (running agent), reason `AwaitingApproval` |
| `Approved` | works | allowed |
| `Deprecated` | keeps working until `retireAfter`, if set. Each user gets `RegistryCurrent=False`, reason `Deprecated`, naming the item and the date, and the console lists them | refused: a definition whose generation changed, or a new profile version, may not name a deprecated version |
| `Retired` | **stops**. A retired server version is removed from every profile that names it at the next pass: the tool gateway no longer offers its tools. A retired profile version is no longer served; agents fall back to the newest version that is still `Approved` or `Deprecated`, or keep no tools if there is none. A retired skill is removed from the agent's next render, which restarts the agent. Agents show `ToolsAvailable=False` with the new reason `ToolRetired`, and `RegistryCurrent=False`, reason `Retired` | refused |

Retire fails closed: the controller never renders a retired version. Its speed is measured (section 7). If the controller is down, a retirement waits; an operator can still remove the tool gateway object by hand.

**Which profile version is served.** The newest version (by order in `spec.versions[]`) that is `Approved` or `Deprecated`. An agent may pin one with `toolProfile.version`; a pinned version that is retired gives the agent no profile tools and `ToolsAvailable=False`.

### 3a. Other ways to run safely without waiting for a person

| Way | What it promises | What it does not promise | Slice |
|---|---|---|---|
| **Automatic policy approval** (mode `policy`, above) | items that pass every required check are usable at once, with a record of the checks | that a checked item is safe; checks see form and source, not behaviour | 1 (release 0.4) |
| **Scoped approval**: `spec.scope.namespaces` on a `RegistryApproval` | an approver can say yes for named namespaces only (for example a team that asked for it) while others wait for a wider review. An approval with a scope counts only for referrers in those namespaces; outside them the version stays `Draft` | that the item is shared: `sharing` and the policy allow-list still apply on top | 1 (release 0.4) |
| **Trial lane**: draft items usable in sandbox namespaces | people can try a draft before approval. A namespace the platform team lists in `policy.registry.trialNamespaces` may resolve `Draft` versions. The policy refuses to list a namespace there unless its agents have no egress beyond the platform, a budget class with a low cap (ADR 0029), no knowledge source that is not itself in a trial namespace, and no `AgentAccess` caller from outside the namespace. Agents there show `status.trial: true`, and their tool gateway objects are rendered apart from the production ones | that the sandbox holds no production data: the platform can check egress, budget, knowledge and callers, not what a person types into a conversation. It also does not make a draft usable anywhere else | 2 (release 0.5) |
| **Provisional approval**: `expiresAt` on a `RegistryApproval` | an approver can let an item be used now, with a date by which someone must confirm it with a normal approval. Until then the version shows `provisional` and its expiry | a hard stop at expiry: an expired provisional approval acts like a deprecation (running users keep it and see a warning, new use is refused). Only retire stops users | 2 (release 0.5) |

In every way above, retire stays available and stops use at once.
### 4. Credentials

- **The controller never reads a Secret** (ADR 0007). This does not change.
- A remote `ToolServer` version names only the **header name and the key** of its credential: `credential: {header: Authorization, key: value}`. The Secret's name is **derived, not written**: `toolserver.<namespace>.<name>` in the tool gateway namespace of the server (today `mcp.namespace`; with ADR 0031 Amendment 1 the same rule applies to its namespace). `status.versions[].credentialSecret` shows the derived name (an opaque string).
- Why derived: a field with a free Secret name would let one team point its server at another team's Secret in the shared tool gateway namespace. With a derived name, a team can only ever name the Secret of its own item. The output guard (section "Security") checks the same rule on what the controller writes.
- **How the credential reaches the tool gateway.** The tools adapter writes the tool gateway object for the server (today an `MCPServerEntry` with a header from a Secret reference, ADR 0026 A4). The kubelet resolves the reference into an environment value of the tool gateway pod, as today. No process of the platform reads the value through the API.
- **Who creates the Secret.** The operator, or a secret sync tool the operator runs (for example External Secrets), in the tool gateway namespace. Teams cannot write that namespace. This is a bottleneck for many teams and is stated as a limit: a tool gateway namespace per team, where the team can create its own Secret, comes with tenancy (0.7), and short-lived credentials with `CredentialGrant` (issue #14, 0.4).
- **What the controller can say.** Whether the Secret exists is `unknown`: the controller cannot get a Secret without reading its data. Whether the backend works is the tool gateway's report, shown in `reachable`.
- Header names follow ADR 0026 A4 (allowed characters, the refused list, only `Authorization` for internet endpoints). No credential value appears in any spec, status, log, event or console answer.

### 5. Visibility and references

**Served namespaces.** The controller serves registry items in the namespaces the operator lists in `controlPlane.registry.namespaces` (default: the controller's namespace), with one namespaced Role each. Items elsewhere are ignored. With tenancy (0.7) and agents in more than one namespace, the list can become a namespace selector, which needs a read-only ClusterRole on the registry kinds only (slice 5).

**Sharing.** An item is visible to agents and profiles in its own namespace. `spec.sharing` adds `namespaces` (names, at most 64) or a `namespaceSelector`. Only items in namespaces listed in `policy.registry.sharingNamespaces` may share outside their own namespace (default: the platform namespaces), so a team cannot publish to the whole cluster unless the operator allows it. Who may label namespaces decides who a selector reaches; that is a cluster administrator's right in most clusters.

**References always carry a namespace.** No search path, no shadowing.

- `AgentDefinition.spec.toolProfile` becomes an object `{name, namespace, version}`; `namespace` defaults to the definition's own namespace; `version` is optional.
- `spec.skills[]` becomes `[{name, namespace, version}]`; `version` is a skill version name, no longer the catalog's digest.
- `spec.knowledge.collections[]` becomes `[{name, namespace}]` and stops being reserved in slice 3.
- `ToolProfile.spec.versions[].servers[].toolServer` is `{name, namespace}`.

A reference resolves when all of these hold, in this order, and the first failure is the reason in `violations`: the target exists; it is in a served namespace; it is in the referrer's namespace or its `sharing` includes it (`ReferenceNotShared`); the policy allow-list admits it; the version is in a state that allows the use (section 3). Changing the shape of `toolProfile` and `skills` is allowed now: the kind is `v1alpha1` and there are no installs to keep (owner, 2026-12-27).

**How today's policy maps onto it.**

| Policy key today | With the registry |
|---|---|
| `allowedProfiles` (names, `"*"`) | entries `namespace/name` or `namespace/*`; `"*"` keeps meaning every profile the definition can see. Default `[]`: none |
| `allowedSkills` | the same form |
| `requireToolProfile` | unchanged |
| (new) `registry.allowedImageRepositories` | repository prefixes an image `ToolServer` may use. Default `[]`: no image server can be approved into use |
| (new) `registry.allowedRemoteOrigins` | origins a remote `ToolServer` may name, with the rules of `mcp.egress.allow` (ADR 0026 A7). Default `[]` |
| (new) `registry.platformNamespaces`, `registry.sharingNamespaces`, `registry.gitOpsIdentities` | sections 3 and 5 |
| (new) `registry.approval.defaultMode`, `registry.approval.namespaces`, `registry.approval.gracePeriodDays` | the approval mode per namespace, its checks and the deprecation grace period (section 3). Default mode `self` |
| (new) `registry.trialNamespaces` | namespaces that may use draft items (section 3a, slice 2). Default `[]` |

The policy narrows; sharing and RBAC grant. An item must pass both, as today a definition must be in both the catalog and the policy.

### 6. The catalog file and the quick start

- With `controlPlane.registry.enabled: false` (the default), nothing changes and the chart's default render is byte-identical. The chart tests check this.
- With it on, the catalog file keeps only the platform level: adapters, namespaces, gateway URL, models, the knowledge, notify and memory sections, reserved names. `tools.<adapter>.profiles`, `chartProfiles` and `skills` leave the file. The controller builds that part of its catalog in memory from its caches of the registry kinds, and no longer needs a restart when a tool changes.
- **The chart seeds the registry.** It renders each `mcp.servers[]`, `mcp.endpoints[]`, `mcp.profiles[]` and `skills` entry as a resource in the platform namespace, with a `RegistryApproval` using `approver: {platform: {}}`. These items carry `app.kubernetes.io/managed-by: Helm`. The controller validates them, shows their status and resolves references to them, and does not render tool gateway objects for them: the chart still does, so chart agents keep working without the controller. The console marks them chart-managed and read-only, as it does chart agents. The label means this only in a platform namespace; elsewhere it is ignored.
- Items created by people (not chart-managed) get their tool gateway objects from the controller's tools adapter. This is new: the controller gains create, patch and delete on the tool gateway kinds in the tool gateway namespace, bounded by the output guard.
- **No migration.** There are no installs to move (owner, 2026-12-27). Once the registry is proven on a cluster, a later slice may remove the catalog fields for profiles and skills altogether, leaving one path; the values lists stay as the way the chart seeds the registry.
- **The quick start** (`PROFILE=quickstart`) keeps working with no key, no chat token and no extra step. With the registry on, its tool server and profile are seeded items with platform approvals, and `hack/ci/smoke.sh` gains a check that the quick start agent's profile reference resolves. Its approval mode is `self`, so a person who adds a tool to the quick start can approve it alone. Whether the quick start turns the registry on by default is decided after slice 1 is proven, not here.

### 7. Enterprise scale

**Design numbers per cluster.** These are targets the build must meet and measure, not claims.

| Object | Target per cluster |
|---|---|
| `AgentDefinition` | 10,000 |
| `ToolServer` | 1,000, up to 16 versions each |
| `ToolProfile` | 2,000, up to 32 versions each |
| `Skill` | 1,000 |
| `KnowledgeSource` | 2,000 |
| `RegistryApproval` | 50,000 |
| Served namespaces | 50 in slice 1 (one Role each); 1,000 with the selector of slice 5 |

**How it holds.**

- **Caches, not calls.** The controller keeps list-and-watch caches of the registry kinds and of definitions (paged lists of 500, watch with re-list on 410, as ADR 0007 does). Resolving a reference reads only the cache. There is **no API read per agent** and no API read on any request path of an agent.
- **Reverse indexes in memory**: server version to profile versions, profile to definitions, skill to definitions. A change finds its users without a scan.
- **Fan-out through profiles.** A change of one server version's state rewrites the tool gateway objects of the profiles that name it, not one object per agent. The tools take effect there, for every agent at once. Agent status follows: condition patches are batched and rate-limited (default 20 per second, a chart value), so 10,000 agents get their status in about eight minutes while their tools already changed.
- **Limits on size.** Every list in a spec has a `maxItems`, every string a `maxLength`. An operator can cap object counts per namespace with a ResourceQuota on the kinds.
- **Console API.** Every list route takes `limit` (default 50, at most 500) and `continue`, and filters by namespace on the server. Users of an item are a paged route; an item's answer carries counts only. No route returns all agents of an item in one answer. The console reads from a cache or from paged API lists, never one call per row.
- **Many clusters through Git.** A hub repository holds the registry objects of the organisation, with approvals for the platform namespaces, reviewed by pull request. A GitOps tool applies it to each cluster, with an overlay per cluster that chooses what applies there. Each cluster's controller resolves locally and needs nothing from the others. A central service is not needed for this, and a fleet view is a later question (0.9).
- **Replicas.** ADR 0007 runs one controller replica without leader election. At these targets a second replica with leader election is needed for availability (ADR 0024). That change comes with slice 1 or before it, and is measured with the rest.

**What must be measured, and how.** A generator creates the target numbers of objects against a real API server in a throwaway kind cluster in CI (the `oa-ci-test` pattern of `make test-apiserver`), with a fake tool gateway. It records:

| Measure | Target |
|---|---|
| Controller memory at the targets | under 512 MiB |
| API requests while 10,000 agents resolve with nothing changing | list and watch only; no get per agent (from the API server's request metrics) |
| Time from a `Retired` approval to the tool gateway objects of 1,000 affected profiles rewritten | p99 under 60 s |
| Time to the last agent status after that | under 10 minutes at the default rate |
| Console list route, one page of 500, at the targets | p95 under 500 ms |

Not covered by that test: a real tool gateway reloading 1,000 profiles, a managed cloud API server, and etcd under that load. Those need a run on a managed cluster before any claim at scale.

### 8. Import and export

- **Import.** A small command-line tool (slice 4, in `tools/`) reads a public registry entry (`server.json` in the MCP Registry schema) and writes a `ToolServer` YAML with one version, for Git or `kubectl apply`. It never writes an approval: an imported item is a `Draft` until a person approves it. It requires a digest for an image package (it refuses a tag, or resolves the digest only when asked to), maps a remote entry to `source.remote`, and refuses package types the platform cannot run as an image (for example an npm or PyPI package started by a command), with a sentence. It runs on the person's machine, not in the cluster, so the console needs no internet access.
- **Export, optional.** A read-only view of the approved, visible items in the shape of the MCP Registry API (`/v0.1/servers`), served by the console API. It comes only after per-user console login (OpenID Connect, 0.4), because what a caller may see depends on who they are. One use: developer tools that can be pointed at an organisation's registry URL (GitHub documents this for Copilot, see "Evidence") would see the same approved list as the agents. Compatibility with any client is *unverified*.
- **Open work, not decided:** a spike on the ToolHive registry server as that export, or as the reader behind it. The questions: can it read our resources (or only ToolHive's own), does it need PostgreSQL for this use, how mature is it, and does its identity filter map onto namespaces. Until the spike runs, nothing here depends on it.

### 9. Run-time discovery and tool search

Left to the tool gateway (ToolHive vMCP behind the `Tools` adapter).

- **Promised:** the registry decides which tools a profile holds; the tool gateway of that profile offers those tools and no others; an agent cannot add tools to itself at run time. If a tool search feature of the gateway is turned on later, it searches only within the profile's tools.
- **Not promised:** a search over the whole registry for agents, an MCP endpoint of the registry that agents call, semantic search quality, or that a tool is found by a search. ADR 0026 A6 keeps the gateway's tool optimizer off on profiles that list endpoint tools; this record does not change that.

## Security

This change decides who may let agents use which tools, skills and knowledge, so it is security-relevant. Each built slice needs an independent review before merge.

| Threat | Mitigation | What remains |
|---|---|---|
| A team lowers its own approval mode | The mode is in the platform policy, which only the platform team writes (chart values or Git today, `PlatformPolicy` later). Teams have no write on it. The guard has the modes rendered in literally | Whoever controls the chart values or the policy repository decides the modes |
| A publisher approves their own version in mode `two-person` | RBAC (two Roles), the guard (identity fields equal the request's user), the controller (`SelfApproval`) | A person who controls two accounts. The GitOps identities of section 3, where the cluster sees one identity by design |
| Self-approval in mode `self` | By design: allowed, recorded with the person's name. The default, so the platform team must raise a namespace that needs more | A careless approval. The record shows who made it |
| A person or a team forges an automatic approval | The guard accepts `approver.automatic` only from the controller's ServiceAccount, and only in a namespace in mode `policy` | |
| The controller approves an item it should not | It creates an automatic approval only when every required check is `pass`; `unknown` is a fail; it re-runs the checks at each pass and stops counting an approval whose checks fail now. The checks are pure functions of the item, the policy and the gateway report, each with unit tests | The checks see form and source, not behaviour. A namespace in mode `policy` accepts that |
| A draft is used outside a sandbox through the trial lane | A draft resolves only for referrers in `trialNamespaces`; the policy refuses a trial namespace that lacks the egress, budget, knowledge and caller limits; trial tool gateway objects are rendered apart | Data a person types into a trial agent. The platform cannot see that |
| A scoped approval is used outside its scope | The controller counts it only for referrers in `scope.namespaces` | |
| A forged approver or publisher name | The guard compares with `request.userInfo.username` on create | Usernames are only as good as the cluster's authentication |
| An approved version is changed afterwards | Entries are immutable (guard); approvals bind a hash (controller); images and skills by digest | A remote server can change behind its URL; tool definition changes are not detected |
| A retirement is undone or delayed | Approvals are append-only; no rendered Role may delete them; most restrictive state wins; `Retired` has no grace period | A cluster administrator can delete objects |
| One team uses another team's credential | Derived Secret names; the output guard allows only the derived name for each tool gateway entry | Every tool gateway pod of a group holds that group's header values (ADR 0026 A3). The Secret reach of tool gateway accounts is ADR 0031's subject |
| A team shares an item to the whole cluster | Only `sharingNamespaces` may share; consumers name the namespace explicitly; the policy allow-list | Whoever may label namespaces widens a selector |
| A compromised controller | Output guard, bound to its ServiceAccount, allowlist of keys: tool gateway objects only in the tool gateway namespace, only with derived names, images only by digest from allowed repositories, Secret references only by derived name, no inline credential fields; status writes on registry kinds only; on `RegistryApproval` only creates with `approver.automatic` in namespaces in mode `policy` (guard) | It can still render any approved and allowed item into any profile it writes, and approve automatically in `policy` namespaces, within those rules. The guard cannot see other objects |
| A malicious public entry | Import writes a draft only; digest required; an approval under the namespace's mode | The reviewer's judgement, or the checks in mode `policy` |
| Text in descriptions or reasons | Length limits; secret-shape scan on `reason`; the console escapes all text | Tool descriptions the server sends at run time are not part of the registry and can carry prompt injection, as today |
| Very large objects or many objects | `maxItems`, `maxLength`, ResourceQuota per namespace | Etcd load at the targets is measured, not assumed |
| The console as a relay | The console writes only registry kinds, through fixed routes (ADR 0007 rules). **It may not create approvals while every console user is one identity**; console approval waits for per-user login (0.4) | |

Defaults: the registry is off; with it on, the mode is `self`; every new policy list is empty; nothing is shared outside its namespace; no image repository, remote origin or trial namespace is allowed. Nothing new leaves the cluster: the registry makes no outbound call, and import runs on a person's machine.

## Consequences

- An organisation can let teams propose tools, approve them in the way each namespace needs, share them on purpose, see who uses them and retire them in one step, with Kubernetes RBAC and Git.
- Issue #140 gets its answer: yes, a tool profile becomes a resource that a person with the publisher Role may create, in the console too once the console writes it. It does nothing until it is approved under the namespace's mode.
- A one-person install is not blocked: mode `self` lets the author approve, and the chart's seeded items need no step at all.
- The controller becomes larger, gains write rights in the tool gateway namespace and creates approvals in mode `policy`. Its output guard and tests grow with it.
- The `AgentDefinition` fields `toolProfile` and `skills` change shape, and it gains the conditions `UpdatePending` and `RegistryCurrent`.
- The API conventions gain a second image-field exception.
- Compatibility: none needed; there are no installs (owner, 2026-12-27).

## Relation to other records

- **ADR 0007.** Fills in the planned kinds and the skill registry. Changes: one `KnowledgeSource` instead of `KnowledgeCollection` and `KnowledgeSource`; the skill states become the four states here, set by `RegistryApproval`; per-namespace visibility, which ADR 0007 listed as a later enterprise candidate for skills, is part of the community mechanism, because the multi-namespace mechanics are community in ADR 0010.
- **ADR 0010.** Decided by the maintainer on 2026-12-27: approval, in all three modes, is part of the open project. That is wider than ADR 0010's line "skill approval by one approver" in community and narrower than its line "separation of duties" in the commercial product. What stays commercial: signed provenance that is enforced, a private marketplace across tenants, approval policies with routing, escalation and response times, a quorum of several approvers, policy packs mapped to regulations, and a tamper-evident approval history with retention. ADR 0010 is not edited by this pull request. When this record is accepted, a short note at the top of ADR 0010 points here, following the rule that an accepted record is changed by a later one that says so.
- **ADR 0013.** It postponed these kinds by demand. The maintainer scheduled slice 1 for release 0.4 and slice 2 for 0.5 (see "Slices"); the roadmap says so.
- **ADR 0016.** Same mechanism (a kind, a controller, a guard executed in tests); `AgentAccess` decides who calls an agent, this record decides what an agent may use.
- **ADR 0026, 0029, 0030, 0031.** `mcp.endpoints[]` becomes a seeded `ToolServer` (ADR 0026 A9). The trial lane uses the budget classes of ADR 0029. `KnowledgeSource` feeds the per-caller collection lists of ADR 0030. Credentials keep ADR 0026 A4 and ADR 0031.

## Slices

Each slice: tests first, chart tests (default render unchanged), Go tests with `-race`, guard cases executed, an independent security review, a live proof, a diary entry and a `what-works.md` row.

1. **Release 0.4: `ToolServer`, `ToolProfile`, `RegistryApproval`, console view.** CRDs, guard, controller caches and resolution, the three approval modes with the checks of mode `policy`, scoped approval, the "never stuck" rules with `UpdatePending` and `RegistryCurrent`, deprecation with `retireAfter`, the tools adapter rendering tool gateway objects for items that are not chart-managed, chart seeding with platform approvals, the three Roles, `AgentDefinition.spec.toolProfile` as an object, a second controller replica with leader election, the console's Tools page reading the registry (read-only, with history, mode and checks). Off by default.
2. **Release 0.5: `Skill` and `KnowledgeSource`**, after an amendment with their exact fields; the trial lane; provisional approval; console writes (a draft server or profile under the publisher Role, and approval in the console once per-user console login of 0.4 exists).
3. **Later: import tool; export after console login; the ToolHive registry server spike.**
4. **With tenancy (0.7): served namespaces by selector.**

Order: tools first, because they carry the most risk (a tool acts) and the most requests (#140); skills next, because they run code; knowledge last, because ADR 0030 already isolates it per caller.

Why slice 1 moved to 0.4 (decided by the maintainer on 2026-12-27): the goal is adoption, and the platforms OpenAgentix is compared with ship a governed registry now (see "Evidence"). A platform team that evaluates OpenAgentix asks for it early.

## Proof plan

Before slice 1 is called done:

- **Offline, guard** (`make test-guard`, then `make test-apiserver`): a forged `publishedBy`; a forged `approver.user`; a changed version entry; a removed approved version; a change of an approval's `spec`; `approver.platform` outside a platform namespace; `approver.automatic` from a person (refused in every mode); `approver.automatic` from the controller in a namespace in mode `self` or `two-person` (refused); a `user` approval from the controller's ServiceAccount (refused); `retireAfter` on a state other than `Deprecated` (refused).
- **Offline, controller**: resolution order, sharing, policy, scoped approval; per mode: `self` accepts the author's approval, `two-person` refuses it (`SelfApproval`), `policy` approves only when every required check passes, **refuses when any check is `unknown`** (one test per check with the input that makes it unknown), records every check in the approval, and stops counting an automatic approval whose check fails later while running agents keep the version; a mode change keeps old approvals; the never-stuck rules (a running agent keeps its revision when its changed definition names a draft, with `UpdatePending`; a new draft version does not change the served version; `AwaitingApproval` names the mode, the Role and the contact); `retireAfter` below the grace period refused; retire removes a server from every profile at the next pass; hash mismatch; most restrictive state; fan-out counts; `unknown` values. The vocabulary test.
- **Chart**: the byte-identical default render; the default mode `self`; the seeded quick start items; the modes rendered into the guard; the exact RBAC.
- **Scale**: the generator test of section 7 in CI on a throwaway kind cluster, with the numbers recorded.
- **Live on kind with the stub model** (no paid calls): the quick start with the registry on, and no approval step needed. Then, per mode: in `self`, the author publishes and approves, and the agent becomes Ready and calls the tool; in `two-person`, a definition that names a draft shows `Ready=False`, reason `AwaitingApproval`, the author's own approval is refused, a second user approves and the agent becomes Ready; in `policy`, an item that passes the checks is approved with no person, and one with a check that is `unknown` stays a draft with the reason. A running agent keeps working while a new draft version waits. A deprecation with `retireAfter` keeps the agent until the date; a retirement removes the tool within the measured time, and the agent shows `ToolsAvailable=False`, reason `ToolRetired`. A remote server reaches its endpoint with the derived Secret. A canary credential is absent from every log, status and event.
- **Before slice 2 is done**, in addition: a definition in a namespace that is not a trial namespace cannot resolve a draft, and the policy refuses a trial namespace without the egress, budget, knowledge and caller limits; an expired provisional approval keeps running users and refuses new use.
- **A managed cloud run** (GKE or another) before any claim beyond kind.

## Limits

- Not built. No claim in the README or `what-works.md` until the proof above.
- One agents namespace until tenancy (0.7). Visibility across team namespaces is designed now and fully useful only then.
- In the default mode `self`, nobody but the author looks at an item. The platform team must raise namespaces that need more.
- The checks of mode `policy` see form and source, not what a tool does.
- Remote servers cannot be pinned; tool definition changes are not detected.
- Credentials for team servers need the operator or a secret sync in the tool gateway namespace.
- The approval history is not tamper-evident.
- In GitOps, the cluster cannot see two people; the separation is in the Git review.
- A retirement needs a running controller to take effect.

## Decisions of the maintainer

Decided on 2026-12-27, on the seven open questions of the first draft. Each is written into the text above.

1. Approval is in the open project and configurable per namespace: modes `self`, `two-person` and `policy`. An agent is never stuck waiting for an approval (section 3, "Never stuck"). Other ways to run safely without a person are in section 3a. What stays commercial is named under "Relation to other records".
2. One-person self-approval: yes, as mode `self`, which is the default.
3. GitOps applier identities for team namespaces: yes, opt-in (`policy.registry.gitOpsIdentities`, empty by default).
4. One `KnowledgeSource` kind instead of two: yes.
5. Release: slice 1 moves to 0.4; slice 2 stays in 0.5. The roadmap is updated.
6. The image field in the `ToolServer` spec: yes, digest-pinned only, recorded as the second stated exception.
7. The kind name `RegistryApproval`: kept.

## Evidence

Read for the survey of 2026-12-27. Vendor products change often and several are previews; read the page again before quoting a line. Rows marked *summary* were read by the survey and not read again for this record.

| Source | What it supports | Read |
|---|---|---|
| AWS Agent Registry in Bedrock AgentCore, <https://docs.aws.amazon.com/bedrock-agentcore/latest/devguide/registry.html> | A private, governed catalog of MCP servers, tools, agents and skills; approval with publisher and curator roles; deprecation; hybrid search; its own MCP endpoint; visibility by IAM or JWT. In preview since April 2026 | *summary* |
| AWS Well-Architected agentic AI lens, <https://docs.aws.amazon.com/wellarchitected/latest/agentic-ai-lens/agentops04-bp01.html> | A tool registry named as a best practice | *summary* |
| AgentCore Gateway (same documentation set) | One MCP endpoint with semantic tool search | *summary* |
| Azure Foundry toolbox, <https://learn.microsoft.com/azure/foundry/agents/concepts/toolbox-overview> | A curated, versioned tool set behind one MCP endpoint; central credential injection; a `tool_search` tool | *summary* |
| Azure private tool catalog, <https://learn.microsoft.com/azure/foundry/agents/how-to/private-tool-catalog> | A private tool catalog backed by Azure API Center; preview | *summary* |
| Entra Agent ID registry convergence, <https://learn.microsoft.com/entra/agent-id/agent-registry-convergence> | Microsoft's agent registry is converging under Agent 365 and Entra Agent ID | *summary* |
| Google Agent Registry, <https://docs.cloud.google.com/agent-registry/overview> | Agents, MCP servers, tools and skills; auto-registration; the Agent Gateway reads the registry at run time | *summary* |
| Databricks managed MCP, <https://docs.databricks.com/aws/en/agents/mcp-tools/managed-mcp> | External MCP servers as Unity Catalog securables | *summary* |
| Official MCP Registry, <https://modelcontextprotocol.io/registry/about> | Public metadata only, no private servers; organisations are told to run their own registry with the same API | *summary* |
| ToolHive registry server, <https://github.com/stacklok/toolhive-registry-server> | Apache-2.0; MCP Registry API v0.1; sources include Kubernetes; visibility by OIDC claims; PostgreSQL. Maturity not stated | *summary* |
| agentregistry editions, <https://docs.solo.io/agentregistry/latest/about/oss-enterprise/> | The open edition has a catalog and a command-line tool; approval and access control are Enterprise only | *summary* |
| Docker MCP Catalog, <https://docs.docker.com/ai/mcp-catalog-and-toolkit/catalog/> and <https://www.docker.com/blog/private-mcp-catalogs-oci-composable-enterprise-ai/> | An organisation builds or forks a catalog and ships it as an OCI artifact; the gateway can be limited to that catalog. Custom catalogs are marked Beta | search result summaries, 2026-12-27 |
| GitHub Copilot MCP policy, <https://docs.github.com/en/copilot/how-tos/administer-copilot/manage-mcp-usage/restrict-based-on-registry> and <https://docs.github.com/en/copilot/how-tos/administer-copilot/manage-mcp-usage/configure-enterprise-allowlist> | An enterprise registry URL setting (public preview, not the recommended method) and an allowlist of MCP servers in managed settings (recommended) | search result summaries, 2026-12-27 |

What these sources do not show: how any of these products performs at scale, how their approval is enforced inside their gateways, or whether their registry APIs are compatible with each other. No claim about those is made here.

## Not checked

- The guard expressions of section 3 (identity comparison, immutability of list entries against `oldObject`, removal by status state) are standard ValidatingAdmissionPolicy features, but their cost and behaviour on our CRDs are *unverified* until `make test-guard` and `make test-apiserver` run them.
- Whether the tool gateway (ToolHive 0.67.1) reloads many profile objects quickly enough for the retirement target is *unverified*.
- Whether a ResourceQuota object count on these kinds works as expected on the clusters we target is *unverified*.
- The MCP Registry API version and the `server.json` schema must be read again before the import tool is built.
- All vendor facts in "Evidence" must be read again before they are quoted.
- Whether today's controller keeps the last applied revision running when a changed definition is refused is not read yet. The rule "never stuck" (section 3) needs it; slice 1 reads the code first and changes it if needed.
- The default grace period of 14 days is a choice, not a measured need.
