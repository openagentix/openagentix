---
title: A2A gate
sidebar_position: 2
description: How to call an agent through the A2A gate, the caller rules format, the audit line, limits, status codes and environment variables.
---

# A2A gate

The A2A gate is a small reverse proxy in front of the kagent controller's A2A port (8083). It checks who the caller is, which agent the caller may reach, which user id the caller may use, and which A2A method the caller may call. It writes one audit line for each request. This page was written from the code in `services/a2a-gate`. If this page and the code differ, the code is right.

Status words used on this page:

- **available**: built and working in the default build.
- **available but off by default**: built, but you must turn it on.
- **reserved (designed, not built)**: planned, but there is no code yet.

The gate is **available but off by default**: the chart value `governance.a2a.enabled` is `false`. With the gate off, every caller that the NetworkPolicy admits can call the controller and name its own user. For why the gate exists and what it does not protect, read [Security](../features/security.md).

## How to call an agent

### Endpoint

| Item | Value |
|---|---|
| In-cluster address | `http://a2a-gate.openagentix-gateway.svc.cluster.local:8080` (namespace from `governance.a2a.namespace`) |
| Agent route | `POST /agents/<namespace>/<name>` |
| Agent card | `GET /agents/<namespace>/<name>/.well-known/agent-card.json` (also `agent.json`) |
| Health | `GET /healthz` and `GET /readyz`, no token, answer `ok` |

`<namespace>` and `<name>` are Kubernetes names: lower case letters, digits, `-` and `.`, at most 253 characters each. For a chart agent the namespace is the kagent namespace (`kagent` by default).

### Request headers

| Header | Needed | Meaning |
|---|---|---|
| `Authorization: Bearer <token>` | yes | One header only. See Tokens below. Over 8 KiB: refused |
| `Content-Type: application/json` | for POST | The body is JSON-RPC |
| `X-User-Id: <id>` | depends on the rule | The user id. Max 256 bytes, no control characters. Rules decide if it is needed (see User id rules) |
| `A2A-Version: 1.0` | by convention | The tools in this repository send it. The gate does not check it |
| `Traceparent` | optional | A W3C trace header. The trace id goes in the audit line |

### Tokens

| Kind | How it is checked |
|---|---|
| Projected ServiceAccount token | Audience must be `openagentix-a2a` (`A2A_GATE_AUDIENCE`). The gate checks it with a Kubernetes TokenReview. A good answer is cached 30 s, a refusal 5 s. The ServiceAccount must have a rule |
| Static key | The SHA-256 of the key is compared with the files in the keys Secret. The file name is the caller name. Used by Agent Kourier bindings |

Make a token for a ServiceAccount:

```sh
kubectl create token quickstart-ask -n openagentix-system --audience openagentix-a2a --duration 10m
```

### Allowed routes

The gate passes only these routes, and only for an agent that the caller's rule lists. Everything else is 403.

| Method and path | A2A method |
|---|---|
| `POST /agents/<ns>/<name>` | The `method` member of the JSON-RPC body |
| `POST /agents/<ns>/<name>/message:send` (also under `/v1/`) | `SendMessage` |
| `POST /agents/<ns>/<name>/message:stream` (also under `/v1/`) | `SendStreamingMessage` |
| `GET /agents/<ns>/<name>/.well-known/agent-card.json` (also `agent.json`) | none |
| `POST /kagent.runtime.v1.MemoryService/List` | memory RPC, only for `memory: true` |
| `POST /kagent.runtime.v1.MemoryService/Delete` | memory RPC, only for `memory: true` |

The path must be plain: no `%` escapes, no `//`, no backslash, no query string use. The gate removes the whole query string before it sends the request on.

### Which A2A methods are allowed

A rule lists the methods that a caller may use in `methods`. If the rule has no `methods`, the default list is:

| Default method | Meaning |
|---|---|
| `SendMessage` | Send a message and wait |
| `SendStreamingMessage` | Send a message and stream the answer (SSE) |

Any other method is refused with 403 and reason `method` unless the rule lists it. For example `GetTask`, `SubscribeToTask` and `CancelTask` must be listed. A method name must match `^[A-Za-z][A-Za-z0-9_./:-]{0,63}$`. The chart's own callers get these lists:

| Caller | Methods |
|---|---|
| The Telegram bridge (`bridge`) | `SendMessage` |
| A schedule (`schedule-<name>`) | `SendMessage` |
| A Kourier binding (`kourier-<name>`) | `SendMessage`, `SendStreamingMessage`, `GetTask`, `SubscribeToTask`, `CancelTask` |
| One of your own callers | what you list, or the default list |

