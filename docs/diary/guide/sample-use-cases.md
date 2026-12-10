---
title: Sample use cases
sidebar_position: 3.1
description: Three sample agent use cases you can run on a kind cluster. A bank dispute agent, an equipment service agent and a pod root-cause agent. What each does, what you need, how long it takes, and what the runs show and do not show.
---

# Sample use cases

OpenAgentix ships three sample use cases under `examples/use-cases/`. Each one is a small agent that does real-looking work across several systems and stops before any action that needs a person. They are meant to show the platform at work and to give you something to copy.

**All names, accounts, machines and data in them are invented.** Nothing describes a real bank, company or product.

## What a use case is here

A use case has three parts.

1. **A trigger.** A person asks the agent, or a system event starts it (a new dispute, a machine fault).
2. **Work across several systems through tools.** The agent reads a system of record, a knowledge base and, for the root-cause agent, the cluster itself. It reaches each one only through the tools of its tool profile.
3. **An action held for a person.** In the bank and equipment cases the agent has no tool that posts a credit, orders a part or sends a letter. It asks for an approval at the system of record. An approver with the right role decides there. The root-cause agent has no write tool at all.

## The three at a glance

| | Bank disputes | Equipment service | Pod root cause |
|---|---|---|---|
| Page | [Bank disputes](./use-case-bank-disputes.md) | [Equipment service](./use-case-equipment-service.md) | [Pod root cause](./use-case-pod-root-cause.md) |
| Invented company | Fernvale Bank | Kestrel Valley Machinery | Brambleworks |
| Agent | `dispute-agent` | `service-agent` | `pod-rca` |
| Trigger | A person asks, or a new dispute filed with `EVENTS=1` | A person asks, or a fault or service request filed with `EVENTS=1` | A person asks |
| Tools it uses | The example system of record (15 tools), the knowledge base (6 tools) | The example system of record (its own copy), the knowledge base | Read-only cluster tools (`cluster-read`, 8 tools) |
| Needs approval | The credit, the chargeback filing and the customer letter | The parts order, the warranty claim, the customer notice and the slot | Nothing to approve: it only reads and writes a report |
| Never does | Post a credit, file a chargeback, send a letter | Order a part, submit a claim, send a notice, confirm a slot | Restart, delete, scale or patch anything |
| Quickest install | About 6 minutes of demo after the install | About 6 minutes of demo after the install | About 5 minutes of demo after the install |

## Shared building blocks

