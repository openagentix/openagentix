---
title: Start an agent from a system event
sidebar_position: 9.7
description: How a system of record starts one agent run for one of its records through the A2A gate, as an event caller. The values, a check, the limits and the ADR.
---

# Start an agent from a system event

Use this when a case system, a fleet service or another system of record should start one agent run for one of its records, for example "Work case SVC-2026-0007". The system sends one short text. The agent reads the record itself through its tools. The text of people stays in the system of record and never rides in the event.

This is an **event caller** on the A2A gate ([ADR 0027](https://github.com/openagentix/openagentix/blob/main/docs/decisions/0027-event-triggers-through-the-gate.md)). It is off by default. Without an `event` block the gate behaves as before.

Status: proven on kind in CI with the stub model, so those runs were scripted. The first real-model runs were one event each, by hand. See [what works](../what-works.md) and the [feature page](../features/event-triggers.md).

## Turn it on

1. The A2A gate is on (`governance.a2a.enabled: true`). The agent is in `agents[]` and has no long-term memory.
2. Add a caller with an `event` block. Every field is required.
3. Admit the sender's pods to the controller's port with `networkPolicy.extraA2ACallers`. The render fails when an extra caller has no matching rule.

```yaml
governance:
  a2a:
    enabled: true
    callers:
      - name: case-events
        serviceAccount: {namespace: records, name: records-events}
        agents: [case-agent]
        event:
          text: 'Work case CASE-[0-9]{4}'      # the whole text must match
          rate: {perMinute: 6, burst: 3}      # perMinute 1..600, burst 1..60
          maxInFlight: 2                      # open calls of this caller, 1..32
networkPolicy:
  extraA2ACallers:
    - {namespace: records, podLabels: {app: records}}
```

4. Install with the same values file list as every run (Helm replaces values): `VALUES_FILE="..." ./install.sh`.

The pattern alphabet is small on purpose: letters, digits, `_ . : -` and space, classes like `[0-9]`, `{n}` and `{n,m}` (m at most 64), `?` and groups. No `|`, `*`, `+`, `.`, `\d` or `^`. There may be at most 16 event callers. A caller with `event` may not set `methods`, `memory` or `key`, and its user id is fixed (`event:<name>` by default). The render refuses a misspelt key.

## Send an event

The sender uses the token of its ServiceAccount with the audience `openagentix-a2a`. By hand, from a pod in an admitted namespace:

```sh
TOKEN=$(kubectl create token records-events -n records --audience openagentix-a2a)
curl -s -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -H 'A2A-Version: 1.0' \
  -d '{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"messageId":"case-0007-v1","role":"ROLE_USER","parts":[{"text":"Work case CASE-0007"}]}}}' \
  http://a2a-gate.openagentix-gateway.svc.cluster.local:8080/agents/kagent/case-agent
```

The gate rebuilds the message itself, asks the runtime to return at once, and answers with the task id and the state, nothing else.

## Check that it works

- The answer holds a task id and a state. A body that does not fit (a second part, a `contextId`, a text that does not match) gets 403 with the reason `message_shape`.
- The gate's audit line has `event_id`, the `messageId` the sender gave, never the text. Read it with `kubectl logs -n openagentix-gateway deploy/a2a-gate`.
- Past the rate you get 429 with `Retry-After`.
- A ready-made sender is in the equipment and bank use cases: `EVENTS=1 ./install.sh` (see their READMEs under `examples/use-cases/`). It is off by default.

## Limits

- The rate and open-call limits live in one gate process. With N replicas they are N times larger, and a restart refills them.
- A 2xx means the task was accepted, not that the run finished. Delivery is at least once, so the work in the system of record must be safe to repeat.
- An event caller cannot read its task or join a conversation. It cannot name an agent made from an `AgentDefinition` or a container agent in this release.
- The one-run-per-message-id rule holds only for calls through the gate.

More: [Event callers on the A2A gate](../features/event-triggers.md), [A2A gate reference](../reference/a2a-gate.md).