How the method is found on the JSON-RPC route:

- The whole body must fit in `A2A_GATE_SNIFF_BYTES` (64 KiB by default, at most 256 KiB).
- The body must be one JSON object with exactly one `method` string. Names are compared without case, so `method` and `Method` together are refused.
- If the method cannot be found, the gate **fails closed**: 403, reason `method`, and nothing goes to the agent. This happens for a larger body, a batch (a JSON array), no `method`, two `method` members, text that is not JSON, or data after the object.

gRPC and gRPC-Web (`Content-Type: application/grpc*`) are refused on every route, except the two memory RPCs for a caller with `memory: true`. A request with an `Upgrade` header is refused.

### Example call

This is what `hack/ask.sh` sends. Run it from your laptop with a port-forward:

```sh
kubectl port-forward -n openagentix-gateway svc/a2a-gate 8080:8080 &
TOKEN=$(kubectl create token quickstart-ask -n openagentix-system --audience openagentix-a2a --duration 10m)
curl -sS -X POST http://127.0.0.1:8080/agents/kagent/assistant \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'A2A-Version: 1.0' \
  -H 'X-User-Id: quickstart:ask' \
  -d '{"jsonrpc":"2.0","id":1,"method":"SendMessage","params":{"message":{"messageId":"m-1","role":"ROLE_USER","parts":[{"text":"Say hello in one sentence."}]}}}'
```

For this call to work, the ServiceAccount `openagentix-system/quickstart-ask` needs a rule (the quick start profile adds one), and the agent `kagent/assistant` must be in the rule's `agents`.

Read the agent card:

```sh
curl -sS http://127.0.0.1:8080/agents/kagent/assistant/.well-known/agent-card.json \
  -H "Authorization: Bearer $TOKEN"
```

The answer is the agent's own answer. It is passed on as it comes, with an immediate flush, so a streaming answer (SSE) arrives piece by piece.

Easier ways to call it:

| Tool | What it does |
|---|---|
| `hack/ask.sh <agent> "<question>"` | Makes a token for `openagentix-system/quickstart-ask`, opens a port-forward to the gate, sends `SendMessage`, prints the answer text. Settings: `ASK_NAMESPACE` (default `kagent`), `ASK_SA` (default `openagentix-system/quickstart-ask`), `GATE_NAMESPACE` (default `openagentix-gateway`), `ASK_TIMEOUT` (default 300 seconds), `ASK_USER` (default `quickstart:ask`), `ASK_PORT`, `KUBECTL`, `KUBE_CONTEXT`. Exit 0 only when the task state is `TASK_STATE_COMPLETED` |
| `tools/a2a-call` | A small A2A 1.0 caller. It runs as the pod of each schedule. Settings: `A2A_URL`, `A2A_USER_ID`, `A2A_TOKEN_FILE`, `PROMPT_FILE` or `PROMPT`, `A2A_TIMEOUT` (default `300s`), `MAX_RESPONSE_BYTES` (default 4 MiB), `PRINT_ANSWER` (off), `TRACEPARENT`. Exit 0 for a completed task, 1 for a failed one, 2 for a bad configuration |

## What the gate does to a request

1. Reads the bearer token and finds the caller's rule. No rule: 403.
2. Checks the path against the allowed routes, and the agent against the rule.
3. Decides the user id (see User id rules).
4. For POST, reads the body (at most `A2A_GATE_SNIFF_BYTES`, within 10 seconds) to learn the JSON-RPC method. For a message (`SendMessage`, `SendStreamingMessage`) it also changes the conversation id of the request and of the answer (see Conversation ids). A message larger than the limit is 413. Other methods pass as they are.
5. Removes these headers: `Authorization`, `Proxy-Authorization`, `Cookie`, `X-User-Id`, `X-Agent-Name`, `X-Share-Token`, `X-Kagent-Insecure-Runtime-Identity`, `Baggage`, `Forwarded`, `X-Real-Ip` and every `X-Forwarded-*`. It removes the whole query string. Then it sets `X-User-Id` itself from the rule.
6. Sends the request to `A2A_GATE_UPSTREAM`. The controller stays in `insecure` mode and never sees a caller credential.
7. Writes one audit line.

## Conversation ids

