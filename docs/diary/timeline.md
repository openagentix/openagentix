---
title: Timeline
sidebar_position: 3
description: Dated diary of OpenAgentix milestones, oldest first, with commit ids and lessons.
---

# Timeline

Dates are commit dates from `git log --date=short`. The history to 2026-11-29 is about 230 commits on `main` over eight days. It has grown since, and later entries run to 2026-12-09. Commit ids are short hashes. Where a lesson comes from a spike note or a decision record rather than a commit message, the source is named.

## 2026-11-22

### MVP 0.1.0 (`e2e1580`, tag `v0.1.0`)

Added the first Helm chart `charts/openagentix`, `install.sh`, `uninstall.sh`, the Telegram bridge, the demo `assistant` agent, and the spike results for kagent, agentgateway, ToolHive and Google AX. Added ADR 0001 and `bridges/ax-adapter` (experimental).

Why: the goal in the original product brief was a demo of an agent on Kubernetes with tools, skills and a model, reachable from a chat app.

What was learned:
- kagent 1.0.1 and Substrate 1.0.1 run on a laptop, with gVisor sandboxes on arm64 (components/runtime/NOTES.md). A Gemini test key had no credits (HTTP 402), so a stub model proved the path first.
- The same agent was built on Google AX. It worked and was not slower, but needed an adapter, an agent loop and images that kagent supplies. Decision: kagent (ADR 0001).
- The first token budget of 100000 per hour was used up by the comparison runs and caused 429 answers. The default was raised to 1000000.
- Fixes before the tag: the installer runs component scripts through `bash`; the skill registry became its own container on the `kind` network because a registry sharing the node network broke after cluster recreation; the `kubectl-ate` download is checked by SHA-256.

### Knowledge base service (`6c70c6d`)

Added `services/kb`: MCP tools `kb_search`, `kb_get_document`, `kb_list_collections`, a token-protected ingest API, memory and PostgreSQL stores, optional pgvector hybrid search. Not deployed yet.

### Tool layer authentication and network policies (`0843360`)

Added NetworkPolicies for `mcp-tools` and for the kagent controller port 8083, and made the vMCP require an actor JWT (OIDC against the Substrate IdP). Added Cedar `toolAccess`.

What was learned: the vMCP could not fetch keys from the IdP until `jwksAllowPrivateIP: true` was set, because the IdP has a private ClusterIP. Substrate creates one actor per session in one atespace, so Cedar can tell sessions apart but not agents. Also tried and reverted: kagent `serviceAccount.authority: kubernetes`, which still answered requests with no token.

### Knowledge base deployment (`2c3bb5e`)

Deployed the kb with PostgreSQL and pgvector and a CPU embedding server (llama.cpp, `bge-small-en-v1.5`). Added the `embed-default` gateway model, the `MCPServerEntry`, `hack/kb-ingest.sh` and a sample corpus.

What was learned: Hugging Face text-embeddings-inference has no arm64 CPU image, so llama.cpp was used. An `MCPServerEntry` without an `MCPExternalAuthConfig` of type `unauthenticated` is silently dropped by the vMCP. A 503 came from the embedding pod before its model loaded, so readiness now waits for the model. A call to the kb could hang past its timeout because the MCP SDK does not pass the request deadline to tool handlers; each tool call now runs under its own timeout.

### Long-term memory (`e1c0e83`)

Enabled kagent memory per agent (`agents[].memory`), with a second embedding server (`bge-base-en-v1.5`, 768 dimensions).

What was learned: kagent stores `vector(768)` only, so the 384-dimension model of the kb cannot be reused. kagent allows one credential per destination origin, so the memory embedding path uses an `ExternalName` alias Service of the gateway. `ttlDays` is recorded but nothing prunes rows in kagent 1.0.1.

### Per-chat user id and Kourier spike (`540554b`)

The bridge now sends `X-User-Id: telegram:<chat id>`. Before that, every Telegram chat shared one memory space. Also added `spikes/kourier/` (Agent Kourier 0.6.0, webhook only).

What was learned: Kourier restarts mid-turn end the turn as `refused` on kagent 1.0.1 even though the task completes; a webhook has no reply route.

### Channels with Agent Kourier (`ba878d9`)

Added the `channels` block: AgentBackend, ChatConnections, Bindings, RBAC for Secrets, a controller NetworkPolicy peer, and install steps. Off by default. Verified live with a signed webhook. Slack was not run.

ADR 0002 was written the same day as a proposal. It found that kagent's own scheduler sends no caller identity, so memory-enabled agents fail, and that its runs hung on a cold agent.

## 2026-11-23

### Notify service (`60f5dae`, `1fb9b3b`, `e23a2f6`, `6091e41`, `c732e4e`, `ebf7544`)

Added `services/notify`, an MCP server with two tools. Then a hardening pass after a security review (`1fb9b3b`), the chart block with per-agent opt-in (`e23a2f6`), installer support that builds the image and creates an owner destination only on request (`6091e41`), demo wiring (`c732e4e`) and docs (`ebf7544`).

Why: agents started by a webhook or a schedule had nowhere to put their answer.

What was learned: the notify bot and the bridge can use the same bot token, because sending and long polling do not conflict (no 409 in the bridge log). Destinations must be named entries in a Secret, never ids chosen by the model.

### Schedules (`522d8cb`, `02d06fa`, `d1127eb`)

Added `tools/a2a-call` (Go, standard library only), the `schedules` and `scheduling` blocks that render CronJobs in `openagentix-schedules`, and accepted ADR 0002 (option B, CronJob).

What was learned: on kindnet the egress NetworkPolicy is enforced for cluster destinations but not for the internet. `backoffLimit` is 0 on purpose, so a failed run is not retried blindly.

### Observability (`18ce764`, `87e571a`, `26ee4c5`, `2afd943`, `069b82a`, `2442873`, `c82a4af`)

Added the `observability` block (gateway tracing, vMCP telemetry and audit, PodMonitors, an optional bundled VictoriaMetrics and Jaeger), installer wiring for kagent and Kourier telemetry, a W3C trace per Telegram message and per `a2a-call` run, `hack/trace-turn.sh`, demo values, and ADR 0003.

What was learned and what went wrong:
- The Go ADK and the vMCP write tool arguments and results into spans whatever the capture setting. The bundled Jaeger deletes those attributes before storage.
- The first roll of the kagent controller with the new telemetry values coincided with about 20 minutes of high load on the node. The API server timed out, `ate-idp-server` and the kagent controller crash-looped on lost leader election, and pods had to be deleted by hand. Cause not established (ADR 0003).
- VictoriaMetrics was killed once for memory at a 192 Mi limit; the limit is now 256 Mi.
- VictoriaMetrics counts the first value of a new counter as an increase, so the first hour after install reads high.

## 2026-11-23: knowledge graph

Added an optional knowledge graph inside the knowledge base service (`knowledge.kb.graph`, off by default). At ingest a background worker sends each document window to a model through the gateway, validates the answer and stores entities and relations as plain tables in the knowledge base PostgreSQL. Three tools read it: `knowledge_kb_graph_search`, `knowledge_kb_graph_entity`, `knowledge_kb_graph_paths`. See [knowledge graph](./features/knowledge-graph.md) and ADR 0004.

What was learned and what went wrong:
- The first run against a real model failed every job with HTTP 400. The model rejects `temperature`, and the gateway turned `json_object` into an open schema that the provider rejects. The request now carries a strict JSON schema and no sampling parameters. A fake model in tests could not have shown this.
- The second run extracted well (26 documents, 42,359 tokens) but the multi-hop question failed. The same thing was stored under several names (`Basalt` and `Team Basalt`, `Teal` and `cluster Teal`), so chains broke. Entities now merge by a canonical name, generic unnamed things are dropped, and chains that span more documents rank first.
- The third run passed: 47,073 tokens, 33 entities, 29 relations, and the path from the Vane-3 outage to the on-call engineer was found through five documents.
- The first canary question was ambiguous. The agent read "the service whose backend had the outage" as the API and refused to guess an owner. That was a fair reading. The question was reworded and the agent then answered correctly with all five citations.
- One wrong relation was stored (`Basalt owns Mira Okafor`) with a real but unrelated sentence as evidence. Literal evidence does not prove the relation is right.
- A VM restart changed the node address and broke Agent Kourier, whose network policy pins the API server address at install time. Re-running the installer fixed it.
- A test helper connected to a database it did not start. Executors may now only use databases they start themselves.

## 2026-11-23: curated graph facts and the Kourier address fix

An operator can now load a hand-written catalogue (services, teams, owners, escalation contacts) into a collection's graph as a named fact set: `hack/kb-graph-load.sh`. The same three graph tools return these facts, marked as curated, next to extracted ones. No model is involved. Re-ingesting or deleting documents never removes curated facts.

Proven live: the sample catalogue was loaded (19 entities, 12 relations) and the agent answered "which service calls Quill, which team owns it, who is the escalation manager" from two extracted facts and one curated fact. It named the fact set as the source of the curated fact and said it could not confirm it in the documents.

Agent Kourier's network policy now allows the node subnet for the API server port on kind, so a Docker restart that moves the node address no longer breaks it.

## 2026-11-23: metrics from kb and notify, and a dashboard without a new pod

Round 1 of observability gave cost per agent, one trace per turn and the tool audit, but our own two services emitted nothing and there was nothing to look at. Round 2 adds Prometheus metrics to the knowledge base and notify services and a local dashboard. The demo node is already full, so there is no Grafana and no new pod.

The services serve metrics on their own port, only when observability is on, and only the bundled VictoriaMetrics may reach it. Labels come from closed sets: no text, queries, ids, destination names or addresses. The first design question was destination names for notify. They are operator chosen and can name a person, so the label is the platform kind instead. The library is a small text-exposition package copied into both modules, because neither had a metrics client and a shared module would have complicated the builds. Tests plant canary strings and check that they never appear in the metrics or the logs.

