---
slug: live-progress-of-an-agent-turn
title: "Live progress of an agent turn, built to hold with thousands of agents"
description: How the Playground got a live list of steps, why no state is kept between console replicas, and what a rolling restart still cuts.
authors: [openagentix]
tags: [design, console, measurement]
---

Imagine you ask an agent a question and then stare at a page that says "the agent is working: 41 s". You do not know if it is stuck. You do not know if it called one tool or twenty. That was our Playground in early December. A turn with 20 tool calls takes 30 to 60 seconds, and the tool names arrived only with the answer.

<!-- truncate -->

We wanted the page to show the steps while the agent works. That is a small feature. The hard part was a rule we hold ourselves to: a design must still hold with thousands of agents, several replicas of every service and more than one cluster. This post is about what that rule did to a "small" feature.

## What we tried

We first wrote the design down, before code, as [ADR 0007 Amendment 3](/decisions/control-plane-and-agent-builder) ([#329](https://github.com/openagentix/openagentix/pull/329)). Then we did something we should do more often. We recorded a real stream from the runtime before we wrote the mapping code ([#330](https://github.com/openagentix/openagentix/pull/330)).

The real stream taught us three things the draft did not know:

- It is incremental. A turn with 20 tool calls sent 15 frames over about 38 seconds after the first one. The first frame itself took 13 seconds in that run.
- Text comes as one piece per model step, not token by token.
- All tool calls of one model step are announced together, and their results arrive together. So the page can show steps, not the start time of each tool.

We also found that our code read token counts from flat keys, while the runtime puts them in an object. The Playground token count was probably empty against this runtime. That was fixed too.

## Why there is no state between replicas

We looked at four ways to carry the stream. `EventSource` cannot send the `Authorization` header. A WebSocket is a second protocol through every ingress. Polling a store needs state shared by all replicas. NDJSON is the same on the wire as SSE, but proxies know `text/event-stream`.

So the same `POST` that sends the message answers as a stream. The stream lives on one request path: browser, one console replica, one gate replica, the runtime, the agent pod. No broker, no sticky sessions. Any replica can serve any turn, because the request carries everything it needs.

```mermaid
flowchart LR
  B[Browser] -->|POST, Accept: text/event-stream| C[Console replica]
  C -->|SendStreamingMessage| G[A2A gate replica]
  G --> R[Runtime]
  R --> A[Agent pod]
  C -. heartbeat every 15 s .-> B
```

The cost is per watched turn, never per agent. A thousand idle agents cost nothing here.

## What we measured, and what we got wrong

The first text of the amendment said a stream costs "under 2 MiB". That was an estimate, and it was too low. With the largest allowed final frame (1 MiB) we measured about 3 MiB allocated and 2.1 to 3 MiB held at once. So 32 streams on one replica are about 100 MiB in the worst case, not 64 MiB ([#334](https://github.com/openagentix/openagentix/pull/334)).

Go tests with a fake gate gave these upper bounds (the clients share the process): 32 open streams cost 7 MiB, 200 open streams 36 MiB, and 32 streams that end together with a 1 MiB answer peak at 90 MiB.

The code had a cap of 4 open turns per console process, which is 8 across two replicas. That cap was made for a page that waits for one answer. We did not keep it. `console.playground.maxTurns` is now a chart value, 32 by default when the stream is on. The memory limit follows it (128Mi plus 3Mi for each turn, rounded up to 64Mi). The render fails when replicas times `maxTurns` is more than the gate can hold in flight. One session may use a quarter of the turns. A slow browser that reads nothing for 10 seconds loses its stream, and a heartbeat every 15 seconds keeps idle proxies from closing a quiet one.

## When may a turn be sent again?

This was the question that taught us most. If the stream fails, can the console just send the message again as a plain call? Only if it is sure the agent did not start.

Our first build resent the turn whenever the first frame was a JSON-RPC error. That was wrong. A runtime can start work and then answer with an internal error, and a second send would run the tools twice. The fix ([#341](https://github.com/openagentix/openagentix/pull/341)) resends only for three cases: the gate says 403 for the method, the runtime says the method is not supported, or no byte of the stream was read. After a byte, never. The test counts requests at a fake gate and expects exactly one.

## The proof, and its limits

On 2026-12-09 we ran it on kind with two console and two gate replicas and a real model (claude-haiku), through a port-forward ([#343](https://github.com/openagentix/openagentix/pull/343)). On one pod `started` came at 2.6 s, the first tool at 4.8 s, its result at 5.9 s and `final` at 10.7 s. A console pod deleted during a turn ended its stream with a `server_shutdown` event about 5 seconds later.

The next day a CI job put ingress-nginx in front of the console ([#354](https://github.com/openagentix/openagentix/pull/354)). A slow turn was not buffered. Then it restarted the console under six open streams. Every stream ended with `final` or `server_shutdown`. Here is the part we did not like: a new turn started during the rollout was often cut the same way, 6 of 7 times, and reached `final` when sent again. A rollout cuts turns in flight. Issue [#336](https://github.com/openagentix/openagentix/issues/336) is still open.

## What is still open

- A clean end of streams when the gate shuts down (#336).
- `CancelTask`: we do not know what the runtime does when its caller goes away, so Stop only closes the stream.
- Resume of a broken stream, planned for 0.4.
- A cloud load balancer, more than 200 streams, and a real model at that load. Nothing here is proven for them.

The record is in the [what works](/what-works) page, the row "Console Playground, live steps of a turn".

## What we would do differently

We would record the real stream on day one, before writing the design. Half of our corrections came from facts the stream had and our draft did not.