ADR 0006 Amendment 3. The runtime accepts a UUID that it made (a message without `contextId` starts a conversation; the answer carries the id), so the gate does not make or change the shape of an id. For a plain caller it shows the client another UUID than the runtime holds: the id of the runtime, enciphered as one block with AES-128 under a key derived from the key file of Amendment 2, the caller and the user id. A request carries the client's id and the gate deciphers it with the sender's key; the answer (a body or a stream) is enciphered as it passes, in place and with no change of length, so nothing is held. Replicas with the key file derive the same ids, so a conversation continues on any replica, and the gate keeps no state. An id that another caller, another user or another key sends deciphers to a value that no conversation has.

| Case | Behaviour |
|---|---|
| Message without `contextId` | Forwarded without one. The runtime starts the conversation, and the answer carries the id the client sees |
| `contextId` | Must be a canonical UUID (36 characters, hex digits of either case). Anything else is 403, reason `context`. Every caller of this repository sends none on the first turn and sends back the id it got |
| An id that does not decipher to the shape of the runtime's ids (UUID variant, version 4 or 7) | 403, reason `context` (31 in 32 of the ids that are not the sender's, and every old id from before the upgrade, or from another key); the Telegram bridge then starts a new conversation. The others reach the runtime and are answered "not found" |
| Message with `taskId` or `referenceTaskIds` | 403, reason `task`, unless the caller's rule sets `taskIds: true` |
| `contextId` of an agent in a form other than a canonical, hyphenated, lower-case UUID (a container agent) | The answer passes as the agent wrote it, and the client's next turn, which sends it back, is 403 `context`. A container agent must return canonical UUIDs to continue conversations through the gate |
| Which ids in an answer are changed | Only the id the turn is bound to (for a message that continues a conversation, the id the gate sent; for one that starts a conversation, the first id at an envelope position), and only in `contextId` members of the answer envelope: the result, the task, the message, the status message, a status or artifact update and the history entries. Any other `contextId`, in parts, data, metadata, artifacts or extensions, passes as it came. The gate sets the header `X-A2A-Gate-Reason: context` on a 403 for a refused conversation id |
| Answer with a content coding | 502. The gate asks the runtime for an answer without compression |
| Batch array, a message member other than `messageId`, `contextId`, `taskId`, `role`, `parts`, `metadata`, `extensions`, `referenceTaskIds`, a second spelling of the member (`contextId`, `context_id`, other case), a member name that is not ASCII (top, `params`, `message`), a body that is not the expected shape, or a `Content-Encoding` | 403, reason `context` |
| REST message larger than `A2A_GATE_SNIFF_BYTES`, or a REST body that is not a message | 413, or 403 `context` |
| Methods other than the two that carry a message | Passed as they are. Task ids are not bound: for a caller allowed a task method or `taskIds`, isolation between callers rests on the runtime (ADR 0006 Amendment 3, step 7) |
| Rule that lists a method name outside the supported list | The rules do not parse (`SendMessage`, `SendStreamingMessage`, `GetTask`, `ListTasks`, `CancelTask`, `SubscribeToTask`, the four `...TaskPushNotificationConfig` names, `GetExtendedAgentCard`) |
| Event callers | Not changed |
| No key file | One replica: a random key for the process (conversations do not continue after a restart). More than one replica (chart default `requireKey: auto`): the gate refuses to start and names the Secret |
| Audit | `context_id` is the id the client sent, `session_id` the id the runtime holds |
| `requireKey: auto` | Follows the rendered replica count; a later `kubectl scale` or an autoscaler is not covered: set `requireKey: true` there |

Callers with a fixed user id share one conversation space per caller. Rotating the key ends conversations in progress, and two keys are live during a rolling restart. A conversation that existed before the upgrade does not continue. Not proven on a cluster.

## Container agents (bring your own agent)

An agent that runs as its own container is listed in a routes file that the controller writes: `{"container": ["<namespace>/<name>", ...]}`, nothing else, at most 1000 entries and 256 KiB. The gate rereads the file every 10 s. For a listed agent the gate builds the upstream itself, `http://<name>.<A2A_GATE_WORKLOAD_NAMESPACE>.svc.cluster.local:<port>`, so the list cannot point the gate at another host. The caller rules, the method rule and the audit line are the same as for any agent. JSON-RPC goes to `POST /` on the agent, `message:send` and `message:stream` to `POST /message:send` and `/message:stream`, and the card to `GET /.well-known/agent-card.json`.

