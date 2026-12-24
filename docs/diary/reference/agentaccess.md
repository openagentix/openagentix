---
title: AgentAccess
sidebar_position: 3
description: Reference for the AgentAccess resource (openagentix.io/v1alpha1) - who may call which agent through the A2A gate, every field, every condition reason, the policy, the access list and the roles.
---

# AgentAccess reference

`AgentAccess` says that one caller may call some agents of the same namespace through the [A2A gate](./a2a-gate.md), with which user ids and which A2A methods. The controller checks the rule against the policy and the other rules, and writes the accepted ones into a list that the gate reloads. You do not change chart values and you do not restart the gate. The design is [ADR 0016](https://github.com/openagentix/openagentix/blob/main/docs/decisions/0016-agent-access.md), with its "Implementation notes, 2026-12-10".

Status of this API: **available but off by default, built and tested offline, not yet proven on a cluster**. It needs `controlPlane.enabled: true`, `governance.a2a.enabled: true` and the chart value `controlPlane.agentAccess.enabled: true`. The version is `v1alpha1`, so fields may change. Read the [API conventions](./api-conventions.md).

Parts of this page are generated from the code, between `generated:begin` and `generated:end` comments. Do not edit them by hand: run `hack/docs/gen-reference.sh`. A test fails when a page and the code differ.

## The resource

<!-- generated:begin aa-names -->
| Item | Value |
|---|---|
| group | `openagentix.io` |
| version | `v1alpha1` (served: true, storage: true) |
| kind | `AgentAccess` |
| plural | `agentaccesses` |
| short names | `oaa` |
| scope | Namespaced |
| subresources | `status` |
<!-- generated:end aa-names -->

The rules live in the agents namespace of the platform (`kagent` in the default install). A rule in any other namespace is refused when you create it, because the controller serves one namespace and the rule would do nothing. `kubectl get oaa` shows the caller, the agents, `Accepted`, `Ready` and the age.

## Example

Let a ServiceAccount of the namespace `ci` send messages to the agent `assistant`:

```yaml
apiVersion: openagentix.io/v1alpha1
kind: AgentAccess
metadata:
  name: ci-smoke
  namespace: kagent
spec:
  caller:
    serviceAccount: {namespace: ci, name: smoke}
  agents:
    - name: assistant
  userId:
    exact: "ci:smoke"
  methods: [SendMessage]
```

This is refused until the operator has put `ci` into `controlPlane.policy.access.callerNamespaces`. Nothing is allowed by default.

## Spec

<!-- generated:begin aa-spec-fields -->
| Path | Type | Required | Limits and checks | Meaning |
|---|---|---|---|---|
| `spec.caller` | object | yes |  | Who may call. Exactly one identity source; only serviceAccount exists in this release. |
| `spec.caller.serviceAccount` | object | yes |  |  |
| `spec.caller.serviceAccount.namespace` | string | yes | min length 1; max length 63; pattern `^[a-z0-9]([-a-z0-9]*[a-z0-9])?$` |  |
| `spec.caller.serviceAccount.name` | string | yes | min length 1; max length 253; pattern `^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$` |  |
| `spec.agents` | array of object | yes | max 16 items | Agents of this namespace that the caller may call. The rule covers this namespace only. |
| `spec.agents[].name` | string | yes | min length 1; max length 63; pattern `^[a-z0-9]([-a-z0-9]*[a-z0-9])?$` |  |
| `spec.userId` | object | yes | rule refuses with: "set exactly one of exact, prefix and fixed"; rule refuses with: "a prefix must end with ':'" | Which user id the caller may assert. Exactly one of exact (the caller may send this value or none), prefix (a value that starts with it and has more after it; it must end with ':') and fixed (the gate always sets this value). |
| `spec.userId.exact` | string | no | min length 1; max length 128; pattern `^[a-z0-9._:@+-]+$` |  |
| `spec.userId.prefix` | string | no | min length 1; max length 128; pattern `^[a-z0-9._:@+-]+$` |  |
| `spec.userId.fixed` | string | no | min length 1; max length 128; pattern `^[a-z0-9._:@+-]+$` |  |
| `spec.methods` | array of string | yes | max 8 items; list type set | The A2A methods the caller may use. The policy's access.allowedMethods may allow fewer. |
<!-- generated:end aa-spec-fields -->

Every field is required. There is no default for `methods` on purpose: with a default, a misspelt field would be dropped and the rule would get the default silently. The API server drops unknown fields, and every required field fails the schema when misspelt, so no typo can widen a rule.

How the rules read:

- **One caller per object.** Deleting the object removes exactly that caller's access. A caller that needs different user id rules for different agents uses two objects.
- **The scope is the namespace of the object.** The caller may live in another namespace. Whoever controls the agents' namespace decides who calls them, as with a RoleBinding.
- **Agents are named, and a grant follows the name.** An agent that is deleted and created again under the same name keeps its grants. A name that has no agent yet is published and works when the agent exists. An agent name with a dot cannot be granted by a resource.
- **User id.** `exact`: the caller may send this value or none, and the gate fills it in. `prefix`: the caller must send a value that starts with it and has more after it; the prefix ends with `:`. `fixed`: the gate always sets this value. Values are lower case, from `a-z 0-9 . _ : @ + -`, at most 128 characters. The gate refuses any other sent value with 403 `user_id`.
- **Methods.** Only `SendMessage`, `SendStreamingMessage`, `GetTask`, `CancelTask` and `SubscribeToTask` can be listed, and the policy may allow fewer. `ListTasks` (it can show the tasks of other users), the push notification settings (they make the agent call a URL the caller chooses), the memory calls, any URL, host, header or key cannot be in a rule at all.
- **Static keys are not an identity source.** They live in a Secret, and the controller never reads a Secret. A caller with a key stays a chart caller.

## Status

<!-- generated:begin aa-status-fields -->
| Path | Type | Required | Limits and checks | Meaning |
|---|---|---|---|---|
| `status.observedGeneration` | integer | no | format int64 |  |
| `status.conditions` | array of object | no | max 4 items; list type map | Ready=True means this rule is in the published access list as written for status.observedGeneration. It does not mean the gate has loaded it yet: every gate replica checks its mounted list every 2 seconds (A2A_GATE_ACCESS_POLL), but the mounted list is refreshed by the kubelet on its own schedule (syncFrequency, 1 minute by default). A grant or a revoke is in force on every replica within 120 seconds on default kubelet settings. Reasons by condition. Accepted: Accepted (passes the policy, no conflict); ShadowedByChart (a chart caller rule names the same ServiceAccount: published, the gate uses the chart rule while it exists); PolicyViolation (each refusal is a sentence in status.violations); Conflict (another rule holds this identity for one of the agents, or the user id space overlaps another caller's; the message names the other rule); LimitReached (maxGrants or the size of the list; older rules keep their place). Ready: Ready (in the published list); NotAccepted (refused, not in the list); PublishFailed (writing the list failed; the message says whether the empty list was written); AgentChanged (an agent named by the rule is another object now: deleted and created again under the same name; its grant is not in the list until the rule is edited); NotSynced (the first full read is not finished). Synced: Synced (the last pass could read everything); TransientError (a read failed; the other conditions are the last known state). |
| `status.conditions[].type` | string | yes | max length 32 |  |
| `status.conditions[].status` | string | yes | one of `True`, `False`, `Unknown` |  |
| `status.conditions[].reason` | string | yes | max length 64 |  |
| `status.conditions[].message` | string | no | max length 1024 |  |
| `status.conditions[].observedGeneration` | integer | no | format int64 |  |
| `status.conditions[].lastTransitionTime` | string | no | format date-time |  |
| `status.caller` | string | no | max length 320 | The identity as the gate matches it: serviceaccount:&lt;namespace&gt;/&lt;name&gt;. An opaque string. |
| `status.agents` | array of string | no | max 16 items | The agents as published, &lt;namespace&gt;/&lt;name&gt;. Empty while the rule is refused. |
| `status.methods` | array of string | no | max 8 items | The methods as published. Empty while the rule is refused. |
| `status.violations` | array of string | no | max 64 items |  |
<!-- generated:end aa-status-fields -->

`status.controller` is private and may change without notice.

<!-- generated:begin aa-status-controller -->
| Path | Type | Required | Limits and checks | Meaning |
|---|---|---|---|---|
| `status.controller.listHash` | string | no | max length 64 | Hash of the access list that was last written. |
| `status.controller.agentUIDs` | array of object | no | max 16 items | The objects (uid) that stood behind the agent names of the rule when the controller first saw them for this generation of the rule. |
| `status.controller.agentUIDs[].name` | string | no | max length 63 |  |
| `status.controller.agentUIDs[].uid` | string | no | max length 64 |  |
<!-- generated:end aa-status-controller -->

**`Ready=True` means this rule is in the published access list as written for `status.observedGeneration`. It does not mean the gate has loaded it yet.** The gate checks the mounted list every 10 seconds, after the kubelet has refreshed it, which can take about a minute (not yet measured on a cluster). A client that needs certainty polls the agent. Deleting or narrowing a rule works the same way: a request that is already running keeps running until it ends.

### Conditions and reasons

<!-- generated:begin aa-reasons -->
| Condition | Reason | Status | Meaning |
|---|---|---|---|
| `Accepted` | `Accepted` | True | the rule passes the policy and conflicts with no other rule |
| `Accepted` | `ShadowedByChart` | True | a chart caller rule names the same ServiceAccount: the rule is published, the gate uses the chart rule while it exists |
| `Accepted` | `PolicyViolation` | False | one or more policy rules refused it; each is one sentence in status.violations |
| `Accepted` | `Conflict` | False | another accepted rule already holds this identity for one of these agents, or its user id space overlaps another caller's; the message names the other rule |
| `Accepted` | `LimitReached` | False | accepting it would pass the policy's maxGrants or the size ceiling of the access list; older rules keep their place |
| `Ready` | `Ready` | True | the rule is in the published access list, as written for status.observedGeneration; every gate replica loads it within 120 seconds on default kubelet settings |
| `Ready` | `NotAccepted` | False | the rule is refused; it is not in the list |
| `Ready` | `PublishFailed` | False | writing the access list failed; the message says whether the controller then wrote the empty list |
| `Ready` | `AgentChanged` | False | an agent named by the rule is another object now (deleted and created again under the same name); its grant is not in the list until the rule is edited |
| `Ready` | `NotSynced` | False | the controller has not finished reading all rules since it started; nothing is published yet |
| `Synced` | `Synced` | True | the last pass could read everything it needed |
| `Synced` | `TransientError` | False | a read failed; the other conditions are the last known state |
<!-- generated:end aa-reasons -->

`NotSynced` is in the table and is not set by this release. A test fails when the controller sets a reason that is not in the table.

## Object rules

<!-- generated:begin aa-object-rules -->
| Rule (CEL) | Applies to | Refusal sentence |
|---|---|---|
| `self.metadata.name.size() <= 63` | the object | name must be at most 63 characters |
| `self.metadata.name.matches('^[a-z0-9]([-a-z0-9]*[a-z0-9])?$')` | the object | name must be a DNS label: lower case letters, digits and dashes (no dots) |
<!-- generated:end aa-object-rules -->

## Printer columns

<!-- generated:begin aa-printer-columns -->
| Column | Type | Source |
|---|---|---|
| Caller | string | `.status.caller` |
| Agents | string | `.status.agents` |
| Accepted | string | `.status.conditions[?(@.type=="Accepted")].status` |
| Ready | string | `.status.conditions[?(@.type=="Ready")].status` |
| Age | date | `.metadata.creationTimestamp` |
<!-- generated:end aa-printer-columns -->

## Conflicts

The controller refuses a rule with `Conflict` when:

- another rule already holds the same ServiceAccount and agent. The older rule wins (creation time, then name). A new object can never take over an existing grant, and takes over only after the older one is deleted;
- its user id rule overlaps the rule of a **different** caller anywhere in the namespace, or a user id rule of a chart caller of another identity (the bridge, a schedule, a Kourier binding, `governance.a2a.callers`, the console). Two rules overlap when two `exact` or `fixed` values are equal, or one value starts with a prefix, or one prefix starts with the other. The same caller may overlap itself.

The check covers the whole namespace and not one agent, because it is not verified that the runtime keeps sessions apart by agent as well as by user id.

A rule for a ServiceAccount that a chart rule names is accepted with the reason `ShadowedByChart` and published, and the gate uses the chart rule while it exists. This is how a caller moves from chart values to a resource with no refused call in between.

## The policy

Set under `controlPlane.policy.access` in chart values, read only when `controlPlane.agentAccess.enabled` is true.

<!-- generated:begin aa-policy-defaults -->
| Key | Default |
|---|---|
| `controlPlane.policy.access.callerNamespaces` | `[]` |
| `controlPlane.policy.access.allowedMethods` | `["SendMessage","SendStreamingMessage"]` |
| `controlPlane.policy.access.maxGrants` | `30` |
<!-- generated:end aa-policy-defaults -->

| Key | What it does |
|---|---|
| `callerNamespaces` | The namespaces whose ServiceAccounts a rule may name. Empty: every rule is refused. The chart refuses every namespace it installs into and `kube-system`. The same list opens those namespaces at the gate's NetworkPolicy |
| `allowedMethods` | The methods a rule may list. The chart refuses `ListTasks`, the push notification methods and any name it does not know |
| `maxGrants` | Accepted rules in the namespace, at most 31. The oldest keep their place |

The switches, under `controlPlane.agentAccess`:

<!-- generated:begin aa-switch-defaults -->
| Key | Default |
|---|---|
| `controlPlane.agentAccess.enabled` | `false` |
| `controlPlane.agentAccess.consolePlayground` | `false` |
| `controlPlane.agentAccess.maxObjects` | `100` |
<!-- generated:end aa-switch-defaults -->

`consolePlayground: true` lets an `AgentAccess` for the console's own ServiceAccount (`<console namespace>/openagentix-console`) add agents to the console Playground. The rule must use the user id prefix `console:` and the methods the console already has. See [the guide](../guide/let-the-console-call-an-agent-you-built.md).

## The access list and the limits

The controller writes the accepted rules into the ConfigMap `a2a-gate-access` in the gate's namespace, one key per rule and agent. The key is `<rule name>.<agent name>`. The value is one line:

```
caller=ci/smoke user=exact:ci:smoke methods=SendMessage
```

| Limit | Value |
|---|---|
| value of one entry | at most 512 bytes |
| entries | at most 500 (31 rules of 16 agents is 496) |
| size of the list | the controller stops at 448 KiB, the gate at 512 KiB |
| rules accepted | `maxGrants`, default 30 |
| objects in the namespace | `controlPlane.agentAccess.maxObjects`, default 100 (a refused rule counts) |

A rule that would pass a limit gets `LimitReached`. Older rules keep their place.

The gate checks the list again before it uses it: strict parse, caller namespaces, agents of the agents namespace, a repeated pair, overlap of user id rules, size. If the list is refused, the gate drops every resource grant (never keeps the old list) and keeps the chart callers. A removed rule disappears at the next load. The audit line gets one more field, `access`, with `<namespace>/<name>` of the rule that allowed the request. It still holds no message text.

If the controller cannot write the list because the admission guard or the API server refuses it, it writes the empty list and says so in `Ready` (`PublishFailed`). If it cannot write at all, the old list stays and the status says that.

## Who may do what

| Who | Right |
|---|---|
| the controller | `get`, `list`, `watch` on `agentaccesses`, `patch` on `agentaccesses/status`, and `get`, `watch`, `patch` on the one ConfigMap `a2a-gate-access`. It never creates, updates or deletes a rule and never reads a Secret |
| `openagentix-access-admin` | create, update, delete and read rules. Rendered with no binding. Whoever holds it can make a ServiceAccount of an allowed namespace call any agent of the namespace |
| `openagentix-access-viewer` | read rules and their status. No binding |
| `openagentix-agent-builder` | **no** access to rules: building an agent and granting access to it are separate rights |
| the console | `get` and `list` on rules, read only, to show them |

The [admission guard](./admission-guard.md) adds three policies when the switch is on.