The dashboard is one static page and a script that port-forwards VictoriaMetrics and proxies its read-only query API with python3, so the page never makes a cross-origin request. It has a check mode that runs every query of the page, so it can be pointed at the cluster later.

Built and tested offline only: Go tests, chart render tests, a fake Prometheus API and a jsdom run of the page. It has not run on the cluster. The queries have not met a real VictoriaMetrics, and the label names of the upstream gateway series are taken from round 1 notes.

## 2026-11-23: observability round 2 goes live, and the runtime speed test is repeated

The 2026-11-23 note said the dashboard queries were checked against the live cluster (14 of 14 valid, 12 scrape targets up). Checked on 2026-12-10: no command output, run record, changelog line or feature page backs that figure, and the dashboard feature page and the record say the queries were not run against VictoriaMetrics. So the claim is not counted as proven.

The kagent versus AX speed test was repeated with traces and three kagent variants (as deployed, memory off, lean). AX was installed again for the test and removed afterwards.

What was learned:
- kagent is not slow. A plain question takes 2.5 to 2.9 s, against 3.4 s for the minimal AX loop and 7.6 s for AX with Claude Code. The 12 s of the first test came from an overloaded node.
- Memory recall is cheap. Memory saving costs an extra model call in the first turn.
- Some new conversations wait 5 to 14 s before the agent starts. The cause is not found yet.
- No call reported a prompt cache read.
- Four conversations at once pushed the node load to 89. Both runtimes did badly, kagent worse.
- AX sandboxes cannot authenticate to our tool layer yet: AX refuses to send a token to a plain-HTTP service.
- Decision record: ADR 0005. Recommendation: stay on kagent and tune it, keep AX as an optional second runtime.


## 2026-11-24: tuning kagent after the speed test

The owner decided to stay on kagent 1.0.1, so the three weak points of ADR 0005 were looked at one by one, with traces and the sources of kagent, Substrate and agentgateway.

- Memory saving: it is the model calling a tool, so it always costs a second model call. A prompt that saves only on request was tested: a mentioned fact takes 1 model call instead of 2 (turn 1 runtime median 3.96 s to 2.7 s). The owner kept automatic saving as the default, so this is an option, not the default. An explicit "remember" is recalled in a new conversation of the same user and not for another user.
- Prompt caching: the gateway adds Anthropic cache marks only when asked. `spec.backend.ai.promptCaching` is now in the chart policy and on by default. Cache reads of 6,635 tokens on every new conversation, 8,036 inside one, cost per call down 74%. Model time is unchanged. kagent itself still shows 0 cached tokens.
- Slow start: the 10 s wait is inside the kagent controller, before it sends to the router. Substrate, the restore, DNS and the node load are not the cause. Not solved; there is no setting for it. The demo node was also found in a restart loop (1 s probe timeouts on a full node), which explains part of the earlier concurrency result.
- The assistant key reached its 1,000,000 tokens per hour after about 125 test calls and the next call got a 429.

## 2026-11-24: public repository and documentation site

- The repository is public under Apache-2.0 at `https://github.com/openagentix/openagentix`. This diary is published as a website (the address is the "Docs site" link in the README) by the `docs` workflow on every push that touches `docs/` or `website/`.
- Layout change before publishing: the kagent and Substrate bring-up moved to `components/runtime/`, the benchmark harness to `components/bench/compare/`. Exploratory spike code and the original product brief are not part of the public repository.
- Memory saving stays automatic (owner decision). The save-on-request variant is documented in ADR 0005.
- Not verified: a fresh install from an empty cluster after the layout change. Syntax checks, chart tests (625) and a re-run of the installer on the existing cluster passed.

## 2026-11-24: the A2A gate (governance round 1)

ADR 0006 round 1 is built and run on the kind cluster. A small proxy, `a2a-gate`, now stands in front of the kagent controller's port 8083 when `governance.a2a.enabled` is true. It is off by default and the default and demo renders are byte-identical to before (20 of 20 `cmp` checks).

- What changes: the bridge and every schedule send a projected ServiceAccount token (one ServiceAccount per schedule); each Kourier binding sends its own static key. The gate checks the caller, allows only the agents and user ids in the caller's rule, answers 403 for gRPC and everything that is not A2A, sets `X-User-Id` itself and writes one audit line per request (user id hashed).
- Proven live, with two model calls: no token gives 401; a pod with the bridge's labels cannot reach port 8083 any more; a bridge token that claims `schedule:demo-brief` gets 403; a schedule Job completed through the gate; a signed webhook ended with `outcome=completed` through the gate.
- Kourier 0.6.0 sends the key from `identity.tokenSecretRef` unchanged as a bearer token, so no JWT was needed.
- One bug on the way: the gate pod had no `fsGroup`, so it could not read its mounted key hashes and every Kourier call got 401. Found from the audit reason, fixed, and the gate now warns about a key file it cannot read.
- Kourier re-checks a binding every 5 minutes, so the bindings turned Ready about 5 minutes after the fix.
- Not verified: a real Telegram turn through the gate (no message was sent), kubelet token rotation, streaming through the real controller. The `kagent` namespace can still call 8083 directly.
- The node load went above 20 for a few minutes during the run, from the node's own probes and other work on the host; the gate pod never restarted.

## 2026-11-24: review of the A2A gate, round 1 fixes

A security review of governance round 1 found a critical hole and several smaller ones. All are fixed and were run on the kind cluster.

- Critical: the kagent UI was an open relay around the gate. Nothing selected its pods, its nginx forwards `X-User-Id`, and the controller serves its whole API over gRPC-Web on `/api/`. A pod in `default` got 200 on the memory List call, with the gate on or off. The UI now has a deny-all NetworkPolicy (`networkPolicy.kagentUI.allowFrom` lists exceptions), and port 8083 admits the UI pods instead of the whole `kagent` namespace. Proven: the probe from `default`, `openagentix-gateway` and `kagent` timed out; `kubectl port-forward` to the UI still works under kindnet. The default render changed on purpose.
- The gate got memory and API limits: 16 KiB headers, a read deadline for the start of a body, a cap on requests in flight, a size limit and a payload pre-check before TokenReview, singleflight and a concurrency limit on reviews, and separate caches for good and bad tokens.
- Each caller has a method list (the chart sets what its callers really send; the default is `SendMessage` and `SendStreamingMessage`). A method outside the list, or a body whose method cannot be determined, gets 403 with `reason: method`.
- The claimed user id is audited only after authentication. The audit `context_id` was empty only because every live request was a first message: a follow-up showed its id.
- A wrong claim in the docs was corrected: a ServiceAccount per schedule does not stop someone who can create pods in the schedules namespace from acting as any schedule.
- One bug on the way: after a read timeout the server waited for the rest of the body, so the 408 never arrived. Fixed with `Connection: close`.
- Two model calls: a schedule turn through the gate and a follow-up in the same conversation. Not verified: a Kourier turn after the change.

## 2026-11-24: tool profiles and per-agent egress (governance round 2)

ADR 0006 round 2 is built and run on the kind cluster. `mcp.profiles` renders one more vMCP per profile with its own tool list, audience and RemoteMCPServer; `agents[].toolProfile` puts an agent on it; `agents[].egress.allow` renders an `EgressPolicy` for the agent. All three are off by default, and 28 renders (default, each demo file, all together, gate on and more) stayed byte-identical to before.

- Open points answered by evidence: tool filters do apply to `MCPServerEntry` backends; a hidden tool is not found directly and is not even bound in code mode; the sandbox of a profile agent gets 403 (or no DNS) for the shared vMCP, the `fetch` proxy and the kb; one extra vMCP pod costs about 30 MB and a few millicores idle (100m CPU and 128 MiB of requests).
- A correction to the earlier reading of the egress proxy: it does not add a token to a request that has none. It replaces an `Authorization` header that is already there. Without one, a vMCP answers 401 anonymous.
- One bug on the way: the first profile install reported `Degraded`. Every vMCP of a group connects to every backend, and the notify policy admitted only the shared vMCP. The kb and notify policies now admit every profile vMCP.
- Proven live with two model calls (a profile agent answered with an allowed tool through the gate; `assistant` still completed on the shared vMCP). The refusals ran through the real sandbox with a stub model and no paid call.
- Not verified: more than one profile on the node, a fresh install from an empty cluster, Cedar `toolAccess` together with profiles.

## 2026-11-24: memory governance (governance round 3)

ADR 0006 round 3 is built and run on the kind cluster: expiry for kagent's memories, `/memories` and `/forget` in the Telegram bridge, and an opt-in scan for secrets. All three are off by default, and 26 renders (default, each demo file, all together, gate on and more) stayed byte-identical to before.

- The problem: kagent 1.0.1 has a function that deletes expired memories and nothing calls it, so `ttlDays` did nothing. Its search and list do not look at `expires_at` either. And only an operator with `psql` could see or delete what is stored about a user.
- Expiry: a nightly CronJob runs kagent's own two prune statements with the controller's own read/write login, by reference. The log has counts only. The SQL was proven against a throw-away PostgreSQL that the test starts itself (29 assertions), including that search returns expired rows before the job and not after.
- Forget and list: the gate now lets a caller with `memory: true` call `MemoryService` `List` and `Delete` over gRPC-Web. The user id is the `X-User-Id` header, which the gate sets from the caller's rule, not the message; the gate also parses the one frame and refuses anything but one allowed agent name.
- Proven live with one model turn: the job completed and the existing nine rows were untouched; own-id calls worked, other ids, other agents, extra message fields, other RPCs and a caller without the flag were refused; a memory saved by the agent was listed and deleted through the gate.
- One bug on the way, found by the SQL test: kagent's database logins are `NOINHERIT`, so the job must assume the read/write role first, as kagent does.
- Not verified: a real Telegram `/memories` or `/forget`, an expired row deleted on the cluster, a cron-fired run. The kagent controller restarted once during the canary (it restarts about every 15 minutes on this node); the cause was not found.

## 2026-11-25: fresh install from an empty cluster, release 0.2.0