The gate rewrites the card of a listed agent (at most 64 KiB, else 502): `supportedInterfaces` becomes the gate's own `JSONRPC` and `HTTP+JSON` entries with `url` `<A2A_GATE_PUBLIC_URL>/agents/<namespace>/<name>`, and `securitySchemes`, `security`, `securityRequirements`, `url`, `preferredTransport` and `additionalInterfaces` are dropped. A missing or bad routes file at start leaves the list empty, so nothing is routed to the workload namespace. A bad update keeps the last good list. Details: [services/a2a-gate/README.md](https://github.com/openagentix/openagentix/blob/main/services/a2a-gate/README.md) and [Bring your own agent](../features/bring-your-own-agent.md).

## Caller rules

The rules are a JSON file, rendered by the chart from its values and mounted from a ConfigMap (`a2a-gate-rules`). It holds no secret. The gate reads it once, at start. A change of the rules replaces the pod. Unknown fields are an error, so a typo cannot loosen a rule.

### Fields of one caller

| Field | Type | Required | Meaning |
|---|---|---|---|
| `name` | string | yes | Letters, digits, `.`, `_`, `-`. At most 63 characters, must start with a letter or digit. Unique |
| `serviceAccount` | object | one of two | `namespace` and `name` of the Kubernetes ServiceAccount whose projected token the caller uses. Each ServiceAccount belongs to one caller |
| `key` | boolean | one of two | `true`: the caller uses a static key. The SHA-256 is in the keys Secret, in a file named like the caller |
| `agents` | array of string | yes, not empty | Each is `namespace/name` in the rules file |
| `userId` | object | yes | Exactly one of `exact`, `prefix`, `fixed` |
| `methods` | array of string | no | The A2A methods the caller may use. Not empty if given. No duplicates. Default: `SendMessage`, `SendStreamingMessage` |
| `memory` | boolean | no | Default `false`. `true` allows the two MemoryService calls |

Set exactly one of `serviceAccount` and `key`.

### User id rules

| Rule | Caller sends | Gate does |
|---|---|---|
| `exact: "ci:smoke"` | Nothing, or exactly that value | Uses that value. Another value: 403 `user_id` |
| `prefix: "ci:"` | A value that starts with the prefix and has something after it | Uses the value. Nothing, or no match: 403 `user_id` |
| `fixed: "ci:smoke"` | Anything | Ignores what was sent. Always uses that value |

For all rules: two `X-User-Id` headers are refused (except with `fixed`), and a value over 256 bytes or with control characters is refused. A rule value follows the same limit. For the agent card route, no user is needed. The gate sets one only for `exact` and `fixed`.

kagent keys sessions and long-term memory by the user id. So the user id decides whose memory an agent reads.

### Valid example: your own caller (chart values)

```yaml
governance:
  a2a:
    enabled: true
    callers:
      - name: ci-smoke
        serviceAccount: {namespace: ci, name: smoke}
        agents: [assistant]
        userId: {exact: "ci:smoke"}
        methods: [SendMessage, SendStreamingMessage]
        memory: false
networkPolicy:
  extraA2ACallers:
    - namespace: ci
```

Notes for the chart:

- In `callers[].agents` a bare name must be in the chart's `agents[]` list. The chart turns it into `<kagent namespace>/<name>`. A value with `/` is used as it is.
- The name must not be `bridge`, and must not start with `schedule-` or `kourier-`. The chart makes those callers itself.
- `callers[]` entries need `serviceAccount`. The chart does not render a `key` caller from values. Key callers are made only for Agent Kourier bindings.
- Every namespace in `networkPolicy.extraA2ACallers` needs a matching `callers[]` entry, or the render fails.
- Without `networkPolicy.extraA2ACallers`, the NetworkPolicy of the gate does not admit your pod.

The chart renders this rules JSON for the example:

```json
{
  "callers": [
    {
      "name": "ci-smoke",
      "serviceAccount": {"namespace": "ci", "name": "smoke"},
      "agents": ["kagent/assistant"],
      "userId": {"exact": "ci:smoke"},
      "methods": ["SendMessage", "SendStreamingMessage"]
    }
  ]
}
```

Make a token for it:

```sh
kubectl create token smoke -n ci --audience openagentix-a2a
```

### Callers the chart makes for you

| Caller | When | Auth | Agents | User id rule |
|---|---|---|---|---|
| `bridge` | `bridge.enabled` | ServiceAccount `<bridge namespace>/telegram-bridge` | the bridge agent | `prefix`: `bridge.userIdPrefix`, default `telegram:`. Gets `memory: true` when `bridge.memoryCommands` is on |
| `schedule-<name>` | each entry in `schedules` | ServiceAccount `<scheduling namespace>/schedule-<name>` | the schedule's agent | `exact`: the schedule's `userId`, default `schedule:<name>` |
| `kourier-<name>` | each Kourier binding (`channels.kourier.enabled`) | static key | the binding's agent | `fixed`: the binding's `userId`, default `kourier:<name>` |

