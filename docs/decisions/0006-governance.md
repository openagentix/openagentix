# ADR 0006: Governance (who may call an agent, which tools it may use, where it may connect, what it remembers, what is recorded)

- **Status:** Round 1 (the A2A gate), round 2 (tool profiles and egress values) and round 3 (memory governance) are implemented, opt-in and proven on kind: see "Round 1 results", "Round 2 results" and "Round 3 results" at the end. The ADR records what the upstream code really does today and a small first slice to build, behind switches that are off by default.
- **Date:** 2026-11-24
- **Evidence:** source of the pinned releases, read in local clones: kagent v1.0.1 (commit `558e3d7`), Agent Substrate v1.0.1 (`7ce6f439`), agentgateway v1.7.0 (`26f5aeb`), ToolHive v0.67.1 (tag clone). Paths below are relative to each repository root and prefixed with the project name. Read-only `kubectl` on the kind cluster `kind-openagentix` for three facts (marked "live"). No model call, no Telegram message, no database connection was made for this record.

## Context

OpenAgentix now has agents, tools, memory, channels, schedules and notify, all wired by one chart. The security page (`docs/diary/features/security.md:65-83`) lists what is not protected. The biggest gaps:

1. The kagent controller port 8083 accepts any caller the NetworkPolicy lets through, and the caller names its own user with `X-User-Id`.
2. Every agent can call every tool of the vMCP.
3. Memory never expires, and nobody but an operator with `psql` can remove it.
4. There is no audit trail that says which person (or system) made an agent do what.

This ADR answers five questions. For each it gives the options, the evidence, a recommendation and an effort (S: up to a day, M: 2 to 4 days, L: a week or more). The MVP slice, values, compatibility rules and tests follow at the end.

## Findings that shape every answer

These are the facts the options depend on. Several of them correct what we believed before.

**F1. kagent's controller authentication is a chain, and the user part has only two modes.** The binary accepts `server.auth.mode` `insecure` or `trusted-proxy` and nothing else (kagent `go/core/cmd/controller/main.go:95-104`, `proto/kagent/config/v1/config.proto:154-163`). On top of that mode, two verifiers are stacked (kagent `go/core/pkg/app/app.go:338-346`):

- a ServiceAccount verifier, only when `server.auth.serviceAccount.authority` is set;
- the Substrate actor verifier, always.

Each verifier looks at the unverified token only to decide whether it is "its" token. If not, it passes the request down to the next verifier, and in the end to the user mode.

- The ServiceAccount verifier claims a token only when its `sub` starts with `system:serviceaccount:` or it has a `kubernetes.io` claim. Anything else falls through (kagent `go/core/internal/httpserver/auth/serviceaccount.go:32-44`). A token it claims is checked by a TokenReview for the fixed audience `kagent-invocation` (`serviceaccount.go:16`, `tokenreview.go:88-111`).
- `insecure` takes the user from `?user_id=`, then from `X-User-Id`, and otherwise uses `admin@kagent.dev` (`authn.go:24-31`).
- `trusted-proxy` needs exactly one `Authorization: Bearer` JWT. It reads `sub` (or a configured claim) **without checking the signature** (`proxy_authn.go:28-53`, `:72-79`).

This is why the earlier try with `serviceAccount.authority: kubernetes` still answered 200 without a token or with a garbage token. Neither token looks like a ServiceAccount token, so both fell through to `insecure`.

**F2. A verified ServiceAccount caller is one user.** The principal is `kubernetes:<authority>` plus the ServiceAccount UID (`tokenreview.go:69-75`). Memory and sessions are keyed by that principal. The bridge would lose its per-chat memory scope, and no header can override this.

**F3. The rest of port 8083 is just as open.** Port 8083 also serves gRPC and gRPC-Web for every kagent API, told apart by content type (kagent `go/core/internal/grpcserver/grpcweb.go:50-69`, `server.go:157`). That includes `MemoryService.List` and `MemoryService.Delete`, which act for the authenticated user (`proto/kagent/runtime/v1/memory.proto:10-16`). The default authorizer permits everything (`go/core/pkg/app/app.go:95-97`, `:140-147`). So in `insecure` mode, any admitted pod can list or delete any user's memories, and read any user's sessions, by naming that user.

**F4. Sandboxes reach the controller with a verified identity, not a header.** For the controller origin, kagent always injects an actor JWT (audience `kagent-runtime`, 300 s) into the sandbox's egress policy. A sandbox cannot supply that header itself: it is reserved (kagent `go/core/internal/substrate/policy.go:31-55`). The egress proxy overwrites or adds it (substrate `cmd/atenet/internal/router/egress/credentials.go:123`). The controller verifies actor tokens and never falls back to the user mode for them (kagent `go/core/internal/runtimeauth/provider.go:24-51`). So the `atenet-egress` peer on port 8083 is not a hole for user impersonation, as long as the egress injection works as read. Not tested live.

**F5. The agent's tool list is enforced inside the sandbox, by the agent's own process.** The Go ADK filters `tools/list` on the client side (kagent `go/adk/pkg/mcp/discovery.go:116-160`, `registry.go:180-193`). The vMCP is not told about it. Every agent also has a `bash` tool by default (kagent `go/adk/pkg/tools/builtin.go:276-315`). The switch is controller-wide, `runtimeDefaults.builtinTools.disableBash`, default false (kagent `helm/kagent/values.yaml:214-217`).

The egress proxy puts the actor JWT on any request to the vMCP origin (substrate `cmd/atenet/internal/router/egress/credentials.go:68-125`, kagent `go/core/internal/substrate/policy.go:18-30`). So a prompt-injected agent can use `bash` to call any vMCP tool directly. It needs no token of its own: the proxy adds the JWT. The `execute_tool_script` tool does the same from inside the vMCP. Its inner calls are checked only by Cedar (toolhive `pkg/vmcp/codemode/decorator.go:91-102`), and Cedar cannot tell agents apart (F6).

**F6. The actor JWT names a session, not an agent.** Its claims are `sub` = `actor/<atespace>/<name>` and `actor.ate.dev` = atespace, actor name and actor UID, with no template, label or agent claim (substrate `cmd/ateapi/internal/controlapi/actor.go:563-615`, `internal/actoridjwt/actoridjwt.go:84-128`). kagent names the actor `session-<id>` (kagent `go/core/internal/substrate/client.go:284`). The atespace is the Agent's Kubernetes namespace and cannot be configured (kagent `go/core/internal/substrate/actor_template.go:110`).

**F7. Substrate egress is deny-by-default per actor, and kagent already fills the allowlist.** With no policy, or a policy without rules, the egress proxy answers 403 (substrate `cmd/atenet/internal/router/egress/egress.go:259-270`, `api/ateapi/v1/ateapi.proto:604`). kagent compiles one rule per origin, from:

- the agent's models and tools ("Integration access inferred from models and tools is always included", kagent `go/api/v1alpha3/agent_types.go:56-65`);
- the controller origin;
- any `EgressPolicy` objects that the Agent lists in `spec.egressPolicyRefs` (kagent `go/core/internal/substrate/policy.go:21-68`, `go/core/internal/controller/reconciler.go:112`).

Rules match host (or SNI) and port only. They cannot match methods or paths (substrate `api/ateapi/v1/ateapi.proto:699`, `:733`, `:762`, kagent `go/api/v1alpha3/egresspolicy_types.go:25`). Live: the cluster has the `egresspolicies.api.kagent.dev` CRD and no `EgressPolicy` objects. Every agent therefore reaches only what its own models and tools imply.

**F8. A ToolHive vMCP really blocks the tools it filters out.** `aggregation.tools[].filter` hides a tool from `tools/list` (toolhive `pkg/vmcp/config/config.go:607-614`). `CallTool` returns not-found for any name that is not advertised (toolhive `pkg/vmcp/core/core_calls.go:25`, `:62-63`, `:90`). Code-mode inner calls go through the same `CallTool` (toolhive `pkg/vmcp/codemode/decorator.go:91-95`). Each VirtualMCPServer has its own `groupRef` and its own aggregation config. Nothing prevents two of them from serving one MCPGroup (toolhive `cmd/thv-operator/controllers/virtualmcpserver_controller.go:1083-1130`). The OIDC audience must be unique per server (toolhive `cmd/thv-operator/api/v1beta1/mcpoidcconfig_types.go:221-231`).

**F9. Memory expiry is not enforced, but upstream already has a per-user delete.**

- `PruneExpiredMemories` exists, but nothing in kagent calls it (kagent `go/core/internal/database/memory.go:125-139`; a search of the source finds only the definition).
- The search query does not filter on `expires_at` ("Expired rows remain searchable until pruned", `memory.go:53-66`).
- `MemoryService.List` and `Delete` act on the caller's own user id, for one agent. `Delete` removes all of that user's rows for the agent (kagent `go/core/internal/service/memory/service.go:176-211`, `memory.go:113-122`).
- Nothing on the write path filters the content (`service.go:254-274`).

## Question 1: A2A caller authentication

### Who calls port 8083 today

| Caller | Where | How it identifies itself today | Evidence |
|---|---|---|---|
| Telegram bridge | `openagentix-gateway`, pod label `app: telegram-bridge` | `X-User-Id: telegram:<chat id>`; it can already send a static `Authorization: Bearer` | `bridges/telegram/internal/a2a/client.go:66-77`, `charts/openagentix/templates/networkpolicy.yaml:88-91` |
| Agent Kourier broker | `agent-kourier` | `X-User-Id` = the Binding's `identity.userId` (default `kourier:<binding>`); a Binding can also carry `identity.tokenSecretRef`, an OIDC bearer token | `charts/openagentix/templates/channels.yaml:111`; live: `kubectl explain bindings.spec.identity` |
| Schedule CronJobs | `openagentix-schedules`, label `openagentix.io/component: schedule` | `X-User-Id: schedule:<name>` | `tools/a2a-call/internal/call/call.go:144`, `networkpolicy.yaml:97-101` |
| Agent sandboxes | through `atenet-egress` | actor JWT injected by the egress proxy (F4) | `networkpolicy.yaml:85-87` |
| Anything in namespace `kagent` | the controller, `kagent-ui`, `kagent-tools`, the worker pool `kagent-default` (live: deployments) | whatever it sends | `networkpolicy.yaml:84` |
| `networkPolicy.extraA2ACallers` | operator-chosen | whatever it sends | `networkpolicy.yaml:102-108` |
| An operator testing by hand | a throw-away pod in an admitted namespace | `X-User-Id` or nothing | `docs/diary/features/runtime.md:70-80` |

### Options

| | A. kagent `trusted-proxy` plus `serviceAccount.authority` | B. Our own small authenticating proxy ("A2A gate") in front of an `insecure` controller | C. agentgateway route in front of the controller | D. Our own controller build with a custom authenticator |
|---|---|---|---|---|
| What verifies the caller | TokenReview for ServiceAccount tokens (F1). Any other JWT is accepted unverified | TokenReview for projected ServiceAccount tokens with our own audience, plus hashed static keys for callers that only have a Secret (Kourier) | `jwtAuthentication` (issuer, audiences, JWKS inline or remote; agentgateway `controller/api/v1alpha1/agentgateway/agentgateway_policy_types.go:1212-1330`) or `apiKeyAuthentication` with per-key metadata (`:1426-1470`) | anything we write, plugged in through `app.Options.Authenticator` (kagent `go/core/pkg/app/app.go:95-97`) |
| Where `X-User-Id` comes from | the ServiceAccount UID: one user per caller (F2). The bridge loses per-chat memory | the gate sets it. Rules per caller say which values are allowed (bridge: prefix `telegram:`; schedule `x`: exactly `schedule:x`; Kourier key: one fixed id) | a CEL `transformation` can `set` and `remove` headers (`agentgateway_policy_types.go:2737-2814`). Checking a header against the caller's allowed prefix in `authorization` CEL was not verified | anything |
| Blocks the other APIs on 8083 (F3) | no | yes: it passes only the A2A paths | yes, if routes match only A2A paths. Not verified how gRPC-Web would look to the route |
| Forgery by an admitted pod | still possible: an unsigned JWT is accepted | possible only from pods that the NetworkPolicy still admits directly (namespace `kagent`, see below) | same as B |
| Streaming (`SendStreamingMessage`, SSE) | native | must flush. Go `httputil.ReverseProxy` with `FlushInterval: -1`, to be tested | not verified: the A2A plugin does not inspect `text/event-stream` (agentgateway `crates/agentgateway/src/a2a/mod.rs:240-246`); pass-through is inferred |
| Kubernetes token check | built in | TokenReview (needs the `system:auth-delegator` binding) | remote JWKS from the API server needs credentials; whether agentgateway can send them is not verified |
| Moving parts | none new, but it breaks per-chat memory | one small Go Deployment (about 300 lines plus tests), same style as `services/notify` | a second Gateway and policy on agentgateway, CEL rules that are hard to test offline |
| Upgrade risk | low | low: it speaks plain HTTP to kagent | medium: two products' semantics combined |
| Effort | S, but not acceptable alone | M | M, with more unknowns |

D gives the cleanest result: a verified caller and an allowed delegated user id inside kagent itself. But it means owning a controller image. The authenticators live in kagent's `internal` packages, so we would rewrite them. Every kagent upgrade then becomes our build. Effort L. Rejected for now. It stays the upstream ask (below).

### Recommendation: B, the A2A gate

1. A Deployment `a2a-gate` in `openagentix-gateway` (new code in `services/a2a-gate`) with a ServiceAccount bound to `system:auth-delegator`. This is the only cluster-scoped permission it needs. It is a reverse proxy to `kagent-controller:8083`.
2. **Authentication.** A request must carry `Authorization: Bearer <token>`. The gate accepts two kinds:
   - a projected ServiceAccount token with the audience `openagentix-a2a` (TokenReview, cached for up to 30 s, the same as kagent's own cache in `tokenreview.go:18-21`);
   - a static key whose SHA-256 is listed in a Secret. `install.sh` creates these keys, the way it creates the gateway virtual keys, and never prints them.
3. **Authorization, per caller.** Rules come from values and are rendered into a ConfigMap:
   - which agents the caller may call (`POST /agents/<namespace>/<name>` and the agent card `GET`);
   - which user ids it may assert: an exact value, a prefix, or "fixed" (the gate sets it).

   Anything else gets 403. That includes gRPC (`application/grpc*`), gRPC-Web and the REST API.
4. **Identity.** The gate deletes the caller's `Authorization`, any `X-User-Id` that breaks the caller's rule, and the `user_id` query parameter. The query parameter matters: `insecure` reads it before the header (`authn.go:25-28`). The gate then sets `X-User-Id` itself. The controller stays in `insecure` mode and never sees a caller credential.
5. **NetworkPolicy.** With the gate on, port 8083 admits only:
   - the gate pod;
   - `atenet-egress` (F4);
   - namespace `kagent`.

   The bridge, Kourier, schedule and `extraA2ACallers` peers move to the gate's own ingress policy. The `kagent` namespace peer stayed in round 1 and was narrowed to the UI pods after the review (see "Round 1 review and fixes").
6. **How each caller authenticates:**
   - **Bridge:** a projected token volume (audience `openagentix-a2a`, `expirationSeconds: 3600`). The client reads the token file again on every request, because the kubelet rotates it. The bridge already sends a bearer token when one is set (`client.go:75-77`); it needs a file source instead of a fixed string. Rule: agent `bridge.agent`, user id prefix `bridge.userIdPrefix` (default `telegram:`).
   - **Schedules:** one ServiceAccount per schedule (`schedule-<name>`) and a projected token volume. The pod keeps `automountServiceAccountToken: false` (`charts/openagentix/templates/schedules.yaml:76`); the projected volume is explicit. `tools/a2a-call` gets `A2A_TOKEN_FILE`. Rule: agent = the schedule's agent, user id exactly `schedule:<name>`. (Corrected after the round 1 review: this does **not** close "anyone who can create a labelled pod there can call any agent". Whoever may create pods in `openagentix-schedules` can mount a projected token of any ServiceAccount in that namespace and so act as any schedule. The boundary is the RBAC for creating pods in that namespace and in the bridge's. A per-schedule ServiceAccount only limits what one stolen token can do and makes the audit line name the schedule.)
   - **Kourier:** one static key per Binding, in a Secret in `openagentix-channels`, referenced by `identity.tokenSecretRef`. Rule: agent = the Binding's agent, user id fixed to the Binding's `userId`. The gate ignores whatever `X-User-Id` Kourier sends. Kourier refuses static `Authorization` and `X-User-Id` headers on the AgentBackend (live: `kubectl explain agentbackends.spec.headers`), so `tokenSecretRef` is the only way. Kourier's documentation calls it an "OIDC bearer token". Whether Kourier sends a non-JWT value unchanged is **not verified**. If it does not, the gate also accepts an HS256 JWT signed with a per-Binding key.
   - **Operator by hand:** `kubectl create token <sa> --audience openagentix-a2a` for a ServiceAccount listed in `a2aGate.callers`.
   - **Sandboxes:** unchanged (F4).
