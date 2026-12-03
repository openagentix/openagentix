---
title: Tool servers that cannot read Secrets
sidebar_position: 9.73
description: How to run every tool server under an account with no right on Secrets, with mcp.virtual.ownServiceAccounts. The value, the commands, a check, the limits and the ADR.
---

# Tool servers that cannot read Secrets

By default the tool group operator makes the account of each tool server, and that account can get, list and watch every Secret in the tools namespace (`mcp.namespace`, `mcp-tools` by default). So one tool server could read the header credential of another. [ADR 0031](https://github.com/openagentix/openagentix/blob/main/docs/decisions/0031-tool-server-secret-reach.md) adds an opt-in that closes this reach.

## Turn it on

```yaml
mcp:
  virtual:
    ownServiceAccounts: true     # default false
```

Or add `components/tools/own-service-accounts-values.yaml` to the `VALUES_FILE` list. The full demo list in the [README](https://github.com/openagentix/openagentix#full-demo-install) includes it.

With it on, the chart writes a ServiceAccount, a Role with no right on Secrets and a RoleBinding named `openagentix-<tool server>` for every tool server it renders, and names the account in the tool server's spec. The header credentials of `mcp.endpoints` still reach the pods as environment values from Secret references, which the kubelet resolves. The pod never reads a Secret through the API.

Turn it on between runs: every tool server restarts once. It is a platform switch. Keep it in the `VALUES_FILE` list of every later run, the use case installers included (`--beside-full-demo`, `ALSO_COMPOSE`). `hack/compose-values.sh` lets a later file turn it on and never off.

## Move the proxies of `mcp.servers[]` out of the tools namespace

The proxy runner of each `mcp.servers[]` entry (`fetch`, `osv`) needs the right to create StatefulSets and Services, and the operator puts that right back if you remove it. So these proxies should not sit in the namespace that holds your header credentials. [ADR 0031 Amendment 1](https://github.com/openagentix/openagentix/blob/main/docs/decisions/0031-tool-server-secret-reach.md) moves them to a namespace of their own. It is off by default.

```yaml
mcp:
  serversNamespace: openagentix-mcp-servers     # default "": the servers stay in mcp.namespace
```

Or add `components/tools/servers-namespace-values.yaml` to the `VALUES_FILE` list (the full demo list in the README has it). With a name set:

- `install.sh` makes the namespace, marks it with the label `openagentix.io/servers-namespace=<release>` and sets Pod Security `restricted`. The chart does not make it. **The namespace must be one the installer made, and nothing else may live in it.** An existing namespace without the label is refused. `ALLOW_SERVERS_NAMESPACE_ADOPT=1` adopts an empty one only (no pods, Secrets, RoleBindings or ServiceAccounts other than `default`). The chart also refuses the namespaces of the A2A callers (`governance.a2a.callers`, `networkPolicy.extraA2ACallers`) and of the diagnostics tools (`logNamespaces`, `statusNamespaces`), and the control plane refuses an egress host inside it.
- The `MCPServer` objects live there, with no `groupRef`. The shared tool group reaches each one through an `MCPServerEntry` with the same name in `mcp.namespace`, so profiles, filters and tool names do not change.
- A default deny for ingress, then one rule for the proxy of each server (the tool servers that call it, on the proxy port, and the ToolHive operator's namespace) and one for each server pod (only its own proxy). There is no egress policy, so `fetch` still reaches the internet.
- `install.sh` restarts every tool server whose group holds a moved server, because a tool server that ran through the move keeps calling the old address until it restarts. The status of the operator does not show it. **Calls to `fetch` and `osv` fail from the move until that restart.** With Helm alone, restart the tool server Deployments by hand (`kubectl rollout restart`), and turn it on between runs. An agent may also lack its tool for a short time after the restart (seen once, 44 s, in CI).
- The install check fails when an `MCPServer` is left in `mcp.namespace`, when a runner account does not exist or can create pods or read Secrets, when any ServiceAccount left in `mcp.namespace` can create pods, StatefulSets or Deployments, or when the new namespace holds a Secret, a ServiceAccount that is not a runner account, or another RoleBinding. The same check of the new namespace also runs before the apply.
- With `networkPolicy.enabled=false` the proxies are open to the whole cluster: `install.sh` and the install notes warn about it.
- `install.sh` refuses to set the value back to `""` on a live release unless `ALLOW_SERVERS_IN_TOOLS_NAMESPACE=1`. It is a platform switch like the one above: keep it in the list of every run, and `hack/compose-values.sh` lets a later file name it and never empty it.

What it does not claim: the runners can still create pods, in their own namespace, which holds no credential. The namespace is not closed to the internet or to other pods where the network plugin does not enforce NetworkPolicy (run the install with `CHECK_NETPOL=1 REQUIRE_NETPOL=1`). The entry has no credential: the network policy is its boundary.

## What the installer does for you

- It asks `kubectl auth can-i` for each account and stops the install when one can get or list Secrets or create pods, StatefulSets or Deployments.
- It checks that every backend of every tool server is ready, because a missing right shows as a dropped backend, not as a tool server that is not Ready.
- It removes the old operator accounts only after the Deployment runs under the new one.
- It refuses to turn the value from true to false on a live release unless `ALLOW_TOOL_SECRET_READ=1`. A plain `helm upgrade` does not refuse.

## Check that it works

```sh
kubectl auth can-i get secrets -n mcp-tools --as=system:serviceaccount:mcp-tools:openagentix-tools    # expect: no
kubectl get serviceaccount,role,rolebinding -n mcp-tools | grep openagentix-
```

The tool server names depend on your profiles (`tools`, `tools-<profile>`, `tools-<profile>-workload`). The CI job `e2e (tool server accounts)` (input `tool_accounts`, `hack/ci/tool-accounts-live.sh`) runs the installer five times as a user would (off, on, refused, back-off and more; see the feature page).

## Limits

- It does not close the namespace. The ToolHive operator, people with rights in the namespace, pods created there and the proxies of `mcp.servers[]` can still read or reach the credentials. The header value stays an environment value of every pod of the tool group.
- Entries whose auth type reads a Secret at run time (`tokenExchange`, `headerInjection`, `xaa` in ToolHive 0.67.1) are refused while it is on.
- The proxies of `mcp.servers[]` (`fetch`, `osv`) can create pods in `mcp.namespace` unless you set `mcp.serversNamespace` (next section). A server that someone makes by hand in `mcp.namespace` is not covered by it.
- Proven on one kind cluster in CI. See [what works](../what-works.md).

More: [Tool server accounts](../features/tool-server-accounts.md).