### Memory calls

A caller with `memory: true` may call two RPCs of kagent's MemoryService over binary gRPC-Web, and nothing else of any gRPC service.

| Item | Rule |
|---|---|
| Paths | `POST /kagent.runtime.v1.MemoryService/List` and `POST /kagent.runtime.v1.MemoryService/Delete` |
| Content type | `application/grpc-web` or `application/grpc-web+proto` |
| Not allowed | native gRPC, base64 text mode, compression (`Grpc-Encoding` other than `identity`), `Search`, `AddSession`, `AddSessionBatch` and every other RPC |
| Which user | Not in the message. The gate sets `X-User-Id` from the rule, as for A2A |
| Body | One frame, at most 600 bytes of message. It must hold exactly one string field, number 1 (`agent_name`), and nothing else. The agent must be one the rule lists |
| Without `memory: true` | 403, reason `memory` |

## Event callers

A caller rule may have an optional `event` block (ADR 0027), for a system of record that starts one agent run for one of its records. Such a caller sends `SendMessage` only, as one short text that matches the operator's pattern (an identifier, never free text), on the JSON-RPC route, to a built-in agent. The gate parses the message strictly, builds its own body and request headers, asks the runtime to return at once (`returnImmediately: true`), answers with the task id and state only, and limits the caller's rate and open calls.

| Member | Rule |
|---|---|
| `event.text` | Required, at most 256 characters. A space may only be fixed text (not under a repeat or an optional), at most 3 spaces, and at most 2 character classes that hold a letter (a class of the two cases of one letter, as in `[Ww]`, is accepted). The gate anchors it as `^(?:pattern)$` and refuses to start unless it has only: literals from `A-Z a-z 0-9 _ . : -` and the space; non-negated classes inside `[A-Za-z0-9_.:-]`; `{n}`, `{n,m}` (`m` at most 64) and `?`; concatenation; groups. Refused: alternation, `*`, `+`, `{n,}`, `.`, escape classes, negated classes, flags, `^`, `$`, and a pattern that matches the empty text. The message text must be printable ASCII and at most 1024 bytes |
| `event.rate.perMinute`, `event.rate.burst` | Required. 1 to 600 and 1 to 60. A token bucket per caller and per gate replica |
| `event.maxInFlight` | Required. 1 to 32. Open calls of this caller at the gate |
| the rest of the rule | ServiceAccount only; no `methods`, `memory` or `key`; `userId` must be `fixed` and no other rule may equal or cover it; at most 16 event callers |

Allowed keys in the message: `jsonrpc`, `id`, `method`, `params` at the top; `message` in `params`; `messageId`, `role`, `parts` in the message; one part with one key, `text`. A repeated key, a key that differs only in case, any other key, and a `Content-Encoding` header are 403 with reason `message_shape`. The `id` is an int64 or a string of 1 to 128 characters of `A-Za-z0-9._:-`. The request the runtime gets has the message id `<caller>:<messageId>:<16 hex of the SHA-256 of the text>` and only these headers: `Content-Type`, `A2A-Version`, a well-formed `Traceparent`, and `X-User-Id` (never `Tracestate`). The rate and the open calls are checked before the body is read: over the rate is 429 `rate`, over `maxInFlight` is 429 `caller_busy`, whatever the body is. The sender's answer is `{"jsonrpc":"2.0","id":<id>,"result":{"id":"<task id>","status":{"state":"<state>"}}}`; a runtime error is its code with the message `refused` and the status 502. The limits are per process: N replicas multiply them and a restart refills the buckets.

## Audit line

The gate writes one JSON line to standard output for each request (not for `/healthz` and `/readyz`). The log message is `audit`. It never holds message text.