7. **Audit line.** The gate writes one JSON line per request: time, caller (ServiceAccount or key name), agent, the user id (see the open decision on hashing), `contextId` from the request, trace id from `traceparent`, status and duration. It never logs the message text.
8. **Upstream asks.** (a) `trusted-proxy` should verify the JWT signature against a configured JWKS. (b) A verified ServiceAccount should be allowed to act for a delegated user id under a rule. Either one would let the gate shrink or go away.

Effort: M for the gate (code and Go tests), S for the chart, S for the bridge and `a2a-call` changes, S for the Kourier keys in `install.sh`.

## Question 2: per-agent tool permissions

### What exists, and what enforces it

| Mechanism | Enforced where | Can a prompt-injected agent get around it? | Evidence |
|---|---|---|---|
| `AgentTemplate.spec.tools[].mcp.tools` (our `agents[].tools`) | in the sandbox, by the Go ADK filtering `tools/list` | **yes**: `bash` reaches the vMCP origin with the injected JWT; `execute_tool_script` calls any tool the vMCP advertises | F5 |
| Cedar `toolAccess` on the one vMCP | in the vMCP | no, but it can only key on atespace or session, and all agents share the atespace `kagent` | F6, `charts/openagentix/templates/mcp.yaml:30-35` |
| One VirtualMCPServer per permission group ("tool profile"), each with a tool `filter`, each agent pointing at its own profile's RemoteMCPServer | in the vMCP (filtered tools are not-found, also inside code mode) and in Substrate egress (the agent's allowlist contains only the origins its tools imply, so other profiles' vMCPs answer 403) | no, as far as the source shows. Not tested live | F7, F8 |
| One Kubernetes namespace per agent, hence one atespace per agent, plus Cedar keyed on the atespace | in the vMCP | no | F6; the chart puts every agent in `kagent.namespace` |
| `MCPToolConfig` (`toolsFilter`, `toolsOverride`) | in the vMCP, per workload | as the profile option; it is the reusable form of the inline filter | toolhive `cmd/thv-operator/api/v1beta1/toolconfig_types.go:25-35`, `pkg/vmcp/config/config.go:602` |

### Recommendation: tool profiles

A values block `mcp.profiles`. Each profile renders:

- one more VirtualMCPServer `tools-<profile>` on the same MCPGroup, with `aggregation.tools[]` filters that list its tools per workload;
- an MCPOIDCConfig audience `openagentix-vmcp-<profile>` (audiences must be unique, F8);
- a RemoteMCPServer `toolhive-vmcp-<profile>` in `kagent` with `actorJwt` for that audience;
- its share of the vMCP NetworkPolicy and observability scrape targets.

An agent sets `toolProfile: <name>`, and its tools then come only from that server. The render fails if an agent lists a tool that is not in its profile. This keeps the ADK list as a convenience and moves the real limit to the vMCP and the egress proxy.

Agents without `toolProfile` keep the shared vMCP, which stays as it is. So the default render does not change.

`execute_tool_script` is a per-profile switch (`codeMode`), because code mode is granted by the vMCP config, not per principal (toolhive `pkg/vmcp/config/config.go:1206-1213`). Inside a profile it can call only that profile's advertised tools.

Cost: one vMCP pod per profile. Its memory was not measured; the whole tool layer idles at about 112 MiB over 6 pods (`docs/diary/features/tools.md:70`). On the fixed 6 CPU / 8 GB demo VM, plan for one or two profiles.

The namespace-per-agent option is cleaner for Cedar, but it moves Secrets, ModelConfigs, RemoteMCPServers and NetworkPolicies into many namespaces. Effort L. Deferred.

Separately, `disableBash` is controller-wide. Turning it off shrinks what an injected agent can do, but only for every agent at once, and skills that run scripts would break. That is a decision for the owner (below). With profiles, `bash` no longer widens tool access. It can still reach the other origins the agent's own allowlist holds, such as the model gateway with the agent's own key.

Effort: M (chart, render-time checks, tests). The vMCP-per-profile pattern needs one live proof before the switch is documented as supported.

## Question 3: egress control per agent

**Today** (F7):

- **Sandboxes.** They reach only the origins their agent's models and tools imply: the model gateway (and the memory alias), the vMCP, the controller, and the OTLP endpoint when tracing is on (ADR 0003, round 1, "no egress policy had to be written by hand"). Everything else gets 403 from `atenet-egress`. That is already per agent.
- **Tool servers.** The real internet egress happens in the tool servers, which are ordinary pods outside Substrate:
  - `fetch` in `mcp-tools` can reach any URL. kindnet does not enforce internet egress (`docs/diary/features/security.md:71-72`).
  - `notify` posts to chat APIs by design.

**What Substrate offers:** host (exact or leftmost wildcard) and port per rule, with `http`, `https` or `tls_passthrough`, and header injection with a secret or an actor JWT. It offers no methods, paths or CIDRs (F7; substrate `api/ateapi/v1/ateapi.proto:796-860`). The per-agent object is kagent's `EgressPolicy` (`destinations[].origin`, optional `authentication`), referenced by `Agent.spec.egressPolicyRefs` (kagent `go/api/v1alpha3/egresspolicy_types.go:17-78`).

**Recommendation:**

1. **Extra origins.** `agents[].egress.allow` (a list of `https://host[:port]` origins) renders one `EgressPolicy` named `<agent>-egress` and adds it to the Agent's `egressPolicyRefs`. Absent means nothing renders and nothing changes. Effort S. It matters only when a skill or `bash` needs an outside API. Tools that reach the internet do so from their own pods.
2. **Internet egress of `fetch`.** Restricting `fetch` per agent means one `fetch` server per profile with an allowlist. Whether gofetch has a host allowlist is not verified. Otherwise it takes a NetworkPolicy egress rule on an enforcing CNI, or an HTTP egress proxy. Deferred: it is a tool-server question, not a Substrate question.
3. **Live canary for the claim in F7.** `bash` in a sandbox does `curl https://example.com`, and the expected answer is 403 from the egress proxy. Not run.

## Question 4: memory governance

