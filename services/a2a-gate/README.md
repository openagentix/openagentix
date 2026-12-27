# a2a-gate

A small authenticating reverse proxy in front of the kagent controller's A2A port (8083). It is off by default
and is switched on with the chart value `governance.a2a.enabled`. Why it exists, and what it does and does not
protect: `docs/decisions/0006-governance.md` (Question 1) and `docs/diary/features/security.md`.

`GET /healthz` and `GET /readyz` (also `HEAD`) answer `ok` with no token and are not audited. Every other path goes
through the steps below.

What it does for each request:

1. Reads `Authorization: Bearer <token>`. Two kinds of token are accepted:
   - a projected ServiceAccount token with the audience `openagentix-a2a`, checked with a Kubernetes
     TokenReview (a positive answer is cached for 30 seconds, a refusal for 5);
   - a static key. Its SHA-256 (64 hex characters) is compared with the files in the mounted keys Secret; the
     file name is the caller name. Agent Kourier sends the key as the Binding's `identity.tokenSecretRef`.
2. Finds the caller's rule in the rules file (JSON, rendered by the chart, holds no secret): the agents the
   caller may reach (`namespace/name`) and the user ids it may assert (`exact`, `prefix` or `fixed`).
3. Passes only these routes, for an allowed agent, and answers 403 for everything else (gRPC and gRPC-Web
   included, content type `application/grpc*`, except the two memory RPCs below for a caller with `memory: true`):
   - `POST /agents/<ns>/<name>` (JSON-RPC) and `POST /agents/<ns>/<name>/message:send` and `.../message:stream` (also with
     a `v1/` segment before `message:`);
   - `GET /agents/<ns>/<name>/.well-known/agent-card.json` (and `agent.json`).

   `<ns>` and `<name>` are Kubernetes names (lowercase letters, digits, `-` and `.`, at most 253 characters). A path with
   `//`, `%` or `\`, or a request with an `Upgrade` header, is 403 `path`. A listed container agent (see below) uses the
   same routes.

   **Methods.** A caller may use only the JSON-RPC methods in its rule (`methods`; without it
   `SendMessage` and `SendStreamingMessage`). The chart sets what its own callers really send: the bridge and each
   schedule `SendMessage`; a Kourier binding `SendMessage`, `SendStreamingMessage`, `GetTask`, `SubscribeToTask` and
   `CancelTask`. A method outside the list gets 403 with `reason: method`. The two REST routes count as
   `SendMessage` and `SendStreamingMessage`. The method is read from the body, so on the JSON-RPC route the **whole
   body must fit in `A2A_GATE_SNIFF_BYTES`** (64 KiB by default, at most 256 KiB) and must be one JSON object with
   exactly one `method` string (names compared without case, as the agent side does, so duplicates cannot hide one).
   If the method cannot be determined (a larger body, a batch, no or two `method` members, text that is not JSON,
   data after the object) the gate **fails closed**: 403, `reason: method`, and nothing reaches the agent.
   The audit field `rpc` carries the method.
   **Memory RPCs (opt-in per caller).** A caller whose rule has `memory: true` may also call two RPCs of kagent's
   `MemoryService` over binary gRPC-Web, and nothing else of any gRPC service: `POST /kagent.runtime.v1.MemoryService/List` and
   `POST /kagent.runtime.v1.MemoryService/Delete` (content type `application/grpc-web` or `application/grpc-web+proto`; no native
   gRPC, no base64 text mode, no compression). Every other path, method, content type and RPC stays 403, `Search`, `AddSession` and
   `AddSessionBatch` included. Which user is meant is **not in the message**: kagent takes it from the authenticated principal, which in
   `trusted-proxy` mode is the `sub` claim of the one identity token (kagent `go/core/internal/service/memory/service.go` `managementScope`). The gate therefore
   sends an identity token from the caller's rule exactly as for A2A (a user id outside
   the rule gets 403, `reason: user_id`). The message holds only `agent_name`; the gate reads the one frame (at most 600 bytes, within the sniff
   timeout), requires exactly one string field number 1 and nothing else (a second, repeated or unknown field, a trailer or compressed
   frame, a wrong length, bytes after the frame, invalid UTF-8 are all refused with `reason: frame`), requires the agent to be one the rule allows
   (`reason: agent`), and forwards exactly the bytes it verified. The audit line has `rpc` = `MemoryService/List` or `MemoryService/Delete`, the agent, the
   hashed user id and never any content. Without `memory: true`: 403, `reason: memory`.
   **Conversation ids (ADR 0006 Amendment 3).** The runtime accepts a UUID that it made and nothing else, so the gate does not make ids. For a message (`SendMessage`, `SendStreamingMessage`) of a plain caller the gate reads the whole body (it must fit in `A2A_GATE_SNIFF_BYTES`; a larger REST message is 413), deciphers the `contextId` of the request with AES-128 under a key derived from the key file of the audit hash, the caller and the user id, and sends the runtime that value. The id of the turn is enciphered the same way in the `contextId` members of the answer envelope (the task, the status message, the history) as the answer or the stream passes: same length, in place, nothing held. Other `contextId` values in an answer pass as they came. So every replica with the key file shows the same id for a conversation, a conversation continues on any replica, and the gate keeps no state. The id of another caller or user deciphers to a value that no conversation has. A message with no `contextId` is forwarded without one: the runtime starts the conversation. An id that is not a canonical UUID, a body that is not the expected shape, two spellings of one member, a member name that is not ASCII or a `Content-Encoding` is 403 with `reason: context`. A message that carries `taskId` or `referenceTaskIds` is 403 (`reason: task`) unless the caller's rule sets `taskIds: true`. Task ids are not changed: a caller whose rule allows `GetTask`, `CancelTask` or `SubscribeToTask` relies on the runtime for that. A rule may list only the supported method names (see the reference page); others do not parse. Event callers are not changed. The audit field `session_id` is the id the runtime holds. With more than one replica (the chart default) and no key file the gate refuses to start; the error names the Secret and the create command. With one replica it uses a random key per process.
4. Removes `Authorization`, `Cookie`, `X-User-Id`, `X-Agent-Name`, `X-Share-Token`, `Baggage`, the `X-Forwarded-*`
   headers and the whole query string, then sends the controller one `Authorization: Bearer` identity token whose `sub` is the user id from the rule (ADR 0006
   Amendment 6; `identity.go`: unsigned, issuer `openagentix`, no `exp`; a request with no user, such as the agent card, gets the user `a2a-gate`) and no `X-User-Id`. The controller runs in
   `trusted-proxy` mode, reads the user from that token only, and never sees a caller credential. A request to a container agent (bring your own agent) still carries `X-User-Id`,
   because that workload is not the runtime.
5. Streams the response with an immediate flush (SSE).
6. Writes one JSON audit line to stdout: `time`, `caller`, `agent`, `user_id`, `context_id`, `trace_id`, `status`,
   `duration_ms`, `method` (HTTP), `rpc` (JSON-RPC method, only when there is one) and, for a refusal or failure, `reason`. The user id the caller claims is
   recorded only after the caller is authenticated, and cut to 128 bytes. `user_id` is a keyed hash by default (`h:` and 16 hex
   digits of HMAC-SHA-256 under the key in `A2A_GATE_AUDIT_KEY_FILE`, ADR 0006 Amendment 2) and `user_key` is the short, non-secret id of that key: lines with
   the same `user_key` can be joined, across replicas and restarts. A key file that is there but shorter than 32 bytes stops the gate. With no file the gate warns and
   uses a random key per process (`user_key` is `ephemeral`: not joinable across pods); with `A2A_GATE_AUDIT_KEY_REQUIRED=true` it refuses to start instead (the chart sets it by default when the gate has more than one replica: `governance.a2a.audit.requireKey: auto`; the same key keys the conversation ids). A Secret created after the pods started needs a rollout restart. Anyone who can read the key can recover low-entropy ids (chat ids) by trying candidates. The chart mounts the Secret `a2a-gate-audit-key` that `install.sh` makes (only when
   absent). To rotate: replace the Secret value, then `kubectl rollout restart deploy/a2a-gate -n openagentix-gateway`; lines before and after cannot be joined, and `user_key`
   shows which side a line is on. The key is read once at start. `A2A_GATE_AUDIT_USER_ID=raw` logs the id itself. The gate reads at
   most `A2A_GATE_SNIFF_BYTES` of a request body and never logs or keeps it.

**Retries and `messageId`.** The gate does not retry a request and does not remember one. A caller that sends a message again after a cut connection (a timeout, or a gate pod that stopped) can make the agent run the turn twice, unless it sends the same `messageId` again. A plain caller's `messageId` goes to the runtime as it was sent. On the pinned runtime (kagent 1.1.1) the check is per user id, and `hack/ci/msgid-scope.sh` proves it against the runtime itself, with the stub model and not through the gate: the same `messageId` with the same text returns the first task and starts no new turn; the same `messageId` with another text is refused with JSON-RPC error -32600; the same `messageId` from another user id is a separate turn. So a caller that retries reuses its `messageId`, and sends a new one only when it means a new turn.

## Settings (environment)

| Variable | Default | Meaning |
|---|---|---|
| `A2A_GATE_UPSTREAM` | required | the controller, `http://kagent-controller.kagent.svc.cluster.local:8083` |
| `A2A_GATE_RULES` | required | path of the rules JSON |
| `A2A_GATE_KEYS_DIR` | `/etc/a2a-gate/keys` | the key hashes (one file per caller) |
| `A2A_GATE_AUDIENCE` | `openagentix-a2a` | audience projected tokens must carry |
| `A2A_GATE_AUDIT_USER_ID` | `hash` | `hash` or `raw` |
| `A2A_GATE_SNIFF_BYTES` | `65536` | body bytes the gate reads whole to bind ids (at most 256 KiB); a larger body is 413 |
| `A2A_GATE_MAX_BODY` | `8388608` | largest request body (REST routes; JSON-RPC bodies are limited by the line above) |
| `A2A_GATE_MAX_INFLIGHT` | `128` | requests handled at once; the next gets 503 with `Retry-After` and `reason: busy` |
| `A2A_GATE_ADDR` | `:8080` | listen address |
| `A2A_GATE_LOG_LEVEL` | `info` | level of the process log (not the audit line) |
| `A2A_GATE_ROUTES_FILE` | empty | path of the controller-written routes file; empty switches "bring your own agent" off and the gate behaves exactly as before |
| `A2A_GATE_ACCESS_DIR` | empty | directory of the controller-written access list of `AgentAccess` resources (ADR 0016), one file per grant. The mount is checked every `A2A_GATE_ACCESS_POLL` (default 2 s, 200 ms to 60 s) and read when its version changed; the kubelet refreshes the mount on its own sync, so a change is in force on every replica within 120 s on default kubelet settings. `A2A_GATE_ACCESS_ALLOWED_METHODS` lists the methods a grant of a plain caller may use (none when empty); a user id of a grant starts with `access:<namespace>:<serviceaccount>:`. Empty: resource grants are off and the gate behaves exactly as before. The list is read strictly and checked again here (key and value shapes, caller and agent namespaces, a repeated identity and agent, overlapping user id rules, at most 500 entries and 512 KiB); a list that is refused, or a missing directory, means **no** resource grants (never the old list), and the chart callers keep working. A chart rule that names a ServiceAccount always wins. The audit line gets `access` (`namespace/name` of the rule) for such a request. Package `internal/access` |
| `A2A_GATE_ACCESS_AGENTS_NAMESPACE` | required with the access directory | DNS label of the one namespace whose agents a grant may name |
| `A2A_GATE_ACCESS_CALLER_NAMESPACES` | empty | comma separated namespaces whose ServiceAccounts a grant may name |
| `A2A_GATE_ACCESS_CHART_GRANTEES` | empty | comma separated names of chart callers that also take grants for agents their chart rule does not name (the console's Playground); each must be a chart caller with a ServiceAccount, no key, no memory, no event block. A grant for one must repeat its user id rule and stay within its methods |
| `A2A_GATE_WORKLOAD_NAMESPACE` | required with the routes file | DNS label of the namespace container agents run in |
| `A2A_GATE_WORKLOAD_PORT` | `8080` | port of those agents |
| `A2A_GATE_PUBLIC_URL` | required with the routes file | address clients use for the gate (`https://a2a.example.com`); used in rewritten agent cards |

## Refusals

The body of an error is `{"error":"<text>"}`; the `reason` is only in the audit line. A 401 carries
`WWW-Authenticate: Bearer realm="a2a-gate"`.

| Status | `reason` | When |
|---|---|---|
| 401 | `no_token`, `bad_token` | no, more than one, or an invalid bearer value |
| 403 | `unknown_caller`, `agent`, `user_id`, `method` | no rule for the caller, agent or user id outside the rule, method not allowed or not found |
| 403 | `path`, `grpc`, `memory`, `frame` | route not allowed, gRPC on an A2A route, memory RPC without `memory: true`, bad memory frame |
| 403 | `message_shape` | an event caller's message is not exactly the shape its rule allows, or the request has `Content-Encoding` |
| 429 | `rate`, `caller_busy` | an event caller is over its rate, or has `maxInFlight` calls open (`Retry-After` is set) |
| 408 | `body_timeout` | the start of the body did not arrive in 10 s |
| 413 | `body_too_large` | body over `A2A_GATE_MAX_BODY` (a memory call over 605 bytes) |
| 502 | `upstream` | the controller (or the container agent) did not answer |
| 503 | `auth_unavailable`, `busy` | TokenReview could not run; `A2A_GATE_MAX_INFLIGHT` reached |

The full table, with the exact texts, is in the [A2A gate reference](../../docs/diary/reference/a2a-gate.md).

## Bring your own A2A agent (container agents)

An agent that runs as its own container (not in kagent) is listed in the routes file. The **controller** writes it; the
gate only reads it. The chart mounts the ConfigMap as a **directory** (not `subPath`), because the kubelet updates a
directory mount in place and never updates a `subPath` mount; `A2A_GATE_ROUTES_FILE` points at the file inside it.

```json
{"container": ["kagent/echo-go", "kagent/other"]}
```

That member and nothing else. Parsing is strict: any other or repeated key, a wrong type, an entry that is not
`<namespace>/<name>` with both parts lowercase DNS labels (1-63 characters, `a-z0-9-`, no dots), a duplicate entry,
more than 1000 entries, a file over 256 KiB, or data after the object rejects the whole file.

- **No host in the list.** For a listed agent the gate builds the upstream itself:
  `http://<name>.<A2A_GATE_WORKLOAD_NAMESPACE>.svc.cluster.local:<port>`. The list chooses only *which* agent goes to
  the workload namespace; whoever can write it cannot point the gate at another host. Agents not listed go to
  `A2A_GATE_UPSTREAM` exactly as before.
- **Paths.** JSON-RPC `POST /agents/<ns>/<name>` goes to `POST /` on the agent; `message:send` and `message:stream`
  (with or without the `v1/` alias) go to `POST /message:send` and `/message:stream`; the card path goes to
  `GET /.well-known/agent-card.json`. The query is wiped and headers are stripped as for any agent.
- **Callers.** Rules are unchanged: a caller needs the agent in its `agents` list, and the agent receives the
  resolved `X-User-Id` (information, not proof).
- **Reload.** The file is checked every 10 s and swapped atomically when its content changes. No restart.
- **Fail closed.** Missing or malformed at start: the feature stays on with an empty list, so a listed agent is not
  routed to the workload namespace; it goes to the kagent upstream like an unlisted one (a 404 there). The gate does
  not refuse to start, because that would take every kagent agent down for one bad file, and an empty list can never
  add a route. A malformed update keeps the last good list and logs one line (the reason, never the file content).
  The rule: a malformed list never adds a route. A *valid* list that no longer names an agent removes its route.
- **Agent card.** The card of a listed agent is parsed (at most 64 KiB; it must be one JSON object, else
  `502 {"error":"agent card ..."}`). `supportedInterfaces` is replaced with the gate's own two (`JSONRPC` and `HTTP+JSON`,
  `url` = `A2A_GATE_PUBLIC_URL/agents/<ns>/<name>`, `protocolVersion` `1.0`); `securitySchemes`, `security`,
  `securityRequirements` (the gate is the authentication) and the legacy `url`, `preferredTransport`,
  `additionalInterfaces` are dropped; all other members pass through. Without this a client would call the pod directly.
  A non-200 answer from the agent passes through unchanged.

