# ADR 0007: control plane and agent builder

Status: Accepted (2026-11-25). Slices are built one at a time; results are added below as they land.

## Context

The product brief asks for an agent builder ("configure agents by providing agent config, instructions and more") and an agent control plane.

Today an agent exists only as an entry of `agents[]` in the chart values. Adding or changing one means editing values and running `install.sh` again, which also creates the agent's gateway key, registers its hash and waits. Nothing shows in one place which agents exist, whether they are healthy and what each may do.

A design study of the code and the running cluster found a second, stronger reason to act. kagent's own resources are an unguarded builder API. Anyone who may write `agents.api.kagent.dev`, `AgentTemplate` or `ModelConfig` in the `kagent` namespace can give an agent:

- the `kagent-tool-server` RemoteMCPServer, whose ServiceAccount is bound to a cluster-admin role;
- the `default-model-config`, which uses a provider key directly and so goes around the gateway's per-agent keys and budgets;
- any harness image and any EgressPolicy.

So "let users create kagent agents" is not a safe builder. The kagent UI could do exactly this, which is one reason it is closed (ADR 0006).

## Options

| | A. CLI edits values, runs `install.sh` | B. Controller watches one ConfigMap | C. kagent resources directly plus a key provisioner | D. Own resource kind plus a narrow controller |
|---|---|---|---|---|
| Effort | small | medium | small, plus many admission rules to make it safe | medium |
| Who may create agents | whoever can run the installer (cluster admin) | whoever may write that ConfigMap, all or nothing | whoever may write kagent resources, with the three problems above | whoever may write the new kind, nothing else |
| Validation | at render time only | asynchronous, one status for all | none | schema, admission policy, controller, shown in status |
| GitOps | poor | conflicts on one object | good, but keys still imperative | one YAML per agent, `Ready` condition |
| Later enterprise split | none | weak | tied to kagent's schema | new kinds in our API group |

## Decision

Option D, in four parts.

1. **A resource kind `AgentDefinition`** in the API group `openagentix.io/v1alpha1` (plural `agentdefinitions`, short name `oad`). It is not called `Agent`, because `kubectl get agent` and `kubectl wait agent/<name>` already mean kagent's kind.
2. **A controller**, `services/control-plane`, that turns one `AgentDefinition` into what an agent needs: the five kagent objects, a gateway virtual key and its registration. It writes status back and removes everything on delete.
3. **A platform policy** owned by the operator (chart values `controlPlane.policy`): which models, tool profiles, skills and egress origins a definition may use, and how many agents may exist. A definition outside the policy is refused.
4. **A web console** (Svelte) and its small API, for building agents and for seeing the platform in one place. The study recommended a command-line tool and a read-only page; the project owner asked for a studio-style web console with a builder, so the console writes. The rules that keep it from becoming a relay like the kagent UI are in "Console" below.

Everything is off by default (`controlPlane.enabled`, `console.enabled`). With both off the chart renders byte-identically to before.

The chart's `agents[]` stay as they are: rendered by Helm, keys made by `install.sh`. They are not migrated in this ADR. The console lists them next to the built ones, marked as chart-managed and read-only.

## Scope: everything is configurable through the control plane

The project owner set the target on 2026-11-25: every configuration the platform has (agents, model routing, channels and triggers, scheduled jobs, knowledge base and graph, connectors, tools, skills) must be doable from the console.

Today most of that is chart values plus imperative installer steps. A console cannot safely edit Helm values. So the rule for the whole programme is:

> Each configurable thing becomes a resource in `openagentix.io`. The control plane reconciles it into the upstream objects. The console, `kubectl` and Git all write the same resources, and nothing else.

The chart keeps installing the platform itself (operators, gateway, services, policies) and the limits inside which those resources may be used. Values lists such as `agents[]` or `schedules[]` keep working and are shown in the console as chart-managed.

Planned kinds, one per slice, in this order:

| Kind | Replaces (today) | Reconciles into | Notes |
|---|---|---|---|
| `AgentDefinition` | `agents[]` | kagent objects, gateway key | this ADR, slice 1 |
| `Schedule` | `schedules[]` | prompt ConfigMap, CronJob, ServiceAccount, gate caller rule | needs the gate to load rules without a restart |
| `Channel` and `Trigger` | `channels.connections[]`, `channels.bindings[]`, the Telegram bridge settings | Kourier ChatConnection and Binding, gate caller rule | credentials are entered once and stored as a Secret, never shown again |
| `ModelProvider` and `ModelRoute` | `gateway.models`, provider key Secrets, the one shared budget | agentgateway models, policy, per-agent budgets | provider keys are write-only in the console |
| `ToolServer` and `ToolProfile` | `mcp.servers`, `mcp.profiles` | ToolHive MCPServer or MCPServerEntry, VirtualMCPServer, RemoteMCPServer | a new server image is a supply-chain decision: digest required, operator approval |
| `KnowledgeCollection` and `KnowledgeSource` | `hack/kb-ingest.sh`, `hack/kb-graph-load.sh` | kb collections, ingest jobs, graph settings, fact sets | connectors (Git, web, object storage) are sources with a sync schedule |
| `Skill` | `skills` map of digests in values | entry in the organisation's skill registry | see "Skill registry" |
| `ObservabilitySettings` | the `observability` values block | gateway tracing, vMCP telemetry, runtime and channel OTLP settings, scrape targets | content capture stays off unless the operator's policy allows it |
| `NotifyDestination` | the destinations Secret created by the installer | notify service destinations | creating a way to message a person stays an explicit opt-in |
| `PlatformPolicy` | `controlPlane.policy`, gate caller rules, egress limits | the policy the controllers enforce | written by operators only; the console shows it and, later, edits it under a separate role |

> Note (2026-12-27): the `ToolServer`, `ToolProfile`, `KnowledgeCollection`, `KnowledgeSource` and `Skill` rows are designed in [ADR 0033](0033-governed-registry.md) (accepted, not built; slice 1 in release 0.4).

Each kind gets its own short decision record when its slice starts, because each has its own security questions (who may add a provider key, who may add a tool server image, what a connector may fetch). The mechanism is the one decided here: schema, policy, narrow controller, status, admission guard.

Two changes to the existing platform follow from this and are part of the slices that need them:

- **The A2A gate reads its rules from resources or reloads its file**, so that a new schedule or trigger does not need a gate restart, and the control plane can add the caller rule for a schedule or channel it creates. Until then, an operator adds caller rules in values.
- **Secrets entered in the console are write-only**: sent once over the port-forward to the console API, stored as a Kubernetes Secret, never returned, logged or shown. The console shows only that a credential exists and when it was set.

### Standard resources, upstream tools as adapters

The project owner also asked (2026-11-25) that these resources standardise the platform, and that the upstream tools sit behind adapters so that one can be exchanged later, for example the agent runtime (kagent today, Google AX as the recorded alternative of ADR 0005).

So the `openagentix.io` kinds are the platform's own contract and carry no upstream vocabulary:

- A spec names platform concepts only (model, tool profile, skill, knowledge, memory, egress). It has no kagent, agentgateway, ToolHive or Kourier field, name or reference.
- Status reports platform facts (ready, endpoint to call, effective tools). The upstream object is named in one generic reference, for people who debug.
- The controller is split into a core (validation against catalog and policy, status, keys, ownership) and adapters behind small Go interfaces. The core never imports an adapter's types.

