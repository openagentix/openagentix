# Security review coverage

This page lists the security-relevant paths of OpenAgentix and the last independent review of each. An independent review is done by a person or a separate agent that did not write the code. It is the exit criterion for release 0.3 (issue #208).

This page holds no findings. Problems that are not fixed stay in private vulnerability reporting ([SECURITY.md](../../SECURITY.md)). Fixes are described in [CHANGELOG.md](../../CHANGELOG.md) under Security, or in the entry of the feature, once they are merged.

## States

- **reviewed, fixes merged**: an independent review took place, and its fixes are merged. Evidence: a private review report, and a pull request whose changelog entry names the review follow-ups.
- **reviewed, decision recorded**: the review led to a decision that is written down (an ADR section or a documented limit), not a code change.
- **reviewed, follow-ups open**: reviewed, and some follow-ups have no recorded result yet.
- **reviewed 2026-12-10, no open finding** or **reviewed 2026-12-10, fixes in progress**: reviewed in the coverage pass of issue #208.
- **NOT reviewed**: no independent review on record.

A review counts only with evidence. Dates are the dates of the review. "Agent" means a separate agent with its own context, given the code and not the author's conclusions.

## Coverage

| Component | Path | Review (date, kind, pull requests) | State |
|---|---|---|---|
| A2A gate | Caller authentication (static keys, ServiceAccount tokens and TokenReview), caller rules, method lists, request limits | 2026-11 (0.2.0), agent, governance rounds of ADR 0006; changelog 0.2.0 Security. 2026-12-09, agent, #332 (two replicas). Spot check 2026-12-10, agent. Conversation binding to the caller and the user, 2026-12, agent, three reviews in #358 (merged 2026-12-19) | reviewed, follow-ups open |
| A2A gate | Audit line (user id after authentication, `rpc` field, no message text) | 2026-11 (0.2.0), agent; changelog 0.2.0 Security | reviewed, fixes merged |
| A2A gate | Event callers (ADR 0027) | 2026-11-28, agent, #269 and #273 | reviewed, fixes merged |
| A2A gate | Memory calls over gRPC-Web (ADR 0006 round 3) | 2026-11 (0.2.0), agent; changelog 0.2.0 Security | reviewed, fixes merged |
| A2A gate | Routes to container agents (ADR 0015) | 2026-11-25, agent, slice 1 of ADR 0015 | reviewed, follow-ups open |
| Console | Token authentication, Host and Origin checks, login throttling | 2026-11 (0.2.0), agent, second review (#10); changelog 0.2.0 Security. 2026-12-09, agent, #332. Spot check 2026-12-10, agent | reviewed, fixes merged |
| Console | Builder writes (create, update, delete of definitions), viewer mode, audit of writes | 2026-11 (0.2.0), agent, second review (#10) | reviewed, fixes merged |
| Console | Playground through the A2A gate | 2026-12-08, agent, #310 | reviewed, fixes merged |
| Console | Playground stream (ADR 0007 Amendment 3) | 2026-12-09, agent, #330 and #339 | reviewed, fixes merged |
| Console | Knowledge page (read-only) | 2026-12-08, agent, #316 | reviewed, fixes merged |
| Console | Read routes for traces, metrics, schedules and access | 2026-12-27, independent review (agent), #420 | reviewed, follow-ups open |
| Control plane | Controller RBAC (namespaced Roles, no Secret read) | 2026-11 (0.2.0), agent, first review; changelog 0.2.0 Security. 2026-12-10, agent, rendered full demo | reviewed 2026-12-10, no open finding |
| Control plane | Admission guard policies (key allowlists, run with the Kubernetes CEL code and on a real API server) | 2026-11 (0.2.0), agent, second review (#10); 2026-11-28, agent, #267 and #271 (budget classes); 2026-12-08, agent, #319 (guard first on upgrade) | reviewed, fixes merged |
| Control plane | Container agent runtime (ADR 0015) and its tool server (ADR 0019) | 2026-11-25 and 2026-11-26, agent, slice 1 of ADR 0015 and #134 | reviewed, follow-ups open |
| Knowledge base | MCP server access, admin API, isolation per collection and graph schema (ADR 0030) | 2026-11-28, agent, ADR review (#275) and #279, #282; 2026-11-29, agent, #287 | reviewed, fixes merged |
| Notify | Named destinations, token handling, link previews off | 2026-11 (0.2.0), agent; fix commit "harden the notify service after security review" | reviewed, fixes merged |
| Diagnostics | `cluster-read` RBAC, admission policy, result cleaning (ADR 0025) | 2026-11-27, agent, ADR review (#232), #237 and #248; 2026-12-01, agent, #297 | reviewed, fixes merged |
| Schedules | `tools/a2a-call` (the caller behind `schedules[]`) | 2026-12-10, agent | reviewed 2026-12-10, no open finding |
| Telegram bridge | Memory commands (`/memories`, `/forget`) | 2026-11 (0.2.0), agent; changelog 0.2.0 Security. Link previews: #234 | reviewed, fixes merged |
| Telegram bridge | Allowlist, chat id to user id mapping, bot token handling, logging | 2026-12-10, agent, #360 and #361 | reviewed, fixes merged |
| Chart | RBAC of tool servers (ADR 0031) and MCP servers namespace | 2026-11-28, agent, ADR review (#276) and #280; 2026-12-02, agent, #300 | reviewed, fixes merged |
| Chart | Use case wiring (`mcp.endpoints`, compose rules, ADR 0026) | 2026-11-27, agent, ADR review (#242), #246, #247, #251, #255, #256 | reviewed, fixes merged |
| Chart | NetworkPolicies (kagent UI and port 8083, tools, diagnostics, knowledge, servers namespace) | 2026-11 (0.2.0), agent; changelog 0.2.0 Security. Per feature in #248, #300 and #316 | reviewed, fixes merged |
| Chart | Pod security settings of every workload | 2026-12-10, agent, rendered full demo | reviewed 2026-12-10, no open finding |
| Chart | Two replicas and disruption budgets (ADR 0024) | 2026-11-26, agent, ADR review (#221); 2026-12-09, agent, #332 | reviewed, fixes merged |
| Chart | Observability (metrics, traces, content capture) | 2026-12-27, independent review (agent), #420; follow-up #416 | reviewed, follow-ups open |
| Installer | Handling of keys and tokens (Secrets from the environment, generated values, gate key hashes, console token) | 2026-11-27, agent, diagnostics bearer in #248; 2026-11-27, agent, #255 (Secrets are not rotated on an error); 2026-12-10, agent | reviewed 2026-12-10, no open finding |
| Installer | Images from a registry, pinned by digest (ADR 0022) | 2026-11-26, agent, #188 | reviewed, fixes merged |
| Installer | Install from release images (`RELEASE_VERSION`) | 2026-12-08, agent, #313 | reviewed, fixes merged |
| Installer | k3d API server serves the signing keys anonymously (#190) | 2026-12-10, agent | reviewed 2026-12-10, no open finding |
| Release pipeline | Image signing, SBOM, verification (ADR 0018), multi-arch images | 2026-12-08, agent, #313 and #315 | reviewed, fixes merged |
| Sample `records` service | Approvals, REST guard, desk page | 2026-11-27, agent, #233 and #238; 2026-11-28, agent, #268; 2026-12-09, agent, #325 | reviewed, fixes merged |
| Stub model | Scripted model for tests and the quick start | 2026-12-27, independent review (agent), #420 | reviewed, follow-ups open |
| Runtime | Controller identity, the network path to the controller and the egress entries of agents (ADR 0006 Amendments 5 and 6) | 2026-12-24, independent review (agent), #405; 2026-12-27, independent review (agent), #412 | reviewed, follow-ups open |
| Model gateway | Upgrade to agentgateway v1.8.1 | 2026-12-24, independent review (agent), #408 | reviewed, follow-ups open |
| AgentAccess | Per-agent access rules and their delivery to the A2A gate | 2026-12-24, agent, three reviews in #363 (merged 2026-12-24) | reviewed, follow-ups open (#398, #406) |

## Not covered here

- `bridges/ax-adapter` is an experiment. It is not built by CI and not shipped.
- Upstream projects (kagent, agentgateway, ToolHive, Agent Kourier) are reviewed only where OpenAgentix configures them.

## How to update this page

After an independent review, add the date, the kind of review and the pull requests to the row, and change the state once the fixes are merged. Do not add finding details. A new security-relevant path gets a row in the same pull request that adds it, with the state NOT reviewed until a review takes place.