| Field | Type | Meaning |
|---|---|---|
| `time`, `level`, `msg` | string | Standard log fields. `msg` is `audit` |
| `caller` | string | The caller name. Empty when the caller was not identified |
| `agent` | string | `namespace/name`. Empty when the request did not name an agent |
| `user_id` | string | A keyed hash by default: `h:` and 16 hex digits of HMAC-SHA-256 under the key in `A2A_GATE_AUDIT_KEY_FILE` (ADR 0006 Amendment 2). The same key on every replica gives the same hash for the same user. With `A2A_GATE_AUDIT_USER_ID=raw`, the id itself. The id the caller claims is recorded only after the caller is identified, and is cut to 128 bytes. For an allowed request it is the id the gate sent on |
| `context_id` | string | The `contextId` the client sees (the one it sent; for a message that had none, the one in the answer). Empty for a method that carries no message, or when the answer carries none. `invalid` when it is not a plain id (1 to 128 of letters, digits, `.`, `_`, `:`, `-`) |
| `session_id` | string | The id the runtime holds for that conversation, for joining with its traces. Only for a message |
| `user_key` | string | The short, non-secret id of the key that made `user_id` (8 hex digits), or `ephemeral` when the gate has no key file and uses a random key for its process. Lines with the same `user_key` can be joined. Not written in `raw` mode or when `user_id` is empty |
| `trace_id` | string | From `Traceparent`. Empty when absent or not valid |
| `status` | integer | The HTTP status sent |
| `duration_ms` | integer | Time taken, in milliseconds |
| `method` | string | The HTTP method |
| `rpc` | string | Only on POST. The A2A method, for example `SendMessage`. `unknown` when it could not be found. `invalid` when it does not look like a method name. For memory calls: `MemoryService/List` or `MemoryService/Delete` |
| `reason` | string | Only on a refusal or failure. See the reason table |
| `access` | string | Only when an `AgentAccess` resource allowed the request: `namespace/name` of the rule (ADR 0016). For a rule of the console's Playground the `caller` stays `console`; for any other resource caller it is `serviceaccount:<namespace>/<name>`. Never present for a chart rule |
| `event_id` | string | Only for a caller with an `event` block (ADR 0027). The `messageId` the caller sent, once the message shape check passed; `invalid` before that. Never the message text and never the message id the gate forwards |

The audit user id is a hash so that the log does not hold personal ids. The hash changes when the pod restarts.

## Status codes and reasons

The body of an error is `{"error":"<text>"}`, with `Content-Type: application/json`. The text is only one of the words below. The `reason` word is written in the audit line and is not in the body.

| Status | `error` text | Audit `reason` | When |
|---|---|---|---|
| 401 | `unauthorized` | `no_token` | No `Authorization` header, more than one, not `Bearer`, or empty token |
| 401 | `unauthorized` | `bad_token` | A key that matches no hash, a token that is not a valid projected token (wrong audience, no `iss`, expired), or one that TokenReview refuses. Also a token over 8 KiB |
| 403 | `forbidden` | `unknown_caller` | The token is valid, but no rule names that ServiceAccount or key |
| 403 | `forbidden` | `path` | Not an allowed route or method, a bad path, or an `Upgrade` header |
| 403 | `forbidden` | `grpc` | gRPC or gRPC-Web on an A2A route, or a bad memory call content type or encoding |
| 403 | `forbidden` | `agent` | The agent is not in the caller's `agents` |
| 403 | `forbidden` | `user_id` | The user id rule refuses the `X-User-Id` |
| 403 | `forbidden` | `method` | The A2A method is not in the caller's list, or the method cannot be found |
| 403 | `forbidden` | `context` | A message whose conversation id or shape cannot be bound (see Conversation ids) |
| 403 | `forbidden` | `task` | A message carries `taskId` or `referenceTaskIds` and the caller's rule has no `taskIds: true` |
| 403 | `forbidden` | `memory` | A memory call from a caller without `memory: true` |
| 403 | `forbidden` | `frame` | A memory call whose frame is not exactly one valid `agent_name` |
| 403 | `forbidden` | `message_shape` | An event caller's message is not exactly the allowed shape (a key that is not allowed, a repeated key, a case variant, a text that does not match the rule's pattern, more than one part, a `configuration`, a `contextId`), the body does not fit in `A2A_GATE_SNIFF_BYTES`, or the request has a `Content-Encoding` header. The answer names no part of the body |
| 408 | `request timeout` | `body_timeout` | The start of the body did not arrive within 10 seconds. The connection is closed |
| 413 | `request too large` | `body_too_large` | Body over `A2A_GATE_MAX_BODY`, or a memory call body over 605 bytes |
| 431 | none (plain text from Go) | none | Header block over 16 KiB |
| 429 | `too many requests` | `rate` | An event caller is over its token bucket (`event.rate`). Answered before the body is read. Header `Retry-After` in whole seconds |
| 429 | `too many requests` | `caller_busy` | An event caller has `event.maxInFlight` calls open, or a plain caller has its `maxInFlight` (default: three quarters of `A2A_GATE_MAX_INFLIGHT`, rounded up) requests open in this replica. Answered before the body is read. Header `Retry-After: 1` |
| 502 | `bad gateway` | `upstream` | The controller did not answer; or, for an event caller, its answer could not be read or was over 1 MiB |
| 503 | `service unavailable` | `auth_unavailable` | The token check could not run (TokenReview failed, or too many checks at once) |
| 503 | `service unavailable` | `busy` | `A2A_GATE_MAX_INFLIGHT` requests are in progress. Header `Retry-After: 1` |

