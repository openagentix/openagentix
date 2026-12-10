---
title: Read-only cluster diagnostics tools
sidebar_position: 9.75
description: How to give a diagnostic agent read-only tools for pods, events, logs, workloads and nodes with cluster-read. The values, the commands, a check, the limits and the ADR.
---

# Read-only cluster diagnostics tools

Use this when an agent should help find why a pod fails, without any way to change the cluster. `cluster-read` (`services/diagnostics`) is a small MCP server with ten typed tools: `pods_list_in_namespace`, `pods_get`, `pods_log`, `events_list`, `workloads_list`, `workloads_get`, `services_list`, `services_get`, `nodes_list` and `nodes_get`. `pods_get` shows the node selector, tolerations and affinity of a pod, the node tools show node labels, and the Service tools show a Service and its ready endpoints (ADR 0025, Amendment 2). It has no tool that writes or runs a command. The design and the limits are in [ADR 0025](https://github.com/openagentix/openagentix/blob/main/docs/decisions/0025-read-only-diagnostic-tools.md). It is off by default, and with it off the render is byte for byte what it was. One recorded exception ([ADR 0024](https://github.com/openagentix/openagentix/blob/main/docs/decisions/0024-availability-defaults.md)): the PodDisruptionBudgets are on by default; `availability.podDisruptionBudgets.enabled=false` gives back the earlier render.

## Turn it on

```yaml
diagnostics:
  enabled: true
  cluster:
    enabled: true
    logNamespaces: [rca-demo]        # pods, events, workloads and pod logs
    statusNamespaces: [kagent]       # pods, events and workloads, never logs
mcp:
  profiles:
    - name: rca
      codeMode: false
      tools:
        cluster-read: [pods_list_in_namespace, pods_get, pods_log, events_list, workloads_list, workloads_get, nodes_list, nodes_get]
agents:
  - name: rca-agent
    toolProfile: rca
```

`nodes: true` (the default of `diagnostics.cluster.nodes`) adds the two node tools. Install with the same `VALUES_FILE` list as every run.

The server runs in the namespace `openagentix-diagnostics`, under its own ServiceAccount, in a tool group of its own. It can get and list a fixed set of resources and has no right on Secrets or ConfigMaps, no `exec` and no `watch`. `install.sh` creates the two bearer Secrets (never printed) and the image, and labels the namespace for Pod Security `restricted`. A Helm-only install must create them first; the comments in `charts/openagentix/values.yaml` above `diagnostics:` say how.

The render refuses: `networkPolicy.enabled` false, `observability.capture.content` true, a platform namespace, `kube-system` or `openagentix-diagnostics` as a log namespace, code mode or an outbound tool such as `fetch` in the same profile (unless `diagnostics.allowWith` names that tool), and a diagnostics profile for definitions or container agents unless `diagnostics.allowDefinitions` is true. With `diagnostics.apiServerCIDRs` empty it also refuses, unless `diagnostics.allowAnyApiServerAddress` is true. The installer sets the CIDRs itself.

## Check that it works

```sh
kubectl get deploy,svc,sa -n openagentix-diagnostics
kubectl auth can-i get secrets -n rca-demo --as=system:serviceaccount:openagentix-diagnostics:cluster-read    # expect: no
```

`install.sh` fails when a tool server of the group has a backend with a `DiscoveredAuthConfig-*` condition that is False (`hack/diagnostics-check.sh`). Then ask the agent about a failing pod in a log namespace. The live check is the `diagnostics` input of the `e2e` workflow (`hack/ci/diagnostics-live.sh`).

## Limits

- An agent on these tools can read the logs of the listed namespaces. Logs can hold text that people or attackers wrote, so treat them as untrusted. Read ADR 0025 before you list a namespace.
- The live job's real calls use API server tokens, not Substrate's actor tokens. A root-cause run by an agent is proven in the software-org use case in CI with the stub model scripting the run, and was measured on one real model (`claude-haiku`, 24 of 24 case runs over 3 runs, a small sample) (`examples/use-cases/software-org`).
- Every tool server of the tool group holds the bearer value, and by default every tool server can read Secrets in the tools namespace. See [Tool servers that cannot read Secrets](./tool-servers-without-secret-reach.md).
- k3s and managed clusters were not tried.

More: [Diagnostics](../features/diagnostics.md), [what works](../what-works.md).