| Adapter interface | Does | First implementation | Could be exchanged for |
|---|---|---|---|
| `Runtime` | turns an agent definition into running-agent objects, reports readiness and the call endpoint | kagent 1.0.1 with Agent Substrate | Google AX, another A2A runtime |
| `ModelGateway` | registers a per-agent key, later models and budgets | agentgateway | another OpenAI-compatible gateway |
| `Tools` | resolves a tool profile to a tool server the runtime can use, later servers and profiles | ToolHive vMCP | another MCP gateway |
| `Channels` | connections and triggers | Agent Kourier, the Telegram bridge | another channel gateway |
| `Scheduler` | timed runs | Kubernetes CronJob with `a2a-call` | a workflow engine |
| `Knowledge` | collections, sources, graph | `services/kb` | an external knowledge service |
| `SkillStore` | stores and resolves skill artifacts | in-cluster OCI registry | an external registry |
| `Observability` | where traces and metrics go, and where the console reads turns, cost and usage from | bundled VictoriaMetrics and Jaeger, or an OTLP endpoint | Prometheus, Tempo, Grafana, a vendor backend |
| `Memory` | long-term memory settings, expiry, a user's list and forget | kagent memory in PostgreSQL with pgvector | another memory service |
| `Sandbox` | isolation, per-session identity, egress rules | Agent Substrate (gVisor) | another sandbox runtime |
| `Notify` | destinations an agent may message | `services/notify` | another notification service |
| `Governance` | who may call an agent, audit | the A2A gate | a service mesh or API gateway policy |

The list is open: a new area of the platform comes with its kind and its adapter interface.

The platform catalog names the active adapter of each interface (`runtime: kagent`, and so on). One adapter per interface is active in a cluster in this version; running two runtimes side by side is not a goal now.

What this does not promise: that a second runtime is a drop-in. Features differ (kagent's memory, Substrate's per-session identity and egress control have no exact AX equivalent, see ADR 0005). An adapter reports what it cannot do, and a definition that needs it is refused with a clear reason. The adapters make an exchange a contained piece of work instead of a rewrite of every values file and every console page.

### Skill registry

Skills are OCI images today: `install.sh` builds the example skill, pushes it and writes its digest into values. For an organisation that is not enough: there is no place to see which skills exist, who published a version, or which agents use it.

Decision: the platform gets an organisation skill registry.

- **Storage:** an OCI registry inside the cluster (one small pod, one volume), or an external registry the operator names. Skills stay OCI artifacts, so kagent's skill loading does not change.
- **Catalogue:** a `Skill` resource per skill: name, description, versions with digests, source (Git URL and commit, or upload), publisher, and a state (`draft`, `approved`, `retired`).
- **Use:** an `AgentDefinition` names a skill and optionally a version. The controller resolves it to a digest. Only `approved` versions resolve. The policy can narrow the set further.
- **Publish:** from Git (the controller builds the artifact from a repository path at a commit) or by upload through the console. A skill runs code in the agent's sandbox, so approval is a separate, deliberate step and is recorded.
- **Console:** the Skills page lists skills, versions, agents that use each one, and shows `SKILL.md`.

Signing of skill artifacts and per-team visibility are later steps (enterprise candidates).

## `AgentDefinition`

```yaml
apiVersion: openagentix.io/v1alpha1
kind: AgentDefinition
metadata:
  name: researcher        # DNS label, at most 40 characters
  namespace: kagent       # only the kagent namespace is reconciled in v1alpha1
spec:
  description: Looks things up            # at most 256 characters
  model: claude-haiku                     # a gateway model the policy allows
  instructions: |                         # the system prompt; required, at most 16 KiB
    You are a careful research assistant...
  toolProfile: lookup                     # required when tools are listed
  tools: [osv_query_vulnerability]        # agent-side names; each must be offered by the profile
  knowledge: false                        # adds the knowledge tools and prompt
  notify: false                           # adds the notify tools and prompt
  memory: {enabled: false, ttlDays: 30}
  skills: []                              # names from the platform catalog, never an image reference
  egress: {allow: []}                     # origins; each must match the policy
status:
  observedGeneration: 3
  conditions:                             # Accepted, KeyReady, Applied, Ready
  agentRef: {apiVersion: api.kagent.dev/v1alpha3, kind: Agent, name: researcher}
  gatewayUserId: researcher
  toolServer: toolhive-vmcp-lookup
  effectiveTools: []
  effectiveEgress: []
  a2aUrl: ""                              # the gate URL when the gate is on
  violations: []                          # one sentence per refused rule
```

There is deliberately no field for a ModelConfig reference, a harness or image, a RemoteMCPServer name, an EgressPolicy reference, an output namespace, A2A callers, a gateway user id or a budget. Those come from the platform, so a definition cannot reach around the policy.

> Amendment (2026-11-25, [ADR 0015](0015-bring-your-own-agent.md)): "no field for a harness or image" is now narrowed by one exception. `spec.runtime.container.image` is the user's own agent image, pinned by digest and matched against an operator allowlist. What changed: a definition may name that one image when the operator allows the `container` runtime. What did not change: there is still no field for a harness image, a platform component image, a ModelConfig, a RemoteMCPServer, an EgressPolicy reference, a gateway user or a budget, and no other image field is added.

> Note (2026-12-27, [ADR 0033](0033-governed-registry.md)): a second image field is added, the digest-pinned image of a `ToolServerVersion` (in release 0.4 only for chart-seeded items). The registry kinds below are designed in ADR 0033, with one object per version and one `KnowledgeSource` kind instead of two.

Refused, with `Accepted=False` and a sentence in `violations`:

- a model, profile or skill that the catalog does not have or the policy does not allow;
- tools without a tool profile (the shared vMCP filters on the client side only, ADR 0006), and a tool the profile does not offer;
- `knowledge` or `notify` when the policy does not allow it or the service is off;
- memory when the memory stack is not installed, when the expiry job is off (the time limit would not be enforced), or with `ttlDays` above the policy maximum;
- an egress origin that is malformed, inside the tools namespace, or not matched by the policy's allowed patterns (default: none);
- instructions that contain something shaped like a secret (the ten patterns of the memory secret scan);
- a name that is reserved (every chart agent, `kb`, `kb-extract`, `memory`) or already used by an object the controller does not own;
- more definitions than `maxAgents`.

## Controller

- **Structure.** A core plus adapters (see "Standard resources, upstream tools as adapters"). Slice 1 has the `Runtime` adapter for kagent and the `ModelGateway` adapter for agentgateway; the tool profile lookup is a `Tools` adapter that reads the catalog.
- **Shape.** Go, standard library only, like the A2A gate: a small REST client for the Kubernetes API (list, watch with re-list on 410, server-side apply, status patch, delete). One replica, strategy `Recreate`, no leader election. controller-runtime was not chosen: about seven kinds in one namespace and no webhook server do not justify its memory and dependency cost. This is revisited when tenancy needs more than one namespace.
- **Loop.** Level-triggered: on a watch event or every 60 s, list the definitions, compute the desired objects, apply them with server-side apply (field manager `openagentix-control-plane`), delete owned objects that are no longer wanted. Reconciles are serialized, so only one agent at a time builds its snapshot.
- **Platform catalog.** A ConfigMap rendered by the chart from the same values that render chart agents: models, profiles and their tool names, the knowledge, notify and memory prompts and tool names, skills with digests, harness image, worker pool, snapshot location, gateway URL, RemoteMCPServer names, tools namespace, gate URL. Mounted as a file, no secret in it. A checksum annotation rolls the controller when it changes.
- **Policy.** A second ConfigMap rendered from `controlPlane.policy`, mounted as a file.
- **Outputs.** The same five objects as `templates/kagent.yaml` (ModelConfig, Harness, AgentTemplate, optional EgressPolicy, Agent), each with the labels `app.kubernetes.io/managed-by: openagentix-control-plane` and `openagentix.io/agent-definition: <name>` and an owner reference to the definition. A golden test compares the Go renderer with `helm template` for the same agent, so the two cannot drift apart unnoticed.
- **Deletion.** A finalizer removes the key hash from the gateway; owner references remove the rest.