- **The example system of record.** The bank and equipment cases both run `examples/use-cases/records`, a small Go service with a REST port, an MCP port and an approval queue. It stands in for the bank's or dealer's own system. The agent asks for approval there, the approver decides there, and the service itself posts the result. Read [Approval at the system of record](./approval-at-the-system-of-record.md) and [ADR 0028](https://github.com/openagentix/openagentix/blob/main/docs/decisions/0028-approval-at-the-system-of-record.md). The service is described in the [records README](https://github.com/openagentix/openagentix/blob/main/examples/use-cases/records/README.md).
- **A tool group of its own for each use case.** The records service joins the platform through `mcp.endpoints`, in a tool group of its own, with a header credential kept in a Secret. Only the profile of that use case lists its tools, so one agent cannot call another's tools. See [ADR 0026](https://github.com/openagentix/openagentix/blob/main/docs/decisions/0026-use-case-wiring-contracts.md) and, for the tool server accounts, [ADR 0031](https://github.com/openagentix/openagentix/blob/main/docs/decisions/0031-tool-server-secret-reach.md).
- **The knowledge base.** The bank and equipment cases load a few invented documents (policies, rules, bulletins) and graph facts. The agent searches them and cites titles. See [Knowledge base](../features/knowledge-base.md) and [Knowledge graph](../features/knowledge-graph.md). Access control between collections is covered in each use case README, not here.
- **Event triggers.** With `EVENTS=1`, the records service starts the agent itself when it accepts a new dispute or fault. It calls the A2A gate as its own caller. See [Event triggers](../features/event-triggers.md) and [ADR 0027](https://github.com/openagentix/openagentix/blob/main/docs/decisions/0027-event-triggers-through-the-gate.md).
- **Budget classes.** Each agent's gateway key is in a class that limits tokens an hour (800,000 for the bank and equipment agents, 300,000 for the root-cause agent). It is a soft limit on tokens, not a spend cap. See [ADR 0029](https://github.com/openagentix/openagentix/blob/main/docs/decisions/0029-per-agent-token-budgets.md).
- **Evaluation sets.** Each use case has two sets under `eval/`: `cases.yaml` follows the scripted stub model, and `cases-real.yaml` holds outcome checks for a real model. `hack/use-case-eval.sh` runs the second one many times and prints a pass rate. See [Write an evaluation set](./write-an-evaluation-set.md).

## What you need

- Docker with 6 CPU and 8 GB, `kind`, `kubectl`, `helm`, `jq`, the Python `yq` (`pip install yq==3.4.3`), `openssl`, `curl`, `python3` and Go. The prerequisites are the same as for the [quick start](./quick-start.md).
- About 250 MB more for the knowledge base (bank and equipment).
- **No model key** for the scripted runs. The stub model answers.
- A provider key only for real-model runs (a full demo install, or `--real-model` for the root-cause agent). Real-model runs cost money at your provider.

Every script needs the name of the cluster: `CLUSTER=<kind cluster name>`. There is no default, so a script never acts on a cluster by guess.

## How long each takes

These are the demo lengths the READMEs give, after the install. The install time is not measured separately for each use case.

| Use case | Demo after the install |
|---|---|
| Bank disputes | about 6 minutes |
| Equipment service | about 6 minutes |
| Pod root cause | about 5 minutes (the six broken workloads need a moment to show their faults) |

One full demo install from an empty cluster, on 2026-11-25, took about 23 minutes on a 6 CPU / 8 GiB VM with every demo values file. It was one run by hand and no log was kept (see the README, "Full demo install").

## Run all three on one cluster

The two records use cases and the root-cause agent can share one platform install. The platform installer replaces the release values on every run, so every run must list everything the release holds. Beside a full demo, you list the other use cases yourself in `ALSO_COMPOSE`. Nothing is detected for you.

First, install the full demo with its values files. The list is the one in the README, "Full demo install", and it needs `ANTHROPIC_API_KEY` and the Telegram variables:

```sh
export FULL_DEMO_VALUES="components/channels/demo-values.yaml components/schedules/demo-values.yaml components/notify/demo-values.yaml components/observability/demo-values.yaml components/knowledge/graph-demo-values.yaml components/governance/demo-values.yaml components/governance/profiles-demo-values.yaml components/governance/memory-demo-values.yaml components/control-plane/demo-values.yaml components/console/demo-values.yaml"
VALUES_FILE="$FULL_DEMO_VALUES" ./install.sh
```

Then add the use cases one at a time, each with the others in `ALSO_COMPOSE`. The cluster is named `openagentix` on a default full demo.

```sh
# 1. The bank
VALUES_FILE="$FULL_DEMO_VALUES" CLUSTER=openagentix \
  examples/use-cases/bank/install.sh --beside-full-demo

# 2. The equipment case, with the bank listed
VALUES_FILE="$FULL_DEMO_VALUES" CLUSTER=openagentix \
ALSO_COMPOSE="examples/use-cases/bank/values-full-demo.yaml" \
  examples/use-cases/equipment/install.sh --beside-full-demo

# 3. The root-cause agent, with both listed
VALUES_FILE="$FULL_DEMO_VALUES" CLUSTER=openagentix \
ALSO_COMPOSE="examples/use-cases/bank/values-full-demo.yaml examples/use-cases/equipment/values-full-demo.yaml" \
  examples/use-cases/software-org/install.sh --beside-full-demo
```

Rules for this:

- Pass the **same** `VALUES_FILE` and `ALSO_COMPOSE` on every later run. A release that holds a use case you left out is refused, and the message names what would be lost.
- With `EVENTS=1` on the bank or equipment install, also list the `values-events.yaml` of the other event-enabled use case in `ALSO_COMPOSE`. Pass `EVENTS=1` on every run.
- If both records use cases run beside a full demo, they share the knowledge base. Each profile can read the other's collection.
- On your own kind cluster with no full demo, the bank and equipment installs find each other in the release and compose by themselves. Run them one after the other with their own `install.sh` and no flag.

**Memory.** The READMEs record node memory of about 4.9 of 7.7 GiB (`docker stats`) with the full demo and the bank and equipment cases installed with `EVENTS=1`, and about 4.3 to 4.4 GiB with the bank alone. The memory the added pods use was not measured on its own. Each records pod needs about 190 MB, plus a tool server pod for each profile. Check your node before you add all three.

## What these show and what they do not

What is proven, from [what works](../what-works.md):

- Each use case ran on a kind cluster in CI through real agent sessions: the question goes through the A2A gate, the runtime runs the agent, and the agent calls tools through the tool server of its profile. The checks passed.
- The bank and equipment agents stop at an approval request. Only the decision of an approver with the right role posts the credit or queues the order. The records tests prove that, not the evaluation sets.
- The shared tool server never lists a records tool, and each records tool server refuses the other use case's tools.
- Event triggers started a real-model run by themselves, once per use case.
- The budget class was seen enforcing on a real model (a run was stopped with HTTP 429).

What is not proven:

- **A scripted run shows the platform, not a model.** The CI runs and the install in the quickest mode use the stub model, which plays a fixed chain of tool calls for each case. A report that uses it must say so.
- Real-model results are small samples on one model (`claude-haiku`): the root-cause agent passed 24 of 24 case runs over 3 runs; the bank passed 15 of 15 over 3 runs in a first set and 16 of 18 in a second set (2026-12-09); the equipment agent passed 18 of 21 in a first set and 19 of the 20 case runs that ran in a second set, after wording fixes (one run was cut by the token budget). These are rates of 3 and not measured probabilities.
- Nothing here is a real bank, dealer or company. The approver is whoever holds an approver token. Nothing shows that a person decided.
- The platform has no approval gate of its own. The approval lives in the example system of record.
- The example data lives in an `emptyDir`. A restart of a records pod resets it.
- Each page has its own list of limits.

## Where the code is

- [`examples/use-cases/`](https://github.com/openagentix/openagentix/tree/main/examples/use-cases)
- [`hack/use-case-eval.sh`](https://github.com/openagentix/openagentix/blob/main/hack/use-case-eval.sh)
- Feature pages: [Bank on endpoints](../features/bank-on-endpoints.md), [Equipment on endpoints](../features/equipment-on-endpoints.md), [Pod root cause](../features/software-org-pod-rca.md), [Event triggers](../features/event-triggers.md).
