---
title: Console
sidebar_position: 10.6
description: The web console with the agent builder, how it reaches the cluster, how it is protected and what was verified.
---

# Console

## What it is for

The console is a web page where a person builds and manages agents without writing YAML. It is slice 3 of ADR 0007. It works on `AgentDefinition` resources, so the same agents can be made with `kubectl`.

It needs the control plane. It is off by default (`console.enabled`).

## How it works

Two parts, one image:

- `services/console`: a small Go API. It has fixed routes, a bearer token and a strict Content-Security-Policy. It does not proxy requests to the cluster. It uses only the standard library.
- `console/`: a SvelteKit single-page app, built into the Go binary. It has a shell, an agents registry, an agent builder whose options follow the platform policy, a YAML view, pause and delete. Overview, Models, Tools, Skills, Memory, Governance, Schedules and Access show read-only data from the cluster. With the registry on (`controlPlane.registry.enabled`), a Tool registry page shows the tool servers and tool profiles with their versions and the approval history of each version, read-only (ADR 0033 Amendment 13; tested offline and in demo mode only). With the bundled observability on, Overview and Costs show spend and tokens per agent and Traces shows recent turns. Channels and triggers has no data source and says "not available yet". Knowledge shows counts when `console.knowledge.enabled` is on. The Playground sends a message to a Ready agent through the A2A gate (off by default, `console.playground`; see "Playground" below).

The design contract is `docs/console/UI-SPEC.md`. The approved mockup is `docs/console/mockup.html`.

```mermaid
flowchart LR
  B["Browser"] -->|"kubectl port-forward, bearer token"| C["Console pod (Go API plus web app)"]
  C -->|"ServiceAccount: read, and write only agentdefinitions"| K["Kubernetes API"]
  K --> D["AgentDefinition"]
  D --> CP["Control plane controller"]
  CP --> A["Agent"]
  C -.->|"reads two mounted files"| F["Catalog and policy"]
```

```mermaid
sequenceDiagram
  participant U as Person
  participant W as Web app
  participant API as Console API
  participant K as Kubernetes API
  U->>W: fill in the builder
  W->>API: POST /api/v1/agents/validate
  API->>K: dry run (schema check)
  API-->>W: schema answer and a predicted list
  U->>W: create
  W->>API: POST /api/v1/agents
  API->>K: create AgentDefinition
  K-->>API: created
  API-->>W: 201
```

The "predicted" list in the validate answer is a small rule set written for the console. It is a guess. The controller's `status.violations` are the real answer.

### Routes

The API has these routes only: `GET /healthz`, `GET /api/v1/session`, `GET /api/v1/platform`, `GET /api/v1/metrics/summary`, `GET /api/v1/traces`, `GET /api/v1/traces/{traceId}`, `GET`, `POST` on `/api/v1/agents`, `POST /api/v1/agents/validate`, and `GET`, `PUT`, `DELETE` on `/api/v1/agents/{name}`. Chart agents are listed as read-only.

### Protection

- The login is a bearer token from a mounted Secret. The real mode refuses a token shorter than 32 characters.
- A Host allowlist closes DNS rebinding. Failed sign-ins are throttled.
- Errors written by the Kubernetes API server are never sent to the browser. The console maps them to its own short sentences.
- There is no ingress. The network policy (on by default, `networkPolicy.enabled`) admits no ingress. Reach the console with `kubectl port-forward`.
- Every user acts as one operator identity, `console`. There are extension points for authentication, authorization and audit. Only the built-in ones exist: a bearer token, one role (read only with `console.viewer: true`) and one JSON audit line for each write on standard output.
- The ServiceAccount can read what it shows and can write only `agentdefinitions`. `console.viewer: true` makes a read-only console.

## Screenshots

All from the console in demo mode, which holds fake data only. They are made by `console/scripts/capture-screenshots.mjs`.

### Overview

![Console Overview page](../../assets/console/overview-light.webp)
![Console Overview page, dark theme](../../assets/console/overview-dark.webp)

*Console in demo mode.*

### Agents registry

![Console Agents registry page](../../assets/console/agents-light.webp)
![Console Agents registry page, dark theme](../../assets/console/agents-dark.webp)

*Console in demo mode.*

### Agent builder

![Console Agent builder page](../../assets/console/builder-light.webp)
![Console Agent builder page, dark theme](../../assets/console/builder-dark.webp)

