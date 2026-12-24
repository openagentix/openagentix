---
title: Let the console call an agent you built
sidebar_position: 9.72
description: How to make an agent that you built in the console builder callable from the console Playground with an AgentAccess resource, with no change of chart values, and how to check it.
---

# Let the console call an agent you built

You built an agent in the console builder. It is Ready, and the Playground does not offer it: the gate has no rule that lets the console call it. Before `AgentAccess`, the fix was a chart value (`console.playground.agents`) and a `helm upgrade`. With `AgentAccess`, you create one small resource.

Status: **available but off by default. Built and tested offline, not yet proven on a cluster.** Read [what works](../what-works.md) before you rely on it.

## Turn it on once (the operator)

Three chart values. This is one `helm upgrade`. After it, no rule needs another.

```yaml
controlPlane:
  agentAccess:
    enabled: true
    consolePlayground: true      # the console takes grants too
console:
  playground:
    enabled: true                # the Playground itself
```

The operator also needs `controlPlane.enabled`, `governance.a2a.enabled` and `console.enabled`. Pass the same values files every time, because Helm replaces the release values on each run.

Nothing is allowed yet. A rule for the console needs no entry in `controlPlane.policy.access.callerNamespaces`, because the console is a chart caller that takes grants. A rule for any other caller does.

Bind the Role `openagentix-access-admin` to the people who may let a caller reach an agent. It is rendered without a binding on purpose:

```sh
kubectl create rolebinding access-admin-alice -n kagent --role openagentix-access-admin --user alice
```

## Let the console call your agent

Say your agent is `kagent/hello`. Create a rule for the console's own ServiceAccount, `openagentix-system/openagentix-console` (the console namespace is the release namespace unless you set `console.namespace`):

```yaml
apiVersion: openagentix.io/v1alpha1
kind: AgentAccess
metadata:
  name: console-hello
  namespace: kagent
spec:
  caller:
    serviceAccount: {namespace: openagentix-system, name: openagentix-console}
  agents:
    - name: hello
  userId:
    prefix: "console:"
  methods: [SendMessage]
```

```sh
kubectl apply -f console-hello.yaml
kubectl get oaa -n kagent
```

The rule has to use the user id prefix `console:` and the methods the console already has (`SendMessage`, and `SendStreamingMessage` when `console.playground.stream` is on). Any other value is refused with `PolicyViolation`, and the reason is in `status.violations`.

## Check it

1. `kubectl get oaa console-hello -n kagent` shows `Accepted True` and `Ready True`. `Ready` means the controller wrote the rule into the list. Every gate replica has it within 120 seconds on default kubelet settings: the kubelet refreshes a mounted list on its own sync, and the gate checks it every 2 seconds.
2. In the console, open **Access**. The rule is listed with the tag `AgentAccess` and the words "In force". A refused rule is listed too, with the reason.
3. Open **Playground**. Reload the page after a minute if the agent is not in the list. The agent has to be Ready as well.
4. Send a message. The audit line of the gate has `caller` `console` and `access` `kagent/console-hello`. It never holds the message.

## Take it away again

```sh
kubectl delete oaa console-hello -n kagent
```

The controller removes the entry at its next pass and every gate replica drops it within 120 seconds on default kubelet settings (the replicas do not change at the same moment). A conversation that is already open keeps running until it ends. The gate then answers 403 for that agent.

## Good to know

- **A rule follows one agent object, not only a name.** If the agent is deleted and created again under the same name, the rule says `Ready False` with the reason `AgentChanged` and the entry for that agent leaves the list at the controller's next pass (a second or so after the change, because the controller watches the agents that rules name), and each gate replica drops it within 120 seconds on default kubelet settings. Until then a replica can still serve the old entry. Edit the rule (any change of the spec) to confirm the agent that stands there now.
- **Turning the switch off keeps the rules.** `controlPlane.agentAccess.enabled=false` keeps the CRD and the `AgentAccess` objects. If you turn the switch on again, every rule that is still there is taken up again. To start with none, run `kubectl delete oaa --all -n kagent` first.
- **Any console user can reach a granted agent.** A rule for the console lets every person who can use the Playground send messages to that agent. Grant only agents that all of them may use.

## If it does not work

| You see | Meaning |
|---|---|
| `Accepted False`, `PolicyViolation` | read `status.violations`. Most often the user id rule or a method is not the console's own |
| `Accepted False`, `Conflict` | another rule already holds the console for that agent, or the user id space overlaps another caller. The message names the rule |
| `Accepted False`, `LimitReached` | the namespace has `maxGrants` accepted rules (default 30) |
| `Ready False`, `PublishFailed` | the controller could not write the list. The message says whether it wrote the empty list |
| Ready, but the Playground says the agent is not allowed | the gate has not loaded the list yet. Wait a minute |
| the agent is not in the Playground at all | the agent is not Ready, or `controlPlane.agentAccess.consolePlayground` is off |

## What this does not do

- It does not let any other caller in: for that, add its namespace to `controlPlane.policy.access.callerNamespaces` and make a rule for its ServiceAccount. See the [reference](../reference/agentaccess.md).
- Everyone who signs in to the console with the console token can send a message to the agent, as the one user id `console:<session>`. Think about that before you let the console call an agent that can act.
- A rule is for one agent object. If the agent is deleted, or deleted and created again under that name, the rule stops applying to it at the next pass and the rule shows `Ready False`. The gate's load time (up to 120 seconds) still applies.
- One namespace holds at most 496 (rule, agent) pairs.