A 401 also has the header `WWW-Authenticate: Bearer realm="a2a-gate"`. Otherwise the status and body come from the agent.

## Limits

| Limit | Value | Setting |
|---|---|---|
| Header block | 16 KiB (431) | fixed |
| Header read | 10 s | fixed |
| Body start must arrive | 10 s (408) | fixed |
| Idle connection | 120 s | fixed |
| Write timeout | none, so a stream can run for minutes | fixed |
| Body read for method and conversation id (a message must fit whole) | 64 KiB, at most 256 KiB (413 beyond it for a message) | `A2A_GATE_SNIFF_BYTES` |
| Largest request body | 8 MiB (413) | `A2A_GATE_MAX_BODY` |
| Requests at once | 128 (503 `busy`) | `A2A_GATE_MAX_INFLIGHT`, 1 to 10000. Chart: `governance.a2a.maxInFlight` |
| Requests at once of one plain caller, per replica | three quarters of the line above, rounded up (429 `caller_busy`) | `maxInFlight` in the caller rule, 1 to 1024; in the chart, `maxInFlight` of an entry of `governance.a2a.callers`. Two callers together can still fill the shared pool, and the cap is per replica |
| Bearer value | 8 KiB | fixed |
| TokenReview cache | 30 s for a good answer, 5 s for a refusal | fixed |
| TokenReview calls at once | at most 8, one for each token at a time | fixed |
| Key hash files | read again at most every 10 s | fixed |
| User id | 256 bytes | fixed |
| Memory call frame | 600 bytes | fixed |
| Health probes | do not count in the request limit | fixed |

## Environment variables

| Variable | Default | Meaning |
|---|---|---|
| `A2A_GATE_UPSTREAM` | none, required | The controller, for example `http://kagent-controller.kagent.svc.cluster.local:8083` |
| `A2A_GATE_RULES` | none, required | Path of the rules JSON |
| `A2A_GATE_KEYS_DIR` | `/etc/a2a-gate/keys` | The key hashes, one file for each caller. Each file holds a SHA-256 as 64 hex characters |
| `A2A_GATE_AUDIENCE` | `openagentix-a2a` | The audience a projected token must carry |
| `A2A_GATE_AUDIT_USER_ID` | `hash` | `hash` or `raw` |
| `A2A_GATE_AUDIT_KEY_FILE` | empty | Path of the key of the user id hash, at least 32 bytes (a trailing newline is cut). A file that is there but too short stops the gate. Missing file or empty setting: a warning and a random key for this process (`user_key` is `ephemeral`). The chart sets it to `/etc/a2a-gate/audit-key/key` in hash mode |
| `A2A_GATE_SNIFF_BYTES` | `65536` | Body bytes the gate reads whole, to find the method and to bind the conversation id of a message (larger: 413). The largest request window the gate accepts is 256 KiB (262144); the default stays 64 KiB. 1 to 262144 |
| `A2A_GATE_AUDIT_KEY_SECRET`, `A2A_GATE_NAMESPACE` | `a2a-gate-audit-key`, empty | Only name the Secret and its namespace in the message of a refusal to start. The chart sets both |
| `A2A_GATE_AUDIT_KEY_REQUIRED` | `false` | `true` or `false`. With `true` the gate refuses to start when the key file is missing or not set, in `hash` and in `raw` mode. The chart sets it from `governance.a2a.audit.requireKey` (`auto`: true when the gate has more than one replica) |
| `A2A_GATE_MAX_BODY` | `8388608` | Largest request body in bytes |
| `A2A_GATE_MAX_INFLIGHT` | `128` | Requests handled at once |
| `A2A_GATE_ADDR` | `:8080` | Listen address |
| `A2A_GATE_LOG_LEVEL` | `info` | Log level of the process log (not the audit line) |
| `A2A_GATE_ROUTES_FILE` | empty | Path of the routes file the controller writes. Empty: container agents are off and the gate acts as without them |
| `A2A_GATE_WORKLOAD_NAMESPACE` | none, required with the routes file | A DNS label: the namespace the container agents run in |
| `A2A_GATE_WORKLOAD_PORT` | `8080` | Port of the container agents. 1 to 65535 |
| `A2A_GATE_ACCESS_DIR` | empty | Directory of the access list that the controller writes, one file per grant (ADR 0016). Empty: `AgentAccess` is off and the gate acts as without it. Every replica checks the version of the mount every `A2A_GATE_ACCESS_POLL` (2 s) and reads it when it changed; the kubelet refreshes the mount on its own sync, so a change is in force on every replica within 120 s on default kubelet settings. Also needs `A2A_GATE_ACCESS_ALLOWED_METHODS` (the methods a grant of a plain caller may list; none when empty) |
| `A2A_GATE_ACCESS_AGENTS_NAMESPACE` | none, required with the access directory | A DNS label: the one namespace whose agents a grant may name |
| `A2A_GATE_ACCESS_CALLER_NAMESPACES` | empty | Comma separated namespaces whose ServiceAccounts a grant may name |
| `A2A_GATE_ACCESS_CHART_GRANTEES` | empty | Comma separated names of chart callers that also take grants for agents their chart rule does not name (the console). Each must be a chart caller with a ServiceAccount |
| `A2A_GATE_PUBLIC_URL` | none, required with the routes file | The address clients use for the gate, an `http` or `https` URL without credentials, query or fragment. Used in rewritten agent cards |