*Console in demo mode.*

### Bring your own agent

Open **New agent**, then **Bring your own agent** (`/agents/new/container`). The link shows only when the platform has container agents installed (`controlPlane.containerAgents.enabled`) and the policy lists `container` in `allowedRuntimes`. If one of those is missing, the page says which.

The form asks for:

- **Image.** A digest, not a tag: `registry/path@sha256:<64 hex digits>`, under a registry prefix the policy allows (`controlPlane.policy.runtimes.container.images`). The hint shows an example built from the first allowed prefix. A tag, a tag next to a digest, a short digest and a registry that is not allowed each get their own plain sentence.
- **Port**, 1024 to 65535, and up to 32 **environment variables**. A name that is not upper case, starts with `OPENAGENTIX_`, `OPENAI_`, `OTEL_` or `KUBERNETES_`, or is set twice is refused. A value shaped like a secret is refused, and the message names the kind of secret and never repeats the value.
- **Model** from the allowed models, and an optional **tool profile** from the profiles that are both allowed and opened to container agents.

There is no instructions field, and no field for memory, knowledge, notify, skills or egress, because the controller refuses them for a container agent. Resource limits are not in the form (the policy defaults apply).

The form checks the draft in the browser with the same rules as the admission policy and the controller. When it has no problem it calls the validate route, which runs the Kubernetes dry run and the console's prediction rules. **Create stays off until that check passes.** The create route runs the prediction rules again for a container definition and answers 422 before it writes anything, so a script cannot skip the check either. The controller still decides after the create. A container agent opens in the builder read-only, with its image, port and variable names, so a save cannot drop the image.

The page shows the isolation facts of ADR 0015 before you create: a container agent is less isolated than a built-in one, and where the network plugin does not enforce network policy it can reach any host.

### Costs

![Console Costs page](../../assets/console/costs-light.webp)
![Console Costs page, dark theme](../../assets/console/costs-dark.webp)

*Console in demo mode.*

### Traces

![Console Traces page](../../assets/console/traces-light.webp)
![Console Traces page, dark theme](../../assets/console/traces-dark.webp)

*Console in demo mode.*

### Governance

![Console Governance page](../../assets/console/governance-light.webp)
![Console Governance page, dark theme](../../assets/console/governance-dark.webp)

*Console in demo mode.*

### Schedules and Access (read-only)

Two pages show what governs an agent today. They read what the chart defines now. They do not use the `Schedule` and `AgentAccess` kinds of the proposed ADRs 0016 and 0017, which do not exist yet.

- **Schedules** lists the schedules of `schedules` in chart values. The console lists the CronJobs that carry the label `openagentix.io/schedule` in the schedules namespace. Each row has the agent, the cron expression in words (for the common shapes only, other expressions are shown as they are), the time zone, the state (active or suspended) and the last start. A click opens a detail view with the overlap policy, the call timeout, the last start and last success, and the creation time. It does not read the prompt, the token or the user id of a schedule. It does not read Jobs, so it cannot say whether the last run worked.
- **Access** lists the callers of the A2A gate, read from the ConfigMap `a2a-gate-rules`: caller name, whether the chart derived it or `governance.a2a.callers` set it, the ServiceAccount, whether it uses a key, its agents and methods, and the kind of user id rule (exact, prefix or fixed). A user id value, a key and a key hash are never read, because a user id can name a person. The Governance page keeps the platform policy and links to Access from its "Gate callers" tab.

Both pages say in plain words when there is nothing to show: no schedule is defined, the gate is off, or the rules file is missing. An unreadable answer shows an error sentence; the Kubernetes text goes to the console log only.

The chart gives the console two small extra Roles, and only when there is something to read. With `schedules` set it adds a Role in the schedules namespace that may `list` CronJobs. With the gate on it adds a Role in the gate namespace that may `get` the one ConfigMap `a2a-gate-rules`. Neither names a Secret. The console gets the namespaces from `CONSOLE_SCHEDULES_NAMESPACE` and `CONSOLE_GATE_NAMESPACE`. With the console off, the chart renders as before.

## How to enable

Add `components/console/demo-values.yaml` after `components/control-plane/demo-values.yaml` (see [Control plane](./control-plane.md)). The installer builds the image, loads it into kind and creates the token Secret `console-token` (48 random characters, only when absent, never printed).