The chart sets `A2A_GATE_ROUTES_FILE`, `A2A_GATE_WORKLOAD_NAMESPACE` (`controlPlane.containerAgents.namespace`) and
`A2A_GATE_PUBLIC_URL` (`controlPlane.containerAgents.publicUrl`, by default the gate's own Service URL) only when
`controlPlane.containerAgents.enabled` is true. It sets no `A2A_GATE_WORKLOAD_PORT`, so the port is 8080. A bad value of
one of these three (not a bad routes file) stops the gate at start.

The gate needs the `system:auth-delegator` ClusterRole for TokenReview (the chart binds it). It has no
dependency outside the Go standard library.

## Event callers (ADR 0027)

A caller whose rule has an `event` block is a system of record that starts one agent run for one of its records. It
may send a short text that matches the operator's pattern, and nothing else. The block is optional. Without it a
caller behaves exactly as above.

```json
{"name":"kestrel-fault-events","serviceAccount":{"namespace":"kestrel-records","name":"records-events"},
 "agents":["kagent/service-agent"],"userId":{"fixed":"event:kestrel-fault-events"},
 "event":{"text":"Work case SVC-[0-9]{4}-[0-9]{4}","rate":{"perMinute":6,"burst":3},"maxInFlight":2}}
```

- **Rules (checked at start; the gate does not start on a violation).** A ServiceAccount caller only. No `methods`,
  `memory` or `key`. `userId` must be `fixed`, and no other caller's rule may equal it or cover it with a prefix. At most
  16 event callers. Every field of the block is required: `text` (at most 256 characters), `rate.perMinute` (1 to 600),
  `rate.burst` (1 to 60), `maxInFlight` (1 to 32). `"event": null` is refused.
- **The text pattern.** The gate wraps it as `^(?:pattern)$` and parses it with `regexp/syntax`. Allowed: literals from
  `A-Z a-z 0-9 _ . : -` and the space; classes whose members are all in `[A-Za-z0-9_.:-]` and not negated; `{n}`,
  `{n,m}` with `m` at most 64, and `?`; concatenation and groups. Refused: alternation, `*`, `+`, `{n,}`, `.`, every
  escape class, negated classes, flags, `^` and `$`, a backslash before a letter or digit, a pattern that matches
  the empty text, and a space under a repeat or an optional (it would let words repeat: a space may only be fixed
  text, as in `Work case CASE-[0-9]{4}`), more than 3 spaces, and more than 2 character classes that hold a letter (fixed spaces between word slots would make a sentence). A class of the two cases of one letter, as in `Work case [Ww][0-9]{4}`, is accepted: Go reads it as a case-folded literal, and the text must still be ASCII. The text must be printable ASCII and at most 1024 bytes, whatever the pattern.
- **Per request, after authentication, the agent check and the user id rule.** Only the JSON-RPC route (REST routes and
  the agent card: 403 `path`), and never a container agent (403 `agent`). Then the rate and the open calls (see Limits),
  **before any byte of the body is read**. Then `Content-Encoding` is refused. The body must
  fit in `A2A_GATE_SNIFF_BYTES` and is parsed strictly: no duplicate key, keys compared exactly (a case variant is an
  unknown key), only `jsonrpc`, `id`, `method`, `params` at the top, only `message` in `params`, only `messageId`,
  `role` and `parts` in the message, one part with one key `text`. So no `configuration`, `contextId`, `taskId`,
  `metadata`, `extensions`, file or data part. `method` is `SendMessage`, `role` is `ROLE_USER`, `messageId` is 1 to
  128 characters of `A-Za-z0-9._:-`, `id` is a string of the same form (1 to 128 characters of `A-Za-z0-9._:-`) or an int64. Any deviation is 403 `message_shape`, and the
  answer names no part of the body.
- **The gate builds its own request.** The body is serialised from the parsed values, with the message id
  `<caller>:<messageId>:<first 16 hex of the SHA-256 of the text>` and `configuration.returnImmediately: true`. The
  caller's bytes are never forwarded. The request headers are `Content-Type: application/json`, `A2A-Version: 1.0`,
  the caller's `Traceparent` when it is a well-formed W3C traceparent, and the gate's `X-User-Id`. `Tracestate` and every
  other header of the caller are dropped, not refused.
- **The answer.** The sender gets `{"jsonrpc":"2.0","id":<id>,"result":{"id":"<task id>","status":{"state":"<state>"}}}`
  and nothing else (this flat form is what the sender reads; the runtime's own answer has `result.task`). A JSON-RPC
  error becomes its code with the message `refused` and the fixed status 502, whatever status the runtime used; an
  answer the gate cannot read, or one over 1 MiB, is 502 with `{"error":"bad gateway"}`. No answer text, and none of the
  runtime's headers or status, reaches the sender.
- **Limits.** A token bucket per caller (`rate`) and at most `maxInFlight` open calls per caller. Every authenticated
  request of the caller is charged one token, refusals included. They are checked right after the route, before the
  body is read: over the rate is 429 `rate` (with `Retry-After` in whole seconds), over `maxInFlight` is 429
  `caller_busy` (`Retry-After: 1`), whatever the body is (a malformed body over the rate gets 429 too). So an event
  caller can never hold more shared slots than its own `maxInFlight`, even with slow bodies. Every answer to an event
  caller closes the connection. The slot is released on every path. The state is in this process: with N replicas the limits are N times the
  values, and a restart (every `helm upgrade` that changes the rules) refills the buckets. `maxInFlight` bounds open
  calls, not running tasks.
- **Audit.** One more field, `event_id`: the caller's `messageId` after the shape check passed, `invalid` before (so also on a 429, which is answered before the body is read). Never
  the text, never the rebuilt id.

## Limits that protect the gate itself

- Header block at most 16 KiB (431 above); header read within 10 s.
- The start of a body must arrive within 10 s (408, `reason: body_timeout`); the deadline is cleared before the
  request is proxied, so a long upload or an SSE stream is not cut. The buffer is sized by `Content-Length`.
- At most `A2A_GATE_MAX_INFLIGHT` requests at once. Probes do not count. A flood from a pod that may reach the gate
  still uses these slots, which is why the gate's NetworkPolicy lists its callers.
- A bearer value over 8 KiB is refused. Before a TokenReview the gate reads the unverified payload and skips the
  call unless the audience is ours, `iss` is present and `exp` is in the future. One review per token at a time
  (singleflight), at most 8 reviews at once, and a refusal cache that is kept apart from the good answers, so a
  flood of bad tokens cannot push a valid caller out of the cache.

## Tests

`make test` runs everything with `-race` and needs nothing but Go.