| Need | Today | Options | Recommendation | Effort |
|---|---|---|---|---|
| Expiry | `ttlDays` only sets `expires_at`; nothing prunes and search ignores it (F9) | (a) a CronJob in `kagent` that runs the same SQL as `PruneExpiredMemories` (extends rows read at least 10 times by 15 days, deletes the rest; `memory.go:125-139`) with kagent's database Secret; (b) upstream: call the prune function on a timer and filter expired rows in search | (a) behind `memory.expiry.enabled`, plus the upstream issue (b). Using upstream's own statement keeps the behaviour the same when upstream turns it on | S |
| "Forget me" | operator `psql` (`docs/diary/features/memory.md:56-63`) | `MemoryService.Delete` for the caller's own user and one agent (F9), reached through the A2A gate | after Q1: a bridge command `/forget` that calls `Delete` for the chat's own user id through the gate (gRPC-Web on 8083, as ADR 0002 used). The gate allows that RPC only for callers whose rule sets `memory: true` and only with their own user id | M |
| Listing | `psql` | `MemoryService.List`, same scoping | a bridge command `/memories` (shows the user's own memory texts in their own chat), same gate rule | S after the above |
| Secrets in memory | prompt advice only; no filter on the write path (`service.go:254-274`) | (a) a scan in the expiry job that deletes rows matching a short list of high-confidence patterns (private-key headers, provider key prefixes) and logs only a count; (b) a filter in the save path (needs kagent changes) | (a) as a later step, opt-in | S |
| Memory of a Kourier Binding or schedule | one scope per Binding or schedule (`memory.md:79-80`) | unchanged | no change; documented | none |

Without Q1, list and delete are unsafe: anyone admitted could forget or read another user's memories (F3). So Q4 comes after Q1.

## Question 5: audit

**What we already have** (ADR 0003, `docs/decisions/0003-observability.md:15-23`, `:52-66`):

- gateway cost and tokens per agent virtual key;
- vMCP `AUDIT` lines with the tool, the outcome and `subjects.user_id` = the session actor (toolhive `pkg/audit/auditor.go:537-555`);
- the bridge's `turn` line with a salted chat hash;
- the `a2a-call` summary;
- traces joined by `contextId` and trace id (`hack/trace-turn.sh`).

**What is missing for an audit trail:**

1. **Who called.** Today nothing authenticated records which caller started a turn. The gate line (Q1) is that record.
2. **Which agent used a tool.** The vMCP subject is the session, not the agent (F6). With tool profiles, the vMCP server name says the profile. The join from session to agent and user lives in kagent's session table, or in traces through `gen_ai.conversation.id`. The vMCP can add more subject fields only from Go code (`WithSubjectEnricher`, toolhive `pkg/audit/subject_enricher.go:10-70`), not from config.
3. **Cost per person.** The gateway counts per agent key. Per-user cost needs a join on the trace or `contextId`. The bundled Jaeger drops `user.id` on purpose (ADR 0003).
4. **Durability.** Everything is pod stdout. A log shipper or a persistent store is an operator choice; we document the fields.

**Recommendation:** the gate line in round 1, and a documented join recipe that extends `hack/trace-turn.sh` (caller → `contextId` → tools → cost) in round 2. A durable or tamper-evident store is deferred.

## Proposed MVP slice

Three rounds, in this order:

1. **Round 1: the A2A gate** (Q1, plus the audit line of Q5). `services/a2a-gate`, chart block `governance.a2a`, bridge and `a2a-call` token files, per-schedule ServiceAccounts, Kourier Binding keys from `install.sh`, NetworkPolicy switch. Live canary on kind.
2. **Round 2: tool profiles** (Q2) and the egress values (Q3, item 1). `mcp.profiles`, `agents[].toolProfile`, `agents[].egress.allow`, render-time checks, live canary of `bash` and code mode against a second profile.
3. **Round 3: memory governance** (Q4). The expiry CronJob, `/forget` and `/memories` in the bridge through the gate, and the opt-in secret scan. The upstream issues for prune and `trusted-proxy` verification are filed by then.

### Values sketch

```yaml
governance:
  a2a:
    enabled: false                 # off: nothing below renders, port 8083 policy unchanged
    namespace: openagentix-gateway
    image: {repository: openagentix/a2a-gate, tag: dev, pullPolicy: IfNotPresent}
    audience: openagentix-a2a      # projected ServiceAccount tokens must carry it
    keysSecret: a2a-gate-keys      # SHA-256 hashes of static keys (install.sh, never printed)
    audit:
      userId: hash                 # hash | raw  (owner decision, see below)
    # Rules for the chart's own callers are derived (bridge, schedules, bindings). Extra callers:
    callers: []
    #  - name: ci-smoke
    #    serviceAccount: {namespace: ci, name: smoke}
    #    agents: [assistant]
    #    userId: {exact: "ci:smoke"}          # or {prefix: "..."} or {fixed: "..."}
    #    memory: false                        # may call MemoryService List/Delete for its own ids
mcp:
  profiles: []                     # empty: only the shared vMCP, as today
  #  - name: research
  #    codeMode: false
  #    tools:
  #      fetch: [fetch]
  #      osv: [query_vulnerability, get_vulnerability]
agents:
  - name: assistant
    # toolProfile: research          # tools then come only from vMCP tools-research
    # egress:
    #   allow: ["https://api.github.com"]   # renders EgressPolicy assistant-egress
memory:
  expiry:
    enabled: false
    schedule: "17 3 * * *"
    secretScan: false
```

### Default-off and compatibility rules

- With `governance.a2a.enabled: false`, `mcp.profiles: []`, no `toolProfile`, no `egress`, and `memory.expiry.enabled: false`:
  - the default render must be byte-identical to the commit before (`cmp`);
  - every demo values file must render byte-identically too;
  - the same rule as ADR 0003.
- Turning the gate on changes how callers are reached:
  - the bridge's and `a2a-call`'s A2A URL becomes the gate Service;
  - the controller NetworkPolicy loses those peers.

  `install.sh` must apply the gate and the token volumes in one `helm upgrade`, so there is no window where callers are cut off. It needs no kagent Helm change and no controller restart. This matters, because rolling the controller is risky on this node (ADR 0003).
- `extraA2ACallers` keeps working with the gate off. With it on, the chart fails the render if `extraA2ACallers` is set without a matching `governance.a2a.callers` entry, so a caller is never silently cut off.
- Memory scopes do not change. The user ids the gate allows are the ones the callers send today (`telegram:`, `schedule:`, `kourier:`), so existing memories stay reachable.

### Test plan

- **Chart tests** (`charts/openagentix/tests/run.sh`), written first:
  - default and demo renders byte-identical;
  - gate on renders a Deployment, a ServiceAccount, a ClusterRoleBinding to `system:auth-delegator`, a rules ConfigMap without secrets, and a gate ingress NetworkPolicy;
  - port 8083 peers are exactly the gate, `atenet-egress` and `kagent`;
  - the bridge has a projected token volume with the audience;
  - each schedule has its own ServiceAccount and keeps `automountServiceAccountToken: false`;
  - Bindings get `tokenSecretRef`;
  - profiles render a vMCP, an OIDC config with a unique audience and a RemoteMCPServer;
  - the render fails for a tool that is not in the profile, for an unknown profile, and for `extraA2ACallers` without a rule;
  - `egress.allow` renders an `EgressPolicy` and `egressPolicyRefs`;
  - no Secret values anywhere.
- **Go unit tests for the gate** (`-race`, standard library plus `client-go` for TokenReview with a fake):
  - no token, a wrong audience or an expired token gets 401;
  - an agent outside the rule gets 403;
  - a user id outside the prefix, exact or fixed rule gets 403 (fixed overwrites);
  - the `user_id` query parameter is removed;
  - `Authorization` is never forwarded;
  - gRPC, gRPC-Web and non-A2A paths get 403, except the memory RPCs for callers with `memory: true`;
  - SSE is flushed per event;
  - canary strings in the message text never reach the audit line.
- **Go tests for the bridge and `a2a-call`:** the token file is re-read on each request, and a missing file is a clear error.
- **Live canary on kind**, at most three model calls:
  1. A direct call to 8083 from the bridge pod times out. A call to the gate without a token gets 401.
  2. A bridge-ServiceAccount token that claims `schedule:demo-brief` gets 403.
  3. A manual schedule Job reaches `TASK_STATE_COMPLETED` through the gate (one model call).
  4. A signed demo webhook ends with `outcome=completed` through the gate (one model call).
  5. In round 2, `bash` in a sandbox of a profile agent calls the shared vMCP and gets 403 from the egress proxy, and `execute_tool_script` calling a tool outside the profile gets not-found (stub model, no paid call).
  6. In round 3, `/forget` and `/memories` are covered by unit tests only (no Telegram messages). The expiry job is run once by hand. It must finish and log only counts. A row cannot be made to expire sooner than `ttlDays: 1` without editing the database, so the deletion of an expired row is proven by a Go or SQL test against a throw-away PostgreSQL, not on the cluster.

## Out of scope and deferred

- One namespace or atespace per agent and Cedar keyed on it (L).
- A custom kagent controller build (option D).
- Narrowing the `kagent` namespace peer on port 8083 to pod labels (needs a log check first).
- Restricting `fetch` per host.
- A tamper-evident or durable audit store; per-user cost dashboards; USD budgets.
- Content filters on prompts or tool results (prompt injection is still not solved).
- Revocation of actor JWTs before expiry; rotation of virtual keys and gate keys.
- Slack-specific identity: in a bound Slack channel, everyone shares the Binding's identity.
- Multi-tenant hardening (ADR 0001 says neither runtime is ready for hostile tenants).

## Decisions only the owner can make

1. **User ids in the gate's audit line:** raw (`telegram:<chat id>` is personal data, but it is what an audit needs) or a salted hash, as in the bridge's log. Settled for round 1: `hash` is the default, because a chat id must not appear in logs; `raw` stays an explicit operator switch.
2. **`bash` for every agent:** keep it (skills can run scripts) or set `disableBash` controller-wide. The switch is not per agent, and turning it on rolls the controller.
3. **Memory expiry by our own CronJob** with kagent's database credentials, or wait for upstream to call its own prune function.
4. **Pod budget for tool profiles** on the fixed 6 CPU / 8 GB VM: how many extra vMCP pods are acceptable.

Settled on 2026-11-24. The owner asked for sane defaults on all four:

- Decision 1: the audit line stores a salted hash of the user id; `raw` is an explicit switch.
- Decision 2: `bash` stays on. Skills run scripts through it, and the switch is controller-wide. The risk is contained by tool profiles and the deny-by-default egress of round 2.
- Decision 3: our own expiry CronJob, off by default, reusing kagent's prune statement. It is removed when upstream calls its own prune function.
- Decision 4: the chart sets no limit on tool profiles. The demo values ship exactly one, which is what the 6 CPU / 8 GB node can carry.


## Not verified

- The egress proxy's actor-JWT injection on the controller origin (F4), and the 403 for undeclared origins (F7), were read in the source, not observed live.
- Kourier's handling of a non-JWT value in `identity.tokenSecretRef`, and whether it still sends `X-User-Id` when a token is set.
- Which pods in namespace `kagent` call port 8083.
- SSE through a Go reverse proxy to kagent; SSE through agentgateway.
- agentgateway: remote JWKS from the Kubernetes API server, CEL on request headers in `authorization`, and the order of `transformation` against `jwtAuthentication`.
- That `aggregation.tools[].filter` applies to `MCPServerEntry` backends (`knowledge`, `delivery`) as it does to `MCPServer` workloads.
- The memory and CPU of one extra vMCP pod.
- Whether gofetch can be limited to a host allowlist.

## Round 1 results (2026-11-24)

Round 1 is built, tested and run on the kind cluster. Rounds 2 and 3 are not started. The gate is **off by default** and is **on** in the demo cluster after this run.

### What was built

- `services/a2a-gate`: a Go reverse proxy with no dependency outside the standard library (33 tests with `-race`; coverage 90% for the proxy, 80% for authentication). It follows Question 1, items 2 to 5 and 7:
  - A projected ServiceAccount token is checked by a TokenReview for the audience `openagentix-a2a` (a good answer cached 30 s, a refusal 5 s). A static key is matched by its SHA-256 against the files of a mounted Secret.
  - Each caller has a rule: the agents it may reach and a user id rule (`exact`, `prefix` or `fixed`). The rules file is strict JSON; an unknown field stops the gate at start.
  - Only `POST /agents/<ns>/<name>` (also `message:send` and `message:stream`, with or without `/v1`) and the agent card `GET` pass. Everything else gets 403, `application/grpc*` included. The gate removes `Authorization`, the whole query string, `Cookie`, `Baggage`, the `X-Forwarded-*` headers and a few identity headers, and sets `X-User-Id` itself.
  - SSE passes with `FlushInterval: -1`; a test proves that the first event arrives before the second is written.
  - One audit line per request: time, caller, agent, user id (salted hash `h:` and 8 hex digits, or raw), `contextId`, trace id, status, duration, method and, for a refusal, a `reason` from a closed set. At most 64 KiB of the body is read to find `contextId` (`A2A_GATE_SNIFF_BYTES`); the body is never logged and is passed on whole.
- Chart: `governance.a2a` and `templates/governance.yaml`, as in the values sketch, with one addition: `sourceHash` (the same rollout trick as the other services). Callers authenticate as designed: projected token volumes for the bridge and for each schedule (one ServiceAccount per schedule, `automountServiceAccountToken: false` kept), `tokenSecretRef` on every Kourier Binding, AgentBackend, bridge and schedule URLs at the gate, the changed port-8083 policy, the gate ingress policy, and the render failure for `extraA2ACallers` without a rule. 78 new chart assertions (703 in all, 0 failing).
- `bridges/telegram` and `tools/a2a-call`: `A2A_TOKEN_FILE`, read again on every request; a missing or empty file is a clear error and nothing is sent.
- `install.sh` and `uninstall.sh`: image build and load, one key Secret per Kourier binding (`a2a-key-<binding>`, created only when absent) and the hash Secret `a2a-gate-keys` (derived from the key Secrets on every run, one field manager per key), all before the one `helm upgrade`. `PURGE_SECRETS=1` removes them.
- `components/governance/demo-values.yaml` turns the gate on.

### Compatibility check

The default render and nine demo or option renders (default, channels, schedules, notify, observability, graph, all five demo files together, bench, `extraA2ACallers`, and `networkPolicy.enabled=false` with channels and schedules), each with and without the Kourier API version, were rendered from `HEAD` (a `git archive` copy) and from the working tree and compared with `cmp`: 20 of 20 identical.

### Live canary (kind, context `kind-openagentix`)

Steps 1 to 4 of the canary. Two model calls were made in all (the agent turn of step 3 and the one of step 4; the gateway log shows two chat completions).

1. **Direct call and no token.** A pod with the bridge's labels calling `kagent-controller:8083` timed out (curl exit 28 after 6 s). The gate answered 401 without a token and 401 with a garbage token. Passed.
2. **A bridge token claiming another identity.** A token of the bridge's ServiceAccount (`kubectl create token`, audience `openagentix-a2a`) that sent `X-User-Id: schedule:demo-brief` got 403 (audit `reason: user_id`). The same token got 403 with no user id, 200 for the agent card of `assistant`, 403 for the card of another agent, 403 for gRPC to `MemoryService/List`, 403 for gRPC-Web on the agent path and 403 for `/api/sessions`. A token with the default audience got 401. Passed.
3. **A schedule through the gate.** A Job built from the CronJob `demo-brief` (its ServiceAccount, projected token, A2A URL and user id `schedule:demo-brief`) reached `TASK_STATE_COMPLETED` in 21.7 s. Audit line: `caller: schedule-demo-brief`, `agent: kagent/assistant`, `user_id: h:713e157c`, status 200, 21555 ms, and the trace id the Job printed. Passed (see the deviation below).
4. **A signed webhook through the gate.** A signed `question.asked` event to `demo-webhook` was accepted (HTTP 200), Kourier logged `session turn ended` with `outcome: completed`, and the gate logged `caller: kourier-demo-assistant`, user id `h:98845f7b` (the gate fixed it to the Binding's id), status 200, 10459 ms, the same trace id as Kourier's. Before that, both Bindings went `Ready=True` through the gate with their static keys (the agent card, status 200). Passed.

After the run the gate is on and healthy: `a2a-gate` 1/1 with no restart, the bridge 1/1 with its projected token and the gate URL, both Bindings Ready, the agent Ready.

### Findings

- **Kourier 0.6.0 sends the static key unchanged.** In its source (`internal/identity/token.go`, `internal/dialect/kagentv1/kagentv1.go`) the value of `identity.tokenSecretRef` is read from the Secret on every call (any non-empty value without control characters) and sent as `Authorization: Bearer <value>`. It sends `X-User-Id` only when there is no token, never both. So no JWT is needed and the HS256 fallback was not built. The live run confirmed it.
- **A Secret mounted for a non-root user needs `fsGroup`.** The first gate pod had no `fsGroup`, so the key hashes (mode 0440) were unreadable and every Kourier call got 401. Root cause found from the audit line (`reason: bad_token`), fixed with `fsGroup: 65532`, a chart test, and a warning in the gate for any key file it cannot use (`key hash file unusable`, once per file).
- **Kourier checks a Binding only every 5 minutes.** After the fix the Bindings turned Ready about 5 minutes later, not at once.
- The Kourier broker needs `list` and `watch` on the key Secrets: the chart adds `a2a-key-<binding>` to the `resourceNames` of the existing Role.
- The Kourier egress policy (marker ConfigMap) and the schedule egress policy had to point at the gate, or the callers would have been cut off by their own policies.

### Deviations from this ADR, and why

- **No `client-go`.** The gate calls the TokenReview REST endpoint with the standard library. That keeps the image and the module free of dependencies, and the fake is a plain `httptest` server.
- **JSON rules, no YAML.** The rules ConfigMap is JSON, so the gate needs no YAML library.
- **The whole query string is dropped,** not only `user_id`. A2A uses no query, and an allow-nothing rule is easier to trust.
- **Canary step 3 used a different prompt.** The demo schedule's own prompt ends by delivering a message to the owner's Telegram chat through notify. No Telegram message was to be sent, so the Job was made from the CronJob's pod template with the same ServiceAccount, token, URL and user id, but the prompt "Reply with exactly one word: pong. Do not use any tool." and no prompt volume. The path through the gate is the same. Canary step 4 used the same short question for the same reason.
- **Metrics were not added** to the gate (the audit line is the record for round 1).
- **The agent card `GET` carries no user id** upstream when the rule is `prefix`; with `exact` or `fixed` the gate sets it.
- Added beyond the ADR, to close small holes: `Cookie`, `Baggage`, `X-Agent-Name`, `X-Share-Token`, `X-Kagent-Insecure-Runtime-Identity` and `X-Forwarded-*` are removed; request bodies over 8 MiB get 413; the gate answers 503 when TokenReview itself fails (it fails closed).

### Not verified

- The bridge calling the gate end to end. The bridge pod runs with the projected token and the gate URL and is Ready, and its ServiceAccount's token is accepted by the gate (step 2), but no Telegram message was sent, so a real chat turn through the gate was not run. It is covered by the client tests (token re-read, missing file).
- Token rotation by the kubelet (the file is read again on every request; no one-hour wait was done).
- SSE through the real controller. Flushing is tested against a fake upstream; no streaming request was sent live.
- Which `message:send` and `message:stream` REST paths kagent really serves. They are allowed because A2A 1.0 defines them; only the JSON-RPC `POST` and the card `GET` were seen live.
- That the Substrate egress proxy still reaches port 8083 (F4) with the new policy. The agents answered in steps 3 and 4, which suggests the sandboxes still reach the controller through `atenet-egress`, but the actor-JWT injection itself was not inspected.
- Behaviour with more than one gate replica, a gate restart during a long stream, and rotation of a Kourier key (a new key Secret value needs the hash Secret updated by `install.sh`, then the gate reads it within about a minute).
- The `kagent` namespace peer on port 8083 is unchanged: a pod there can still impersonate a user.
- A fresh install from an empty cluster with the gate on.

## Round 1 review and fixes (2026-11-24)

A security review of round 1 found one critical hole, three important problems and two smaller ones. All are fixed and were run on the kind cluster. Each fix started with a test that failed.

### Findings and fixes

**C1, critical: the kagent UI was an open relay around the gate.** No NetworkPolicy selected the `kagent-ui` pods. Its nginx proxies `/api/`, `/a2a/` and `/mcp` to the controller and passes `X-User-Id`, and the controller serves every API (memory, sessions, A2A) over gRPC-Web on that path. A pod in `default` got HTTP 200 from `POST /api/kagent.runtime.v1.MemoryService/List` on `kagent-ui:8080`. The hole existed with the gate off too, and the gate's own policy work did not touch it. The `kagent` namespace peer on port 8083 also admitted every pod of that namespace.

- Fix: a new NetworkPolicy `openagentix-kagent-ui` selects the UI pods (`app.kubernetes.io/component=ui`, `app.kubernetes.io/name=kagent`) and admits nobody. `networkPolicy.kagentUI.allowFrom` lists peers (`namespace`, optional `podLabels`) for the UI port. It renders whenever `networkPolicy.enabled` is true, which is the default, so **the default render changed on purpose**. The 8083 policy now admits the UI pods by label instead of the whole `kagent` namespace.
- Evidence for the narrowing: in the kagent source only the UI proxies to the controller from inside the namespace; `kagent-tools` has no controller URL (its settings are the tools port, metrics and Prometheus and Grafana URLs); the sandboxes get the controller URL as their control plane address and their traffic leaves through `atenet-egress`, which stays a peer. Live: after the change an agent turn through the gate completed, so the sandbox path works.
- Proof on the cluster: the List probe with `X-User-Id: probe:none` and an empty body, from a pod in `default`, in `openagentix-gateway` and in `kagent`, timed out (curl exit 28, no HTTP status). `kubectl port-forward` to the UI still works with kindnet (root page and `/health` answered 200, `/api/version` through the UI answered 200, the UI pod stayed Ready with no new restart). Port-forward is the way to open the UI. A CNI that also filters the kubelet's connection would need `allowFrom`.
- Not covered: the UI still proxies `/a2a/` and `/mcp` to the controller for anyone who may reach it, which is why the UI is closed rather than the gate being relied on. A pod of the controller calling its own Service was not seen in the source; if a future version does that, the narrowed policy would need the controller pods as a peer.

**I1, important: cheap memory exhaustion of the gate.** Only `ReadHeaderTimeout` was set, headers could be 1 MiB, the body sniff took 64 KiB per request and waited with no deadline, and the pod limit is 64 MiB.

- Fix: `MaxHeaderBytes` 16 KiB (431 above it); a read deadline of 10 s for the start of the body, set with `http.NewResponseController` and cleared before the request is proxied, so long uploads and streams are not cut (408, `reason: body_timeout`); at most `A2A_GATE_MAX_INFLIGHT` (default 128, chart `governance.a2a.maxInFlight`) requests at once, the next gets 503 with `Retry-After` and `reason: busy`; the sniff buffer follows `Content-Length`.
- A bug found on the way: after a read timeout the server waited for the rest of the body before it answered, so the 408 never arrived. The gate now sets `Connection: close` on that answer.
- Live: a 30000 byte header got 431.

**I2, important: TokenReview amplification and cache flush.** Any three-part string cost an API call, there was no limit, and the cache emptied itself at 2048 entries.

- Fix: bearer values over 8 KiB are refused; the unverified payload must name our audience, have `iss` and a future `exp` before a TokenReview is made; one review per token at a time (singleflight), at most 8 at once with a 2 s wait that then fails closed with 503; good and refused answers live in separate bounded maps, so a flood of bad tokens cannot evict a good entry.

**I3, important, documentation: a wrong claim.** The ADR said a ServiceAccount per schedule closes "any labelled pod can call any agent". It does not. Whoever can create pods in `openagentix-schedules` (or in the bridge's namespace) can mount a projected token of any ServiceAccount there. The ADR, `security.md`, `schedules.md` and the README now say the boundary is the RBAC for creating pods in those namespaces. A per-schedule ServiceAccount limits what one token can do and puts the schedule's name in the audit line. A ValidatingAdmissionPolicy that ties a pod to its own ServiceAccount is a possible later step and is **not built**.

**M1: the claimed user id was audited before authentication.** It is now recorded only after the caller is authenticated (an unauthenticated line carries none), and cut to 128 bytes.

**M2: every JSON-RPC method passed.** Each caller now has a method list; the default is `SendMessage` and `SendStreamingMessage`. Evidence for what the chart's own callers use: the bridge and `a2a-call` send `SendMessage` only; Kourier 0.6.0 (read in its source: `internal/agent/agent.go`) sends `SendStreamingMessage`, and also uses `GetTask`, `SubscribeToTask` and `CancelTask`. The chart sets those lists, and `governance.a2a.callers[].methods` can set a list for an extra caller. A method outside the list gets 403 with `reason: method`; the audit line has the method in `rpc`.

- The method is read from the body, so on the JSON-RPC route the whole body must fit in the sniff window (64 KiB by default, `A2A_GATE_SNIFF_BYTES` up to 1 MiB) and be one object with exactly one `method` string. Anything else fails closed (403, `reason: method`): a larger body, a batch, a body that is not JSON, no or two `method` members (names are compared without case, as Go's decoder does, so a second member cannot hide one), data after the object. This also closes a trick where a second `method` member after the window would be read by the agent. Messages above the window can use the REST routes (`message:send`, `message:stream`), which name their method in the path and are not limited by the window.
- Live: `GetTask` as a schedule got 403 with `reason: method` and `rpc: GetTask`.

**Extra: the audit `context_id` was always empty.** The extraction itself works for the real request shape. A test with the body the bridge builds (a map with `jsonrpc`, `id`, `method` and `params.message`, where `contextId` is left out for a first message) shows the id for a follow-up. It was empty in the live logs because every live request was a first message (schedules always start a new conversation; the bridge had no traffic). Live proof: a follow-up with the `contextId` of the first answer showed that id in the audit line. The extraction is now exact (it reads `params.message.contextId` from the parsed body), so an id in metadata or in the text is not taken.

### What was proven live

- The canary: the UI List probe from `default`, `openagentix-gateway` and `kagent` timed out; the UI answered through port-forward; the UI pod kept running.
- Two model calls in all: a schedule's turn through the gate (`TASK_STATE_COMPLETED`, 18.9 s) and one follow-up in the same conversation (HTTP 200, the id in the audit line).
- Through the gate: `GetTask` 403 (`method`), a 30000 byte header 431, no token 401, the agent card of both Kourier bindings 200 after the new pod started.
- Tests: chart 722 assertions, gate 51 tests with `-race`, no failures.

### Not verified

- A Kourier turn after the change. The Kourier bindings call the agent card through the new gate (200), but no signed webhook was sent after the roll-out, so the exact methods Kourier sends during a turn are taken from its source, not from a live run. A binding that needs a method outside its list shows up as `reason: method` in the audit line.
- Memory use of the gate under load (the cap was tested, not the 64 MiB limit).
- The narrowed 8083 policy with a feature that calls the controller from a `kagent` pod other than the UI. None was found in the source or in the cluster.
- Whether the UI works for a user who reaches it by a route other than port-forward (an ingress needs `allowFrom`).
- A ValidatingAdmissionPolicy for pod ServiceAccounts: not built.

## Round 2 results (2026-11-24)

Round 2 is built, tested and run on the kind cluster: tool profiles (`mcp.profiles`, `agents[].toolProfile`) and per-agent egress (`agents[].egress.allow`). Round 3 is not started. Everything is **off by default**: with no profile, no `toolProfile` and no `egress`, 28 renders (the default, each demo values file, all together, the gate on, the bench values, the `networkPolicy` and `mcp` and `kagent` switches, each with and without the Kourier API version) were saved before the change and compared with `cmp` afterwards: 28 of 28 byte-identical.

### The open points, answered by evidence

Source reading first (ToolHive v0.67.1), then a live run on the kind cluster with the demo profile.

**(a) Do tool filters apply to `MCPServerEntry` backends? Yes.**

- Source: the filter is keyed on the backend id, and the id of an `MCPServerEntry` is the entry name (toolhive `pkg/vmcp/workloads/k8s.go:546`, `pkg/vmcp/aggregator/default_aggregator.go:720-740`). The same code path serves `MCPServer` and `MCPServerEntry`.
- Live: the profile `lookup` lists `knowledge: [kb_search]` and `osv: [query_vulnerability, get_vulnerability]`. Its `tools/list` returned exactly `knowledge_kb_search`, `osv_get_vulnerability`, `osv_query_vulnerability` and `execute_tool_script`. The knowledge entry offers six tools with the graph on and the other five were absent. `delivery` (also an entry) and `fetch` were absent.
- A detail that matters: `aggregation.tools[].filter` names the backend's own tool name (`kb_search`), not the prefixed name the agent sees (`knowledge_kb_search`). The chart takes the backend names in the profile and builds the agent-side names itself.
- Another detail: a filter alone only hides a backend's own tools from the list. A backend with no entry would stay fully visible. The chart therefore also sets `defaultToolVisibility: deny` on every profile vMCP, so a backend that the profile does not name contributes nothing, and a backend added to the group later is not exposed by accident.

**(b) Is a hidden tool unreachable through code mode? Yes.**

- Source: ToolHive keeps hidden tools in the routing table for composite workflows, but `CallTool` refuses a name that is not advertised (`pkg/vmcp/core/core_calls.go:62-100`), and the code-mode script is bound only to the advertised tools of the caller.
- Live, from the sandbox of the profile agent, with the real actor JWT: a direct `tools/call` for `fetch_fetch`, `knowledge_kb_get_document`, `delivery_notify_list_destinations` and the alias form `fetch.fetch` all answered JSON-RPC error `-32602 tool ... not found`. `execute_tool_script` with a script calling `fetch_fetch`, `knowledge_kb_get_document` or `delivery_notify_list_destinations` failed with `script execution failed: undefined: <name>`: the hidden tool is not even bound in the script. The allowed tools worked directly and from a script (`osv_get_vulnerability`, `knowledge_kb_search`). The profile vMCP audit log recorded each refusal as `application_error` with the session actor as the subject.

**(c) Does a profile agent have any path to the shared vMCP? No, and not through its own egress policy.**

- The sandbox of `profile-demo` was driven by the stub model (no paid call) through `bash`. Its egress allowlist holds only the origins its own tools imply (its profile vMCP), the model gateway, the controller and the `egress.allow` origin.
- By name, the shared vMCP does not resolve (`wget: bad address`). By Service IP with the correct `Host` header, the answer was `403 Forbidden` from the egress proxy, with a placeholder `Authorization` header present. The same 403 came for the `fetch` tool server's proxy and for the kb (both are unauthenticated and protected only by NetworkPolicy), and for the profile vMCP's own IP with a wrong `Host`.
- Its own profile vMCP answered 200 for the same kind of request. So the 403 comes from the allowlist, not from a broken request.
- **A correction to F5.** F5 says the egress proxy puts the actor JWT on any request to the vMCP origin. Live, it does not add one: a request without an `Authorization` header reached the profile vMCP anonymous and got 401. The proxy **replaces** an `Authorization` header that the request already carries (the kagent type says so: "Requests must send the header"). So `bash` needs one placeholder header to be authenticated as the session, which is no real obstacle, but it is not "no token at all". The conclusion of F5 stands: a prompt-injected agent on the shared vMCP can call every tool on it. With a profile, it can call only the profile's tools.

**(d) Cost of one extra vMCP pod.** Measured from the node (`crictl stats`, the metrics API is not installed): working set 30.0 MB and resident 29.2 MB for `tools-lookup`, against 30.8 MB working set and 27.9 MB resident for the shared `tools`, over three samples taken a few seconds apart; CPU 2 to 6 millicores while idle or answering a handful of calls. The operator gives each vMCP requests of 100 millicores and 128 MiB and limits of 500 millicores and 512 MiB, so the scheduler counts 100m and 128 MiB per profile. After the install: node requests 2720m CPU (45%) and 4322 MiB (54%) of the 6 CPU / 8 GB node, 46 running pods (one more than before), load average 0.7 to 2.1 over the run. One profile is cheap; several would add up in requests rather than in use.

### What was built

- Chart `mcp.profiles`. Each profile renders:
  - a VirtualMCPServer `<virtual.name>-<profile>` on the same MCPGroup, with `defaultToolVisibility: deny` and one `aggregation.tools` entry per backend;
  - the `codeMode` block when the profile sets `codeMode: true` (the limits are the shared ones);
  - the audit and telemetry settings of the shared vMCP;
  - an `incomingAuth` that reuses the one MCPOIDCConfig (issuer, keys and CA are the same) with its **own audience** `<oidc.audience>-<profile>`;
  - a RemoteMCPServer `<remoteMCPServer.name>-<profile>` whose `actorJwt.audiences` is that audience;
  - an ingress NetworkPolicy equal to the shared one, and a metrics policy when observability is on.
- Chart `agents[].toolProfile`: the agent's tools come only from the profile's RemoteMCPServer. The render fails for an unknown profile, for a tool the profile does not offer (and says what it offers), for `execute_tool_script` on a profile without `codeMode`, for an extra tool that `knowledge: true` or `notify` adds and the profile lacks, and for a tool entry that names another server.
- Chart `agents[].egress.allow`: an `EgressPolicy` `<agent>-egress` in the agent's namespace and `egressPolicyRefs` on the Agent. Entries follow the kagent CRD pattern (`https` or `http`, a lower case DNS name, an optional port, a wildcard only for one leftmost label, no path, no address) and the render fails for any other entry, a duplicate, more than 64, and an origin inside the tools namespace (that would reach a vMCP or an unauthenticated tool proxy around the profile).
- Render failures also cover: duplicate profile names, an invalid profile name, an unknown backend, an empty tool list, a profile with `incomingAuth.type` other than `oidc`, `toolProfile` with `mcp.enabled` or `kagent.remoteMCPServer.enabled` off.
- The kb and notify ingress policies admit every profile vMCP (see the finding below).
- `install.sh` waits for each profile vMCP to be Ready; `uninstall.sh` needs nothing (the objects go with the release).
- `components/governance/profiles-demo-values.yaml`: one profile `lookup`, the `assistant` agent restated unchanged (the agents list is replaced by a later file, so the file must come last), a small agent `profile-demo` on the profile with `egress.allow: ["https://api.osv.dev"]`, and a caller `profile-canary` for the gate (inert with the gate off).
- 103 new chart assertions (827 in all, 0 failing).

### Live canary (kind, `kind-openagentix`)

Install with the six current demo files plus the profiles file, without rebuilding the unchanged images (`SKIP_*_IMAGE=1`). Two model calls were made in all (the budget was four); the refusals were proven without a paid call.

1. **A profile agent answers with an allowed tool.** `profile-demo`, called through the gate as the caller `profile-canary` (a projected token and `X-User-Id: canary:profiles`), completed (`TASK_STATE_COMPLETED`, 21.9 s) and said it used `osv_get_vulnerability` for the Log4Shell advisory. One model call.
2. **A tool outside the profile cannot be used.** Stub model, no paid call, same real objects: the ModelConfig of `profile-demo` was patched to a stub for the test and patched back. Through `bash` in the real sandbox: the direct and code-mode refusals listed under (b).
3. **Egress.** From the same sandbox: `https://api.osv.dev` answered 200 (inside `egress.allow`); `https://example.com` and `https://api.github.com` did not resolve; example.com by IP was refused (403 over http, a reset over https); the shared vMCP, the `fetch` proxy and the kb by IP with their real `Host` header got 403. No paid call.
4. **`assistant` is unchanged.** It completed (10.4 s) through the gate and used `osv_get_vulnerability` on the shared vMCP; the shared vMCP audit shows that call and the profile vMCP shows none for it. One model call.

After the run: both agents Ready, both vMCPs Ready with four backends, the stub, the test ServiceAccount and the test Jobs removed, every pod Running.

### Findings

- **Every vMCP of a group connects to every backend.** The first profile install showed `Degraded`: the profile did not list a notify tool, the notify ingress policy had admitted only the shared vMCP pod, and the profile's health check of `delivery` timed out for about eight minutes before it recovered once the policy was fixed. A profile hides tools; it does not remove a backend from the vMCP's view. The kb and notify policies now admit every profile vMCP. The hidden tools are still not callable (b).
- The agent-side tool filter is client side (F5), so a hidden tool cannot be tried through the model: the stub only calls a tool the ADK advertises. The proofs above therefore go through `bash`, which is the realistic path for an injected agent.
- The sandbox has `wget` and `sh`, no `curl`, no `python3`.
- Outside hosts that are not on the allowlist usually fail at DNS inside the sandbox (`bad address`). The 403 appears when the address is used directly.
- An `egress.allow` entry takes effect without a restart: `EgressPoliciesApplied` was `True` and the allowed host answered in the first test.

### Deviations from this ADR, and why

- **One OIDC config, not one per profile.** The ADR said an MCPOIDCConfig audience per profile. In ToolHive the audience is a field of the reference (`oidcConfigRef.audience`, "must be unique per server"), not of the MCPOIDCConfig. The issuer, keys and CA are the same for every vMCP, so one MCPOIDCConfig is reused and each profile gets its own audience. The chart fails if two vMCPs would share an audience.
- **`defaultToolVisibility: deny`** was added (not in the ADR): see (a).
- **Cedar is permit-all on a profile.** `toolAccess` names tools of the shared vMCP and would silently remove tools from a profile; the filter is the limit.
- **No `fetch` host allowlist and no `MCPToolConfig`.** Not part of this round.
- The profile agents' tool names for a backend are written with the shared `prefixFormat`; the chart builds them from the profile.
- The stub test changed a ModelConfig by hand for a few minutes and restored it; a Helm upgrade would also have restored it.

### Not verified

- More than one profile on the node, and what a pod budget of several profiles does to the node under load. Only one profile ran.
- A Cedar `toolAccess` on the shared vMCP together with profiles (profiles ignore it by design; no test with it set).
- The demo run with a fresh install from an empty cluster.
- Whether a future ToolHive version keeps hidden tools out of `CallTool` and code mode: this is source and live behaviour of v0.67.1.
- A hidden tool through a composite tool (the chart defines none).
- `egress.allow` with a wildcard or with `http` live (only the exact `https` origin was run); `EgressPolicy` credentials are not rendered by the chart at all.
- The model gateway origin and the other always-allowed origins are still reachable from a profile agent's sandbox by design (its own key); `bash` stays on (owner decision).
- Token revocation: an actor JWT of a profile works until it expires.
- That a model, not a stub, can be talked into a refused call: the refusals were proven at the vMCP and the proxy, which are the same whoever asks.

## Round 3 results (2026-11-24)

Round 3 is built, tested and run on the kind cluster: the memory expiry CronJob (`memory.expiry`), the `/memories` and `/forget` commands of the bridge through the gate (`bridge.memoryCommands`, `memory: true` in a gate rule) and the opt-in secret scan (`memory.expiry.secretScan`, `secretScanDelete`). Everything is **off by default**: 26 renders (the default, every demo values file singly, all together, the gate on, the gate and profiles on, the bench values, `networkPolicy.enabled=false`, each with and without the Kourier API version) were saved from `HEAD` before the change and compared with `cmp` afterwards: 26 of 26 byte-identical. No kagent Helm change, no controller roll by us.

### What was built

- **Gate** (`services/a2a-gate`, `memory.go`, `rules.go`): a caller whose rule has `memory: true` may call `POST /kagent.runtime.v1.MemoryService/List` and `/Delete` over binary gRPC-Web, and nothing else of gRPC. The method list of the rule does not apply to them. Details in "How the user id is bound" below. 11 new Go tests, 62 in all, with `-race`; coverage of the gate package 93%.
- **Bridge** (`bridges/telegram`): a small gRPC-Web client (`internal/memory`, no protobuf library, errors with numbers only), the commands `/memories` and `/forget` (then `/forget confirm`), and the settings `MEMORY_GATE_URL` and `MEMORY_AGENT`. About 25 new tests, 122 in all, with `-race`. The reply of `/memories` shows at most 10 items of 200 characters, at most 3500 characters, and a count of the rest. A failing call gives a generic reply; the log has the outcome (`memories`, `forget`, `forget_ask`, `memory_error`), a count, and for an error only the HTTP and gRPC status numbers. A test plants a canary string in the memory content and in the error text and asserts that neither reaches the reply or the log, nor the chat id.
- **Expiry job** (`charts/openagentix/files/memory-expiry.sh`, `templates/memory-expiry.yaml`): a CronJob `memory-expiry` in the `kagent` namespace (schedule `17 3 * * *`, `concurrencyPolicy: Forbid`, `backoffLimit: 2`, 300 s deadline; it was 0 until issue #202: the script now waits for DNS and the database for half the deadline, a refused login exits 78 and a pod failure policy fails the job at once with no retry). It runs the two statements of kagent's `PruneExpiredMemories` (`go/core/internal/database/memory.go` lines 125-139, kagent v1.0.1 commit `558e3d7`; the predicates are the same, wrapped in a counting CTE) with psql from the image of kagent's own database (`pgvector/pgvector:pg17`, by digest, already on the node). The login is the existing Secret `kagent-postgres-readwrite` key `readWriteConnectionString`, by `secretKeyRef`; no value is copied, rendered or logged. The pod is non-root, read-only, drops all capabilities and mounts no ServiceAccount token. The log is two lines of counts. A NetworkPolicy `openagentix-kagent-pg` (only with `networkPolicy.enabled`) lets only the controller pods and the job's pods reach kagent's PostgreSQL, which was open to every pod before.
- **Secret scan** (same script): ten patterns with fixed names (AWS access key id, bearer token, GitHub token, Google API key, JWT, private key header, provider `sk-` key, Slack token, Stripe key, Telegram bot token). The log gives a count per name and the number of matching rows, never text. Report only by default; `secretScanDelete: true` deletes the matching rows and needs `secretScan: true`.
- **Chart**: `memory.expiry`, `networkPolicy.kagentPostgres`, `bridge.memoryCommands`, `governance.a2a.callers[].memory`. The render fails for `memoryCommands` without the gate, without the bridge, without the agent in `agents[]` (in the kagent namespace) or with `memory.enabled` off on it; for non-boolean switches; for `secretScanDelete` without `secretScan`; for a bad schedule, schema, role, Secret or deadline; and for a non-boolean `memory` on an extra caller. 74 new assertions (901 in all, 0 failing).
- **SQL test** (`charts/openagentix/tests/memory-expiry-integration.sh`, 29 assertions): starts a throw-away `pgvector/pgvector:pg17` container itself (`docker run --rm`, stopped by a trap, the way `services/kb` does `make test-integration`), builds kagent's roles and schema with the repository's own `components/runtime/dl/kagent-setup.sql`, creates the `memory` table like kagent's vector migration, and runs the job script exactly as mounted, as the read/write login. It is the only database the test connects to.
- `components/governance/memory-demo-values.yaml`: expiry on, secret scan report only, `bridge.memoryCommands`, and a caller `memory-canary` (`memory: true`, user ids with the prefix `probe:` only, inert without a ServiceAccount). `install.sh` and `uninstall.sh` needed no change: the existing image build and source hashes roll the gate and the bridge.

### How the user id is bound for the memory RPCs

Decided by evidence, not by assumption.

- The request messages are `MemoryServiceListRequest` and `MemoryServiceDeleteRequest`, each with the single field `agent_name = 1` (`proto/kagent/runtime/v1/memory.proto`). There is no user field.
- In the service, `managementScope` takes the user from the authenticated principal (`go/core/internal/service/memory/service.go`); the gRPC interceptor builds the principal from the forwarded metadata `x-user-id` (`go/core/internal/grpcserver/interceptors.go`), which the `insecure` authenticator reads (`go/core/internal/httpserver/auth/authn.go`; for gRPC the query is empty).
- So the user id is **the `X-User-Id` header**, not the message. The gate sets it from the caller's rule exactly as for A2A: `exact`, `prefix` or `fixed`, two values refused, the query string dropped, `Authorization` and the other identity headers removed.
- The message is still checked, because it names the agent and a later API version could add a field. The gate reads the one frame (at most 600 bytes, within the sniff timeout), requires exactly one string field number 1 and nothing else, requires the agent to be in the caller's rule, and forwards the bytes it verified (not the original reader). Refused with 403 and a `reason`: not POST or another path (`path`), another content type, base64 text mode or a compression header (`grpc`), no `memory: true` (`memory`), a user id outside the rule (`user_id`), a bad frame (`frame`), an agent outside the rule (`agent`). Too large: 413. Slow: 408.
- The bridge sends `X-User-Id` = prefix + chat id, from the chat id Telegram puts on the update, never from text.

Live evidence (below) shows the same: a request that names a user id in the message (field 2) gets 403 `frame`; one that names another user id in the header gets 403 `user_id`; neither reached the controller.

### Does search return expired rows before the job runs? Yes

`SearchAgentMemory` and `ListAgentMemories` have no `expires_at` filter (`memory.go` lines 53-66 and 85-101: "Expired rows remain searchable until pruned"). The integration test shows it with the statement of `SearchAgentMemory` against the throw-away database: a user with two expired and two valid rows gets four rows back before the job and two after. Effects:

- An expired memory is still recalled into the model's context, and still listed by `/memories`, until the next run of the job (up to a day with the default schedule). With the job off, for ever.
- A memory that is recalled often does not die: kagent's rule gives fifteen more days to an expired row that was read ten times, and each recall is one read.
- The delete that `/forget confirm` does is immediate and does not depend on the job.

### Live canary (kind, context `kind-openagentix`)

Install with the eight demo files (the command of the task, with `SKIP_KB_IMAGE=1 SKIP_NOTIFY_IMAGE=1 SKIP_A2A_CALL_IMAGE=1`); it took 191 s, every pod Running afterwards. **Two model calls** (one agent turn, two chat completions in the gateway log).

1. **Expiry job by hand** (`kubectl create job --from=cronjob/memory-expiry`): it completed in 4 s. Log: `total_before=9 expired=0 extended=0 deleted=0 total_after=9`, then `secret_scan=on delete=off rows_matching=0 rows_deleted=0 patterns=` and ten names with count 0. Counts only. After the probes below a second run showed `total_before=9 ... total_after=9`: the nine existing rows were untouched.
2. **Bridge** Ready with `memory_commands: true` in its start line and the gate URL and agent in its environment. No Telegram message was sent.
3. **Through the gate** with a test caller `memory-canary` (`memory: true`, prefix `probe:`), from a pod in the schedules namespace with a projected token, using a small throw-away client that prints status numbers and counts only:
   - `List` and `Delete` for its own made-up id `probe:own-1`: HTTP 200, gRPC status 0, zero items.
   - `List` naming an id with the prefix `telegram:`, `List` naming `schedule:demo-brief` (the id of the real demo schedule), `Delete` naming a `bench:` id and `List` without a user id: 403 each, audit `reason: user_id`, so nothing was forwarded. `List` naming another agent: 403 `agent`. A message with a second field: 403 `frame`. `Search` and `AddSession`: 403 `path`. Those ids were named only in the header of requests that the gate refused before anything was forwarded (the audit lines show status 403 and no agent), so no real user's memory was listed or deleted; but one of them was a real schedule's id, which the task asked to avoid even as a name.
   - A caller without the flag (a schedule's own ServiceAccount, sending `probe:own-1`): `List` and `Delete` both 403, `reason: memory`.
   - **One model turn** as `probe:own-3` ("remember that my probe codename is ..."): the agent saved a memory (200, `TASK_STATE_COMPLETED`, 24 s). `List` for `probe:own-3` then returned one item with HTTP 200. Its answer, captured as hex, decodes to the saved sentence and an `expires_at` 30 days later (it is now a test fixture of the bridge). `Delete` for `probe:own-3`, then `List`: zero items. This is the full path: gate, controller, database, and back.
   - Audit lines carry `rpc` (`MemoryService/List` or `Delete`), the agent when allowed, the hashed user id and the status; no content.
4. **The database policy** (`openagentix-kagent-pg`) was active during all this: the controller read and wrote through it, and the expiry job connected through it.

The test ServiceAccounts and jobs were removed. The throw-away client image `openagentix/memprobe:dev` stays in the node's image store (nothing runs it).

### Findings

- **kagent's database logins are `NOINHERIT`.** The login `kagent_readwrite_user` has no privileges of its own; kagent itself runs `set_config('role', 'kagent_readwrite')` after every connect (`go/core/pkg/postgres/pool.go`). The first run of the SQL test failed with "no schema has been selected" and "permission denied": the job now runs `SET ROLE` first (`memory.expiry.role`). Found by the test, not on the cluster.
- **The first live probe of a caller without the flag returned `unknown_caller`**, not `memory`: the memory demo file replaces the `governance.a2a.callers` list of the profiles demo file (lists are replaced, not merged), so `profile-canary` was no longer a caller. The demo file says so; the live test used a schedule's ServiceAccount instead.
- **The kagent controller restarted once during the canary** (exit code 1 at 13:49, back Ready after about 20 seconds, restart count 143). It had restarted 142 times in the 32 hours before (leader election and start-up races were noted in round 1 and in ADR 0003). The previous log was not available; the cause was not found, and nothing links it to the new policy (it reconnected to the database and answered later calls).
- The node's load average stayed between 4 and 7 for about half an hour after the previous round with the CPU 90% idle (a node with many processes); builds waited for the one-minute value under 4.

### Deviations from this ADR, and why

- **Image:** the ADR says "a tiny image already on the node or a pinned `postgres` client image matching the server major version". The job uses the server's own image, `pgvector/pgvector:pg17` by digest: it is already on the node, has the same major version and has psql. It is large (676 MB on disk) and not tiny.
- **`SET ROLE`** (see Findings). The SQL is kagent's statements with a counting wrapper (`WITH x AS (UPDATE ... RETURNING 1) SELECT count(*)`), so the log can have counts; the predicates are unchanged.
- **The SQL test is a shell script with `docker exec psql`, not a Go test**, because the job is a psql script and the chart ships it. It publishes no port (the kb test publishes one on 127.0.0.1); the start, readiness wait and trap-stop follow the kb test.
- **Policy on kagent's PostgreSQL** is added only with `memory.expiry.enabled` (it is open to every pod otherwise, as before). The task text allowed reading "only this job's pods in addition to today's peers"; the only peer found in the cluster is the controller, so those two are the peers. Not verified: that nothing else of kagent connects (the controller's own migrations and pools were not disturbed).
- **gRPC-Web only.** The gate listens on HTTP/1.1, so native gRPC cannot reach it and the memory RPCs are open for binary gRPC-Web only; base64 text mode and compression are refused.
- **The upstream issues** (call the prune function, filter `expires_at` in search, verify `trusted-proxy` signatures) are **not filed**; the ADR said they would be by round 3. They need your decision and an account.
- `bridge.memoryCommands` needs the bridge's agent in `agents[]` in the kagent namespace; a bridge that talks to an agent outside this chart cannot use it.

### Not verified

- A real Telegram `/memories` and `/forget confirm` (no Telegram message was sent). The bridge side is covered by unit tests with a fake gate, and one of them decodes a real controller answer; the gate side was run live with the same protocol.
- The deletion of an **expired** row on the cluster. Expiry is proven in the throw-away database only (a row cannot expire on the cluster before its `ttlDays`, and the cluster has no expired row); the cluster run found `expired=0`.
- A cron-fired run of the CronJob (only a manual run), the secret scan deleting rows on the cluster, and the scan patterns on real text (false positives and misses were not measured).
- PostgreSQL versions other than 17, and a fresh cluster pulling the job image from a registry.
- Many parallel memory calls through the gate, group chats, and a user id with unusual characters through the bridge.
- That nothing else in the cluster needs kagent's PostgreSQL than the controller and the job.
- The cause of the controller restart.


## Round 3 review and fixes

An independent security review of the round 3 change found no critical or important issue. The gate opening for the two memory calls held: a differential fuzz test of the frame parser against a protobuf decoder found no difference, and cross-user access, other calls and leaks into logs were all refused on the gate side. It also confirmed from the kagent source that the controller is the only client of kagent's PostgreSQL, so the new database policy cuts off nothing.

Three minor findings, all fixed test-first:

- **Database password in the process arguments.** The expiry script passed the whole connection string to `psql`, so the password was readable in the process list of the node while the job ran. The script now splits the string: the password goes into the `PGPASSWORD` environment variable (percent-decoded) and `psql` gets the string without it. The integration test checks both the script text and a percent-encoded password.
- **Group chats.** A group shares one memory scope, so any member could delete it for all. `/forget` is now refused outside a private chat, `/memories` in a group says "from the members in this chat", and a forwarded message is never taken as a memory command.
- **Reply length.** Telegram counts its message limit in UTF-16 code units. The `/memories` reply is now bounded in those units, so a list of emoji-heavy memories cannot make the reply fail.

Not verified after these fixes: the commands in a real Telegram group, and the forward markers of Telegram clients older than Bot API 7.0 other than `forward_date`.


## Amendment 2 (2026-12-10, issue #335): one audit hash key for every gate replica

Status: Accepted. Owner delegated the decision, 2026-12-10. An independent security review comes before merge.

### Problem

The gate writes `user_id` in its audit line as `h:` and 8 hex digits of SHA-256 over a random salt (made per process) and the id. With two gate replicas (ADR 0024, issue #199) one user has two hashes at once, and a new hash after every restart, so audit lines cannot be joined across pods or across a rollout. ADR 0024 decision 2 left this open because it changes what the audit record lets a reader link over time. This amendment decides it. The 32-bit hash also collides often with tens of thousands of users.

### Decision

1. **A keyed hash with one key for every replica.** `user_id` is `h:` and the first 16 hex digits (64 bits) of `HMAC-SHA-256(subkey, user id)`. `subkey` is `HMAC-SHA-256(key file, "openagentix.io/a2a-gate/audit-user-id/v1")`, so the file content is never used directly. The field name `user_id` and the `h:` prefix stay, so a reader that matches `h:` still works. The length changes from 8 to 16 digits: this is a contract change (CHANGELOG, README of the gate, `what-works.md`). `raw` mode is unchanged.
2. **The key is a Secret made by `install.sh`, mounted as a file.** Secret `a2a-gate-audit-key` (value `governance.a2a.audit.keySecret`), key `key`, 32 random bytes as 64 hex characters, in the gate namespace. `install.sh` creates it only when absent, never prints it and keeps it on re-runs (the helper that makes the gate's static keys). The chart mounts it as a directory (`/etc/a2a-gate/audit-key`, read-only, mode 0440, `optional: true`) only when `audit.userId` is `hash`, and sets `A2A_GATE_AUDIT_KEY_FILE`. The key is never an env value, an argument, a ConfigMap, a log line, a status field or audit output. The controller does not read it and has no access to the gate namespace Secrets. The gate reads the file once at start.
3. **A key id in the audit line.** Each audit line with a hashed user id also has `user_key`: the first 8 hex digits of `HMAC-SHA-256(key file, "openagentix.io/a2a-gate/audit-key-id/v1")`. Lines with the same `user_key` can be joined; lines with a different one cannot. It is one-way and the key has 256 bits, so 32 bits of an HMAC under another label show nothing useful about the key or the user id. It is also in the start-up log line (`audit_key_id`). Lines without a hashed user id and `raw` mode have no `user_key`.
4. **Missing or bad key.**
   - The file is there but shorter than 32 bytes (after trailing white space is cut), or cannot be read: the gate **refuses to start** and says so without the content. An operator who made the file wants one key on every replica, so a mistake must be seen, not hidden.
   - The file is not there (a chart-only install without the Secret, an old Secret store, `helm template` and GitOps tools that never run `install.sh`) or no file is set: the gate **starts**, logs one warning, and uses a random key for this process, like today. Every audit line then has `user_key: "ephemeral"`, so a reader knows those hashes are not joinable across pods. This keeps the quick start, one-replica installs and chart-only installs working with no extra step, and loses nothing against today. Refusing here would stop every chart-only upgrade of an existing install.
   - **Opt-in refusal (review of this amendment):** `governance.a2a.audit.requireKey: true` (default `false`) sets `A2A_GATE_AUDIT_KEY_REQUIRED=true`, and the gate then also refuses to start when the file is missing or no file is set. **Recommended for GitOps and chart-only installs with more than one replica**, where a missing Secret would otherwise give each pod its own key without anyone noticing. `raw` mode ignores it. The default render is unchanged; with the value on, the gate gains one env value.
   - **Warnings.** `NOTES.txt` (printed by `helm install` and `helm upgrade`, never by `helm template`) warns when the gate is on, in hash mode, with more than one replica and `requireKey` false. `install.sh` warns when the Secret exists but has no data key `key` (it reads key names only, never a value; it does not replace a Secret it did not make).
   - **A Secret made after the pods started** is not seen until `kubectl rollout restart deploy/a2a-gate -n openagentix-gateway`: the gate reads the key once at start. The kubelet may add the file to a running pod later, but the gate has already chosen its key (the per-process one) and does not look again.

### Why this source (options considered)

| Option | Result |
|---|---|
| A. A Secret rendered by the chart with Helm `lookup` | Refused. The chart never renders a Secret (rule since round 1). `lookup` returns nothing under `helm template`, Argo CD and Flux, so every render would make a new random key: the key would change on each sync and the hash would be worse than today. |
| B. Derive from a Secret the gate already mounts | Refused. The only one is the key hash Secret (`a2a-gate-keys`). It is optional, absent without a Kourier binding, and holds hashes of caller keys that rotate for other reasons. Reusing it ties audit joinability to caller key rotation, and mixes two purposes. |
| C. A Secret made by `install.sh` | **Chosen.** It is how every secret of this chart is made (gate keys, console token, kb passwords), and the gate already reads such a Secret as an optional mount. The console's per-replica key can be derived from a Secret every install has (its login token); the gate has no such Secret on every profile, so it needs its own. The cost of C (a chart-only install has no Secret) is handled by the stated fallback above, which is today's behaviour with a visible marker. |

A chart-only or GitOps install gets a joinable hash by creating the Secret itself before the first sync: `kubectl create secret generic a2a-gate-audit-key -n openagentix-gateway --from-file=key=<(openssl rand -hex 32)`. This amendment does not add a way for the chart to do it, on purpose.

### Scope of the key: per cluster

One key per cluster is the default: `install.sh` makes a random one in each cluster. The same user id then has a different hash in each cluster, which is the safer default (a log of one cluster cannot be matched with another's without the key). An organisation that wants to follow one user across clusters sets the same value in the Secret of each cluster. The key id then also matches. This is an operator choice, not something the platform does.

### Rotation

- **What it does.** A new key gives new hashes. Lines written under the old key keep their old hash and old `user_key`; lines under the new key use the new ones. Old and new lines of one user **cannot be joined** (this is the point of rotating), and only `user_key` tells a reader which side a line is on. The raw id is not stored anywhere, so old lines cannot be recomputed.
- **How to rotate.** Replace the Secret value (`kubectl create secret generic a2a-gate-audit-key -n openagentix-gateway --from-file=key=<(openssl rand -hex 32) --dry-run=client -o yaml | kubectl apply -f -`), then `kubectl rollout restart deploy/a2a-gate -n openagentix-gateway`. The gate reads the key at start, so a changed Secret has no effect until the restart. This is deliberate: a mounted file that changes under a running pod would give two keys in one pod.
- **During the rollout** old and new pods write different `user_key` values for a short time. That is visible, not silent.
- **Losing the key** (the Secret deleted, then a restart) behaves like a rotation, or, if no new Secret exists, like the fallback above (`ephemeral`).
- Re-running `install.sh` never rotates it.
- **Every profile creates it, the quick start included.** One replica does not need a shared key, but a restart would still change the hashes, and the quick start on a remote cluster with two or more nodes runs two gate replicas (ADR 0024 decision 1). The quick start's recorded installer commands (ADR 0022, `components/quickstart/tests/golden/`) therefore gain exactly three calls: `create secret` (only when absent), `get secret`, and a `get secret -o json` that reads key names only. The golden lists were regenerated and the diff reviewed.

### What this does not change or protect

- **Anyone who can read the key Secret can recover low-entropy user ids from the hashes.** User ids such as Telegram chat ids are short numbers, so a reader with the key tries every candidate, computes its hash and matches it against the audit lines. The hash is a pseudonym that protects against readers of the audit log only, not against a reader of the key. Do not treat the audit log plus the key as anonymous.
- The hash is still a pseudonym: anyone with the key can test a guessed user id (for example a chat id) against the hashes. The key protects against a reader of the audit log who does not have the Secret. Anyone who can read Secrets in the gate namespace can also read the key; that is the same trust as for the gate's key hashes.
- A longer hash makes collisions rare (64 bits) and does not make it harder to guess a low-entropy id for a key holder.
- The controller's access: the key is not a Secret the controller reads (rule kept).
- The default render of the chart is unchanged, because the gate is off by default. With the gate on and `audit.userId: hash`, the gate Deployment gains one env value, one volume and one mount; with `raw` it is byte-identical to before.
- ADR 0024's text about "the salt of the audit user id hash" per process now applies only to the fallback.

### Tests

- Go (`services/a2a-gate`): two instances with one key give one hash and one key id; a different key gives a different hash; the format is `h:` and 16 hex digits; a canary key and its derived subkey never appear in audit output, the process log or an error; a `UserKey` printed by pointer or by value shows its id only; an unreadable key file (mode 0000) stops the gate; with `A2A_GATE_AUDIT_KEY_REQUIRED` a missing file stops it too; a short key file stops the gate; a missing file or no setting gives the `ephemeral` fallback with a warning; `raw` needs no key.
- Chart (`charts/openagentix/tests/run.sh`): no Secret is rendered; the gate mounts the Secret as an optional read-only directory; the key is a file path, never an env value; the name is a value and a bad name fails the render; both replica counts mount it; `requireKey` is off by default and sets the env value when on; `raw` renders none of it.
- Not run here: `hack/ci/rolling-restart-test.sh` was not extended. A live check needs an authenticated call to each gate pod and a read of each pod's log; it is not cheap, and it cannot be run from this session. It stays as a follow-up for the cluster proof. The offline tests above are the proof of the hash; the live proof of two real pods is **not done**.


## Amendment 3 (2026-12-10): conversation ids belong to the caller and the user

Status: Accepted. Owner delegated the decision, 2026-12-10. An independent security review comes before merge. It builds on Amendment 2 (the shared gate key) and merges after it. Revised 2026-12-19: the first form of this amendment (a tag added to a client's id) was refused by the runtime in the first live run, so the form below replaces it. The reason is in "What the runtime accepts".

### Design statement

From this release, the conversation id that a client sees for a plain caller's message is derived by the gate from the caller, the user id and the id of the runtime. A conversation therefore belongs to one caller and one user, and that does not depend on how the runtime or a container agent (ADR 0015) scopes its sessions. The gate keeps no state for this and makes no lookup: the id is a function of the id of the runtime and one key that every replica shares. The id keeps the shape of the runtime's id (a UUID), so a client, the runtime and every tool that reads the id see a valid one.

### What the runtime accepts

Evidence is the source of kagent 1.0.1 (`go/core/internal/service/session/service.go`, `validateIdentity`, and `interactions.go`; read on 2026-12-19) and the failed live runs of the first form (jobs e2e (quickstart), lifecycle and rolling restart of this pull request, 2026-12-10, answer `-32600 "Session identifier is invalid"`).

- A conversation id is a session id, and the runtime reads it with a UUID parser (`uuid.Parse` of google/uuid). Anything else is refused with that message. The parser also reads the `urn:uuid:` form, braces and 32 digits without dashes; it does not check the version. The runtime writes the id back in the canonical lower-case form.
- The runtime makes the id itself (a UUID of version 7). A message without `contextId` starts a conversation; a message with one continues the session that has that id and is owned by the caller's user, and any other id is refused as not found. A client therefore cannot choose a new id, and a gate cannot make one.
- Not verified on a cluster at the time of writing: that a container agent (ADR 0015) accepts every UUID. The sample agent does not read the id.

So the first form (a client id, a dot and a tag) and the gate-made id of its step 3 could never work with this runtime. The offline tests used a runtime double that accepted any string. The gate tests now use a double that enforces the rule above (`conversation_test.go`), so this kind of break fails offline.

### Decision

1. **The client sees another UUID than the runtime holds.** For a message (`SendMessage` and `SendStreamingMessage`, on the JSON-RPC route and on the REST routes) of a plain caller, the gate changes the conversation id with AES-128 used on one 16-byte block. The key is the first 16 bytes of `HMAC-SHA-256(conversationKey, input)`. The input is, in this order, three parts each with a 4-byte big-endian length in front: the kind (`context-id-permutation`), the caller (the rule name) and the user id (the one the rule resolved). `conversationKey` is `HMAC-SHA-256(key file, "openagentix.io/a2a-gate/conversation-id/v1")`; the file is the one of Amendment 2, so there is no second Secret. The id of the runtime is read as 16 bytes and enciphered; the result is written as a lower-case canonical UUID. A test pins one derived value, so a change of the derivation is seen.
2. **Request.** The `contextId` of the message must be a canonical UUID (36 characters, dashes in place, hex digits of either case). The gate deciphers it with the key of the sender and sends the result to the runtime. A message without `contextId` is forwarded without one: the runtime starts the conversation.
3. **Answer.** In the answer to a message (a JSON body or a stream of events) the gate enciphers one id: the id this turn is bound to. For a message that continues a conversation it is the id the gate sent to the runtime. For a message that starts one it is the first id at the top positions of the answer, and from then on no other. The top positions are `result` and the objects `task`, `message`, `statusUpdate` and `artifactUpdate` directly under it (on the REST routes: the top object and the same objects directly under it), in the first event of a stream or in a plain answer; never `status.message`, an entry of `history`, or any deeper object. A sender cannot set those ids, because a message with any spelling of `contextId` continues a conversation. Only `contextId` members (also `context_id`, any case) with a canonical UUID value, in an object that is reached from the top only through the members `result`, `task`, `message`, `status`, `statusUpdate`, `artifactUpdate` and `history` (an array only under `history`), are considered. Any other `contextId` passes as it came: another id at an envelope position, and every one inside `parts`, `data`, `metadata`, `artifacts` or `extensions`. So what a sender or an agent puts in an answer cannot make the gate encipher a value of their choice. A value that passes as it came is of no use to any caller, because every id in a request is deciphered with the key of the sender first and the result is then another value. The body is read with a small state machine that knows strings, escapes and nesting (at most 12 levels are followed), so a member name that only ends in an escaped quote is not a member. Enciphering keeps the length, so the body is changed in place as it passes: nothing is held, the length does not change, a stream keeps its timing, and at most 38 bytes are held back, only when an unfinished string could be such an id and only until the next read. The gate asks the runtime for an answer without compression and refuses (502) an answer that comes with a content coding, because it could not change it. The first pair (the id of the runtime and the id of the client) goes into the audit line. The gate removes the header `X-A2A-Gate-Reason` from an answer of the runtime or an agent, so only its own refusals carry it.
4. **What follows from the form.**
   - The id is a function of the caller, the user, the key and the id of the runtime, and the same on every replica. The same conversation shows the same id on every turn, so the client's id does not change and does not grow.
   - Another caller, another user or another key that sends the id gets it deciphered with its own key. The result is a value that looks random. It reaches the runtime only if it equals an id of an existing session. The chance is at most `N / 2^128` for one try, with `N` sessions in the runtime (for 2^40 sessions, 2^-88). The runtime also checks the owner of a session. This replaces the 96-bit tag of the first form: no tag is carried, so no tag can be forged. The cipher is one-to-one, so two conversations of one caller and user never show one id, and there is no collision to bound. With a block cipher under a key per caller and user, the ids of one sender tell nothing about the ids of another (their keys are independent outputs of HMAC).
   - A changed key gives a different id for the same conversation, and the old id deciphers to a value that no session has. The conversation does not continue (see below). It never becomes the conversation of someone else, with the same bound.
   - An id that did not come from the sender is also checked for the shape of the runtime's ids (RFC 4122 variant, version 4 or 7). 31 in 32 such ids are refused at once with 403 `context`, which the Telegram bridge takes as the sign to start a new conversation. This check is for a clear error. It is not a security check, and isolation does not depend on it. The other ones reach the runtime and are answered "not found". A runtime that makes ids of another version needs this check changed.
5. **What is refused.** The gate rewrites the body, so for a message it must be read whole and in the clear. 403 with `reason: context`: a message with a member other than `messageId`, `contextId`, `taskId`, `role`, `parts`, `metadata`, `extensions` and `referenceTaskIds` (compared without case and underscores; `parts` and `metadata` are not read), so an object named like part of an answer cannot be put into a message that an agent may echo; a body with `Content-Encoding`, a body that is not a JSON object with the expected shape (a batch array included; on the REST routes the `message` is at the top, on the JSON-RPC route it is in `params`), a `contextId` that is not a canonical UUID or that does not decipher to the shape in step 4, two spellings of the member (the runtime reads names without regard to case, and `context_id` as `contextId`), and any member name that is not ASCII at the top, in `params` and in `message` (Go's JSON decoder reads some other characters, such as U+017F and U+212A, as ASCII letters). A repeated member keeps the last, as the runtime's decoder does, and reaches the runtime once. 413: a REST message larger than `A2A_GATE_SNIFF_BYTES` (with or without a length), which already applied to the JSON-RPC route. 403 with `reason: task`: a message that carries `taskId` or `referenceTaskIds`, unless the caller's rule sets `taskIds: true` (default off; the chart takes `taskIds` in an entry of `governance.a2a.callers`). No caller of this repository sends a task id in a message: the bridge, the console, `a2a-call`, the schedules and the event callers do not. Every caller of this repository sends no `contextId` on the first turn and sends back the one it got afterwards.
6. **Methods.** Only the two methods that carry a message are changed, in the request and in the answer. Every other method passes as it is, in both directions. A caller rule may list only these method names, and the gate refuses to parse a rule with any other name, with a message that names the method and the list: `SendMessage`, `SendStreamingMessage`, `GetTask`, `ListTasks`, `CancelTask`, `SubscribeToTask`, `CreateTaskPushNotificationConfig`, `GetTaskPushNotificationConfig`, `ListTaskPushNotificationConfig`, `DeleteTaskPushNotificationConfig`, `GetExtendedAgentCard`. A name from an older protocol version that also carries a message cannot skip the rewrite. The answer of a task method that is allowed shows the id of the runtime, not the one of the client.
7. **Task ids are not changed.** The runtime makes them, and a task id belongs to the session of its user in the runtime. The task methods stay off unless a caller rule lists them (default: the two send methods), and they pass as they are. The chart gives each Kourier binding `GetTask`, `SubscribeToTask` and `CancelTask`, because the binding's flow with the runtime uses them (the chart note on the rules says so). For a caller that is allowed a task method, or `taskIds`, the gate does not check that a task belongs to the caller: isolation between callers on a shared runtime rests on the runtime, on its task ids being unguessable, and on the caller rule that names the agents and the user id. Allow these only for a caller that this suits.
8. **Event callers (ADR 0027) are unchanged.** The gate builds their message, they cannot send a `contextId`, and the answer holds only a task id and a state.
9. **The key.** The gate needs the key file on every replica. The chart default `governance.a2a.audit.requireKey: auto` makes the gate refuse to start without the Secret when the rendered `governance.a2a.replicas` is more than 1, and the refusal names the Secret and the namespace (passed by the chart as `A2A_GATE_AUDIT_KEY_SECRET` and `A2A_GATE_NAMESPACE`) and the create command. `auto` follows the rendered value: a later `kubectl scale`, or an autoscaler that an operator adds, is not covered, so set `requireKey: true` there. `install.sh` stops before helm when the requirement is rendered and the Secret has no `key` entry. One replica without the Secret works (the quick start): the gate warns and uses a random key for the process, so after a restart the ids that clients hold no longer decipher, and those conversations end. The key file is read, and may be required, in `raw` audit mode too. Chart-only installs (Helm, Argo CD, Flux) create the Secret before the first sync: `kubectl create secret generic a2a-gate-audit-key -n openagentix-gateway --from-file=key=<(openssl rand -hex 32)`. A chart that makes the Secret itself is a later item (#365). This changes the default of the opt-in refusal in Amendment 2 (`requireKey`, which was `false`) to `auto`.
10. **Audit.** `context_id` is the id the client sees and `session_id` is the id the runtime holds, for joining with its traces and tables (`hack/trace-turn.sh` takes it). For a message that starts a conversation both come from the answer. They are empty when the answer carries no id.

### Cost and behaviour change

- The id that a client holds is another UUID than the runtime's. It has the same length, so clients, the console and the bridge need no change.
- Conversations that exist at the upgrade do not continue through the gate: the id a client holds is the runtime's own, and it is now deciphered. It most likely gives a 403 `context`, and a client then starts a new conversation. Memory per user is not affected.
- A client can no longer choose its own id. An id that is not a UUID is 403. The runtime did not accept one either.
- A REST message larger than `A2A_GATE_SNIFF_BYTES` (64 KiB by default, at most 256 KiB) is refused, and so is a REST body that is not a message.
- A message that carries `taskId` or `referenceTaskIds` is refused unless the caller's rule sets `taskIds: true`.
- With two or more replicas and no key Secret, the gate no longer starts. See step 9.
- A 403 for a refused conversation id has the header `X-A2A-Gate-Reason: context`; the body is the same as for any 403. The console reads it: its Playground forgets the id, says "This conversation can no longer be continued. A new one was started; send the message again.", and gives the text back (it does not resend by itself).
- The chart sets `GOMEMLIMIT` on the gate to 80 percent of its memory limit when the limit is in Mi or Gi (`51MiB` for the default 64Mi), so a burst of large bodies is collected before the pod is killed. This changes the default render of the gate Deployment by that one environment variable. It is not an opt-in feature: it is a limit on what the process may hold, and a limit written in other units gets none.
- Cost per message: the request body is decoded one level at a time at the top, in `params` and in `message`; every other value is kept as the bytes it came in. Measured on a worst-shape body (the bulk is a long array of numbers, objects or strings), the gate allocates about 11 to 14 times the body: about 0.7 to 1 MiB for a 64 KiB body (the default window) and about 3 MiB for a 256 KiB body (the largest window the gate accepts, lowered from 1 MiB). A test bounds it at 16 times. The window times about 16 times the number of requests in flight must fit the pod memory limit of the gate (the chart default is 64Mi with 128 requests in flight). An answer costs one 16 KiB buffer and a few bytes per request: a 15 MiB answer passes with a small, fixed amount of memory, and a test checks it.

### Scope and limits

- Callers whose rule gives one fixed user id (each Kourier binding, a schedule) share one conversation space per caller. That is intended: the caller and the user are the unit.
- Rotating the key ends the conversations that are in progress, because every id changes. During a rolling restart two keys are live, so a conversation can end once. Rotation is a planned reset of conversations.
- The isolation of this amendment does not need the runtime's own check, and the runtime's check stays.
- The cipher gives no proof that an id came from the sender. An id of another sender is refused or is not found, and it never reaches the sender's conversation, but it is not told apart from a stale id.
- An id that appears in an answer anywhere other than the envelope positions of step 3 (inside `parts`, `data`, `metadata`, `artifacts`, `extensions`), or as a second id at an envelope position, is not changed. It may show an id of the runtime to a client that is allowed to read that answer. A client that sends it back as a `contextId` gets a value that no conversation of the sender has, because every id in a request is deciphered first; the tests send such ids (echoed in the history and in artifacts) and check that no conversation of another sender receives a turn.
- The answers of the task methods (`GetTask`, `SubscribeToTask`, `CancelTask`, `ListTasks`) are not changed, so they show the id of the runtime. The same holds for them as above.
- A container agent must return its `contextId` as a canonical, hyphenated, lower-case UUID for a conversation to continue through the gate. Any other form passes as the agent wrote it and the next turn is refused (403, header `X-A2A-Gate-Reason: context`). A client that checks the id as a UUID of version 4 sees a UUID that does not have that version.
- Proven offline, with a runtime double that enforces the rule above. The live proof is the e2e, lifecycle and rolling restart jobs of this pull request. Not proven: a container agent that makes ids of its own, and a client that sends the id in a form other than a `contextId` member.

## Amendment 4 (2026-12-24, issue #387): extra DNS destinations for NodeLocal DNSCache

Note (2027-01-01): a live run showed that `dnsExtraCIDRs` does not work for NodeLocal DNSCache on Dataplane V2. See Amendment 7, which adds `networkPolicy.dnsExtraPodLabels`.

Status: Accepted. Owner delegated the decision, 2026-12-24. An independent review came before merge; its fixes are in this text.

### Problem

On a GKE cluster with NodeLocal DNSCache the cluster's DNS traffic can end at a destination that the chart's DNS rules do not name. Every DNS egress rule of the chart selects only the cluster DNS pods (`kube-dns`, or `openshift-dns` on OpenShift). Seen live on 2026-12-19, on a cluster with Dataplane V2: the console could not reach the A2A gate, and 3 of 27 smoke checks failed. The workaround of that run was one hand-made policy per restricted workload that selected the `node-local-dns` pods by label, and it made the smoke run pass.

What is known and what is not, from Google's page on NodeLocal DNSCache (read 2026-12-24):
- The cache pods do not use host networking when the cluster uses Dataplane V2 and does not use Cloud DNS. In other setups they do.
- The resolver address that pods use (`/etc/resolv.conf`) is `169.254.20.10` when the cluster uses Cloud DNS. Google says the kube-dns Service address can then differ from the name server address the pods use. Without Cloud DNS the page does not give the address.
- Google's example policy for NodeLocal DNSCache is an `ipBlock` rule that names the kube-dns Service address, for clusters that use neither Cloud DNS nor Dataplane V2.
- What is **not** known is which destination a Dataplane V2 policy has to name for the cluster of 2026-12-19. It was not measured. So this change gives the operator a way to name the destination, and does not claim to know it.

### Decision

1. **One value, `networkPolicy.dnsExtraCIDRs`.** A list of CIDRs, default `[]`. With it empty, the NetworkPolicy objects of the default, quick start and full demo renders equal a golden made from `main` before this change (a chart test checks that on every run; the golden is kept with `OA_UPDATE_GOLDEN=1`). The name sits with the other network policy values and says what it is: addresses, not pod labels.
2. **Every DNS rule gets the same addition.** For each NetworkPolicy of the chart with a DNS rule (console, control plane, notify, schedules, the vMCPs of an endpoint group), one more egress rule: the listed CIDRs as `ipBlock` peers, UDP and TCP port 53, no other port, no `except`. It is one helper (`oa.dnsExtraRule`), so a new policy that includes it cannot differ. A chart test finds every policy that has a DNS rule and fails if one lacks the extra rule. Agent Kourier's own policy (a separate chart) has its own DNS rule: the same rule is added to the `brokerEgress` that the platform hands to it.
3. **Container agents.** The controller writes the per-agent policy, so the value goes into the catalog (`runtime.container.dnsExtraCIDRs`, omitted when empty). The adapter adds the CIDRs as more peers of its one DNS rule, so the policy still has two egress rules. The admission guard pins exactly those peers in that order; a missing, extra or wider peer, another port or a third rule is refused. The guard test runs the Kubernetes CEL code. The peers come from the Helm values, not from the live catalog, so editing the catalog widens nothing.
4. **Validation, the same in the chart and in the controller.** Port 53 to an address is a network path to whatever listens there, not only DNS. So the list is narrow: at most 8 entries, no duplicate, each an IPv4 address with a prefix of /24 or longer or an IPv6 address with a prefix of /120 or longer. An unspecified address (`0.0.0.0/8`, `::`), a multicast address and an IPv4-mapped IPv6 address are refused, and so is any `/0`. A value that is not a list, or an entry that is not a string, fails too. The check runs on every render, also when no template uses the value. A link-local range is accepted when it is narrow: `169.254.20.10/32` is the use case. A wide one (`169.254.0.0/16`) is refused by the prefix rule. The chart checks the IPv6 syntax with a regular expression (Sprig has no CIDR parser) that is stricter than Go's parser, so an entry that renders is never refused by the controller. One file of test vectors (`charts/openagentix/tests/dns-extra-vectors.txt`) is run by the chart tests and by the Go tests, so the two cannot drift.
5. **GKE.** `hack/gke/values-nodelocal-dns.yaml` is a template that names both candidates, the node-local address and the kube-dns Service address, and says how to find the right one: `cat /etc/resolv.conf` in a pod (the `nameserver` line), and `kubectl -n kube-system get svc kube-dns`. The operator keeps the one that applies. It is not on by default, and the PR for this change only refers to issue #387: the issue stays open until a live run shows which destination works.

### Why this source (options considered)

| Option | Result |
|---|---|
| Add a rule for the `node-local-dns` pods by label (the issue's first idea) | Not chosen as the only way. On Dataplane V2 without Cloud DNS the cache pods are not host-network pods, so such a rule can match them, and it did pass the smoke run of 2026-12-19. It ties the chart to one product's labels and does not help a setup where the cache pods are host-network pods or where the address is a Service address. It can be added later as a second value if the live run shows it is the right one. |
| Open port 53 to `0.0.0.0/0` or a wide range | Rejected. It would give every restricted workload a raw path out on port 53. Refused in the value. |
| A value for the DNS pod labels | Rejected. It cannot name an address and does not help OpenShift. |
| CIDR list, narrow, off by default (chosen) | One value, the same rule everywhere, tested without a cluster. |

### Enterprise scale

The value is per release, so a fleet of clusters sets it in the values file of the cluster class that runs the cache. It adds one rule per restricted workload and nothing per agent: container agents add peers to a rule they already have, so a thousand agents add a thousand identical short peer lists, not a thousand more rules. The cap of 8 entries bounds the size of every policy and of the guard expression.

### Upgrade

The guard and the catalog change in the same Helm release. For a short time after a change of the value, the previous controller pod may still write the earlier policy shape, and the guard refuses those writes until the pod restarts with the new catalog. This is brief and the refusal is the safe side.

### Not verified

Render, Go and guard tests only. The chart tests cannot show that a dataplane lets the traffic through with this rule, and the right destination for Dataplane V2 is not known. The live check (the GKE smoke run without the hand-made rule) is still to be done, and `what-works.md` says so. Whether the API server refuses a CIDR with host bits set (`169.254.20.10/24`) was not checked; both sides accept it. Whether a dataplane matches an `ipBlock` for a Service address was not checked. The standalone manifests in `services/notify/deploy` and `examples/use-cases` are not chart output and are unchanged.

## Amendment 5 (2026-12-24): the controller's network policy denies by default

### What changed and why

The chart's `openagentix-kagent-controller` NetworkPolicy used to admit named peers on the A2A port (8083) and then admit every pod on all other ports. The second rule was written with the first policy (commit `e9ec84bc`, 2026-11-22) on the premise that the controller serves one port, so nothing else needed closing. kagent 1.1 breaks that premise: its chart always adds a TLS listener on port 8444 that serves the same API as 8083, and an optional metrics port exists. A pod in any namespace could then have reached the API without the A2A gate.

The policy now has one kind of rule: the A2A port, each time from a named source. No other port is open to any pod. The rule for all other ports is removed.

### Who calls the controller, and on which port

Read from the 1.1.1 chart, our install and our policies:

| Caller | Port | Allowed by |
|---|---|---|
| the A2A gate, or without the gate the Telegram bridge, the Kourier broker, the schedules and `extraA2ACallers` | 8083 | the named rules, as before |
| the kagent UI pods | 8083 | the named rule, as before |
| the controller itself (the `kagent-api` RemoteMCPServer) | 8083 | the named rule, as before |
| the Substrate egress proxy (the sandboxes' task-store calls) | 8083 | the named rule, as before |
| anything on 8444 (TLS) | 8444 | nothing. Runtimes use the A2A port unless `config.runtimeDefaults.controlPlaneUrl` is set to the TLS address, which this chart does not do |
| a metrics scraper | the metrics port | nothing. Metrics are off in our values, and telemetry is pushed by OTLP |
| an admission webhook | none | the kagent chart has no webhook |
| the kubelet's probes | the A2A port | not subject to the policy on the cluster types we run (they come from the node) |

A caller that is added later states its own rule. Any port that upstream adds later is closed until a rule names it.

### Tests

- Chart tests: no rule of the policy lacks a source, and the only port any rule admits is 8083 (gate off, gate on, extra callers).
- Live, on k3s in CI (which enforces NetworkPolicy; kind's default plugin does not): `hack/ci/controller-netpol-live.sh` runs from a pod of the kagent UI labels (a named source) and from a pod in another namespace. The named source reaches 8083 and not 8444. The other namespace reaches neither. The agent still answers through the gate.

### Limits

The live check proves what the plugin of the cluster enforces. On a cluster whose plugin does not enforce policies, the chart renders the same policy and nothing is closed.

## Amendment 6 (2026-12-25): the runtime takes no identity header, only an identity token

Status: Accepted. Merged 2026-12-27 in #412. An independent review came before merge; its fixes are in this text. It builds on F4 and Amendments 3 to 5, and it applies to kagent 1.1.1 (the runtime pin of this release) on fresh installs. It has no migration: an install made earlier is reinstalled.

### Design rule

The runtime trusts no identity header from a sandbox. A sandbox runs code that the model chose, so what it sends to the runtime cannot be believed to name a user. Every request that reaches the runtime's controller on the A2A port must carry exactly one `Authorization: Bearer <token>` header. The user id is the `sub` claim of that token. `X-User-Id` and `?user_id=` are not read.

### Why

The controller used to take the user from a request header. It is now hardened: it requires an identity token, and a request with no token names no user.

### Decision

1. **The runtime is set to `config.server.auth.mode: trusted-proxy`** in `components/runtime/values/kagent.yaml`. A test renders the pinned kagent chart with our values and checks the mode.
2. **What that mode checks**, read in kagent v1.1.1 (`go/core/internal/httpserver/auth/proxy_authn.go`, `go/core/internal/runtimeauth/provider.go`, `go/core/pkg/auth/credential.go`) and run against the real provider code in a scratch copy of v1.1.1 with our token (the request shapes and answers are in "Proof"):
   - exactly one `Authorization` header with the scheme `Bearer`, else refused (no header: refused; two headers: refused);
   - the token is parsed **without checking a signature**; the user id is the `sub` claim (`server.auth.userIdClaim` can name another claim; we keep `sub`); the issuer is the `iss` claim; a token with no `sub` is refused; an `exp` in the past is refused, and `exp` is checked again each time the controller reuses the token for the same request;
   - `X-User-Id` and `?user_id=` are not read for such a request;
   - a token with the claim `actor.ate.dev`, or whose issuer is the Substrate actor issuer, takes the runtime's own verified path and never falls back to this one;
   - the principal id is `base64url("trusted-proxy:" + iss) + "." + base64url(sub)`.
3. **The token is an identity carrier, not a credential.** It is unsigned (`alg` `none`), has the claims `iss` and `sub` only, and has no `exp` (the controller checks `exp` at each use, and one turn can last longer than any short lifetime; a token with no `exp` has no lifetime to outlast). `iss` is the fixed value `openagentix` for every caller, so one user id is one principal, whichever of our components sends it and whichever gate replica handles it.
4. **Who may name a user, since the mode checks no signature.** (a) A sandbox gets its identity from the platform's egress path, and the controller refuses a request that has no token. (b) Every other pod is held by the network policy on port 8083, which names the gate, the egress proxy, the runtime's own pods and the callers the operator lists. A pod that is one of those sources can name any user. That is the trust each of them had before this amendment. On a cluster whose network plugin does not enforce policies (kind's default), any pod can reach 8083.
5. **Who sends the token.**

   | Component | Before | Now |
   |---|---|---|
   | A2A gate: A2A calls, agent card, event calls, memory routes | `X-User-Id` | one identity token for the user the caller's rule resolved (the card uses the fixed id `a2a-gate`). It removes every caller-sent identity header, the query and `Authorization` as before. A container agent of a route (ADR 0015) is not the runtime and still gets `X-User-Id` |
   | Telegram bridge with the gate off (A2A and memory) | `X-User-Id` | the same token. With the gate on it calls the gate and nothing changes |
   | Schedules (`tools/a2a-call`) with the gate off | `X-User-Id` | the same token. With the gate on (a token file is set) it calls the gate and nothing changes |
   | `tools/oa-eval` | through the gate (`X-User-Id`, bearer token) | with a token file: unchanged. With none (`--agent-url` to the controller): the same token |
   | Console Playground | through the gate | unchanged |
   | `hack/ask.sh` | through the gate | unchanged |
   | Kourier broker | `X-User-Id`, or a key to the gate | **needs the gate.** The broker is not ours and cannot send an identity token; with the gate off the render fails and says so |
   | `networkPolicy.extraA2ACallers` | `X-User-Id` | the operator's component sends the token (`docs/` and the values comment give the shape). Without a token the controller refuses it |
   | kagent UI | `X-User-Id` through its proxy | **does not work** without an authenticating proxy in front (kagent's own `oauth2-proxy` option). Its policy admits nobody by default, as before. The UI strips `X-User-Id` in this mode by design |
   | the controller's own `kagent-api` tool server | no header | the controller cannot send a token to itself, so its tool discovery is switched off for that one object (the label `kagent.dev/discovery: disabled`, set by the post-renderer). The object stays `Accepted` and agents that use it list its tools at run time with their own token |
   | CI scripts that call 8083 directly (`msgid-scope.sh`, event live checks, bench, use case helpers) | `X-User-Id` | the same token, built by one shell helper (`hack/ci/lib/identity-token.sh`; the bench client and the verify sender have the same few lines in Python) |

6. **Egress origins.** An agent's `egress.allow` entry (chart agents) and an origin the control plane writes are refused in three places: the chart render (`oa.agentEgress`), the controller's check (`catalog.ForbiddenEgressHost`) and the admission guard (a key allowlist, written in CEL and run in `hack/ci/guardtest`). One table of cases (`services/control-plane/testdata/egress-hosts.json`) drives the Go check and the guard test. The forms:
   - refused in all three, whatever the operator lists: a name of the agents namespace (`<ns>`, `<ns>.svc`, a name under either, with any cluster domain); a pod DNS name; a wildcard over service or pod names (`*.svc...`, `*.pod...`); any origin on the controller's ports (`networkPolicy.controllerPort`, 8083, and the TLS port 8444), whatever the host;
   - refused by the controller check and the guard unless the operator lists exactly its host:port in `egress.inClusterDestinations`, and rendered by the chart (chart agent entries are written by the operator): other names that are not public (an address, a name without a dot, a last label such as `.local` or `.internal`, a wildcard under one of those, a `.pod.` name outside the listed namespaces).
   A render with no such entry is byte for byte what it was. A platform policy should not list a host whose DNS the operator does not control: a name that resolves to a cluster address is the operator's to prevent, and only the port rule above holds for it.
7. **The shell tool stays on, and this is narrowing that is not done.** kagent 1.1.1 has one switch for the built-in shell tool, `config.runtimeDefaults.builtinTools.disableBash`, in the controller's configuration. It has no per-agent field. Skills run through the shell tool, and the quick start and the use cases use skills, so setting it for the whole install would break them. It is left on. This amendment does not rely on it: step 1 is what closes the path, and any other tool that can send an HTTP request is covered the same way.
8. **`components/runtime/up.sh`** used any `kubectl-ate` it found on the path without looking at its version, and an older one cannot create the P-384 pools. It now runs `kubectl-ate --version`. A binary on the path is used only when its version is the pinned one. Otherwise the pinned one is taken from the install's own tool directory (`KUBECTL_ATE_DIR`, default `$HOME/.local/share/openagentix/kubectl-ate/v<version>/`) or downloaded there with its SHA-256 checked as before, and put first on the path for this run. The binary on the path is never replaced.

### Places that read the user id as the runtime has it

The principal id at the runtime is a function of the user id (`sub`) and the fixed issuer, so it is stable. It has a different form from before: the raw string became `base64url(...).base64url(...)`. Every place that handles the id is listed here with how it is covered.

| Place | What it holds | Covered by |
|---|---|---|
| Gate: conversation binding key (Amendment 3) | the gate's own user id (the rule's id), not the runtime's | unchanged code path, `conversation_test.go`; `identity_test.go` shows one user is one principal in two gate processes and across the A2A and memory routes |
| Gate: audit line `user_id` hash, `user_key` | the gate's own user id | unchanged, `gate_test.go` audit tests |
| Runtime sessions (creator) and the session ownership check (`msgid-scope.sh`) | the principal | the script sends the same token on both calls; live in CI |
| Runtime long-term memory rows and the gate's memory `List` and `Delete` | the principal | the A2A call and the memory call carry the same token (`identity_test.go`); the memory expiry job selects by `expires_at` and content, not by user, so its code is unchanged |
| Tool server audit subjects (`actor/kagent/session-...`) | the sandbox's actor token, not the user | unchanged |
| Model gateway key metadata (`user_id` of a virtual key) | the agent's key | unchanged |
| Quotas and budgets (ADR 0029) | per agent key | unchanged |
| Console (users, Playground) | the gate's caller and user | unchanged, it uses the gate |

A user's rows written before this amendment are not visible after it (a fresh install has none).

### Scale

There is no new component, no extra hop and no state per agent or per replica. The token is a pure function of the user id, so any number of gate replicas, Telegram bridge pods and schedule pods send the same token for the same user. The refusal in the controller is one header check per request. The egress checks are in the render, the controller and the guard, and cost nothing per request. A fleet with many clusters sets the mode once in the runtime values file.

### What remains

- A pod that is a named source on 8083 can still name any user, as before (point 4b). The network policy is the boundary, and it is only as strong as the cluster's network plugin.
- The controller does not check the token's signature in this mode. A signature check would need the controller to hold a key that every caller shares or a key per caller, and the controller never reads Secrets. If the runtime later adds verification, the tokens can be signed then.
- An allowlist entry that names a host whose DNS the operator does not control is not covered by the host rules (point 6). The port rule still refuses it on the controller's ports.
- The runtime forwards a user's identity token to the agent runtime. It is not a credential.
- The shell tool is on (point 7).

### Proof

- Offline: the gate, bridge and `a2a-call` tests decode what they send with a copy of the runtime's rules (`kagentPrincipal` in `services/a2a-gate/internal/gate/identity_test.go`); the chart tests render the runtime values and the egress refusals; `make test-guard` runs the guard on the Kubernetes CEL code with the shared host table.
- The real provider code of kagent v1.1.1 (a scratch test in a clone, not in this repository) with our token: no `Authorization` header gives "unauthenticated: missing or invalid Authorization header", also with `X-User-Id` and `?user_id=` set; our token gives the principal `dHJ1c3RlZC1wcm94eTpvcGVuYWdlbnRpeA.dGVsZWdyYW06NDI` for `telegram:42` and ignores `X-User-Id` and `?user_id=`.
- Live, on k3s in CI, which enforces network policy: `hack/ci/runtime-identity-live.sh`, after an install with the probe scenario (`components/runtime/tests/identity-probe`, a scripted run of the stub model that drives the bash tool from inside the sandbox). The result is in `docs/diary/what-works.md` once the run has passed.

## Amendment 7 (2027-01-01, issue #387): extra DNS pods chosen by label, for NodeLocal DNSCache

Status: Accepted for the chart value and its offline tests. **Not proven live with the chart rule itself.** A rule of the same shape was applied by hand on a live cluster and made the smoke run pass; the next live run has to apply the chart's rule. An independent review is pending (see "Review"). Decided by the maintainer's delegation to the implementing agent, 2027-01-01.

### What the live run showed

On 2027-01-01, on a GKE cluster (version 1.37.3, Dataplane V2, NodeLocal DNSCache addon on), the chart ran with `networkPolicy.dnsExtraCIDRs` set. Three destinations were tried one after the other: the kube-dns Service address, `169.254.20.10/32` and the pod address range. Every one of them failed. The smoke run had 24 checks passed and 3 failed (the console route to the gate answered 502, and two audit checks). With one hand-applied policy that had a namespace selector for `kube-system` and a pod selector for `k8s-app=node-local-dns`, the smoke run had 32 of 32 checks passed. So on Dataplane V2 an `ipBlock` rule did not match traffic to the cache pods, and a selector rule did.

### Decision

1. **A second value, `networkPolicy.dnsExtraPodLabels`.** A list of label maps, default `[]`. Each entry becomes one peer with a namespace selector for `kube-system` and a pod selector with `matchLabels` set to the entry. With the value empty, the default, quick start and full demo renders do not change (the golden of Amendment 4 and a chart test check it). `dnsExtraCIDRs` stays: other dataplanes may need an address rule.
2. **The same rule, in the same places.** The peers go into the helper `oa.dnsExtraRule`, so every policy that already takes the extra CIDR rule takes the selector peers in the same egress rule: UDP and TCP port 53, nothing else. This covers the console, the control plane, notify, the schedules and the vMCPs of an endpoint group. Agent Kourier's broker gets the same peers in `brokerEgress`. A chart test finds every policy with a DNS rule and fails if one lacks the selector rule.
3. **Narrow by validation.** The list must be a list of maps. At most 4 entries, no duplicate, 1 to 3 labels in each. Every key and value follows Kubernetes label syntax: a key is an optional DNS-subdomain prefix (lower case, at most 253 characters) and `/` and a name, a name and a value are at most 63 characters of letters, digits, `-`, `_` and `.` that start and end with a letter or digit, and a value is not empty. A key with a space, a quote or two slashes, and a value with a newline, are refused. An empty map is refused, because an empty pod selector selects every pod in `kube-system`, and port 53 to all of them is a path to pods that are not DNS servers. The check runs on every render, also when nothing uses the value.
4. **The namespace is `kube-system`.** It is not a value: the cache pods live there on GKE, and a value for it would widen the rule.
5. **GKE.** `hack/gke/values-nodelocal-dns.yaml` now sets `networkPolicy.dnsExtraPodLabels` to `k8s-app: node-local-dns` and no longer sets an address. `hack/gke/up.sh` takes `NODE_LOCAL_DNS=1` (default off), which adds `--addons=NodeLocalDNS` and writes `NODE_LOCAL_DNS=1` to the state file. `hack/gke/install.sh` then adds the values file by itself, so it cannot be forgotten.
6. **Amendment 4, point 5 and its options table** are changed by this: the by-label rule was kept for later there, and the live run showed it is the one that works on Dataplane V2. The CIDR rule is not shown to work there.

### Limits

- **Container agents are not covered.** The controller writes the per-agent policy and the admission guard pins its DNS peers. Both still know only `dnsExtraCIDRs`. With NodeLocal DNSCache on Dataplane V2 a container agent pod still cannot reach the cache. A later amendment has to change the catalog, the adapter and the guard together.
- **DNS rules that do not get the new peer.** Besides the per-agent policy of container agents: the egress policies in the standalone manifests `examples/use-cases/bank/manifests/records.yaml` and `examples/use-cases/equipment/manifests/records.yaml`, and the standalone `services/notify/deploy/networkpolicy.yaml`. They are not chart output. Their DNS rule admits the `kube-dns` pods only; a reader who runs NodeLocal DNSCache adds a namespace and pod selector peer for the cache pods by hand (a `/32` ipBlock does not match them on Dataplane V2).
- **Golden comparison.** The byte-for-byte comparison against a render of `main` runs only when `OA_BASELINE_CHART` is set. Without it the tests check that the render with the value empty equals the render without it, and the NetworkPolicy golden of Amendment 4 still runs.
- **Kourier broker.** "The broker gets the same peers" is shown in the render only (the `brokerEgress` of the channels ConfigMap). Whether Agent Kourier applies it was not checked on a cluster.
- **Proof.** The chart tests render the rule and check its shape in every policy. They do not show that a dataplane lets the traffic through. The live evidence is a hand-applied policy of the same shape.
- **Live run of the chart rule (2027-01-01, second run of the day).** On GKE `1.37.3-gke.1094000` with Dataplane V2, three Spot nodes, `main` at `3027e197`, the chart rule ran once with no hand-made policy: the console and control plane policies carried the peer and `hack/ci/smoke.sh` printed `passed=32 failed=0` (container agent checks skipped). One run, one cluster. The per-agent policy of container agents was not covered. Details: `docs/diary/what-works.md`.
- **Other clusters.** A cluster whose cache pods carry other labels, or whose cache pods use host networking (no pod to select), needs another value. Nothing here claims those.

### Review

The change touches a network rule, so it needs an independent review before the issue is closed. The properties to try to break: that the selector rule admits only port 53, that no list the chart accepts selects pods outside `kube-system` or every pod of it, and that the default render does not change.

### Enterprise scale

The value is per release, like `dnsExtraCIDRs`. It adds at most 4 peers to each of five policies and to the broker egress, and nothing per agent.