The kind cluster was deleted and built again with one `./install.sh` run and all eight demo values files (channels, schedules, notify, observability, knowledge graph, A2A gate, tool profiles, memory governance). This was the first install from nothing since the bring-up scripts moved to `components/runtime/` and since the governance rounds.

- The run ended with exit code 0 after 22 min 46 s. The longest steps were Substrate (about 7.5 min, image pulls) and kagent (about 4 min).
- 45 pods Running, agents `assistant` and `profile-demo` Ready, both Kourier bindings Ready, the gate and the profile vMCP `tools-lookup` up. No error or warning in the installer log.
- A locally signed demo webhook got 200 and the turn ended `completed` in 15 s through the A2A gate (audit line: caller `kourier-demo-assistant`, `SendStreamingMessage`, status 200, user id hashed). A wrong signature got 401.
- The memory expiry job, started by hand from the CronJob, completed and logged counts only (0 rows on the new cluster).
- Not verified in this run: a Telegram turn, a schedule run, the knowledge graph canary, and tool-profile refusals (all proven on the previous cluster).

Release `v0.2.0` was tagged after this run. The changelog has one section for it, with upgrade notes for the changed defaults.

## 2026-11-25: control plane, agent builder and console

ADR 0007 slice 1 (control plane) and slice 3 (console) are built and run on the single-node kind cluster. Both are off by default (`controlPlane.enabled`, `console.enabled`), and the default chart render did not change. The platform contract for products built on top (ADR 0012) is part of it. Pages: [Control plane](./features/control-plane.md) and [Console](./features/console.md).

- Control plane: a resource kind `AgentDefinition` and a controller. A definition became a Ready agent in 13 to 31 s. The agent answered a question with a tool from its tool profile in 9.4 s, and the model gateway recorded the call under the agent's own gateway user (`kagent.researcher`). A definition with a tool outside its profile and an in-cluster egress host was refused with two violation sentences, and nothing was created.
- Lifecycle: the key registration survived a second installer run. Deleting a definition removed every object and the key entry. Suspend set `Ready=False` with reason `Suspended`, removed the runtime agent and the key entry, and resume restored the same key and `Ready` in about 12 s.
- Guard: an admission guard of 8 ValidatingAdmissionPolicies allows only the fields the controller writes. Impersonating the controller, deleting a foreign Secret, deleting a chart agent, creating a stray Secret and writing an egress policy that injects a Secret were all denied. The controller cannot read Secrets.
- Console: deployed by the installer. Without a token the API answered 401. With the token it listed the two chart agents and the built one. An agent created through the console API became Ready in 25 s, and delete through the API removed it. The console's ServiceAccount cannot read Secrets and cannot write kagent resources, and its log has no "forbidden".
- Two independent reviews. First: no critical, 7 important, 12 minor. Second, after the console: 1 critical, 6 important, 17 minor. All were fixed test-first. The critical one: the guard checked egress hosts but not a field that injects a Secret into outbound requests. The guard was rewritten as an allowlist. CI now runs it with the Kubernetes admission code (406 cases) and against a real API server (71 checks).
- One bug found only by a live upgrade: the API server refuses a CRD schema that describes `metadata`. It was fixed, and an API-server test covers it.
- One mistake during testing, not a product defect: an installer run with `SKIP_SKILL=1` deployed a placeholder skill digest, and the chart agent `assistant` stopped being Ready until the installer ran again without it. Issue 9 tracks failing early.
- Decisions recorded: ADR 0007 to 0013. ADR 0013 sets one focus (governed agent runs for platform teams), moves bring your own A2A agent to release 0.3, adopts identity in 0.4 and lists the postponed work.
- Project process: governance and community files, DCO sign-off, CI on every push, 68 GitHub issues with milestones 0.3 to 0.6 and a Backlog, issue templates, a decision process, Discussions and private vulnerability reporting.
- Not verified: the browser UI against the real cluster (it was driven only through the API in this run, and in demo mode with an in-memory backend), enforcement of the quota at its limit, the Playground (it does not exist yet), and bring your own agent (planned, not built). The end-to-end install in CI does not work yet.

## 2026-11-25: quick start in CI, and how the project presents itself

The quick start (ADR 0014, commit `b84cc09`) installs a governed agent with one command and no key: `PROFILE=quickstart ./install.sh`. The keyless end-to-end job in CI now runs it on a GitHub-hosted runner from nothing cached and passes the smoke test (`hack/ci/smoke.sh`): install in 366 to 394 s, node memory about 2.4 GiB. Page: [Quick start](./features/quick-start.md). This replaces the last line of the entry above: the end-to-end install in CI works for the quick start profile.

- The README and the landing page now start with one definition, five points in the reader's terms, a diagram of the request path, the quick start commands and the status. The detailed reference moved below that, unchanged in content.
- New pages under "Start here": [Why OpenAgentix](./guide/why.md), [Concepts](./guide/concepts.md), [Use cases](./guide/use-cases.md) and the [FAQ](./guide/faq.md).

## 2026-11-26: the quick start on GKE, once

