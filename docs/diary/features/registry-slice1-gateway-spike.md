---
title: Registry slice 1 gateway spike
sidebar_position: 15.96
description: What a throwaway-cluster spike showed about the tool gateway objects that the controller must render for a team's tool profile version (ADR 0033, slice 1), and the rights it needs to do that.
---

# Registry slice 1 gateway spike

Issue [#431](https://github.com/openagentix/openagentix/issues/431), [ADR 0033](https://github.com/openagentix/openagentix/blob/main/docs/decisions/0033-governed-registry.md) sections 4 and 6, and its Amendment 1 (written from this spike). This page is the record of one spike. It does not describe a feature of the product. Nothing in the chart, the CRDs or the services was changed. The controller does not render these objects yet.

The question: in slice 1 the controller must render the tool gateway objects for a team's `ToolProfileVersion` (remote tool servers only) in the tools namespace, next to the profiles the chart renders from values. Can the two live side by side, and exactly which objects must the controller render?

Short answer: yes. Eleven objects, five of them made by the controller and six by the operator. The chart's gateways were untouched. Every constraint of ADR 0033 section 4 holds, with one addition: each gateway needs its own ingress NetworkPolicy, and so the controller needs rights on NetworkPolicies.

## What was run

The workflow `spike-registry` (`.github/workflows/spike-registry.yml`) installs the quick start on a kind cluster of a hosted runner (`PROFILE=quickstart`, no key, no token, the stub model) and runs `hack/ci/registry-spike-live.sh` with `REGISTRY_SPIKE_LIVE=1`. Nothing was run on a developer machine. The script:

1. Takes a snapshot of the chart's gateways (`tools`, `tools-lookup`): status, uids, restarts, group.
2. Creates a stand-in for the controller: a ServiceAccount, a Role with the rights of ADR 0033 section 4 (create, patch, delete, get, list, watch on the four ToolHive kinds; create and delete on ServiceAccounts, RoleBindings and NetworkPolicies; `bind` on one Role by `resourceNames`; no `escalate`; no Secrets), and the one shared gateway Role `spike-registry-gateway` (the tool gateway rights of ADR 0031, no rule on Secrets).
3. Applies a ValidatingAdmissionPolicy (`hack/ci/registry-spike/guard.yaml`) that limits only that account. The same file is executed in `make test-guard` (`hack/ci/guardtest/registry_spike_test.go`, 7 allowed and 23 refused cases).
4. Writes the objects as that account (`kubectl --as`), for one remote server. The "remote" is the chart's `osv` tool server, reached through its proxy Service by URL, as a remote endpoint would be.
5. Waits for the gateway to be Ready, lists tools through it with a token of its audience and calls one tool.
6. Deletes the gateway object as that account and checks that everything it owned goes.
7. Compares the chart's gateways with the snapshot, and calls the quick start agent's tool before, during and after.

Every check has a control: a refusal is paired with an accepted case, a "cannot read" with a "can read" for the account that should, a search for a value with a search for the name that must be found. An offline test with a fake `kubectl` (`hack/ci/registry-spike-live-test.sh`) runs the script against a good model and against seven broken ones; each broken one must fail. That test was written after the script, not before; the first live run found two faults it could not see (below).

| Run | Result |
|---|---|
| [52160171466](https://github.com/openagentix/openagentix/actions/runs/52160171466) | 72 passed, 3 failed. Object creation, status, rights, credential, guard and retire were fine. The session, `tools/list` and the call failed: the gateway answered `invalid_token ... failed to lookup JWKS`. The API server serves the signing keys only to authenticated callers, and ToolHive 0.67.1's gateway fetches them without a token. The chart handles this with `controlPlane.containerAgents.serviceAccountTokens.anonymousKeys`; the quick start without that sample agent does not. A fault of the spike, not of the design. |
| [52161735687](https://github.com/openagentix/openagentix/actions/runs/52161735687) | Same script plus the ClusterRoleBinding of the chart for the keys. **76 passed, 0 failed.** The answers below come from this run. |

The full log is the artifact `registry-spike` of each run, with the stored objects (`objects-as-stored.json`), the pod, the gateway log and the status.

## The objects

For one profile version with one remote server, in the tools namespace (`mcp-tools`):

| # | Kind | Name | Made by | Notes |
|---|---|---|---|---|
| 1 | `MCPGroup` | `tp-<profile:20>-<h8>` | controller | One group per gateway. Not the chart's group `tools`. |
| 2 | `MCPExternalAuthConfig` | `ts-<server:20>-<h8>-noauth` | controller | `type: unauthenticated`. An entry with no auth config is dropped. |
| 3 | `MCPServerEntry` | `ts-<server:20>-<h8>` | controller | `remoteUrl`, `transport`, `groupRef`, `externalAuthConfigRef`, `headerForward`. |
| 4 | `VirtualMCPServer` | `tp-<profile:20>-<h8>` | controller | The gateway. |
| 5 | `ServiceAccount` | same as the gateway | controller | The gateway runs as this account. |
| 6 | `RoleBinding` | same as the gateway | controller | To the one chart Role. |
| 7 | `NetworkPolicy` | same as the gateway | controller | Ingress to this gateway only (section "Ingress"). |
| 8 | `Deployment` | the gateway name | operator | Owned by the gateway object. |
| 9 | `Service` | `vmcp-<gateway name>` | operator | Port 4483. |
| 10 | `ConfigMap` | `<gateway name>-vmcp-config` | operator | |
| 11 | `Secret` | `<gateway name>-hmac-secret` | operator | A session key. The pod gets it as an environment value from a reference. |

The controller sets the gateway object as owner of objects 1 to 3 and 5 to 7 (a patch after the create, because the owner's uid is not known before). One delete of the gateway object then removed all eleven objects in under one second of polling (the control: the same listing found them before).

The credential Secret is not in the list. The operator makes it in advance, with the derived name, and a delete of the gateway leaves it (checked).

Example (names shortened, the h8 values are from the run):

```yaml
apiVersion: toolhive.stacklok.dev/v1beta1
kind: MCPGroup
metadata: {name: tp-registryspikeprofile-891c3a68, namespace: mcp-tools}
spec: {description: "Backends of the tool profile version spike-registry/registryspikeprofile/1"}
---
apiVersion: toolhive.stacklok.dev/v1beta1
kind: MCPExternalAuthConfig
metadata: {name: ts-osvregistryspikeserv-d77a0e3f-noauth, namespace: mcp-tools}
spec: {type: unauthenticated}
---
apiVersion: toolhive.stacklok.dev/v1beta1
kind: MCPServerEntry
metadata: {name: ts-osvregistryspikeserv-d77a0e3f, namespace: mcp-tools}
spec:
  groupRef: {name: tp-registryspikeprofile-891c3a68}
  remoteUrl: http://mcp-osv-proxy.mcp-tools.svc.cluster.local:8080/mcp
  transport: streamable-http
  allowPrivateEndpoint: true              # needed only for a cluster-local address
  externalAuthConfigRef: {name: ts-osvregistryspikeserv-d77a0e3f-noauth}
  headerForward:
    addHeadersFromSecret:
      - headerName: Authorization
        valueSecretRef: {name: toolserver.spike-registry.osvregistryspikeserv.a67c2e70, key: value}
---
apiVersion: toolhive.stacklok.dev/v1beta1
kind: VirtualMCPServer
metadata: {name: tp-registryspikeprofile-891c3a68, namespace: mcp-tools}
spec:
  groupRef: {name: tp-registryspikeprofile-891c3a68}
  serviceAccount: tp-registryspikeprofile-891c3a68     # set: the operator makes no account of its own
  incomingAuth:
    type: oidc
    oidcConfigRef: {name: <chart's MCPOIDCConfig>, audience: <one audience per gateway>}
    authzConfig:
      type: inline
      inline:
        policies:
          - permit(principal, action == Action::"call_tool", resource == Tool::"<entry>_query_vulnerability");
          - permit(principal, action == Action::"list_tools", resource);
  outgoingAuth: {source: discovered}
  config:
    aggregation:
      conflictResolution: prefix
      conflictResolutionConfig: {prefixFormat: "{workload}_"}
      defaultToolVisibility: deny
      tools: [{workload: <entry name>, filter: [query_vulnerability]}]
---
apiVersion: v1
kind: ServiceAccount
metadata: {name: tp-registryspikeprofile-891c3a68, namespace: mcp-tools}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: {name: tp-registryspikeprofile-891c3a68, namespace: mcp-tools}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: Role, name: <the one chart Role>}
subjects: [{kind: ServiceAccount, name: tp-registryspikeprofile-891c3a68, namespace: mcp-tools}]
```

The NetworkPolicy is in the section "Ingress". Each object also carries `ownerReferences` to the gateway.

## What the operator did on its own

Read from the run (section 5 of the log):

- A Deployment, a Service `vmcp-<name>`, a ConfigMap `<name>-vmcp-config` and the HMAC Secret, all owned by the gateway object.
- Because `spec.serviceAccount` is set, no `<name>-vmcp` ServiceAccount, Role or RoleBinding. Control: the chart's `tools-lookup`, which sets none, has `tools-lookup-vmcp`, and that account can read Secrets. Setting the field is what keeps the gateway pod from reading Secrets.
- The pod runs as the ServiceAccount that the controller made.
- The gateway reports `Ready=True`, `observedGeneration` equal to `metadata.generation`, and `discoveredBackends[]` with the entry's name and `status: ready`, 18 seconds after the objects were created. These are the fields `services/control-plane/internal/adapters/toolhive/toolhive.go` already reads for `ToolsAvailable`. The entry's own status has conditions `RemoteURLValidated`, `GroupRefValidated`, `ExternalAuthConfigValidated`, `HeaderSecretsValid` and others.

## ADR constraints

| Constraint | Result | What the run showed |
|---|---|---|
| Names derived with a hash fit DNS label limits | **Possible** | `tp-<20>-<8>` is 32 characters, `ts-<20>-<8>` 32, the longest derived name (the credential Secret) 55, which is under the 253 limit for a Secret. The operator adds `vmcp-`, `-vmcp-config` and `-hmac-secret`: the longest is 44 characters, under 63. |
| One ServiceAccount per gateway, a RoleBinding to one chart Role, with `bind` on that Role only, no `escalate`, no Secrets | **Possible** | The controller account created both. A RoleBinding to a Role that reads Secrets was refused by the RBAC. The same RoleBinding to the one Role was accepted. |
| A Role per gateway with `resourceNames` | **Not possible** (as ADR 0033 said) | Refused by the RBAC: the controller does not hold those rights and has no `escalate`. The cluster admin could create the same Role (control). The one shared Role stays. |
| The credential Secret is named by derivation and read only by that gateway's pod | **Possible** | The gateway pod has an environment value from a `secretKeyRef` to the derived Secret, no plain value. No other pod of the tools namespace refers to it. The pod mounts no Secret volume. The gateway's account cannot get, list or watch Secrets. |
| The controller never reads Secrets | **Possible** | The controller account could not get the credential Secret (the cluster admin could). A search of every object, event and log of the gateway for the credential value, from a file, found nothing. The control: the same dump held the Secret's name. |
| The output guard pins what the controller may write | **Possible, with limits** | See "The output guard". |

How the credential reaches the pod: the operator reads the entry's `headerForward` and writes two environment variables on the gateway Deployment of every gateway whose group holds the entry, one with the header manifest and one with `valueFrom.secretKeyRef` (upstream `cmd/thv-operator/controllers/virtualmcpserver_deployment.go`, `buildHeaderForwardEnvVarsForEntries`, line 623 of v0.67.1). The kubelet resolves it. So a credential reaches only the pods whose group holds that entry, and the entry is in the gateway's own group.

## The output guard

`hack/ci/registry-spike/guard.yaml` is a ValidatingAdmissionPolicy that applies only to the controller's account. It is a key allowlist with these rules. Each was refused on a real API server in a dry run, and each refusal was paired with an accepted object:

- A gateway: derived name; only the spec keys the controller needs (no `podTemplateSpec`, which could mount or read any Secret); `serviceAccount` equal to its own name; `groupRef` equal to its own name; the chart's identity settings by name; outgoing auth `discovered`.
- An entry: derived name; a group with a `tp-` name; the matching auth config; only `addHeadersFromSecret`, with a Secret name that matches the derived pattern.
- A ServiceAccount: a derived name, no `secrets`, no `imagePullSecrets`.
- A RoleBinding: a derived name, one subject (the account of the same name in the tools namespace), the `roleRef` of the one Role.
- A NetworkPolicy: a derived name, ingress only, a pod selector of exactly the gateway's labels.
- Refused as well: a gateway on the account of a chart gateway, a gateway with no `serviceAccount`, a gateway or entry named like a chart one, an entry in the chart's group, an entry that names another team's Secret, a RoleBinding to another subject, a NetworkPolicy that selects every pod.

Limits of the guard, found while writing it:

- A CEL rule can check that a Secret name **matches the pattern** `toolserver.<namespace>.<name>.<8 hex>`. It cannot check that the 8 hex are the hash of the origin, because CEL has no `sha256`. The binding of the name to the origin is therefore a controller rule, not a guard rule. A buggy or compromised controller could name another team's Secret with a correct pattern. The guard still stops any Secret name that does not follow the pattern. What remains open: a wrong controller could name another team's Secret, which has a correct pattern. ADR 0033 section 4 must not claim more than the pattern.
- The guard stops the named account only. The operator is not stopped by it. A gateway that the operator runs under an account of its own (no `serviceAccount` set) can read Secrets in the namespace; the control above shows that for the chart's `tools-lookup`. This is why `spec.serviceAccount` must be set and why the guard refuses a gateway with none.
- The CRD defaults `serviceType` and `sessionAffinity`; the allowlist includes them.

## Ingress

The tools namespace denies ingress by default (the chart's `openagentix-mcp-tools-default`), and each chart gateway has its own policy that names who may call it. A new gateway has none:

- A pod in the tools namespace reached the new gateway (the control for the next line).
- A pod in the `default` namespace did not, before any policy admitted it. The cluster of the run enforces ingress policies, so the answer is real. (Where the network plugin does not enforce them, the script reports that and skips the checks; kind's default plugin does not enforce egress to the internet, see CLAUDE.md. This run's answer for ingress was positive.)
- The controller made a NetworkPolicy named like the gateway, selecting `app=virtualmcpserver` and `toolhive-name=<gateway>` on port 4483. A pod it names reached the gateway; a pod it did not name did not.
- The guard refused a policy that selects every pod.

So **each controller-made gateway needs a NetworkPolicy**, and the controller needs create and delete on `networkpolicies` in the tools namespace. ADR 0033 section 4 did not list that. Who the policy must admit in a real install (the agent runtime and the A2A gate's egress, as `networkpolicy.yaml` does for the chart's gateways) is a design question of the slice; the spike used a test client.

## Tools through the gateway

With the token of the gateway's audience a session opened, `tools/list` returned exactly one tool, and a call answered with the real result of the remote server. A token of another audience and no token were both refused with HTTP 401. A tool of the same server that the profile does not list was refused (the control: the listed call had answered).

The tool name an agent sees is `<entry name>_<tool>`, with the prefix format `{workload}_` that the chart uses: `ts-osvregistryspikeserv-d77a0e3f_query_vulnerability`, 52 characters. ADR 0033's table assumed names like `vulndb_query_vulnerability`. That does not hold with the hash in the entry name. Two ways out, neither tried: `conflictResolution: manual` with a rename in `overrides` (upstream `pkg/vmcp/config/config.go`, `WorkloadToolConfig`, line 596, read from source only), or an entry name without the hash, which fails when two teams use the same server name. The 52 characters are under common 64-character limits for tool names; a longer server name could cross them.

## The chart's gateways stay as they were

Checked during the objects' life and after the delete (sections 8 and 11 of the log): the chart's gateways `tools` and `tools-lookup`, their backends, their uids, their restart counts and the group `tools` were equal to the snapshot. The group of the chart listed no entry of the controller, and the backends of the new gateway were only its own entry. The Helm release manifest holds the chart's gateways and none of the controller's objects, so a Helm upgrade does not own or prune them. The quick start agent called `osv_query_vulnerability` through the chart's profile before, during and after.

## What the spike did not show

- **Mixing seeded and team servers in one gateway.** The stand-in remote was a chart server reached by an entry, which shows that an entry can point at a seeded server's proxy. It was in the tools namespace, where the namespace's default policy admits it. In the layout of ADR 0031 Amendment 1 (proxies in `mcp.servers`'s own namespace) the chart's policy names the allowed gateways one by one, so an entry for a seeded server would need that policy changed. Not tried. The ADR's fallback stays for slice 1: refuse a profile version that mixes seeded and team servers, with a sentence.
- A remote server that really is remote, with a real credential. The header Secret held a value, the reference resolved, and the value was checked to be nowhere readable, but the chart server does not check it, so the run shows that the Secret reached the pod's environment by reference, not that a server accepted it.
- The agent side: a `RemoteMCPServer` for kagent for each gateway. The chart renders one for each chart profile (`kagent.yaml`). Who renders it for a controller-built agent was not traced.
- A gateway's memory and the time for many gateways. One gateway was made.
- `conflictResolution: manual` and renames.
- A change to an existing gateway (a new version): only create and delete.
- Authentication by a real identity provider; the spike used the cluster's ServiceAccount tokens.
- Upstream facts are for ToolHive operator v0.67.1 (commit `2d33d6be`). The paths read: `api/v1beta1/mcpserverentry_types.go` (spec lines 17 to 58, `HeaderSecretRefsValidated` line 120), `api/v1beta1/virtualmcpserver_types.go` (spec line 38, status line 397), `controllers/virtualmcpserver_controller.go` (`ensureRBACResources` line 1440, which returns early when `spec.serviceAccount` is set; the Service name `vmcp-<name>`), `controllers/virtualmcpserver_deployment.go` (`vmcpDiscoveredRBACRules` line 111, which reads ConfigMaps and Secrets). The live run agrees with each of these.

## What it changes

ADR 0033 gets Amendment 1 (the rights, the guard keys, the ingress policy, the tool name, the limit of the Secret-name rule) and loses one item from "Not checked". The fallback for mixed profiles stays.