When `controlPlane.containerAgents.enabled` is true the chart also sets `A2A_GATE_ROUTES_FILE`, `A2A_GATE_WORKLOAD_NAMESPACE` (`controlPlane.containerAgents.namespace`) and `A2A_GATE_PUBLIC_URL` (`controlPlane.containerAgents.publicUrl`, default the gate's Service URL). It has no value for `A2A_GATE_WORKLOAD_PORT`.

The chart sets `A2A_GATE_ADDR`, `A2A_GATE_UPSTREAM`, `A2A_GATE_AUDIENCE`, `A2A_GATE_RULES`, `A2A_GATE_KEYS_DIR`, `A2A_GATE_AUDIT_USER_ID`, `A2A_GATE_AUDIT_KEY_FILE` (hash mode) and `A2A_GATE_MAX_INFLIGHT`. It has no value for `A2A_GATE_SNIFF_BYTES`, `A2A_GATE_MAX_BODY` or `A2A_GATE_LOG_LEVEL`.

## What is off by default

| Item | Status | How to turn on |
|---|---|---|
| The gate itself | **available but off by default** | `governance.a2a.enabled: true`. Needs `kagent.enabled: true` |
| Caller rules for your own services | **available but off by default** | `governance.a2a.callers[]` and `networkPolicy.extraA2ACallers` |
| Caller rules as resources | **available but off by default** | `controlPlane.agentAccess.enabled: true`, then an [`AgentAccess`](./agentaccess.md) per caller. Chart rules keep working and win |
| Memory calls | **available but off by default** | `memory: true` in a caller rule. For the bridge: `bridge.memoryCommands: true` |
| Raw user ids in the audit line | **available but off by default** | `governance.a2a.audit.userId: raw` |
| Static key callers made from your own values | **reserved (designed, not built)** | The rules format has `key: true`, but the chart makes key callers only for Agent Kourier bindings |
| Per-method or per-agent rate limits | **reserved (designed, not built)** | There is only the global `maxInFlight` limit |

Chart values of `governance.a2a`:

| Value | Default | Meaning |
|---|---|---|
| `enabled` | `false` | Render the gate |
| `namespace` | `openagentix-gateway` | Where the gate runs |
| `image` | `openagentix/a2a-gate`, tag `dev` | Image |
| `audience` | `openagentix-a2a` | Token audience |
| `keysSecret` | `a2a-gate-keys` | Secret with the key hashes. Optional: the gate starts without it |
| `maxInFlight` | `128` | Requests at once |
| `audit.userId` | `hash` | `hash` or `raw` |
| `callers` | `[]` | Your own callers |
| `resources` | requests 10m CPU and 24Mi, limits 250m CPU and 64Mi | Pod resources |

With the gate on, the controller's port 8083 admits only the gate and a few system pods. The gate has the cluster role `system:auth-delegator`, for TokenReview. It runs as user 65532 with a read-only root filesystem and no capabilities.