The quick start ran on a managed cloud for the first time: one GKE Standard cluster (1.37.2-gke.1606000, one Spot `c3-standard-4`, Dataplane V2) in a new project, with `CLUSTER_TYPE=remote` and the stub model. The four images were built in Cloud Build and given in a values file, because the installer cannot push to a registry yet (issue #162). The preflight stopped on a missing default StorageClass, which was marked by hand. Install 625 s; smoke test 13 passed; NetworkPolicy ingress and egress enforced; demo passed. The model gateway Service got a public IP, the known gap (issue #165). The project was deleted after about 21 minutes. Page: [Install on GKE](./guide/install-gke.md). Scripts that repeat it: `hack/gke/` (tested offline only).

## 2026-11-26: install, CI and release work around the GKE run

The same day as the GKE run, the installer and CI got most of what a second cluster type needs. `CLUSTER_TYPE=remote` with a preflight, images built and pushed by digest (ADR 0022), the model gateway Service as `ClusterIP` by default (ADR 0023), and the docs site built on every pull request that touches docs (a broken link now fails the pull request). Release signing, SBOM and provenance were built (unproven until a real tag runs). CI got a green-streak script, a nightly flake sweep (`-race -count=20` per module), the real result of the k3s job, an upgrade test from v0.2.0 (issue #205) and an install, uninstall and reinstall test (issue #206). Bring your own agent got tools through a workload tool server (ADR 0019), and the console got the container agent form and read-only Schedules and Access pages.

Two flaky Go tests (control plane, knowledge base) were fixed.

## 2026-11-27: evaluation harness, sample use cases and diagnostic tools

- Availability defaults (ADR 0024): a PodDisruptionBudget for every Deployment and StatefulSet, on by default. A drain of one of two kind workers finished in CI with the budgets in place. A second replica, a one-node drain and a node failure are not proven.
- Two replicas of the A2A gate and the console by default (issue #199, ADR 0024): soft spread, rolling update, a preStop sleep, and a shared key so the Playground user id is the same on both console replicas. Rendered and unit tested; the rolling-restart check ran in CI on 2026-12-09 (job `rolling`): no new request failed under light load. A request still running when its pod stops was not tested.
- `tools/oa-eval` (evaluation and replay of a set of cases through the A2A gate) and stub model scenario files (a scripted multi-step run). A scripted run is not the behaviour of a model, and the docs say so wherever it appears.
- Sample use cases: `examples/use-cases/records`, a small system of record with a bank domain and then an equipment domain, and the bank dispute agent in offline mode.
- ADR 0025: read-only cluster tools for diagnostic agents. `services/diagnostics` (`cluster-read`) and then its chart block. The live run on kind found that the server never became Ready because its rights check refused a default read of `clustertrustbundles`; the check was fixed the same day.
- ADR 0026: chart contracts for wiring a use case. Stub model scenarios through the chart, and `hack/compose-values.sh`, which merges values files by entry name and reports what it did.
- Recovery after a node restart (issue #203): a nightly workflow measures the time until every pod is Ready. It found that kagent 1.0.1 exits when the Substrate API does not answer within 10 s; the installer now adds an init container that waits for it.
- Hardening: database passwords out of process arguments, link previews off in the Telegram bridge.

## 2026-11-28: events, budgets, approval, isolation, tool server accounts

- `mcp.endpoints` (ADR 0026, slice 2): an MCP service that already runs joins a tool profile in a tool group of its own with a header credential from a Secret. Profile tool servers now allow only tool calls and listing.
- The three use cases ran live on kind in CI with the stub model: the bank dispute agent, the equipment service agent and the pod root-cause agent. The first runs on a real model (`claude-haiku`, by hand) found defects that were fixed (a write that replaced a pending approval request, one coolant rise rule that three documents stated differently). Pass rates with tokens per run were measured with `hack/use-case-eval.sh`: small samples, three runs per case.
- Installer safety: `install.sh` stops when the release holds values this run would drop (`ALLOW_VALUE_REMOVAL=1` goes on), and `CHECK_NETPOL=1` probes whether the network plugin enforces NetworkPolicy.
- Four decisions: ADR 0027 (event triggers through the A2A gate; Amendments 1 and 2 after the build review and a found repeat of a message id), ADR 0028 (approval stays in the system of record; the platform gives a result convention `v1alpha1` and rules, not a hold on tool calls), ADR 0029 (budget classes) and ADR 0030 (knowledge base isolation per tool group and a graph schema per collection).
- Built from them: event callers on the gate and event senders in the equipment and bank use cases; budget classes in the gateway policy, in the control plane and in the use cases; knowledge base isolation (`knowledge.access`) and graph schemas (`knowledge.kb.graph.schemas`), each proven on one kind cluster in CI with the stub model.
- ADR 0031 and `mcp.virtual.ownServiceAccounts`: tool servers under accounts with no right on Secrets, proven on one kind cluster in CI. A live script sweep: every live script now refuses a kube context that is not a named throwaway cluster.
- Fixes found by live runs: the Substrate API server restarted a second time after a node restart (it now waits for its PostgreSQL); the knowledge base and notify network policies now admit the workload tool servers; the event sender repeated a run that finished fast, and a record id that came back reused an old message id (the id now carries a store epoch).
- By hand, on a full demo cluster with the three use cases: the seven ConfigMaps that the tool operator had created in the tools namespace held none of the three header credential values and no line that looked like a credential. One cluster, one point in time (see [what works](./what-works.md)).

## 2026-11-29: the next step for tool server Secrets, decided and not built

ADR 0031 Amendment 1 (the proxies of `mcp.servers[]` in a namespace of their own) was accepted after a spike on a throwaway cluster. It is now **built** (chart value `mcp.serversNamespace`, off by default) and ran live in CI on k3s and kind (see [what works](./what-works.md)); until it is turned on, those proxies stay in `mcp.namespace`. The documentation sweep of this day (issue #212) added guides for event callers, budget classes, knowledge isolation and graph schemas, tool server accounts, `mcp.endpoints`, the diagnostics tools and the installer guards, and removed duplicate rows from [what works](./what-works.md).

## 2026-12-09: the first real release tags

The tag `v0.3.0-rc.1` (2026-12-08) built, pushed and signed its images and chart (linux/amd64 only) and then failed at the last step: the release body was too long (fixed in #311). It has no release page. The tag `v0.3.0-rc.2` replaced it and went through the release workflow green ([run 48271563595](https://github.com/openagentix/openagentix/actions/runs/48271563595)): images for linux/amd64 and linux/arm64, the OCI chart, signatures, SBOMs, provenance, the `hack/verify-release.sh` gate and a pre-release with 23 files. The ghcr.io packages are public. The quick start then installed from those images with no build, on a linux/amd64 runner ([run 48275751603](https://github.com/openagentix/openagentix/actions/runs/48275751603)) and on a linux/arm64 runner ([run 48276845527](https://github.com/openagentix/openagentix/actions/runs/48276845527)): smoke test 27 passed, 0 failed, on kind with the stub model. Limits are in [what works](./what-works.md): the full demo from release images, a check of the signatures outside the workflow, and Apple silicon are not proven, and there is no final 0.3.0 yet.

## 2026-12-09: live steps of a turn, and the real model measured again

The Playground got a live list of the steps of a turn (ADR 0007 Amendment 3, #329, #330, #339, #340, #341). It was built to hold with many replicas: no state between console replicas, caps per replica, a heartbeat, and a turn sent again only when it is certain that it did not run. The first memory estimate (under 2 MiB a stream) was too low and was replaced by a measured figure (about 3 MiB). Live on kind with two console and two gate replicas and a real model, through a port-forward (#343). The software organisation use case passed 24 of 24 case runs on a real model and the bank use case 16 of 18; the two failed runs were one case, and the answer text was not kept, so the cause is not known (#342). Stories: [Live progress of an agent turn](/blog/live-progress-of-an-agent-turn) and [Measuring agents on a real model](/blog/measuring-agents-on-a-real-model).

## 2026-12-10: proof, decisions and a red job explained

- A claims check: every public page was read against [what works](./what-works.md) (#351). Pages were fixed, some claims were softened, and the numbers with no record were left marked or removed in a follow-up (#359). The bank README test that then failed `main` counted open boxes instead of testing the rule, and was fixed (#362). Story: [A check that every public claim has a record behind it](/blog/a-check-that-every-public-claim-has-a-record).
- The nightly flake sweep, red on 12 nights, was red because two modules were slow, not because tests were flaky (#357). The fixtures and the seeding of the test stores were made cheap. The first sweep that could finish found two real 1-in-20 flakes. Story: [The flake sweep was red for twelve nights](/blog/the-flake-sweep-was-red-for-twelve-nights).
- A CI job `stream` puts ingress-nginx in front of the console and restarts it under open streams (#354). A slow streamed turn was not held back or cut by the ingress. A turn started during the rollout is often cut and must be sent again (issue #336 is open). New chart value `console.ingressNamespaces`.
- Condition `ToolsAvailable` on `AgentDefinition` (ADR 0007 Amendment 4, #350).
- Decisions accepted as designs, none built: ADR 0016 (`AgentAccess`), 0017 (`Schedule`), 0020 (egress proxy for container agents), 0021 (infrastructure tools behind MCP) and ADR 0032 (a coding workspace). Issue #348 recorded that ADR 0032 and ADR 0020 disagree about who adds the model key.
- CI: the keyless e2e install is part of `ci-ok` (#353) and `e2e` also runs on pushes to `main` (#347). The runtime install retries the database steps that follow a Ready report (#352). `docs/security/review-coverage.md` lists each security-relevant path with its last independent review (#349).

## 2026-12-10: AgentAccess is built, and not yet proven

ADR 0016 was accepted the same day and its first build followed (issue #3): the kind `AgentAccess`, the controller that writes the access list, the gate that reads it and the admission guard, all off by default and tested offline. The aim was small and concrete: an agent built in the console builder can be called from the console Playground by creating one resource, with no `helm upgrade`. That needed one narrow exception to the ADR (the console is a chart caller in a chart namespace, so the ADR as written could never have added an agent for it), recorded in the ADR's implementation notes and listed there for the independent review. What is not done: the proof on a cluster (the reload delay is not measured), the migration guide for `governance.a2a.callers[]` and `Schedule`. See [what works](./what-works.md) and the [AgentAccess reference](./reference/agentaccess.md).

## 2026-12-19: AgentAccess meets the conversation binding

The AgentAccess branch was nine days behind `main`, and `main` had changed the rules it builds on: a per-caller in-flight cap, a list of supported method names checked when rules are read, and the gate binding a conversation id to the caller and the user. The first idea was to copy those checks into the access package. That would have left two lists of what a rule may say, one for chart rules and one for grants, and they would drift. Instead the checks of one caller rule became one function (`rules.Caller.Validate`) that the chart parser and the access list both call. A grant now has the same refusals by construction, and tests pin the defaults: no task ids, no memory, no own cap (so the three-quarters default per caller applies), and a caller name made of the identity (`serviceaccount:<namespace>/<name>`) that no chart rule can have, because chart names allow no `:` or `/`. So two identities with grants cannot share a conversation key, and a grant cannot take over the key of a chart caller. The size limit did not move: the entry format gained no field, so 496 pairs still fit. Still not proven on a cluster. See [what works](./what-works.md).

## 2026-12-19: licences, a bridge that logs less, and a smaller design

- `THIRD-PARTY.md` lists the licence of every Go module the repository compiles in (#359). ADR 0018 and 0019 are accepted.
- The Telegram bridge logs no agent text and caps a chat's backlog (#360). `a2a-call` shows a failed task's text only with `PRINT_ANSWER`, and the installer refuses an empty random secret (#361).
- ADR 0032 Amendment 1 (#376): after reading the runtime's own coding harness (kagent v1.0.2 and v1.1.0), it becomes the proposed default engine for a coding workspace, and the two new kinds of the first design are put on hold. Nothing is built, and the spike that confirms or rejects it (#373) has not run. Story: [We planned a workspace engine for coding agents. The runtime already had most of it](/blog/we-planned-a-workspace-engine-the-runtime-had-most-of-it).

## 2026-12-19: a live run on GKE, three nodes, two replicas

- The quick start ran on GKE Standard 1.37.3 with three Spot `c3-standard-4` nodes, Dataplane V2 and NodeLocal DNSCache, with two replicas of the gate and the console and nine images from `main`. Sixteen install tries from a laptop did not finish (issue #388); the installer ran from a small VM in the same cloud project and finished in 318 s.
- The first smoke run passed 24 and failed 3: the chart's egress policies let DNS go only to `kube-dns` pods, and GKE sends lookups through `node-local-dns` (issue #387). With one extra DNS rule per restricted workload, added by hand, smoke passed 32 of 32. The chart is not fixed yet.
- A conversation continued on the other gate replica with the same audit user hash; the console builder API created, updated and deleted an agent (API only, no browser, issue #1); a pod in another namespace got no answer from the runtime controller. The `ToolsAvailable` condition stayed `Unknown` (issue #389).
- A second run, with a real model, tried the AgentAccess branch (PR #363, not merged, before its review fixes) and a spike for a coding agent on the runtime's Claude harness (issue #373, ADR 0032 spike result). The spike needed the gateway to accept `x-api-key`, changed by hand, not in the chart. A file written in turn 1 was still there after a suspend and a 6 minute wait.
- Each thing was measured once. Story: [Three tries to prove it on a real cluster](/blog/three-tries-to-prove-it-on-a-real-cluster). Records: the rows dated 2026-12-19 in [what works](./what-works.md).

## 2026-12-24: ToolsAvailable on a tool profile

- The condition `ToolsAvailable` (#350) was Unknown for every agent on a tool profile on GKE (issue #389). The runtime's object for a profile's virtual tool server was accepted but listed no discovered tools, and an empty list is not written at all, so the adapter correctly refused to guess.
- What was learned: the first source was right to say Unknown. The fix is not to read the empty list differently but to ask the object that knows the profile. ToolHive's `VirtualMCPServer` has a Ready condition and a per-backend status, and our live scripts already read it. The controller now reads it (get only, one Role in the tools namespace) and uses the runtime's report only when this one cannot say. ADR 0007 Amendment 5 states what True means: the server and every backend of the profile are ready. It does not mean that a named tool answered a call.
- Not shown: a lost backend. The False mapping is checked by unit tests with the shapes of the CRD, not by a failure on a cluster.

## 2026-12-24: DNS rules for a node-local cache

- The DNS failure seen on GKE with NodeLocal DNSCache (issue #387) became one chart value, `networkPolicy.dnsExtraCIDRs` (ADR 0006 Amendment 4). Every DNS rule of the chart allows UDP and TCP port 53 to the listed CIDRs and nothing else; a `/0` prefix fails the render.
- What was learned: a rule that names pods by label is a rule about one product, so the value is an address. A test that finds every policy with a DNS rule and demands the extra rule is what keeps the next policy from missing it. The per-agent policy that the controller writes is a second place with a DNS rule, and an admission guard pins its exact shape, so the guard had to learn the same peers.
- The first text assumed the cache is a host-network pod that answers on 169.254.20.10. Google's page says otherwise for Dataplane V2: the pods are not host-network pods there, and 169.254.20.10 is the resolver address only with Cloud DNS. An independent review found it. The text now names both candidate destinations and says how to find the right one. A value that opens port 53 to a range is a path out for every restricted workload, so it is narrow, and the chart and the controller run one shared list of test vectors so that they cannot disagree.
- Not shown: a run on a cluster that enforces egress with the cache on, and which destination works there. The issue stays open. [what works](./what-works.md) says so.

## 2026-12-24: AgentAccess, hardened and run on a cluster

An independent review of the first build and the GKE run of 2026-12-19 led to a set of changes in the same pull request (#363, ADR 0016 Amendment 1). What changed in the code: the gate reads the names and the contents of its list from one version of the mount; chart callers that overlap each other no longer affect which grants are valid; a user id of a grant starts with its own caller; the gate checks the operator's allowed methods itself; a grant is held back when an agent is deleted and created again under the same name; and the installer waits for the quota on `AgentAccess` objects, so the first rule after an install is accepted.

The measured surprise from GKE was that a revoke is not in force at the same moment on two gate replicas. Each replica checked its mounted list every 10 s, but the longer part is the kubelet's own refresh of a mounted ConfigMap, which each node does on its own sync. The gate now checks the version of the mount every 2 s and reads it only when it changed, and the delay that is left is named (the kubelet's `syncFrequency`, 1 minute by default) with a stated bound of 120 s on default settings. The ADR had promised "the kubelet refresh plus up to 10 s" and called the refresh unverified; the amendment states the real bound instead of weakening the text, and issue #398 asks for a faster path.

A CI job (`agent_access` input of the e2e workflow, `hack/ci/agent-access-live.sh`) now installs the quick start with the stub model and two gate replicas, and asks each gate pod itself. One run (51611961391, one kind node) passed 14 checks: the first rule after the install was accepted, the first 200 came after 14 s, and after the delete the pods refused after 51 s and 59 s. Each number is one measurement; see the row in [what works](./what-works.md).

A second independent review of the same pull request led to three more changes (ADR 0016 Amendment 1, points 5 and 8). The controller no longer stops before it writes the list when it cannot read the agents: it writes every removal, adds nothing it cannot confirm, and says `Synced=False` on the rules. It now watches the agents that rules name, so a deleted or new agent starts a pass in about a second, where before it waited for the 5-minute resync; the pages that still said a grant follows the name were corrected, and the time window (the pass plus the gate's 120 s load bound) is written down. The admission guard now checks the console grant's user id against the console's own rule, with three new refused cases in the executed guard test (54 cases). The live job ran again on that head (run 51625202802, 14 checks passed): first 200 after 37 s, first 403 after 78 s and 85 s, inside the 120 s bound and slower than the first run's numbers. Tests: `TestFailedAgentListStillAppliesRemovals`, `TestADeletedAgentLeavesTheListAtOnce`, `TestAnAgentThatARuleNamesTriggersAPassWhenItIsDeletedOrCreated`.

## 2026-12-24: the installer checks before it changes anything

- Three findings from the GKE run on a slow link (issue #388) became early checks in `install.sh`: Helm 4 is refused at once, an interrupted Helm step is found and cleared in the one safe case, and `docker` is asked for only when an image is built. The budget call of `hack/gke/up.sh` is retried with a bounded backoff. ADR 0022 Amendment 1 has the rules.
- What was learned: the dangerous part of a repair is the guess. The installer rolls back only a release that has a deployed revision and a pending step old enough to be dead, and it deletes only when the operator says so, one release. A younger pending step may be a live run in another terminal, so it stops and prints the command. The checks are one `helm list`, so they cost the same on a cluster with thousands of releases.
- Not shown: a real interrupted step and a real rollback. The tests use a fake `helm`.

## 2026-12-24: the runtime moves to kagent 1.1.1 on Agent Substrate 1.1.0

- A study of 2026-12-24 (kagent 1.0.1 to 1.1.1, 197 upstream commits) found no break in the API objects we write. The risks were in install and upgrade: the Substrate chart moves to 1.1.0, the router and egress gateway run a pre-release agentgateway build, the sandbox configuration goes from v7 to v9, and the controller opens a TLS port 8444 with a pod certificate.
- The two products are pinned apart now (`components/runtime/versions.sh`): kagent 1.1.1 is built against Substrate 1.1.0, and there is no Substrate 1.1.1. The agent runtime image is `golang-adk@sha256:6dbe1c41...` (it was `d3b1151d...`) in the chart, three manifests and the test fixtures.
- Port 8444: read in the Substrate source, the ServiceDNS signer issues a certificate for any pod that a Service in its namespace selects, whatever the key type. `kagent-controller` is selected by its own Service, so the certificate is issued. When it is not, the pod waits in ContainerCreating; `kagent-helm.sh` now prints the certificate requests then.
- `install.sh` now runs `components/runtime/upgrade.sh` on an existing install (issue #245): releases in order, and a release is applied again when its post-renderer init container is missing. The scope of the move was fresh installs; old data is not claimed to move.
- The network policy of the runtime controller now denies by default. It used to admit named sources on the A2A port and every pod on all other ports, on the premise that the controller serves one port. kagent 1.1 adds a TLS port (8444). The open rule is gone: only the A2A port is open, each time from a named source (ADR 0006, Amendment 5). A live check on k3s (`hack/ci/controller-netpol-live.sh`) asks from another namespace and from a named source.
- Moving an existing runtime in place is opt-in now: `install.sh` stops with a message unless `RUNTIME_UPGRADE=1` is set. The CA pools are created with the curve that Substrate 1.1.0 uses (P-384).
- Proof in CI on this branch: see the rows dated 2026-12-24 in [what works](./what-works.md).
- 2026-12-25: hardening: the runtime's controller now requires an identity token (ADR 0006 Amendment 6, issue #10). What we learned while building it: the mode that names a user from a token reads the token's claims and checks no signature, so a signing key would have bought nothing, and the controller never reads Secrets anyway. Who may name a user is decided by where a pod may connect, so the network policy and the egress rules carry that weight. The controller's own `kagent-api` tool server could no longer discover its tools (it has no token to give itself), so the chart's post-renderer turns discovery off for that one object. Agent egress rules now refuse the runtime's own names and ports. Not done: the per-agent shell switch does not exist in kagent 1.1.1 (only a global one), and skills run through the shell.
## 2026-12-24: model gateway to agentgateway v1.8.1

- The pin moved from v1.7.0 to v1.8.1 (#65), the newest stable release. Before the move we read the notes of v1.8.0 and v1.8.1 and compared the v1.7.0 and v1.8.1 CRD charts field by field: nothing we render was removed, and only `required` lists were loosened.
- Two things changed on our side. The upstream chart no longer has the switch `agentgatewayModels.enabled`, so the values file does not set it. The CRD chart keeps its files under `files/crds/` instead of `templates/`, so the API server test looks in both places.
- The notes name three behaviour changes: Bedrock native endpoints, the default user identity (the JWT email comes first), and `passthrough` on a model. We use none of them: our access log and metrics name the caller with the explicit expression `apiKey.user_id`, we set no `passthrough`, and we have no Bedrock model.
- What CI showed is in the row "Model gateway on agentgateway v1.8.1" in [what works](./what-works.md).

## 2026-12-25: a gate test that failed about once in 32 runs

- `TestAccessGrantedCallerGetsTheConversationBinding` (A2A gate, AgentAccess) failed now and then with a 200 where it wanted 403 `context`. The cause was in the test. The runtime id was random, and the gate's shape check refuses a foreign conversation id only 31 times in 32, as ADR 0006 Amendment 3 says: the other ids reach the runtime and get "not found". 4000 tries in one run sent 121 such ids to the runtime (3.0 percent, 1 in 32 is 3.1), and none of them was the owner's id.
- The test now picks the runtime id for each case: one where the gate refuses the foreign id and one where the runtime does. Both cases check that the owner's conversation gets no turn from the other identity. 500 runs with `-race` passed. A change that gives two identities one key fails both cases.
- What was learned: a test that asserts a check that holds "31 times in 32" fails about 3 percent of the time. Pin the input when a property is probabilistic.

## 2026-12-27: an audit test that assumed the lines come in send order

- `TestEventAuditLine` (A2A gate) failed in the nightly sweep, 1 run in 20. It sent four requests one after the other and read the audit lines as 0 to 3. The gate writes the line when the handler returns, which can be after the client has its answer. So the line of request 1 can land after the line of request 2. Under load the test failed about 5 times in 3000 runs, with the shape line in first place.
- The gate is right: it does not promise an order across requests. The test now finds each line by its caller and status.
- What was learned: waiting for the right number of audit lines is not enough. Do not index them by send order either.

## 2026-12-27: a log test that searched for "777" in digits that change every run

- `TestNumberOfChatsWithAWorkerIsCappedWithAllowAll` (Telegram bridge) failed in the nightly sweep, 1 run in 20. It checks that no chat id (the test ids start with 777) is in the log, by searching the whole line for "777". The line also holds the time with microseconds and the 8 character chat hash. Either can contain "777" by chance. Under load it failed 16 times in 3000 runs.
- The bridge is right: the log holds only the hash. The test now reads the line as JSON, checks there is no `chat_id` key, checks the hash has the form of a hash, and searches the other fields.
- What was learned: a "must not contain" check on a short digit string needs to skip the fields that are random by design.

## 2026-12-27: the trace content check now reads the whole stored trace

- The first proof of "no message text in stored traces" looked at span attribute keys on kagent 1.0.x. `hack/ci/trace-content-live.sh` now sends a turn with a marker in the question and one in the scripted answer, reads every trace of the window from the bundled Jaeger in two forms, and searches the raw text. With content capture off it found nothing (kagent 1.1.1, run 52152144386). With capture on it found the marker in `gen_ai.input.messages`.
- What was learned: a "not found" proves little unless the same search finds the text when it is there, so the script tries its search on a made-up document first and the second phase turns capture on. Its failures print the place (span, kind of field, key) and never the text, because the log of a public run must not hold content.

## 2026-12-27: what a survey of governed registries taught

- Before writing ADR 0033 (proposed), we read how managed platforms and open projects keep a catalog of approved tools: AWS Agent Registry in AgentCore, Azure Foundry's toolbox and private tool catalog, Google Agent Registry, Databricks, the official MCP Registry, the ToolHive registry server, agentregistry, Docker's MCP catalogs and GitHub's MCP policy. The sources are in the record.
- What they share: a thin layer of metadata (a pointer, a tool list, a state), private to the organisation, with an approval step and deprecation; visibility that depends on who asks; a gateway that enforces it at run time; credentials held centrally. Organisations use such a registry first to allow-list, then to reuse.
- What surprised us: knowledge sources mostly get no catalog treatment, and in two open projects the approval and access control are the part that is not open, or the project does not state its maturity. The official MCP Registry holds public entries only and tells organisations to run their own.
- What we took from it: the platform already has the parts most of them build (a resource API with RBAC, namespaces, an admission guard executed in tests, a gateway per tool profile). So the record proposes resources in the control plane as the one source of truth, with an open registry API only as a reader or exporter later. Nothing is built.
- The first draft made a second person the only way to approve. The maintainer changed that the same day: a one-person install would never get past its first tool. Approval is now a mode per namespace (`self` by default, `two-person`, or `policy` with automatic checks where an unknown result fails), and the record states that an agent is never stuck waiting for one: it keeps what it resolved, a missing approval is a named status reason, and only retire stops a tool. The first slice moved to release 0.4.
- An independent design review before acceptance changed the design in two places worth remembering. A retirement must name the version, not the content hash, and a version string must never come back; otherwise a retired tool could return under a version that is removed and added again. And a list of versions inside one object grows past what etcd stores in one value once its limits multiply, so each version is now its own object, kept unchanged by a schema rule.
- The review also shrank the first slice to what can be proven in 0.4: remote tool servers and profiles, the modes `self` and `two-person`, the deny list and retire. The third mode and sharing across namespaces moved to 0.5. The record was accepted with nothing built.

## 2026-12-27: the first browser run of the builder on a cluster found a "Failed" that was not a failure

- The live check `hack/ci/console-builder-live.sh` drives Chromium against the real console on the CI cluster (issue #1). Run 52152374101 passed six of seven stages. After Resume the badge said "Failed" for 10 minutes while the agent was Ready at the right generation.
- Two causes. The controller cuts the key on purpose while a resume waits (`KeyReady=False`, reason `KeySuspended`, with `Ready=False`, reason `ResumeDelayed`), and the console mapped any `KeyReady=False` to Failed. And the page polls only while a status is pending, so it stopped on that wrong word.
- The console now reads `KeySuspended` as not a failure, so the state is Pending with the reason and the page keeps polling. A unit test came first. Run 52154741290 passed all seven stages.
- What was learned: the API-only run on GKE could not see this. A real browser against a real controller shows what a person sees, including a state word that is wrong for a short time.

## 2026-12-28: the trace content check failed once in the positive control, and it now waits for a complete trace

- Run 52155824611, attempt 1: the `on` phase found the trace of its turn but not the marker, and the same commit passed on attempt 2. At the end of that install the agent showed `READY False`, and the install had taken 35 s (a green run took 56 s).
- What was checked: in 10 later runs the agent was `READY False` at the end of the install in 5 of them and the first turn still carried the text. In 20 turns with a log of the waits, the model call span was in the trace from the first reading, and the trace grew from 14 to 32 spans in the first seven seconds and was complete after 11 to 13 s. So neither cause (the setting not yet in effect, or the model call span not yet in the store) was seen again, and the one failure is not explained.
- What changed: both phases wait until the trace holds the model call span and the agent span and its span count has not changed over two polls, and say what they wait for. An `off` phase that finds no marker is only asserted on such a trace. The `on` phase waits for the agent to be Ready and then sends probe turns until one shows capture in effect, so a turn sent before the setting applies is not counted against the search.
- What was learned: an absence check needs proof that the thing that could hold the text was in what was searched; and a positive control must wait for the setting it tests. It is not known if a restart of the runtime can leave capture off for a while after the install ends; the probe turns now show it in the log if it happens (a line `probe N: capture not in effect yet`).

## 2026-12-28: the registry spike showed that a gateway needs its own network policy

- Issue #431 asked whether the controller can render a team's tool gateway next to the chart's gateways (ADR 0033, slice 1). The opt-in CI script `hack/ci/registry-spike-live.sh` made the objects for one remote server as a stand-in account with the planned rights. Run 52161735687 passed 76 checks. The chart's gateways stayed as they were, and one delete retired all eleven objects.
- The first run, 52160171466, failed three checks. The gateway could not fetch the signing keys of the API server, because they are served to signed-in callers only and this operator version asks without a token. The chart already has a setting for it (`anonymousKeys`). A spike on a cluster with only the quick start had not turned it on.
- What the spike changed in the design (ADR 0033 Amendment 1): the controller needs create and delete on network policies, because the tools namespace denies ingress by default and a new gateway has no policy. The guard cannot check that a credential Secret's name is the hash of its origin, since CEL has no `sha256`; only its shape. Agent-side tool names carry the entry's hash.
- The offline test of the script was written after the script, not before. It could not have found either of these live faults.


## 2026-12-28: the registry kinds and their guard, tested without a cluster

- Issue #432 added the five registry kinds, their guard and their Roles (ADR 0033, slice 1). The controller does not act on them yet.
- A CRD rule that the API server refuses is found only on a real API server, and this work had no cluster. The guard test module now loads the API server's own CRD code (`k8s.io/apiextensions-apiserver`). It runs the static validation of each CRD, which compiles the CEL rules and checks their cost, and it validates objects with the schema, the list-map keys, the pruning and the rules, a transition rule (`self == oldSelf`) included. It showed the real size of the largest objects: the guard costs at most 5,000 units for a profile or a server version at the size limits, far under the budget.
- The guard cannot see the author of another object. The modes `self` and `two-person` are therefore the controller's check and not the guard's. The guard checks what one object says about itself: the user in `publishedBy` and `approver.user`, the append-only rules, the allowlists of keys, and the delete rule.
- The delete rule uses the namespace object (`namespaceObject.metadata.deletionTimestamp`), not the name of the namespace controller's identity, so it holds whatever identity a cluster gives that controller. A test case for it needed the test engine to pass a namespace object, which it did not do before.
- `make test-apiserver` runs the cases that need a real API server (the CRDs install, a version cannot change, a bad name, a delete, a namespace delete, both profile fields). The author did not run it: the brief banned a local cluster, so CI runs it first.

## 2026-12-28: two guard cases failed because only one of two policies was waited for

- Issue #194. In the `apiserver` job, "the controller may create the NetworkPolicy with the third egress rule" and "egress to the profile's server for Substrate agents is refused" failed now and then and passed on a rerun. Seen in runs 52172106762, 147778375504's run, 147769578389's run, 147672861848's run and a December 1 run (job logs 142902648371), in about 6 of 28 failed pull request runs.
- In every failed log the answer was the text of the old policy ("admits only the A2A gate ... DNS and the model gateway") and the step before had taken 0.08 s. In a green log that step took 1.3 s. The test waited for the Deployment guard to admit a Deployment, then asserted on the NetworkPolicy guard, which is a second policy that the API server reloads on its own.
- What changed: the test also waits (at most 60 s, and prints how long it waited) until the NetworkPolicy guard admits the third egress rule, before the two cases run.
- What was learned: when a test updates several admission policies, wait for each one by the object it guards. One policy being live says nothing about the next.

## 2026-12-28: hardening of the registry kinds after review

- An independent review of the registry kinds (pull request #439) led to a short list of changes, all inside the design. An approval is now append-only by a rule of its schema too, so the rule holds when the registry switch is turned off and the guard is gone. A reference to a registry tool profile is refused on every runtime, not only the built-in one. Version strings that start with `chart-` belong to the platform. A secret shape in an approval's reason is refused. `generateName` is allowed on approvals only.
- The cost test now builds each object at the schema maxima and asserts at most 5,000 units. Measured: server version 4,000, profile version 1,000, approval 3,000. The secret-shape rule first cost 20,000 units for the longest reason. A cheap literal check before each pattern brought it to 3,000, and 15,000 when every literal is present.
- What was learned: a test that replaces a rule by `true` and stays green shows a rule with no test. Two cases for the labels and annotations of a status write closed such a gap. The decisions are in ADR 0033, Amendment 2.

## 2026-12-28: the controller's own status write came back as a change

- Issue #433 part 2a made the controller write the status of the registry objects (ADR 0033, Amendment 4). The first version of the test that counts evaluations showed each profile and each server item evaluated twice after one change.
- Cause: the controller wrote a status, and the watch delivered the event of that very write before the write call returned. The controller had not yet noted what it wrote, so it took its own status for an edit by somebody else and evaluated the item again. At the ADR's targets that would double the work of every change.
- What changed: the controller notes the status it is about to write before it sends the write, and forgets it when the write fails. A test now checks that the status is on record when the patch reaches the API server (the API server is held to answer late, so the event comes first) and that the item is evaluated once. A first version of that test passed even with the fix removed, because the queue ignores a key that is already being evaluated; the check of the record at the moment of the patch is what turns red.
- What was learned: if a controller reads its own writes from a watch, it must know what it wrote before it writes. A test that asserts the set of evaluated items, and not only the final status, finds this.
- Also found while designing: the date of a mode entry compares the creation time of each object, so it needs no timer when the date passes. A first design had one.

## 2026-12-28: hardening of the registry status controller after review

- An independent review of pull request #447 led to changes inside the design. A status the API server would refuse is never built: the list of approvals is cut to the 64 of the schema (a stop first), and a refused status is replaced by the smallest valid one and is not sent again. A list that fails marks its namespace not in sync and nothing is evaluated from it. The deny list takes only http and https origins, the modes take no empty value, and each served namespace gets a quota. The decisions are in ADR 0033 Amendment 4.
- The test fake API server checked no schema, so the controller could build a status the real server would refuse and no test could see it. The fake now reads the status limits of the CRD files and answers 422 for what it checks (type, enum, pattern, maxLength, maxItems, required, unknown fields, date-time, int32, the key rule of a list map); it is still a fake, and the 422 fallback has not run against a real API server. What was learned: a fake that accepts anything hides the one answer that matters most for a controller that writes status.
- A second find came from a new test: a platform namespace with no registry object at all never made the controller Ready, because nothing was queued and the worker was never woken to look at the first pass. A fresh install is that case.
- A test that pins today's behaviour of `gitOpsIdentities` showed that one applier identity on both sides is still `SelfApproval`. The ADR may mean otherwise; the decision is left open and the logic is unchanged.

## 2026-12-28: one GitOps applier on both sides

- The test that pinned `gitOpsIdentities` showed that the opt-in did nothing for the common setup. Argo CD and Flux use one ServiceAccount to publish and to approve, and that was `SelfApproval`, so agents would wait for an approval that could never count. ADR 0033 Amendment 5 follows section 3: one listed `system:` identity on both sides counts, with `approvedVia: GitOps`. A person on both sides, or an unlisted applier, is still refused.

## 2026-12-28: inputs for resolution of a registry profile

- Issue #433 part 2b starts with inputs only: nothing resolves a profile for an agent yet. ADR 0033 Amendment 6 settles seven points before the code: the order of checks, a gone running version, an origin allow-list for remote servers, a mixed profile, three calls on the controller, a read of the Namespace object and the `allowedProfiles` forms.
- A test for the answer about a namespace first showed that the answer depended on whether the item existed: an item that does not exist gave `ReferenceNotFound` before the namespace was looked at. The namespace is now checked first, and a test compares the answer for every combination of item present, absent and not cached.
- Adding the allow-list turned the tests red in many places, because every remote origin the old tests used was now unlisted. That is the right default (an empty list means no remote server counts), and the tests now list the origins they use.
- The deletion of a namespace takes its approvals with it, so a stopped version could look approved again. The controller remembers the versions it saw `Retired` or `Deprecated` in this run and keeps them stopped while the namespace is terminating or its phase cannot be read. A failed read is unknown, never "not terminating".
- The answer about the phase counts by what the controller has seen, not by time. It counts the objects its caches lose in each namespace, and an answer "not terminating" counts only when it was read after the last deletion in that namespace. A namespace whose phase was never read is not evaluated. A namespace known to be terminating serves nothing: its versions are `Draft` with `NamespaceTerminating`, a `Retired` one stays `Retired`, and a running agent there gets a stop.
- Measured in the fake API server with a fake clock that moves past the time an answer is kept: many evaluations and no deletion gave one request for the Namespace object of each served namespace in all. A request log test asserts that nothing lists or watches namespaces.
- What was learned: an answer that a caller reads must not change with something the caller may not see, a memory that can only say no is safe to keep in process, while one that can say yes is not (it must permit no more than the same input without it, which a test compares by what is permitted, not by the names of states), and the validity of an answer that says yes must follow what the reader has seen, not the time.

## 2026-12-29: tool gateways of the registry, and two things the tests showed first

The controller of the registry now renders a tool gateway for each served team profile version (ADR 0033 Amendment 7, issue #433). Two failures of the offline tests taught something. First, a new version was served before its gateway was ready, because the status loop and the gateway loop do not run in a fixed order; the fix is a hold in the status loop itself, with a memory of the last served version, and the test `TestServedMovesOnlyAfterReady` pins it. Second, the fake API server deadlocked a test that read it from inside one of its own callbacks; the test now reads before it writes. Nothing here is proven on a cluster yet: the job `registry-live` runs only in CI.

## 2027-01-01: the tool gateways of the registry, hardened after an independent review

A separate reviewer read the tool gateway controller of ADR 0033 Amendment 7 without our assumptions and ran its own attacks. The first version passed its own tests and the live run, and the review still found six kinds of fault. All are fixed in the same pull request, each with a test that was red first.
- **A name is not an identity.** The gateway name had 8 hex of a hash (32 bits). The reviewer found two version strings that gave two teams one gateway name, and the controller wrote over the first team's gateway while the first team's status still said ready. Now the name has 16 hex of a length-prefixed hash, every object carries the registry namespace, profile and version, and the controller reads the identity of an object before it writes, adopts or deletes it. The guard also refuses an update that changes an identity.
- **Closed at the top is not closed.** The guard listed the keys of `spec` and nothing below it, so `config.audit` could copy request and response data, `outgoingAuth` could name another auth config, and `serviceType` could be `LoadBalancer`. Now every map and every list item is closed, the values that could do harm are pinned, and a test adds an unlisted key at each of 71 maps of a valid gateway, so a level added later cannot be forgotten.
- **Stepping aside by name steps aside too far.** The other guards stepped aside for a resource name in the tools namespace, and that included `serviceaccounts/token` and `virtualmcpservers/status`, which then had no judge. They now step aside only for the exact resource, with the controller's labels.
- **A watch without the selector sees everything.** The list used the label selector and the watch did not, so a chart gateway that appeared after the start was deleted, and an object that only looked like ours was adopted. Both use the selector now, and an object that is not exactly the controller's is ignored.
- **A recorded fingerprint is not a finished gateway.** The render annotation was written with the gateway, before its children, so one failed write left a gateway that was never completed. The seal now comes last, and the children are listed and watched, so a child deleted by hand, or missing after a restart, is written again.
- **A restart forgets what was served.** With no facts in memory, a waiting version was served and the old gateway was removed. The served version is now read from the stored status, and every other version waits for a ready gateway.
- **The guard had never judged the renderer.** The first live run of the hardened change was refused with a bare 422, and the error said only "Invalid". The upstream CRD defaults three fields of the audit block and the API server adds them before admission, which a closed guard refuses. Now the error of a refused request carries the policy's own sentence, the renderer's output is a golden file that the guard test judges, and the guard allows those three values and no other. The next run of the job passed.
- **A second review, a second round.** The re-check found that the step-aside still ignored the API group (a labelled `networkpolicies` of another group was judged by no policy), that a first write was a forced apply over an object the labelled cache could not show, that the status of any gateway could be written by any other gateway account, that the error text copied any words after two markers, that the guard left some values free, and that a stale stored served version brought back the gateway of a retired version. Each is a test that was red first. The step-aside and the guard's rules now come from one list of group and resource pairs; every leaf of the renderer's output is pinned by a generated test or named on a short list; the first write is a create; a gateway account writes its own status only (a new policy); only the chart's own sentences are repeated; the stored served version is a hint.
- **A third round: a first write that only half fails.** The second round made the first write a create, so that a taken name gave a 409 and no write over it. The re-check found that this was not enough: the gateway and the children written before the one that failed stayed, and they referred to the foreign object (a binding to a foreign account, an entry with a foreign auth config). It also found that a field written by a create is never removed by a later apply. The fix changes the design of the first write instead of patching it: every derived name is read from the API server by name before anything is written, a taken name writes nothing for the version, and the objects are made by apply. A write that is refused between the read and the write removes what the pass made, by uid. The same round fixed a regression of the second round (the gateway of the served version was no longer made again when it was deleted by hand while a newer version was not ready), removed a branch that no test could reach, paired the step-aside with the operations of the guard, closed a parent map that the leaves test never removed, and measured the largest object the guard admits (about 456,847 units) instead of the largest the renderer makes (208,935).
What was learned: a test that says "the guard is an allowlist" must walk every level, not the ones its author thought of; a hash that is short enough to write is short enough to search; and the number of a passing live run says nothing about an attack it did not make.

## 2027-01-01: a third live run on GKE

- One run by hand in a new project, about 48 minutes, then the project was deleted. GKE Standard `1.37.3-gke.1094000`, three Spot `c3-standard-4` nodes, Dataplane V2, `main` at `0c9c90db`, stub model only. Issues #183, #184, #387 and #423 were the questions.
- The installer built and pushed its own four images on the first attempt (issue #183, ADR 0022), from a VM in the project, and marked `standard-rwo` itself. 68 pods were Running. The VM needed a docker buildx plugin that Debian 12's `docker.io` package does not ship; the installer needs it, and the recipe did not say so before.
- Surprise: the documented fix for NodeLocal DNSCache did not work (issue #387). With the value `networkPolicy.dnsExtraCIDRs` set to the address a pod really asks, the smoke test still gave 24 passed and 3 failed. Rules for the Service address, for `169.254.20.10` and for the pod range of the cache pods all gave no answer. On Dataplane V2 the cache pods are pods, and an `ipBlock` rule does not match them. Only a rule that names the `kube-system` namespace and the `k8s-app=node-local-dns` pods worked (32 of 32 with one such policy for each restricted workload). The offline tests could not have shown this: kind does not enforce egress and a render test cannot know what the dataplane matches.
- What was learned: a policy for a destination needs the kind of selector the dataplane uses for that destination, and a test that renders the rule is not a test that the rule matches. The guide and the values file had named two candidate addresses, and both were wrong for this cluster. The smoke test also ran 27 checks instead of 32 when the console path failed, and said only `passed=24 failed=3`.
- Node settings (issue #184): the quick start was Ready with the same smoke result with and without the node settings DaemonSet. One cluster, one order, not repeated.
- Surprise: the tool layer saw one actor for each session (`actor/kagent/session-<id>`), not one for each agent (issue #423). The gate's audit line and the tool server's audit event share the session id, so the two can be joined. Per-agent identity at the tool layer was not shown. Egress: the allowed origin answered; two unlisted origins failed at name resolution, so no HTTP status for a refusal was seen.
- Two replicas of the gate and the console were 2 of 2 and the smoke test passed 32 of 32 with the hand-made DNS policies. All ten test calls went to one gate pod.

## 2027-01-01: a selector value for NodeLocal DNSCache

- The third live run (entry above) showed that `networkPolicy.dnsExtraCIDRs` does not match the NodeLocal DNSCache pods on Dataplane V2, and that a namespace and pod selector for `k8s-app=node-local-dns` does. Issue #387 got a second value, `networkPolicy.dnsExtraPodLabels` (ADR 0006 Amendment 7), that uses the same helper, so every DNS rule of the chart and the Kourier broker egress get the same addition. It is proven by a hand-applied policy of the same shape; the chart rule itself awaits a live run. The per-agent policy of container agents is not covered yet, because the controller and the guard have to change together.
- The smoke run counted 27 checks when the console path failed and 32 when it worked, and nothing said that checks were left out. The summary now says how many were skipped and why.
- What was learned: a count of passed checks means little without a count of the checks that did not run. And a chart test that renders a rule is not a test that the dataplane matches it, so the offline tests here only show the shape.

## 2027-01-01: the chart rule for NodeLocal DNSCache ran on GKE

- A second live run of the day (three Spot nodes, Dataplane V2, stub model, about 29 minutes, project deleted) applied the chart's own rule. `NODE_LOCAL_DNS=1 hack/gke/up.sh` made the cluster with the addon, and `hack/gke/install.sh` added `hack/gke/values-nodelocal-dns.yaml` itself. No DNS value and no NetworkPolicy were made by hand. Smoke gave `passed=32 failed=0`, where the run with `dnsExtraCIDRs` gave 24 passed and 3 failed (issue #387).
- The egress probe from the agent sandbox (issue #459) showed `HTTP/1.1 200 OK` for the listed origin, no name resolution for two names that are not listed, and `HTTP/1.1 403 Forbidden` for the listed host with a scheme that is not listed. With two gate replicas, 20 calls through `hack/ask.sh` all reached one pod, because a port-forward to a Service picks one pod; calls addressed to each pod gave 10 audit lines each.
- What was learned: the offline tests could not show the dataplane match, and one live run did. Limits: one run, the per-agent policy of container agents is not covered (issue #463), balancing through the Service is not shown, cost was not read.

## 2027-01-01: a taken name takes the gateway down, every pass

- After the tool gateways of ADR 0033 Amendment 7 were reviewed, four limits were still open: a rollback delete was tried once, a child replaced by a foreign object in steady state left the sealed gateway pointing at it, a refusal that the controller's own render caused was reported as a name collision, and the stored served version could make a gateway after a restart. All four needed a principal that can write in the tools namespace, and teams cannot, but the design did not close them.
- Issue #467 (ADR 0033 Amendment 8) closes them by rule. The clean-up is checked at every pass and holds no memory of one attempt: a profile version with a taken name keeps no object of the controller, the gateway is deleted by the uid the cache holds, and a failed delete is tried again at the backoff. A new admission policy keeps the identity labels for the controller. A refusal of the render has its own reason, `RenderRefused`. The fake API server used in the tests had no garbage collection, so the tests could not show what the cluster does with the children of a deleted gateway; it now deletes owned objects.
- The upstream operator was read before the policy was written. It does not copy labels onto these kinds, so no exception was needed.
- What was learned: a rollback that remembers what one attempt made is not a rule that holds after a crash. Write the invariant, check it at every pass, and the cases (failed delete, cancelled pass, a restart) are the same case. Limits: a cluster admin can remove the policy; the live and apiserver cases run only in CI.

## 2027-01-02: check the render against the cluster before writing it

- After review of the tool gateways (ADR 0033 Amendments 7 and 8), the controller was changed to check a render against the cluster before it writes. The limits that the output guard enforces were also written by hand in the renderer and the decision logic, and no test compared the copies.
- Issue #433 (ADR 0033 Amendment 9) changes the order. The controller reads the names, then sends every object of the render as a server-side apply with `dryRun=All`, then writes. A refusal of the check writes and deletes nothing. A dry run needs the same rights as the write, and the chart's policies run for it (read in the source of `k8s.io/apiserver` v0.38.0). The children of a new gateway name a placeholder owner in the dry run, because the gateway has no uid yet, and the guard only asks that the uid is a string.
- The limits are one file of cases (a value just inside and just outside each) that four judges answer: the renderer, the decision logic, the schema of the server version and the guard. A test fails when the guard gets a number that is in no case. The schema of the server version now has the guard's bound for the URL. The repeat of a refused render, a taken name and a failed pass now doubles its wait, from 10 seconds to 10 minutes.
- What was learned: a check that copies a number by hand is a second place to be wrong. Put the number in a file that every judge reads, and make the test fail when the guard has a number that the file does not. The fake API server needed to know dry runs, and a test that counts writes must not count them. Limits: the dry run is not the write; the live job ran on one cluster and lowers one limit of the guard to show the refusal.

## 2027-01-02: agents get their tools through the registry

- The tool gateways of ADR 0033 Amendment 7 existed, and no agent used them. Issue #433 (ADR 0033 Amendment 10) lets an agent of the builtin runtime name `spec.toolProfileRef`. The controller resolves it with the decision logic of Amendment 3 and writes the agent with the gateway of the version as its tool server.
- The design question was which field says what an agent runs. A definition's status and the applied spec are written by, or copied from, the tenant's own object, so the running link is read from the rendered `AgentTemplate` (the controller's object) and the identity of the gateway from its annotations in the tools namespace. The applied reference only chooses between "changed" and "unchanged", and only when it matches the gateway; otherwise the agent is treated as new, which gets nothing more than a new agent would.
- A registry answer never deletes an agent. A stop takes only the profile's tools away (`ToolsAvailable=False`, reason `ToolRetired`); the agent, its key and its other objects stay. A new agent that waits writes nothing and makes no key. Unknown changes nothing.
- One registry event marks only the definitions of that profile and starts a targeted pass: one list plus the reconciles of those agents, with the status patches paced by a rate (`controlPlane.registry.agentStatusRate`).
- The link of each gateway (a `RemoteMCPServer` in the agents namespace) is the eighth object the gateway reconciler writes. An owner reference cannot cross namespaces, so the clean-up is by the uid in the cache, at every pass, and an orphan is removed at the start. It has its own closed guard policy, and the identity policy and the step-aside list now carry the namespace of each kind.
- What was learned: the step-aside list that was one list of group and resource needed a namespace to carry an object outside the tools namespace; adding it to the one list kept the guards from drifting. Some code was written before its tests in this change; an independent review then mutated the code rule by rule and found the rules whose tests did not fail (the agents-namespace condition and the update rule of the link guard, the version-gone input, the sweep of a targeted pass), and the fix round added their tests and showed each red by mutation. A restart removed the gateways that only an agent's need kept, because the needs live in memory: the restart rule (no removal for "nobody needs it" before one full pass of the core) came from that, with a test that builds the wiring of `main` and restarts it in both start orders. A stale watch event of a draft that overwrote the sealed cache entry was the cause of a flaky test that also failed on main. Limits: the registry job shows objects and status on one cluster, not a model call through the gateway; the judgement "inside the cluster" for a private endpoint is by the host's name only.

## 2027-01-02: the chart seeds the registry by content hash

- Issue #434 (ADR 0033 Amendment 11) adds `oa-registry hash` and makes the chart write its own tool servers and profiles as registry items, each with a version named after its content hash and a platform approval. A test compares the hash that Helm computes with the hash of the Go command for four variants. They agree, which settles the open question of ADR 0033 about `toJson`.
- Three things were not in the plan. First, Helm builds every object of a release before it creates any, so a tool server in the same release as its kind fails with "no matches for kind"; `install.sh` now applies the CRDs first. Second, a quota that counts a kind has no status for minutes after the kind appears, and every create of that kind is refused meanwhile. Third, the content hash holds `publishedBy`, and the guard wants `publishedBy` to be the requesting user, which the chart cannot know. A fixed publisher for `chart-` versions from a platform identity fixed it.
- What was learned: a hash that holds the name of who made the object cannot be made by a chart. And a seeded profile cannot wait for a gateway that the controller does not render, or it would never be served.


## 2027-01-02: the string toolProfile goes through the registry

- Issue #433 (ADR 0033 Amendment 12) closes the gap that the seeding left: an agent that names a seeded profile by the string `spec.toolProfile` is now answered by the registry, so a retired or denied seed takes its tools away. A yes changes nothing in the render (a test compares the plan and the objects with and without the registry), and a stop writes the same agent without the profile tools, as for `toolProfileRef`.
- The design had one fork. "Go through the registry when the registry has an item of that name" fails the wrong way: a seeded profile whose item is deleted would fall back to the catalog and keep serving. So the chart says which profiles it seeded (the catalog key `registry.seedProfiles`), and a missing list means unknown, which waits for a new agent and stops nothing that runs.
- Three places had to learn about the string, and a first reading found only one: the pass itself, the previous generation that keeps running while an edit is refused, and a change from a string to a reference that waits. Without the last two a stopped profile would come back through a refused edit. Each has a test that was written first.
- The same pull request fixes a leak found in an earlier review: the "may need" marks of a definition only grew with every edit of its reference while the answer stayed Unknown. They are now a set that one call replaces.
- Hardening after review: the string is governed for every runtime that gets tool access from it (the builtin and the container runtime) through one decision point, with a table test over all runtime types; a deprecated seeded version keeps the tools of an agent that runs with them, read from the stored object of the agent, and a stopped agent stays stopped.
- What was learned: the answer for a string has no "keep" in the linker. The chart's own server carries no version or hash that the controller can read back, so the string is answered as a new reference each pass, and the stop is decided by the answer alone. Still no run that shows an agent's tool call with the registry on.
