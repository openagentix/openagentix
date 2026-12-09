# Recorded A2A streams

Two real streams of the agent runtime, recorded through the A2A gate with `SendStreamingMessage`. The tests in `../stream_test.go` read them and compare the console's events with the `.events` files next to them.

| File | Turn | Frames |
|---|---|---|
| `stream-no-tool.sse` | a short turn with no tool call ("Say hello in one sentence") | 5 data frames |
| `stream-tools.sse` | a turn with 20 tool calls in 6 model calls (work one sample case with the bank example's dispute agent) | 15 data frames |
| `stream-no-tool.events`, `stream-tools.events` | the events the console must produce for each stream, one `kind json` per line | |

## When and with what

- Recorded on 2026-12-09 on a kind cluster, through the gate, as the bank example's desk caller.
- Runtime: kagent controller `ghcr.io/kagent-dev/kagent/controller:1.0.1`, A2A version 1.0 (`A2A-Version: 1.0`), a real model behind the model gateway (so the token counts are real).
- The gate answered `200 text/event-stream` with `Cache-Control: no-cache` and `X-Accel-Buffering: no`.

## What was replaced

The files are sanitised by `hack/sanitise-a2a-stream.py`, which is an allowlist: only what it knows is kept. Kept: the framing, the JSON field names it lists, task states, roles, the part type words, the token counts and the tool names in `hack/a2a-public-tool-names.txt`. Everything else is replaced, in particular:

- all message text (the user's message and every answer text) with `Placeholder text N.`; the same text gets the same placeholder;
- tool arguments with `{"arg":"placeholder"}`;
- tool results with `{"output":{"result":"placeholder"}}`;
- task, context, message, artifact, tool call and SSE event ids with `task-0001`, `ctx-0001`, `msg-0001`, `art-0001`, `call-0001` and `evt-0001` style ids;
- every timestamp with `2026-01-01T00:00:00Z`;
- every string that is not in the list above with `placeholder`, every other number with 0, and every field name it does not know with `key-NNNN`.

A tool name that is not in the names file becomes `tool-NNNN`. A file, bytes, raw or URI part stops the run. The output is written to a temporary file and moved into place only when the whole stream was read.

## What the streams show (this runtime, this version)

- Frames: two `task` frames (state submitted), one `statusUpdate` (working), one `artifactUpdate` for each model step, one `artifactUpdate` for each batch of tool results, and one last `task` frame (state completed) that holds the whole task: all artifacts, history and the token counts.
- An `artifactUpdate` that has `kagent.dev/a2a/usage` in its metadata is a model step. Its parts hold the step's text (one whole text per step, not pieces) and the tool calls the model asked for (data parts with `name`, `id`, `args`).
- A tool result is a data part with the same `id` and a `response`, in a later `artifactUpdate` without usage. All the calls of one model step are announced together; their results come together.
- No heartbeat frame was seen. There is no `event:` line; the kind is in the JSON.
- The token counts in the task metadata are an object under `https://kagent.dev/extensions/usage/v1` (the non-streamed answer has the same shape).

## Record again

```sh
RECORD_A2A_STREAM=1 KUBE_CONTEXT=kind-<name> RECORD_SA=openagentix-system/<caller> RECORD_USER=<id the rule accepts> \
  hack/record-a2a-stream.sh <agent> "<message>" services/console/internal/playground/testdata/<name>.sse
UPDATE_GOLDEN=1 go test ./internal/playground -run TestFixtureGolden   # in services/console; then read the diff
```

The script needs `RECORD_A2A_STREAM=1` and a context named `kind-*`, and the agent and namespace must be DNS labels. The raw stream is kept in a private temporary directory and removed. Set `RECORD_OFFSETS=<file outside the repository>` to keep the arrival time of each line; that file can hold real text and is never committed. A turn may write to the agent's tools: use a caller and an agent that are meant for tests.