### Virtual keys

`install.sh` creates each chart agent's key Secret, reads it back, hashes it and rewrites the whole `llm-api-keys` ConfigMap. The controller does this differently:

- The key (`vk-` plus 16 random bytes in hex) exists only in process memory and in the body of one `POST` that creates the Secret. The Secret is immutable, labelled and owned by the definition.
- The hash goes into the controller's **own** ConfigMap `llm-api-keys-control-plane` in the gateway namespace, labelled `agentgateway.dev/apikey=true` (the gateway policy selects key ConfigMaps by that label). The installer's ConfigMap is never touched, and the installer never touches this one.
- The controller never reads a Secret. Create answers 201 (write the hash), or 409 with the hash present (nothing to do), or 409 with no hash (delete its own Secret, create a new one, write the hash).
- Logs carry the agent name, the Secret name and the outcome. A test plants a canary key and asserts that it reaches no log line, status or event.

### Permissions

Namespaced Roles only. No ClusterRole, no wildcard.

- In `kagent`: `agentdefinitions` get, list, watch, update; `agentdefinitions/status` patch; the five kagent kinds get, list, watch, create, patch, delete; `secrets` **create and delete only**.
- In the gateway namespace: `configmaps` get, patch, update on the one name `llm-api-keys-control-plane`.

A ValidatingAdmissionPolicy bound to the controller's ServiceAccount (`control-plane-output-guard`) limits what even a compromised controller can write:

- Secrets it creates or deletes must be named `<something>-virtual-key` and carry its label (so it can never delete kagent's database Secrets);
- an AgentTemplate's tool server must be a profile server (never `kagent-tool-server` or `kagent-api`);
- a ModelConfig must point at the gateway with provider OpenAI;
- a Harness must use the catalog image.

A second policy (`agentdefinition-policy`, slice 2) refuses the simple violations at `kubectl apply` time. The controller checks everything again and is the authority.

Two Roles are rendered without bindings: `openagentix-agent-builder` (write `agentdefinitions`) and `openagentix-agent-viewer` (read). Operators bind them. Nobody who builds agents should get write access to kagent resources, Secrets or `pods/exec` in `kagent`.

### Governance for built agents

- **Who may call it.** Nobody, until an operator adds a gate caller rule with `agents: [kagent/<name>]`. The controller does not write gate rules.
- **Tools.** Only through a tool profile.
- **Egress.** Default none; only origins the policy allows.
- **Memory.** Only with the expiry job on; time limit capped.
- **Budget.** The gateway's per-key token budget applies, because each agent gets its own gateway user.

## Console

A Svelte single-page application, built to static files, served by a small Go service `services/console` together with a JSON API. The layout follows common agent-studio products (navigation by area on the left, a registry table, a builder with a form on one side and capabilities on the other, detail panels on the right). The name and the visual design are OpenAgentix's own.

Rules:

1. **No relay.** The console API has a fixed list of routes, each implemented explicitly. There is no generic proxy to the Kubernetes API, to the kagent controller or to any service. It never forwards `Authorization` or `X-User-Id` from the browser.
2. **Narrow identity.** The console's ServiceAccount has the viewer rights plus the builder Role (write on `agentdefinitions` only). So the most a console user can do is create a definition, and the policy and the output guard bound what that produces.
3. **Closed network.** Its NetworkPolicy admits nobody. It is reached with `kubectl port-forward`, which needs an operator's rights.
4. **Login.** A bearer token from a Secret that `install.sh` generates when absent and never prints (the pattern of `kb-admin`). The browser keeps it in memory for the session. Requests without it get 401. Strict Content-Security-Policy, no third-party requests, same-origin only.
5. **One operator identity.** Every console user acts as the console. Per-user identity (OIDC, impersonation), teams and approvals are the enterprise line.
6. **Only real data.** A page exists when the platform has the thing behind it. No page with invented numbers.

Pages. "Now" means the first console slices; "with its kind" means the page becomes editable when the kind of the table above exists, and is read-only before that.

| Area | Page | Source | Editable |
|---|---|---|---|
| Agents | Registry | `AgentDefinition` plus chart agents | - |
| Agents | Builder: instructions, model, capabilities, YAML view, status | `AgentDefinition`, catalog, policy | now |
| Agents | Playground | A2A gate, as caller `console` with user id `console:<session>` | now (sends a message) |
| Models | Providers, models, routing, budgets, usage per agent | gateway resources, metrics | with `ModelProvider`, `ModelRoute` |
| Tools | MCP servers, tools of each, tool profiles | ToolHive resources | with `ToolServer`, `ToolProfile` |
| Skills | Registry: skills, versions, users, `SKILL.md` | `Skill`, registry | with `Skill` |
| Knowledge | Collections, documents, sources and connectors, graph statistics and search, fact sets | kb service | with `KnowledgeCollection`, `KnowledgeSource` |
| Channels | Connections, triggers, the Telegram bridge | Kourier resources | with `Channel`, `Trigger` |
| Schedules | Schedules, last runs | CronJobs | with `Schedule` |
| Memory | Which agents remember, expiry job and its last run | catalog, CronJob | settings with `AgentDefinition`; a user's memories are never listed here |
| Governance | Gate callers, egress per agent, platform policy | ConfigMaps | policy stays operator-owned (values or Git), shown read-only |
| Traces | Recent turns, cost | Jaeger, VictoriaMetrics | - |

**Stack.** Svelte 5 (runes) with SvelteKit and the static adapter (a single-page application, fallback `index.html`), Vite, TypeScript in strict mode, Tailwind 4 with design tokens in `@theme` and a `.dark` class for the dark theme, pnpm, Vitest with Testing Library for components, Playwright for one end-to-end path. No component kit at the start; a small set of own components (button, field, switch, table, panel, tabs). The built files are embedded in the `services/console` Go binary, so the console is one image with no Node at run time.

Not built, because the platform has nothing behind them yet: voice, a semantic data model, a simulation or improvement engine, third-party guardrail providers, compliance frameworks, PII redaction, blueprints.

## Slices

1. **Control plane core.** CRD, controller, catalog and policy ConfigMaps, the controller's gateway key ConfigMap, Roles, the output guard, Deployment, NetworkPolicy, installer and uninstaller support. Proof on kind: a definition becomes a Ready agent that answers through the gate under its own gateway user; a definition with a tool outside its profile is refused without a model call; the key registration survives `helm upgrade` and a second installer run; delete removes everything; the output guard refuses a Secret delete outside the controller's own.
2. **Admission policy and roles.** `agentdefinition-policy`, builder and viewer Roles, demo values, README section.
3. **Console API and shell.** `services/console` (routes, login, hardening), the Svelte application shell, the agents registry and the builder.
4. **Console pages.** Playground, then the read-only pages of the table above, in the order tools, models, skills, knowledge, channels and schedules, memory, governance, traces.
5. **The other kinds**, one slice each with its own decision record, in the order of the table in "Scope": `Schedule` (with the gate rule reload), `Channel` and `Trigger`, `ModelProvider` and `ModelRoute`, `ToolServer` and `ToolProfile`, `KnowledgeCollection` and `KnowledgeSource`, `Skill` and the registry. Each makes its console page editable.

Each slice: tests first, chart render assertions (default render unchanged), Go unit tests with `-race`, one live proof, review, diary entry.

## Out of scope

- Migrating chart `agents[]` to definitions.
- In slices 1 to 4: schedules, Kourier bindings and the Telegram bridge pointing at built agents (they still validate against `agents[]`), and the controller writing gate rules. Both come with slice 5.
- More than one namespace, a team policy kind, per-user identity in the console, approval workflows beyond skill approval, version history, key rotation on demand, harness or image overrides.
- A command-line tool `oa`. `kubectl` and the console cover the first use; it can follow.

## Open points, with the chosen default

| Point | Default |
|---|---|
| The gateway reading more than one labelled key ConfigMap is not yet proven | Prove in slice 1. If it fails, the controller patches single keys of `llm-api-keys` and the installer stops rewriting the whole object |
| `helm upgrade` or the installer's apply might wipe the controller's ConfigMap data | The chart renders it without `data`; proof in slice 1. Fallback: the controller creates it itself |
| kagent accepting owner references to a foreign kind, and clean garbage collection | Prove in slice 1. Fallback: delete by label in the finalizer |
| Snapshot CPU on the 6 CPU / 8 GB node | `maxAgents: 5`, serialized reconciles |
| Disabling the switch must not delete agents | CRD kept on uninstall of the switch; the uninstaller deletes definitions first, on purpose |
| Open core | Open: CRD, controller, policy, console as described. Enterprise later: team policy and tenancy, single sign-on and per-user writes, approvals, audit history, key rotation, as new kinds, without changing `AgentDefinition` fields |

## Amendment 1 (2026-12-08, issue #1): the Playground

Status: Accepted. Owner delegated the decision, 2026-12-10.

The decision above says the Playground goes through the A2A gate as caller `console` with user id `console:<session>`. It leaves four points open. This amendment fixes them, and changes nothing else.

- **Which agents the console may reach.** Only the agents the operator names in chart values (`console.playground.agents`, an `agents[]` name or `namespace/name`). The chart derives one gate rule for the caller `console` from that list: the console's own ServiceAccount, user ids with the prefix `console:`, the method `SendMessage` only, no memory service, no event block. With no agent named the render fails (deny by default). `console.playground.allChartAgents: true` adds every name in `agents[]`; built agents are never covered by it. There is no wildcard: the gate matches names exactly, so a new built agent needs its line and a `helm upgrade`, like any other caller.
- **The credential.** A projected ServiceAccount token of the console pod with the gate's audience (`governance.a2a.audience`), 10 minutes, renewed by the kubelet. The console reads the file on every call and keeps nothing. No Secret, no key, no long-lived token. The console's network policy gets one egress rule to the gate pod on 8080, and the gate's ingress policy admits the console pod.
- **The user id.** `console:<id>`, where `<id>` is the first 16 hex characters of an HMAC-SHA-256 of the trimmed console token, under a key of 32 random bytes made when the console starts (never logged or sent). The browser cannot choose it, and the id cannot be used to check a guess of the token (it is written to the gate's audit line). **One console token is one user id: everyone who signs in with it is the same user to the agent, shares its conversations (a context id continues the same conversation for any of them) and its memory.** It is not a per-person session. The id changes when the console restarts, so a conversation or per-user memory does not carry over a restart. Per-person ids need per-user sign-in, which is the enterprise line. The gate does not bind a context id to a user id; that binding is the runtime's. **Changed on 2026-12-09 (issue #199, two console replicas):** the key is no longer random per process. It is an HMAC-SHA-256 of the fixed text `openagentix.io/console/playground-user-id/v1` under the trimmed console token, made when the token file is loaded. So every replica gives the same id for the same token, the id stays the same over a restart, and it changes when the token is rotated. The key and the token are still never logged or sent. A random key per process remains only in demo mode or when the token file cannot be read.
- **Viewer mode and audit.** Sending a message makes an agent act. A viewer console refuses it (the new action `message` counts as a write for the Authorizer and the audit sink), and the chart refuses `console.playground.enabled` with `console.viewer`. The console writes one audit line per message (who, agent, outcome, status, request id). It never logs or stores the message, the answer, tool names or the token, and nothing from the gate's body is copied into an error.

Not decided here: per-user identity in the console (still the enterprise line), and tokens, cost and model calls in the turn footer (the gate's answer does not carry them; they come with the tracing work, ADR 0009).

## Amendment 2 (2026-12-09, issue #1): the Knowledge page

Status: Accepted. Owner delegated the decision, 2026-12-10.

The Knowledge page shows what the knowledge base holds, read only. The table above says "collections, sources, graph". Sources and sync schedules, and the graph path view, have no resource behind them (ADR 0013), so the page says it does not show them. This amendment fixes how the console reads the knowledge base, and changes nothing else.

- **What the console may read.** Names, counts, times and labels: per collection the name, document count, chunk count and time of the last write; where the graph is on, entity and relation counts and extraction job counts, and, only for a collection that has a declared graph schema (ADR 0030), the labels of that schema with their counts (any other label is added up under `other`). Without a schema the entity types and predicates are free text that a model chose and can be a person's name, so only totals are shown. Never a document, a chunk, a title, a source address, an entity name, evidence or a search result. The knowledge base does not put them in the answer, and the console copies only listed fields, checks each name and label by shape, clamps numbers and cuts the lists, so a wrong or newer answer cannot carry text through.
- **The route and the network path.** `GET /v1/stats` of the knowledge base, new, read only, served on its own listener and port (`KB_STATS_ADDR`, default 8081, started only when `KB_STATS_READER_FILE` is set) with no other route on it: every other path there is 404, `/mcp` included, and port 8080 does not serve it. It is not an MCP tool, so no agent can call it. The admin token is refused on it, and its value is refused on every admin route. **The console pod is on a network path to the knowledge base for the stats port only.** It cannot reach 8080 (`/mcp`, which has no check when `knowledge.access.mode` is off or `report`, ADR 0030, and the admin API). With `enforce` the value is also refused on `/mcp`, because it is no tool group's value.
- **The identity.** The console's own bearer value, a file mounted from a Secret (`kb-stats-reader` in the knowledge namespace, `console-kb-reader` in the console namespace, one random value, made by `install.sh` only when absent, never printed). The knowledge base reads the file on every request and compares SHA-256 digests in constant time, so a new value needs no restart. The start is refused if the value is too short, is the admin token or is a tool group's value (ADR 0030); the error names the problem, never a value. A missing or empty file only logs a warning (at most once a minute): both Secret volumes are `optional`, so a missing Secret never stops the knowledge base or the console, the route refuses everyone, and the page says the knowledge base is not ready. This is not a tool group, so it has no collection list and works with `knowledge.access.mode` set to `enforce` without giving the console access to any collection's content. A ServiceAccount token with TokenReview was not used: it would give the knowledge base a cluster-wide permission and a Kubernetes API path, the knowledge base's own check is enough for one route, and the value file is the pattern ADR 0030 already uses. It shares ADR 0031's limit: whoever can read the Secret in either namespace can read the counts, and nothing more.
- **The switch.** `console.knowledge.enabled`, off by default, needs `knowledge.enabled`; with the console off it changes nothing. On: the two mounts and variables, the stats port on the knowledge base Service, one NetworkPolicy from the console pod to port 8081, one egress rule to 8081. The default render is byte-identical. It is on in `components/console/demo-values.yaml`.
- **The console API.** `GET /api/v1/knowledge`, allowed in viewer mode (it reads counts only). Without the switch it answers `configured: false`. Errors have one sentence and the request id; the upstream text goes to the log only. Demo mode answers invented data and says so.

Not decided here: per-collection ownership of what the page shows (every console role, viewers included, sees the names, counts and last write times of all collections, whichever tool group owns them), `KnowledgeCollection` and `KnowledgeSource` kinds, and a page that reads documents.

## Amendment 3 (2026-12-09, issue #1): live progress of a running turn in the Playground

Status: Accepted. Owner delegated the decision, 2026-12-10.

Note of 2026-12-10, issue #1. Accepted. Owner delegated the decision, 2026-12-10. New chart value `console.ingressNamespaces` (a list of namespace names, default empty). The console NetworkPolicy admits no ingress by default. An operator who puts an ingress controller in front of the console had no supported way to let it in, so the value adds one rule: TCP 8080 of the console from the pods of the named namespaces (a `kubernetes.io/metadata.name` selector), next to the OpenShift router rule of `console.route`. Empty, the default render is byte-identical to before. This is a public contract change (a chart value) and a change of a NetworkPolicy, so it needs an independent review. It is used by the live proof `hack/ci/stream-proxy-test.sh`, which also uses a new option of the stub model (`delay_ms` and `answer_delay_ms` in a scenario; test component, off by default).

Note of 2026-12-10 (second), issue #1. Accepted. Owner delegated the decision, 2026-12-10. Two new chart values: `console.trustedProxies` (a list of addresses or CIDRs, at most 64, default empty) and `console.hsts` (a boolean, default `false`). They set `CONSOLE_TRUSTED_PROXIES` and `CONSOLE_HSTS`. Behind an ingress every client reaches the console with the address of the proxy, so the failed-login throttle, which counts per address, counts all of them as one address. With `trustedProxies` set, a request whose connection comes from one of those addresses is counted under the client address that `X-Forwarded-For` names: the first address, read from the right, that is not itself a trusted proxy. An entry to the left of that one is never used, a malformed entry is skipped, at most the last 32 entries are read, and when nothing usable is left the address of the connection is used. From any other peer the header is not read. IPv6 clients are counted per /64, so clients in the same /64 share one failed-login limit, as clients behind one IPv4 NAT do. The chart and the console refuse an IPv4 range shorter than /8, an IPv6 range shorter than /16, and an IPv4-mapped IPv6 range (it would match nothing). Empty, the default, `X-Forwarded-For` is never read and the default render is byte-identical to before. `hsts: true` makes the console send `Strict-Transport-Security` with `includeSubDomains` and a one-year age; set it only when the console is served over TLS for good, because a browser that saw it keeps asking for HTTPS. What the throttle does: it counts failed sign-ins per client address, so one client that sends wrong tokens waits (back-off from one minute up to fifteen) and another client behind the same proxy does not. What it does not do: the global failure cap (`CONSOLE_AUTH_FAIL_LIMIT_GLOBAL`, default 100 per window) still applies to all clients of a replica together, so many clients, or one client with many addresses in different /64 ranges, can still make every client wait; and the throttle is per replica. Keep a request rate limit and a source restriction at the ingress. Trust: every trusted address must be a proxy that appends the real peer address to `X-Forwarded-For`. A whole pod range is not that: any pod in it that can reach port 8080 could choose its address. Name the ingress controller pods or nodes narrowly (for a controller with a fixed address, one `/32`), keep `console.ingressNamespaces` to the ingress namespace, and use a network plugin that enforces NetworkPolicy. If a load balancer or a node address translation sits in front of the ingress, the address that the ingress appends is theirs, and all clients share it again: use `externalTrafficPolicy: Local` or add their addresses. This is a public contract change (two chart values and two environment variables) and it touches the address that a security control counts, so it needed an independent review; its findings are fixed in this change. The address is used at one place (the failed-login throttle).

Corrected on 2026-12-09 to match the implementation (#330, #339): the order of the checks and the open stream, the heartbeat from the first byte, no `CancelTask` in this amendment, the `maxTurns` default and the checks of the chart, the memory formula, the session cap, the fallback inside the turn's time, the exact fallback rules, the measured range (one process, not a cluster), `traceId` in `started`, and the slices delivered.

A turn with 20 tool calls takes 30 to 60 seconds. Today the console calls the gate with `SendMessage` and waits. The page shows only "the agent is working: N s", and the tool names and outcomes arrive with the answer. This amendment lets the page show what the agent does while it runs. It changes public contracts (a chart value, the methods of the console's gate caller, a response type of an API route), so it is recorded before code. It changes nothing else in Amendment 1.

### What the code does today

| Fact | Where |
|---|---|
| The console sends `SendMessage` as JSON-RPC, reads at most 1 MiB, reports tools by name and outcome only, never copies arguments or results | `services/console/internal/playground/playground.go` |
| One turn may take `PlaygroundTimeout` (default 2 minutes). The message route moves the connection's write deadline to that plus 15 s; every other route keeps the server's 60 s `WriteTimeout` | `services/console/internal/server/server.go` (`HTTPServer`, the `isMessage` branch), `internal/config/config.go` |
| At most 4 open turns per console process (`maxTurns`); the next one gets 429 | `services/console/internal/server/message.go` |
| The gate proxies with `FlushInterval: -1`, so SSE passes through chunk by chunk. No cap on the response size, no write timeout on its server, a header timeout only for container agents (300 s). One audit line per request, written when the handler returns, so at the end of a stream | `services/a2a-gate/internal/gate/gate.go`, `services/a2a-gate/cmd/a2a-gate/main.go` |
| `SendStreamingMessage` is in the gate's `DefaultMethods`, **but the chart gives the `console` caller `methods: [SendMessage]` only**. Today the gate would refuse a streamed call from the console with 403 | `services/a2a-gate/internal/rules/rules.go`, `charts/openagentix/templates/_helpers.tpl` (the `console` caller) |
| The gate allows 128 requests in flight per process. A stream holds its slot for its whole life, as a long `SendMessage` does today | `gate.go` (`MaxInFlight`) |
| The console and the gate Deployments run two replicas by default (`console.replicas` and `governance.a2a.replicas`, both 2; ADR 0024, issue #199, delivered in #332). On a one-node cluster set 1 | `charts/openagentix/values.yaml`, `templates/console.yaml`, `templates/governance.yaml` |
| The console is reached with `kubectl port-forward` (one pod), an OpenShift Route, or an operator's own Ingress with `console.allowedHosts`. There is one console per cluster and it sees one namespace. No ADR describes a console over several clusters | `templates/console.yaml`, `templates/networkpolicy.yaml` |
| The runtime's agent card says `streaming: true`, and a streamed turn was seen once by hand. **No recorded kagent SSE stream is in the repository** (`components/runtime/NOTES.md` names `a2a-sample-stream.txt`, which is not checked in). Only non-streamed fixtures exist. `tools/a2a-conform` checks only that each `data:` line is a JSON-RPC object | `bridges/telegram/internal/a2a/testdata/`, `tools/a2a-conform/internal/conform/conform.go` |

### Decisions

**1. Transport: the same `POST`, answered as a stream.** The browser sends `POST /api/v1/agents/{name}/messages` with `Accept: text/event-stream` and reads the body with `fetch` and a `ReadableStream`. Without that header the route answers the same JSON as today, byte for byte. The checks of the JSON route (auth, Origin, Host, size, viewer, agent Ready), the turn limit, the drain check and the per-session cap run first and answer as plain JSON errors with status codes. Once they pass, the stream is open (headers and a first comment line are sent) before the gate is called. Every later failure is an `error` event after `started`, including the gate's refusals.

| Option | Why not |
|---|---|
| `GET` with `EventSource` | Cannot send the `Authorization` header; the token is in memory only, and a token in the URL ends up in logs. A second request must find the turn, which needs state shared between replicas |
| WebSocket | A second protocol through every ingress and load balancer; the gate already refuses `Upgrade`; no gain for a one-way flow |
| Poll a store | Needs a store shared by all replicas, a write per event, and keeps turn data at rest. Against "no state" and "never keep the answer" |
| NDJSON instead of SSE | The same on the wire. SSE was chosen because proxies know `text/event-stream` (with `X-Accel-Buffering: no` they do not buffer it) and its comment line is a standard heartbeat |

The stream starts with a comment line, and the console sends one (`: hb`) every 15 s, also while the gate has not answered and while a fallback call runs, so an ingress or load balancer with an idle timeout above 15 s keeps the connection open. Under HTTP/1.1 a browser opens at most 6 connections per host; a turn uses one. HTTP/2 to the ingress removes that limit.

Settings an operator needs in front of the console:

| Where | Setting | Proven by us |
|---|---|---|
| Any proxy | Response buffering off for the message route (NGINX: `proxy_buffering off`; the console also sends `X-Accel-Buffering: no`) | not yet |
| Ingress or cloud load balancer | Idle (read) timeout above 15 s, and a total request timeout above `PlaygroundTimeout` (2 minutes) | not yet |
| Browser to ingress | HTTP/2, or enough HTTP/1.1 connections per host for the turns a person watches at once (6 per host in browsers) | not yet |
| Port-forward and OpenShift Route | Nothing extra expected | port-forward in slice 3; Route not yet |

**Stop and a dropped connection.** This amendment does not send `CancelTask`, and the chart does not give the `console` caller that method. Stop, like a dropped connection, closes the stream only; the console lets the gate call run to its end, because the agent may already have acted, and the audit line records the turn with `client_gone`. The page says the agent may still finish. Whether kagent stops when its caller goes away, or on `CancelTask`, is **not measured**. `CancelTask` needs its own amendment after the runtime's behaviour is measured: it widens the `console` caller by one method, so it is a security review point there.

A broken stream is **not resumed** in this amendment. The page says "the connection broke; the agent may still be working" and keeps the conversation id, so the next message continues the conversation. Resume with `SubscribeToTask` is planned for 0.4 together with console login (OpenID Connect). It needs the gate to bind a task to the user who started it first; today the gate does not (Amendment 1), so any console user could subscribe to any task id they learn.

**2. The event set is the console's own, small and closed.** The console maps runtime events to these and to nothing else. It drops unknown runtime events. No upstream word reaches the browser.

| Event | Fields | Limits |
|---|---|---|
| `started` | `traceId`, `contextId` (when known) | once, first. `traceId` is empty when the console ends a turn before the gate answered |
| `model` | `n`: the number of the model call in the turn | |
| `tool` | `n`, `name`, `phase` (`called` or `done`), `outcome` (`ok`, `error` or `unknown`; only with `done`) | name cut at 100 bytes and at most 50 distinct tools, as today |
| `text` | `delta`: a part of the answer | optional: only if the runtime sends partial text; at most 1 MiB in sum per turn, as today. Step events (`model`, `tool`) are the required part |
| `final` | exactly the JSON body of today's answer (`messageOut`) | once, last |
| `error` | `code`, `message`: the same code and sentence as today's error answers | once, last |

Never in an event: tool arguments, tool results, the status text of a working task, any runtime field not listed above. At most 2,000 events per turn; past that the console sends no more `model`, `tool` or `text` events and still sends `final`. Each `started`, `model`, `tool`, `text` and `error` event is at most 64 KiB. `final` carries the whole answer, so it has its own bound of 2 MiB. Example:

```
event: tool
data: {"n":3,"name":"get_pods","phase":"done","outcome":"ok"}
```

The page ends in the same state as with the JSON route, because `final` carries the same object.

**3. No state, and the cost at scale.** The stream lives only on its one request path: browser, one console replica, one gate replica, the runtime's controller, the agent pod. No broker, no shared memory, no fan-out, no sticky sessions. Any replica serves any turn, because the request carries all it needs. The cost is per watched turn, never per agent: a thousand idle agents cost nothing here.

- Per open stream in the console: about three goroutines (handler, gate reader, heartbeat), a 64 KiB read buffer, and the answer it collects for `final` (at most 1 MiB, as today). Measured in slice 1 with a final frame of 1 MiB (the largest allowed): about 3 MiB allocated for the whole stream, and a peak of 2.1 to 3 MiB held at once. The first figure of this amendment, "under 2 MiB", was an estimate and was too low.
- Caps: `maxTurns` stays the cap on open turns per process, streamed or not, and becomes the chart value `console.playground.maxTurns`, a whole number from 1 to 128. Unset, it is **32 per console replica** when the stream is on and the code's 4 when it is off. At up to 3 MiB per stream, 32 turns bound the stream memory of one replica at about 100 MiB (most turns need far less: a typical final frame is tens of KiB). With the stream on, the console's memory limit is 128Mi + 3Mi x `maxTurns`, rounded up to the next 64Mi (32 turns: 256Mi), and never below the limit in `console.resources`. A `console.playground.streamMemoryLimit` below that need fails the render. The chart also refuses console replicas x `maxTurns` above the gate's in-flight limit (`governance.a2a.maxInFlight`, 128 per replica) x gate replicas. A turn ends at `PlaygroundTimeout`, streamed or not.
- Fairness: one session may hold a quarter of `maxTurns` streamed turns, at least 1. Until console login a session is the console token (Amendment 1), so the cap is per replica and per token, not per person. A per-person cap comes with console login (OpenID Connect, 0.4). A fallback runs inside what is left of the turn's time (`PlaygroundTimeout`); it does not start a new timeout.
- A slow browser: each write has a 10 s deadline. A browser that reads nothing for 10 s loses the stream and its slot; the gate call then runs to its end, as for any dropped connection. The console never queues events without a bound.
- The gate holds no per-stream state: a stream is one request in flight for its whole life, counted in `MaxInFlight` (128 per gate replica). Nothing new.
- Rollout or drain: the console stops within 10 s, the gate within 25 s. An open stream on that replica ends with `error` or a cut connection, and the page says so. New turns go to the other replicas.

**Watched turns per cluster = console replicas x `maxTurns`.** With the default of 2 replicas (slice 0) that is 64. An operator who needs more raises the replicas, `maxTurns` and the memory limit; the gate's `MaxInFlight` and replicas must cover the same number. Tested range: up to 200 streams in one process (Go tests with a fake gate: 32 open streams +7 MiB, 200 open streams +36 MiB, 32 streams ending together with a 1 MiB answer peak +90 MiB; these are upper bounds, because the clients and the fake gate share the process). **Not proven on a cluster yet:** two replicas, a rolling restart with open streams, an ingress or a cloud load balancer. Also untested: more than 200 streams and real models. This is a path for people watching agents, not for application load; applications call the gate directly.

**More than one cluster.** True today: one console per cluster, and a stream never crosses clusters. A fleet console over several clusters is not designed here. If one is built, it must not hold streams centrally: each cluster's console serves its own streams, and the fleet view links to it or uses the observability path (decision 4).

**4. "What are all my agents doing right now" is another feature.** A view over thousands of agents must not open one stream per agent. It belongs to the observability path (ADR 0003, ADR 0009): spans and metrics go through the collector into the trace and metrics stores, sampled, and the console queries them. This amendment does not design it.

**5. The gate.** No new rule kind. The chart's `console` caller gets `methods: [SendMessage, SendStreamingMessage]` when `console.playground.stream` is true, and keeps `[SendMessage]` otherwise, so the default render does not change. Audit stays one line per turn at the end, in the gate and in the console, with status, duration and outcome. No line per event.

**6. Fallback.** The console falls back to the non-streamed `SendMessage` only when the gate answers 403 for the method, the runtime answers a JSON-RPC error that says the method is not supported (for example `-32004`) as a plain JSON answer, or the first frame of the stream is a JSON-RPC error that says the method is not supported (the same test: code `-32004` or `-32601`, or those words; any other JSON-RPC error as the first frame ends the turn with `started` and `error` and is not sent again, because the runtime may have started work), or the stream ends before a single byte of it was read. A 200 answer that is plain JSON is read as the answer of the turn and never sent again; one that cannot be read ends in `error`. If bytes were read (even only comment lines) and the stream then ends before its first event, the console does not fall back and does not send the message again: the agent may already have acted, and a second send could run its tools twice. The page shows an error for that turn. While a turn runs the page shows the steps first and the seconds ("the agent is working: N s") as before. A stream that fails after its first event is not retried, because the agent may already have acted; it ends with `error`. The JSON route stays byte-compatible for other clients.

**7. What the security review must test.**

- Tool arguments, tool results and message text never appear in an event other than `text` and `final`, and never in a log line. A canary in a tool argument and in a tool result is absent from the stream and from the logs.
- Event injection: an answer that contains `\n\nevent: final\ndata: {...}` arrives as one `text` event. Every `data:` line is one line of JSON from the encoder; the console never writes runtime bytes as frames.
- Caps: 2,000 events, 64 KiB per event, 1 MiB of text, 50 tools, `maxTurns`, `PlaygroundTimeout`.
- `CancelTask` is not part of this amendment (decision 1). When it gets its own amendment, the review must check that it is sent only for a task id from the console's own stream, and that a console user cannot cancel another caller's task.
- Auth on the stream is the same as on the JSON route: bearer token, Host and Origin checks, viewer refused, the user id from the HMAC.
- A slow reader is cut when a write takes more than 10 s (each write has that deadline) and frees its slot. A reader that never reads holds no memory beyond the caps.
- The header and read timeouts of the console server do not change; only the message route's write deadline moves, as today.
- No text from a gate or runtime error body is copied into an event, as today for errors.

**8. Test plan.**

- Unit: mapping recorded runtime events to the event set. Slice 1 records a real kagent stream with the stub model and checks it in as a fixture. Caps, dropped unknown events, the injection case.
- Console API: a fake gate that streams; heartbeats; the slow reader; fallback on 403, on a JSON answer and on `-32004`; the JSON route answers byte for byte as before.
- Playwright: demo mode streams invented events, marked as demo; the page shows the steps and ends in the same state as the JSON route.
- Live on kind with the stub model (no paid calls): a turn with several tool calls shows steps before the answer; Stop and a dropped connection, and whether the runtime stopped and whether the turn finished; one audit line per turn in the console and in the gate.
- Scale check: 2 console replicas behind the Service. A rolling restart while streams are open: those streams end with `error` or a cut connection and the page says so; new turns work. Then 32 and 200 concurrent streams with the stub agent (with `maxTurns` set to cover them); record memory and goroutines per replica, and the 429s. It proves the cost per stream, the caps and that any replica serves a turn. It does not prove behaviour through a cloud load balancer, beyond 200 streams, or with real models.

**9. Rollout.** Chart value `console.playground.stream`, off by default, needs `console.playground.enabled`. The default render is byte-identical. Slices, each one shippable:

0. Prerequisite: issue #199, two replicas for the gate and the console (ADR 0024). Delivered in #332. The claim "any replica serves a turn" is proven only with two replicas and a rollout during an open stream. On 2026-12-09 both replicas served a streamed turn and one pod was deleted during a stream; a full rolling restart with open streams is not done yet.
1. Record a kagent stream fixture. The event mapping in `playground` with unit tests. The console calls `SendStreamingMessage` and builds the same `final`, so the JSON route is unchanged while the stream path is proven. The chart values and the gate method. Delivered in #330.
2. The streamed answer of the route (`Accept: text/event-stream`): heartbeat, caps, fallback, API tests.
3. The page: the list of steps, Stop, the broken-connection message; vitest and Playwright; live proof and the scale check; diary and `what-works.md`. Slices 2 and 3 are delivered in #339, tested offline and in demo mode. Live proof on a cluster, 2026-12-09: kind, one node, two console and two gate replicas, a real model (claude-haiku), through a port-forward. A raw stream on each console replica, a browser turn in Chromium with the step list growing, and a console pod deleted during a streamed turn (the stream ended with an `error` event, code `server_shutdown`, about 5 s after the delete; the other replica stayed up). The detail and the limits are in `docs/diary/what-works.md`. Still open: the proof through an ingress or a load balancer, a rolling restart with open streams, a load figure on a cluster, `CancelTask` (its own amendment), resume with `SubscribeToTask` (0.4), and a clean end of streams when the gate shuts down (#336).

Not decided here: resuming a broken stream with `SubscribeToTask` (0.4, with console login), a view of all running agents, and showing tool arguments to a person with more rights (that needs per-user identity, the enterprise line).

## Amendment 4 (2026-12-10, issue #307): the condition `ToolsAvailable`

Status: Accepted. Owner delegated the decision, 2026-12-10.

**Why.** In the nightly job "node failure (two workers)" the quick start agent was Ready and answered, but without its profile tool. The agent was not holding an old list. The tool server `osv` is a Deployment and a StatefulSet pod made by ToolHive. After the node was lost the StatefulSet pod stayed Terminating (Kubernetes does not move it off an unreachable node), so the profile's server listed no tool. Nothing in the status said so. The cause is how ToolHive runs a tool server, so this amendment does not fix it. It makes the status tell the truth.

**Decision.**

1. One new condition on `AgentDefinition`, `ToolsAvailable`, informational like `KeyReady`, `Applied` and `Synced` (docs/api-conventions.md: only `Ready` is the promise).
   - It is present only when the definition declares tools and the runtime adapter can report on the profile's tool server. No tools, or a runtime without the report: no condition (not applicable is absence, as for `Synced`).
   - True `ToolsAvailable`: the runtime reports the tool server accepted and every declared tool is in its list.
   - False `ToolsMissing`: the list is empty, or lacks a declared tool (the message names the tools). False `ToolServerNotReady`: the runtime does not accept the tool server.
   - Unknown `ToolsUnknown`: the report is missing, unreadable or not understood. A fact that cannot be verified is Unknown, never a guess.
2. **`Ready` stays independent of it in 0.3.** No agent flips to not Ready because of this change. `kubectl get oad -o yaml` and the console's JSON API show the condition. The console's condition list shows it after the four, when present. Whether a missing tool should make an agent not Ready is revisited in 0.4, with proof of what the runtime reports.
3. The builtin runtime adapter (kagent) reads the `RemoteMCPServer` that the agent's tools point at: `status.conditions[type=Accepted]` and `status.discoveredTools[].name`. These field shapes were read on a live cluster in the healthy state only. What they hold when a backend of the tool server is gone is **not observed**; any value the adapter cannot interpret is Unknown. Until the nightly node-failure job or a live check shows it, the False mapping is proven only by unit tests with those shapes. The value is as fresh as kagent's own discovery. In the #307 case the upstream object may keep reporting Accepted with the old tool list while the tool server pod is stuck, so the condition may stay `True` then; this was not observed, and the nightly node-failure job does not check the condition yet. **This amendment does not claim that the condition detects #307.** An absent `discoveredTools` field is `Unknown`; only an explicit empty list is `False`.
4. The check is level-triggered, on the control plane's existing passes (a change of a definition, the 60 s resync). There is no early retry for a Ready agent with `ToolsAvailable=False`: at thousands of agents on one failing tool server it would multiply the work of the outage, so the 60 s resync is the cadence. Reads of the server object, failed reads too, are kept for 10 s and concurrent misses share one read (the cache holds at most 256 objects). Status holds our own fixed message per reason, never the upstream's text; a failed read has a fixed message and its error goes to the log only. Release 0.4 moves this to a watch. The adapter reads one `RemoteMCPServer` at most once per 10 s however many agents use it, so thousands of agents on one profile cost about one read per profile per 10 s. There is no watch on the kagent kinds (the controller watches its own definitions only, ADR 0007), no new loop and no per-agent poll. The control plane still runs one replica (no leader election); with several replicas each would do the same reads, and the status patch is idempotent.
5. **RBAC.** One rule is added to the control plane's Role in the agents namespace: `get` on `remotemcpservers` in `api.kagent.dev`. No list, no watch, no write, no Secret read. The admission guard does not change (it covers writes).
6. Upstream words stay in the adapter. The core knows an optional runtime interface and the reasons of the condition table; the vocabulary test passes.

**Not decided here.** Making the tool server move off a lost node (a ToolHive matter), `Ready=False` for a missing tool (0.4), and reading the ToolHive `VirtualMCPServer` backend count directly (it would need a second upstream kind and a Role in the tools namespace; the `RemoteMCPServer` is in the agents namespace and is already the object the agent uses).

**Test plan.** Go tests: the adapter maps the field shapes above to True, False and Unknown and reads a shared server once per window; the core sets the condition, keeps `Ready` unchanged, recovers without touching runtime objects, drops the condition when no tools are declared, and maps an unknown reason to Unknown. Chart test: the Role has exactly the new read-only rule. Live: the nightly job "node failure (two workers)" must show `ToolsAvailable=False` while the node is down (the test does not assert it yet).

## Amendment 5 (2026-12-24, issue #389): `ToolsAvailable` reads the profile's own tool server

Status: Accepted. Owner delegated the decision, 2026-12-24.

**Why.** On GKE on 2026-12-19 (kagent 1.0.1) the condition was `Unknown` with reason `ToolsUnknown` for the quick start agent and for an agent built in the console, while the agent called its profile tool correctly. The runtime's object for the profile's tool server (the `RemoteMCPServer`) was accepted but reported an empty list of discovered tools, and an empty list is not written at all, so the adapter of Amendment 4 read "no list" and said Unknown. The two tool servers that are not profiles reported 27 and 126 tools. So for a tool profile the condition could never be True. The cause is probably on the runtime's side, not the agent: the chart's `RemoteMCPServer` sets `actorJwt` (the per-session identity, which stays), and a source read of the runtime (reported by the project coordinator, not run live, not read by the author at the pinned 1.0.1) says that it then skips tool discovery on purpose and reports Accepted with reason `DiscoveryDisabled`. If so, the runtime never lists tools for our profile servers, and the second source below can only ever give the Accepted fact. Amendment 4 named this option under "Not decided here": read the tool server object ToolHive keeps for the profile.

**Decision.**

1. Two sources, in this order. First the tools adapter's own report on the profile's tool server: the `VirtualMCPServer` the chart renders for each profile, named `<mcp.virtual.name>-<profile>` in the tools namespace. Second, what Amendment 4 reads (the runtime's `RemoteMCPServer`).
2. The tools adapter first checks that the status is current: `status.observedGeneration` must be present and not older than `metadata.generation`, otherwise the state is **Unknown `ToolServerStatusStale`** (a status of an older spec, or one without a generation, says nothing about the spec the chart renders now; a stopped ToolHive operator leaves such a status behind). Then it says **True** when `status.conditions[type=Ready]` is `True` and every backend the profile draws its tools from is in `status.discoveredBackends` with status `ready`; the message says what was checked (the server and its backends, not the tool names). It says **False `ToolServerNotReady`** when Ready is `False`. It says **False `ToolsMissing`** when Ready is `True` but a backend of the profile is not listed or not `ready`; the message names the backends (our own catalog's names). Everything else is **Unknown**: no object, no Ready condition, a Ready status that is not True or False, no list of backends. An absent list is not an empty list. The state holds fixed messages, never the upstream's text.
3. The core takes a True or False from the tools adapter as the verdict. An Unknown, an error and "no source for this profile" fall through to the runtime's report, so nothing Amendment 4 reports is lost; when both are Unknown, the tools adapter's reason is the one shown, because it is the more specific. A state or reason outside the table is Unknown (as before). With no tools declared there is no condition, and nobody is asked.
4. **What True means, exactly.** The tool server of the profile is ready and every backend it draws from is ready. The adapter does not list tool names: the profile's filter (which tools it advertises) is rendered by the chart from the same values that make the catalog, so a ready backend is what the filter needs. It does not prove that one named tool answers a call. Tool names declared by a definition are checked against the profile's tool list by the plan before this (a definition may name only tools of the profile).
5. The catalog gets two optional fields per profile, `virtualServer` and `backends`, set together. A catalog without them (an older chart) gives the tools adapter no source, so the runtime is asked as before. The loader refuses one without the other, a name that is not an object name, and a `virtualServer` without `namespaces.tools`.
6. **RBAC.** One Role and RoleBinding in the tools namespace: `get` on `virtualmcpservers` in `toolhive.stacklok.dev`, **with `resourceNames` set to the profile servers that the chart renders**, nothing else. No list, no watch, no write, no Secret. Rendered only when the catalog has a tool profile. Why `resourceNames`: the kind can hold inline credential fields in its spec (header values, client secrets, telemetry and optimizer headers), and a get returns the whole object, status and spec together, so RBAC cannot limit the read to the status. The chart's own servers carry none of those fields (a chart test checks that on the full demo), but a server that an operator or a use case adds to the tools namespace could. With the names pinned, such a server is out of reach of a controller that by design never reads a Secret. The adapter also keeps only the fields it decides with (the Ready status, the generations, the names and status of the backends), never the object. The chart refuses a tool server whose Role name would be `openagentix-control-plane`, the name of this Role. The admission guard does not change (it covers writes).
7. **Scale.** The check stays level-triggered on the existing passes (60 s resync), with no early retry and no watch. The adapter reads a server object by name, keeps each read, a failed read too, for 10 s and shares one read between concurrent misses (at most 256 objects held). Thousands of agents on one profile cost about one read per profile per 10 s, and many clusters each read their own.
8. Upstream words stay in the toolhive adapter. The core knows an optional interface, `ToolServerState`, and the reasons of the condition table; the vocabulary test passes.

**Not decided here.** Whether `Ready` should follow this condition (0.4, with proof of what the objects report when a backend fails). Reading the tool server of the `-workload` variant (a container agent has no `ToolsAvailable`).

**Unverified.** The field shapes are from the ToolHive CRD of chart 0.67.1 (conditions with `Ready`, `discoveredBackends[].name` and `.status`) and from the live script `hack/ci/tool-accounts-live.sh`, which already reads `discoveredBackends` with status `ready` on kind. What the object holds when a backend is lost or the tool server pod is stuck (the case of issue 307) was not observed, so the False mapping is shown by unit tests only, and `Ready` of the server object may lag behind a lost pod. The live script asserts True for the quick start definition on kind (the run is recorded in the pull request); it has not been run on GKE.

**Test plan.** Go: the adapter maps each shape above, names the missing backends, reads in the tools namespace, has no source without a reader or a virtual server, and reads once for many agents; the core takes the adapter's verdict, falls through on Unknown, error and no source, gives a runtime without a report the adapter's verdict, and asks nobody when no tools are declared; the catalog loader refuses the malformed fields. The adapter marks a status of an older spec or without a generation as Unknown, keeps no part of the object, and does not remember a canceled read. Chart: the Role has exactly the one rule with `resourceNames` equal to the profile servers, is absent without profiles, no rendered tool server carries an inline credential field, a tool server cannot take the Role's name, and the checks that count tool server accounts leave out exactly that Role and its binding (name, namespace and rules). Real API server: the controller may get the named object and may not get another, list, or read a Secret in the tools namespace. Live: `hack/ci/tool-accounts-live.sh` waits for `ToolsAvailable=True` on the definition `quickstart`.