```sh
kubectl port-forward -n openagentix-system svc/openagentix-console 8080:8080
# then open http://127.0.0.1:8080
```

## What was proven

On the kind demo cluster, 2026-11-25:

- The installer deployed the console.
- Without a token the API answered 401.
- With the token it listed the two chart agents and the built one.
- An agent created through the console API became Ready in 25 s. Delete through the API removed it.
- The console's ServiceAccount could not read Secrets and could not write kagent resources. Its log had no "forbidden".

Tests: Go tests with `-race`, 116 component tests including accessibility checks, and 15 Playwright flows. The Playwright flows run in a demo mode with an in-memory backend.

Bring your own agent (issue #107) was tested only offline and in demo mode, on 2026-11-26: Go tests of the container rules (`internal/predict`), of the platform summary (no workload URL or audience in it), of the create route refusing a bad container definition before any write, and of the YAML of a container agent; 219 vitest tests in total, among them 23 for the draft and its rules and 15 for the form (with an accessibility check); and a Playwright flow in demo mode that types a tag (refused in plain English), another registry (refused, allowed one named), a secret-shaped value (refused, not echoed), then a good digest, waits for the check to pass, creates the agent and sees it Pending as a container agent. 23 Playwright flows passed. It has not been run against a cluster with container agents on.

The Schedules and Access pages (issue #5) were tested only offline, on 2026-11-26: Go tests of the CronJob and ConfigMap readers against a fake Kubernetes API (no secret, prompt or user id in the answer), route and auth tests, 181 vitest tests in total with accessibility checks, 22 Playwright flows in demo mode (one new, for these two pages), and chart render tests for the two extra Roles. They were not run against a cluster, so the Roles and the real CronJob and ConfigMap shapes are not proven live.

A bug found on a live install, 2026-11-26: the builder's Tool profile list was empty, so with `requireToolProfile: true` no agent could be created. The console read `toolServer` and `profiles` at the top of the catalog, the shape of its own demo fixtures, but the control plane writes the profiles under `tools.toolhive.profiles`, and the demo mode and the tests used the fixture shape, so nothing caught it. The console now reads the real shape, from a golden catalog shared with the control plane tests and the chart tests, and the demo fixtures use it. The same review found that the policy entry `"*"` ("everything the catalog has") was read as a literal name; that is fixed too. When the policy requires a tool profile and none is available, the builder now shows a message naming the chart value `mcp.profiles` and disables Create with that reason. Checked offline: Go tests (the golden catalog gives the profile, knowledge, notify, memory, skills and adapters; the control plane copy test fails on drift, which was shown by changing the copy), 227 vitest tests, and 24 Playwright flows in demo mode (one new, for the empty case). The CI smoke test now also reads `GET /api/v1/platform` on the quick start and expects its profile; that check has not run on a cluster yet.

The second review of the control plane ran after the console was built. Its console findings were fixed (token strength, Host allowlist, no upstream error text in answers).

## Playground

Issue #1, 2026-12-08. The page `/agents/playground` sends a message to one Ready agent and shows the answer. The console calls the A2A gate as the caller `console`, with its own projected ServiceAccount token (audience of the gate, 10 minutes, read on every call) and the user id `console:<id>` (a keyed hash of the console token: one token is one user id, shared by everyone who signs in with it, and it changes when the console token is rotated; every replica derives the same key from the token). Switch it on with `console.playground.enabled` and name the agents in `console.playground.agents`; the chart adds a gate rule for exactly those agents, the console's egress to the gate and the gate's ingress from the console. It is off by default, and on in the quick start (agent `quickstart`) and in `components/console/demo-values.yaml` (`assistant` and `kagent/researcher`). A viewer console refuses it. The console logs one audit line per message and never the text. The decisions are in ADR 0007, Amendment 1; the route is in the [Console API reference](../reference/console-api.md).

What the page shows: the agent select (Ready agents only), the caller and the user id, the conversation (kept in the page only), tool calls as collapsed rows with a name and an outcome, the duration the console measured, the error states, and "Open trace" when the trace store is on. Token counts come from the usage in the A2A task metadata when the runtime reports it. It does not show cost or model calls (the console has no price, and the answer has no count of model calls). Arguments and results of tools are never copied.

Tested offline and in demo mode: Go tests of the route (sign-in, cross-site refusal, viewer refusal, body and message limits, the token file read on every call, the gate's errors, no message text in the log or the audit line, a turn longer than the short request timeout, at most four open turns), of the gate client against a fake gate, of the config and of the demo fake; 29 vitest tests; a Playwright flow (send, answer, tool rows, refusal, failed task, 390 px); chart render tests for both states. Live: the `e2e` job runs check 5b of `hack/ci/smoke.sh` on the quick start with the stub model (the route answers 200, state completed, the gate has an audit line for the caller `console`, no message text in the gate's or the console's log). The tool calls are read from the data parts of the task's artifacts (name, id, args, response), the shape the e2e log showed for the quick start agent; the live check expects the stub run's `osv_query_vulnerability` call to be listed with outcome ok. Other runtimes may put them elsewhere.

### The streamed turn (ADR 0007 Amendment 3, slices 2 and 3)

Issue #1, 2026-12-09. With `console.playground.stream=true` the page shows what an agent does while a turn runs, which takes 30 to 60 seconds for a turn with 20 tool calls. The browser sends the same `POST /api/v1/agents/{name}/messages` with `Accept: text/event-stream` and reads the body with `fetch`; the token stays in memory (no `EventSource`, no token in a URL). The console calls the gate with `SendStreamingMessage`, reads the runtime's stream with the decoder of slice 1, and writes only its own events. There is no state between requests, no broker and no sticky session, so any console replica can serve any turn. The design is the amendment; what the code does:

- **Events.** `started`, `model`, `tool`, `text`, `final`, `error`, each as `event: <name>` and one line of JSON. `final` is the JSON body of the plain answer, so the page ends in the same state. A comment line `: hb` goes out every 15 s. Never in an event: tool arguments, tool results, status text of a working task. Caps: 2,000 events, 64 KiB per event (2 MiB for `final`), 1 MiB of text, 50 tools.
- **The checks of the JSON route run first**: sign-in, role, Origin and Host, body limit, agent Ready, the turn limit (a streamed turn holds one slot until it ends), then the drain and the per-session cap (a quarter of the turns, at least 1; per token until console login). A refusal is the JSON route's own answer. After that the stream is open at once (headers, a first comment line, heartbeats while the gate is silent and during a fallback) and every failure, the gate's own refusals included, is an `error` event after `started`.
- **Fallback** to `SendMessage` only when the agent cannot have got the turn: the gate's 403 for the method, a first frame that is a JSON-RPC error saying the method is not supported (any other first-frame error ends the turn with `started` and `error`, with no second request), a stream with no byte, or plain JSON that is a JSON-RPC error saying the method is not supported. A plain JSON answer with a task is the answer (`started`, `final`) and is never sent again. A stream that sent a byte (even a comment) and ended before its first event is not sent again: it ends with `started` and `error`. A fallback still answers in the stream format (`started`, then `final`), inside what is left of the turn's time, and is audited `failed` when it ends in an error.
- **The browser goes away or reads too slowly.** The console stops reading, closes the upstream body and frees the slot at once. Each write has a deadline of 10 s, so a client that never reads holds nothing for long. The gate call is not cancelled and no `CancelTask` is sent: what kagent does with it is not measured. The audit line says `client_gone`.
- **Shutdown.** On SIGTERM the console tells open streams to end; each gets an `error` event with the code `server_shutdown` and the connection closes, inside the 10 s drain (ADR 0024 is unchanged).
- **The page.** A step list in the waiting bubble: "Model call 2" with its tools under it ("Tool cluster-read_pods_get: done", "failed" or "no result seen"), the last 50 rows and "and N earlier steps", the seconds as before, and the last interim text of the agent as plain dimmed text. On `final` the list is replaced by exactly the answer, tool rows, footer and trace link of the plain route. On `error` after steps, or when the connection breaks, the steps stay and the text is not put back in the box, because the agent may have acted. Stop aborts the request. The list is not a live region; one short summary is announced at most every 5 s.
- **Memory** (Go tests, one process holding the console, a fake gate and the clients): 32 open streams cost 0.2 MiB each; 32 streams that each finish with a 1 MiB answer peak at about 90 MiB together (about 2.8 MiB each); 200 open streams cost 0.18 MiB each (+36 MiB). The numbers are upper bounds for the console alone.

Tested offline and in demo mode: Go tests with a fake gate (the recorded stream of slice 1 sent slowly: golden events, every fallback class, caps mid-stream, refusals identical to the JSON route, turn limit, browser gone, slow reader, shutdown, hostile agent text and a canary through the whole route, 32 and 200 streams), chart tests, vitest (the parser at every split offset, the page), and Playwright against a second demo console with the stream on. 

**Live proof on a cluster (2026-12-09).** Kind, one node (VM with 6 CPU and 8 GiB), the platform at `main` f70fa7a with the full demo and the three use cases, `console.playground.stream: true`, `console.playground.allChartAgents: true`, two console replicas and two A2A gate replicas, a real model (claude-haiku through the gateway).

- **Raw stream on each console replica.** One streamed turn with curl to each of the two console pods in turn (port-forward to the pod), agent `researcher`. Both answered HTTP 200, `Content-Type: text/event-stream`, with the same events: `started`, `model`, `tool` (called), `tool` (done, outcome ok), `model`, `text`, `final` (state completed, with the answer). The events arrived while the turn ran: on one pod `started` at 2.6 s, the first tool at 4.8 s, the tool done at 5.9 s, `final` at 10.7 s.
- **Browser.** Chromium (Playwright) signed in through a port-forward to the Service, Playground, agent `pod-rca`, a question about a failing pod. The response was `text/event-stream`. The step list grew while the agent worked: 2 rows at 6 s, 5 rows at 8 s, 9 rows at 10 s (model calls and the read-only cluster tools by name, running or done). The answer was shown at 18 s, rendered as Markdown. No HTTP error in the page.
- **A console pod stopped during a turn.** A turn to `pod-rca` was open on one console pod. The pod was deleted 5.9 s into the turn. The stream kept delivering events for about 5 s more, then ended with one `error` event, code `server_shutdown`, message "The console is restarting. The agent may still be working. Send the message again in a moment." The HTTP response ended cleanly (curl saw no transport error). The turn was not finished for that client and is not resumed. A new console pod was Running 5 s after the delete and the other replica stayed up.

**Limits.** One node. Reached through a port-forward, not through an ingress or a load balancer, so proxy buffering and idle timeouts are not proven. One stream at a time, so there is no live load figure (the memory figures stay the Go test figures above). The last model step before the answer appeared in the stream only when it ended, at the same moment as the text. The agent's task is not cancelled when the client goes away (`CancelTask` is not built). Resume of a cut stream is deferred to 0.4. A rolling restart with zero failed new requests is covered by the CI test `hack/ci/rolling-restart-test.sh` on the quick start with the stub model; it was not repeated here with open streams.

## Console behind an ingress

Issue #1, 2026-12-10. By default nothing can reach the console in the cluster (its NetworkPolicy admits no ingress), so you use `kubectl port-forward`. To serve it through an ingress controller, three things are needed. This is what the CI job `stream` does with ingress-nginx.

1. Let the controller's namespace in. Set `console.ingressNamespaces: [ingress-nginx]` (the namespace of your controller). The chart then admits TCP 8080 of the console from the pods of that namespace, and from no other. On OpenShift, `console.route` does this for the router.
2. Name the host. Add the host of the Ingress to `console.allowedHosts`. Any other `Host` header is answered `421`.
3. Make an Ingress that points at the Service `openagentix-console`, port 8080. The console still asks for its token on every request.

**What you must add yourself.** The chart and the CI proof do not do these, and a console behind an ingress is not safe without them:

- **TLS at the ingress.** The CI proof used plain HTTP. Without TLS the bearer token travels in clear text on every request. When the ingress serves TLS set `console.hsts: true` so the console sends HSTS (`CONSOLE_HSTS=1`).
- **Name only a namespace that the ingress controller uses alone** in `console.ingressNamespaces`. Every pod in that namespace can reach port 8080 of the console. Never name a shared namespace such as `default`.
- **A rate limit and an IP allowlist at the ingress, and `console.trustedProxies`.** By default every client behind the ingress has the proxy's address as seen by the console, so the failed-login limit (10 failures per address, back-off up to 15 minutes) is shared by everyone who comes through the ingress. Set `console.trustedProxies` to the addresses of the proxies that talk to the console, for example `[192.0.2.10/32]` for an ingress controller with a fixed address (a node address for a controller on the host network). The console then counts a failed login under the client address from `X-Forwarded-For` (read from the right, the first address that is not a trusted proxy; IPv6 clients per /64, so clients in the same /64 share one failed-login limit, as clients behind one IPv4 NAT do), so one client that sends wrong tokens waits and another client behind the same proxy does not. What this does not do: the global failure cap (default 100 per window) still applies to all clients of a replica, so many clients, or one client with many addresses in different /64 ranges, can still make everybody wait; and the throttle is per replica. Keep a request rate limit and a source restriction at the ingress. Every trusted address must be a proxy that appends the real client address. Do not put a whole pod range there: any pod in it that can reach port 8080 could choose its address. Keep `console.ingressNamespaces` to the ingress namespace and use a network plugin that enforces NetworkPolicy. If a load balancer or node address translation sits in front of the ingress, the ingress appends their address, so use `externalTrafficPolicy: Local` or add their addresses. The console and the chart refuse a range shorter than /8 (IPv4) or /16 (IPv6) and an IPv4-mapped IPv6 range. This is covered by unit tests and chart tests; it has not been run through a live ingress yet.

```yaml
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata: {name: console, namespace: openagentix-system}
spec:
  ingressClassName: nginx
  rules:
    - host: console.example.org
      http:
        paths:
          - {path: /, pathType: Prefix, backend: {service: {name: openagentix-console, port: {number: 8080}}}}
```

For the streamed Playground turn (`console.playground.stream`) the console sends `Content-Type: text/event-stream`, `Cache-Control: no-store` and `X-Accel-Buffering: no` on the stream, and a comment line `: hb` every 15 s, the first one at once. With ingress-nginx this needed no annotation in the CI run: the stream was not held back, also on an Ingress with `proxy-buffering: "on"` (the console sends `X-Accel-Buffering: no`, which nginx honours; a run without the header was not made), and an Ingress with `proxy-read-timeout: "20"` did not cut a turn whose silent gaps were 25 s, because the heartbeat comes every 15 s. What you still set yourself: the total timeout of the proxy or load balancer must be above the Playground timeout (2 minutes), and a proxy that does not honour `X-Accel-Buffering` needs buffering turned off for the route `POST /api/v1/agents/*/messages` (see `services/console/README.md`). With ingress-nginx the default `proxy-read-timeout` is 60 s, which the heartbeat stays well under. Not proven: a cloud load balancer, another ingress controller, TLS, HTTP/2, a browser.

## Knowledge

Issue #1, 2026-12-09. The page `/knowledge` shows the collections of the knowledge base (name, documents, chunks, last ingest) and, where the graph is on, a card per collection with entity and relation counts, extraction job counts and type labels. It is off by default (`console.knowledge.enabled`) and reads counts and times only: the knowledge base has a new route `GET /v1/stats` that only the console's own value opens, and the console copies only the fields it lists. Sources, sync schedules and the graph path view are not built, and the page says so. Decision: ADR 0007 Amendment 2 (proposed). Tested offline and in demo mode; the live check is written in `hack/ci/kb-access-live.sh` and has not run yet.

## Known limits

- The browser UI was not driven against the real cluster. In the live run only the API was used. The UI was exercised in demo mode. The one exception is the streamed Playground turn, which was driven in Chromium against a kind cluster on 2026-12-09 (see "The streamed turn").
- The Playground shows the answer, the tool names with their outcome, and the duration. It does not show cost, tool arguments or results (never copied). It shows no steps unless `console.playground.stream` is on (see "The streamed turn"). The tool list depends on what the agent runtime puts in the A2A task (read for kagent; see the Playground section).
- A container agent can be created in the builder but not edited there: it opens read-only. To change its image, port or variables create a new agent, or edit the definition with kubectl. The form has no resource limits, and a private registry is not supported (ADR 0015). The builder's rules are a copy of the controller's; the controller stays the authority.
- Chart agents are read-only. Channels and triggers has no data source and shows "not available yet".
- Schedules shows the CronJob's own times, not the result of single runs. Access shows the kind of user id rule, never its value. Neither reads `Schedule` or `AgentAccess` resources, which do not exist yet.
- One shared operator identity. No login by user, no per-user audit yet.
- Behind an ingress, the streamed turn is proven in CI with ingress-nginx on kind (see "Console behind an ingress"). Serving it over TLS, a cloud load balancer and other ingress controllers are not tested.
- One kind node, one namespace.

Sources: `services/console/README.md`, `docs/console/UI-SPEC.md`, `docs/decisions/0007-control-plane-and-agent-builder.md`.
