# Decision records

This directory holds the Architecture Decision Records (ADRs) of OpenAgentix. An ADR is a short document that says what was decided, why, what else was considered, and what is still open. It is the place to look when someone asks "why is it like this?".

## When an ADR is required

Write an ADR before code when a change:

- adds or changes a **resource kind** in `openagentix.io`, or an **adapter interface** (the places where an upstream tool can be exchanged);
- is **security-relevant**: it changes who can call what, a default, what is recorded, what leaves the cluster, or the trust between components;
- changes a **public contract**: a field of a resource, a chart value, an API route, an event type, a label key;
- **adopts or replaces an upstream component** (a runtime, a gateway, a database, an identity or policy engine);
- changes the **scope of a release** or the editions rule.

Bug fixes, tests, documentation and changes that follow an accepted ADR do not need one. If you are not sure, open an issue and ask.

## Life cycle

1. **Issue.** Open an issue with the `kind/design` label (use the "Design proposal" template). It states the problem, not the solution. Triage adds `status/needs-design` while the question is open.
2. **Draft.** Copy [`0000-template.md`](0000-template.md) to the next free number, `NNNN-short-title.md`, set the status to `Proposed`, and open a pull request. One ADR per pull request. Link the issue.
3. **Discussion.** Review happens in the pull request. Objections give a reason and, if possible, an alternative. The pull request stays open at least 7 days for a change to a public resource, a default or the security model (see [GOVERNANCE.md](https://github.com/openagentix/openagentix/blob/main/GOVERNANCE.md)).
4. **Decision.** A maintainer merges the pull request with the status set to one of:
   - `Accepted`: the direction is decided. Slices are then built, each with tests.
   - `Rejected`: kept in the repository, with the reasons, so the question is not asked again from scratch.
   - `Superseded by ADR NNNN`: a later ADR replaced it. The old file stays and gets a note at the top that links the new one.
5. **After acceptance.** Results of each slice are added to the ADR or to the diary. A status such as "Accepted as direction" means nothing has been built yet; the text then says what is *unverified*.

An accepted ADR is not final. Change it with a new ADR that says which one it replaces.

## Numbering and names

- Four digits, in the order the pull requests are opened: `0013-...`. Take the next free number when you open the pull request; if two pull requests collide, the later one renumbers.
- File name: `NNNN-short-title.md`, lower case, words joined by hyphens.
- The first line is `# ADR NNNN: title`. Then the status, the date, and the sections of the template.
- Do not renumber or delete an accepted ADR.

## What to write

Follow the style of the existing records:

- Plain words. Short sentences.
- Say what you measured and what you did not. Mark anything not yet run on a cluster as *unverified*.
- Give each option its cost, not only its benefit.
- Say what the decision rules out.
- No secrets, personal data or private plans in an ADR. It is public.

## Index

| No. | Title | Status | Date |
|---|---|---|---|
| [0001](0001-agent-runtime-kagent-vs-ax.md) | Agent runtime for the MVP: kagent over Google AX | Accepted for the MVP | 2026-11-22 |
| [0002](0002-schedules-and-trigger-delivery.md) | Scheduled runs and delivery of results from triggered agents | Accepted (schedules and notify implemented) | 2026-11-22 |
| [0003](0003-observability.md) | Observability: cost per agent, one trace per turn, tool audit | Accepted for the first slice | 2026-11-23 |
| [0004](0004-knowledge-graph.md) | Knowledge graph in the knowledge base | Implemented and tested | 2026-11-23 |
| [0005](0005-runtime-speed-kagent-vs-ax.md) | Runtime speed, kagent versus AX, and whether to build on AX | Accepted: continue with kagent | 2026-11-23 |
| [0006](0006-governance.md) | Governance: who may call an agent, which tools, where it may connect, what it remembers, what is recorded | Rounds 1 to 3 implemented, opt-in | 2026-11-24 |
| [0007](0007-control-plane-and-agent-builder.md) | Control plane and agent builder (Amendments 1 to 3 are in the file and accepted; Amendment 3 is live progress of a turn in the Playground) | Accepted | 2026-11-25 |
| [0008](0008-model-routing-and-gateways.md) | Model routing, and one gateway or two | Accepted as direction | 2026-11-25 |
| [0009](0009-finops-and-agent-tracing.md) | Cost, FinOps and agent tracing | Accepted as direction | 2026-11-25 |
| [0010](0010-community-and-enterprise-editions.md) | Community and enterprise editions | Accepted as direction (changed by 0011) | 2026-11-25 |
| [0011](0011-foundation-readiness.md) | Readiness for a foundation | Accepted as direction | 2026-11-25 |
| [0012](0012-platform-primitives-for-agentic-delivery.md) | Platform primitives for products built on OpenAgentix | Accepted | 2026-11-25 |
| [0013](0013-focus-and-runtime-neutrality.md) | One focus, bring your own agent, adopted identity | Accepted | 2026-11-25 |
| [0014](0014-quick-start-profile.md) | A quick start profile that needs no paid key and no chat token | Accepted | 2026-11-25 |
| [0015](0015-bring-your-own-agent.md) | Bring your own agent: run a user's A2A container under platform control | Accepted | 2026-11-25 |
| [0016](0016-agent-access.md) | AgentAccess, the A2A gate's caller rules as a resource | Accepted | 2026-11-25 |
| [0017](0017-schedule.md) | Schedule: scheduled agent runs as a resource | Accepted | 2026-11-25 |
| [0018](0018-release-signing-and-sbom.md) | How release artefacts are signed, described and verified | Accepted | 2026-11-25 |
| [0019](0019-container-agent-tools.md) | Tools for container agents through a workload tool server | Accepted | 2026-11-26 |
| [0020](0020-container-agent-egress-proxy.md) | Outbound access for container agents through a platform egress proxy | Accepted | 2026-11-26 |
| [0021](0021-infrastructure-tools-and-targets.md) | Tools that act on infrastructure, behind MCP, with a scoped identity per target | Accepted | 2026-11-26 |
| [0022](0022-image-registry-and-platform.md) | Build images for a remote cluster and push them to a registry | Accepted | 2026-11-26 |
| [0023](0023-model-gateway-service-type.md) | The model gateway Service type | Accepted | 2026-11-26 |
| [0024](0024-availability-defaults.md) | Availability defaults for platform workloads | Accepted | 2026-11-27 |
| [0025](0025-read-only-diagnostic-tools.md) | Read-only cluster and database tools for diagnostic agents, and how a tool server gets a credential | Accepted | 2026-11-27 |
| [0026](0026-use-case-wiring-contracts.md) | Chart contracts for wiring a use case: running MCP endpoints in tool profiles, stub model scenarios, composed values | Accepted | 2026-11-27 |
| [0027](0027-event-triggers-through-the-gate.md) | Event triggers, how a system starts an agent run through the A2A gate (Amendments 1 and 2 of 2026-11-28 are in the file) | Accepted | 2026-11-28 |
| [0028](0028-approval-at-the-system-of-record.md) | Approval stays in the system of record; the platform gives a result convention and a trace link | Accepted | 2026-11-28 |
| [0029](0029-per-agent-token-budgets.md) | Per-agent token budgets in the one gateway policy, by budget class | Accepted | 2026-11-28 |
| [0030](0030-knowledge-base-isolation-and-graph-schema.md) | Knowledge base isolation per tool group, and an optional graph schema per collection | Accepted | 2026-11-28 |
| [0031](0031-tool-server-secret-reach.md) | Credentials of tool endpoints, and tool servers that cannot read the Secrets of the tools namespace (Amendment 1, the proxies of `mcp.servers[]` in a namespace of their own: accepted 2026-11-29, **not built**) | Accepted | 2026-11-28 |
| [0032](0032-coding-workspace.md) | A coding workspace that an agent reuses across turns of one conversation (Amendment 1, 2026-12-19: the runtime's own coding harness is the proposed default engine, after a spike; the template and workspace kinds are on hold) | Accepted as a design (not scheduled) | 2026-12-09 |
| [0033](0033-governed-registry.md) | A governed registry of tool servers, tool profiles, knowledge sources and skills: one immutable object per version, approval by a separate resource under a mode per namespace, retire as a kill switch (slice 1 in 0.4, slice 2 in 0.5; **kinds and guard of slice 1 built; the controller writes their status (part 2a; one listed GitOps applier may publish and approve, Amendment 5), inputs for resolution built (Amendment 6), tool gateways rendered for served team profile versions (Amendment 7, built and tested offline only; the clean-up of a taken name and the reserved identity labels, Amendment 8; the render is checked against the cluster by a dry run before it is written, one set of limits, a growing wait, Amendment 9), agents resolve `toolProfileRef` through the registry and get their tools from its gateways, Amendment 10; the hash command and the chart seeds its tool servers and profiles by content hash, Amendment 11; the `toolProfile` string of a seeded profile resolves through the registry too, so a retired or denied seed stops it, Amendment 12; a read-only console page for the registry with approval history, Amendment 13**) | Accepted, Amendment 1 (2026-12-28), Amendment 2 (2026-12-28), Amendment 3 (2026-12-28), Amendment 4 (2026-12-28), Amendment 5 (2026-12-28), Amendment 6 (2026-12-28), Amendment 7 (2026-12-29), Amendment 8 (2027-01-01), Amendment 9 (2027-01-02), Amendment 10 (2027-01-02), Amendment 11 (2027-01-02), Amendment 12 (2027-01-02), Amendment 13 (2027-01-02) | 2026-12-27 |

Dates and statuses are copied from the first lines of each file. If they differ, the file is right; fix this table.
