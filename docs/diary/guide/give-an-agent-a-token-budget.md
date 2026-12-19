---
title: Give an agent a token budget
sidebar_position: 9.71
description: How to set a token budget for every agent, or a different one for some agents, with budget classes. The values, a check, the limits and the ADR.
---

# Give an agent a token budget

Every agent has its own gateway key. By default every key has the same budget, `gateway.policy.tokenBudget` (1,000,000 tokens an hour per key). A **budget class** gives some agents a smaller or larger limit, or one limit that several agents share ([ADR 0029](https://github.com/openagentix/openagentix/blob/main/docs/decisions/0029-per-agent-token-budgets.md)). With no class the render is byte for byte what it was. One recorded exception ([ADR 0024](https://github.com/openagentix/openagentix/blob/main/docs/decisions/0024-availability-defaults.md)): the PodDisruptionBudgets are on by default; `availability.podDisruptionBudgets.enabled=false` gives back the earlier render.

The limit is soft. It is counted per gateway replica, a gateway restart empties the counters, tokens are counted when a call ends (calls in flight pass), and it is in tokens, not money.

## Turn it on

Define classes, then name one on an agent.

```yaml
gateway:
  policy:
    tokenBudget: {tokens: 1000000, unit: Hours}      # keys with no class
    budgetClasses:
      - {name: case-agents, tokens: 800000, unit: Hours, per: agent}
agents:
  - name: case-agent
    budgetClass: case-agents
```

Each class has four required fields: `name` (a DNS label of at most 40 characters; `default` is reserved), `tokens` (1 to 2147483647), `unit` (`Hours`, `Minutes` or `Seconds`) and `per`. With `per: agent` each key of the class has its own bucket. With `per: class` every key of the class shares one bucket. There can be at most 15 classes. The three use cases each define one class in their `values.yaml`.

Agents made from an `AgentDefinition` get one class that the operator names for all of them. A definition cannot choose it:

```yaml
controlPlane:
  policy:
    budgetClasses:
      definitions: case-agents        # a class with per: agent; empty keeps the default budget
```

Changing it restarts the controller. Pass the same values file list on every run.

## Check that it works

```sh
# the key entries of the chart agents carry the class (no hash is printed)
kubectl get configmap llm-api-keys -n agentgateway-system -o json | jq '.data|with_entries(.value|=(fromjson|.metadata))'
# an agent made from a definition reports it
kubectl get agentdefinition <name> -n kagent -o jsonpath='{.status.budget.class}'
```

When a class is used up the gateway answers 429. The live check that CI runs is `hack/ci/budget-classes-live.sh` (the `e2e` workflow, input `budget_classes`).

## Limits

- It is not a spend cap and not in money. Two gateway replicas count apart.
- It counts model tokens only. It does not limit tool calls.
- Size a class from a measured run. In the equipment use case a class of 800,000 tokens an hour allows about one full seven-case run an hour on the real model (`hack/use-case-eval.sh --tokens per-case` measures it).

More: [Model gateway](../features/model-gateway.md), [what works](../what-works.md).
