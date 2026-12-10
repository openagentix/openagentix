---
title: Compose values files and the installer guards
sidebar_position: 9.76
description: How to merge several Helm values files without losing agents, and what the installer refuses to do on its own (dropped values, knowledge isolation or tool server rights turned off, a cluster that does not enforce NetworkPolicy).
---

# Compose values files and the installer guards

Helm replaces lists. A values file that adds an agent must restate the agents of the file before it, and a shorter `VALUES_FILE` list than the one you installed with removes whole features. This page shows the helper that merges files and the checks the installer makes. Nothing here changes the chart.

## Compose values files

```sh
hack/compose-values.sh -o /tmp/bank-values.yaml components/quickstart/values.yaml examples/use-cases/bank/values.yaml
PROFILE=quickstart VALUES_FILE=/tmp/bank-values.yaml ./install.sh
```

Without `-o` the result goes to standard output. The report goes to standard error. It needs `jq` and the Python `yq` (`pip install yq==3.4.3`).

- These lists are merged by the `name` of their entries: `agents`, `schedules`, `governance.a2a.callers`, `gateway.models`, `mcp.servers`, `mcp.endpoints`, `mcp.profiles` and `gateway.policy.budgetClasses`. `networkPolicy.extraA2ACallers` is merged by `namespace`. The report names every entry it adds and every scalar a later file changes. A value under a key that names a Secret or a key is never shown.
- The same name with different content is refused, with both file names, unless you pass `--later-wins`.
- Security keys (the allow lists of `controlPlane.policy`, `networkPolicy.*`, `governance.a2a.enabled`, `mcp.virtual.incomingAuth.*`, `gateway.policy.*`, `knowledge.access.*`, the egress of agents and others) may not change in a later file without `--later-wins`. A later file that sets a security key to anything but the chart default is refused. `mcp.virtual.ownServiceAccounts` may be turned on but never off, even with `--later-wins`.
- A caller rule, an `extraA2ACallers` namespace or a profile with code mode added by a later file is reported as security-relevant, not refused.
- Every other list is replaced by the later file, as Helm does, and reported.

The use case installers do this for you (`ALSO_COMPOSE`). Read the header of `hack/compose-values.sh` for the full rules. The test is `hack/ci/compose-values-test.sh`.

## What `install.sh` refuses by itself

| Guard | What it stops | How to go on |
|---|---|---|
| Dropped release values (`hack/release-values-diff.sh`) | A run whose values lack key paths or named list entries that the live release holds. It lists up to 30 and exits 1 before it changes anything. A first install passes. | Pass the same `VALUES_FILE` list and `STUB_SCENARIOS` as before, or `ALLOW_VALUE_REMOVAL=1` when the removal is on purpose. A release that cannot be read stops the run even with it. |
| Tool server rights | Turning `mcp.virtual.ownServiceAccounts` from true to false on a live release | `ALLOW_TOOL_SECRET_READ=1` |
| Knowledge base isolation | Turning `knowledge.access.mode: enforce` off | `ALLOW_KB_ACCESS_OFF=1` |
| Header Secrets of endpoints | A run where a Secret of `mcp.endpoints` is missing | Create the Secret first |

The check of dropped values compares paths and entry names, not values. Keys the installer sets itself are not compared (`hack/release-values-ignore.txt`). The three use case installers under `examples/use-cases/` still have their own check.

## Does the cluster enforce NetworkPolicy?

The isolation of tool servers, records endpoints and agent egress is written as NetworkPolicy objects. It holds only when the network plugin enforces them. kind's default plugin does not enforce egress to the internet.

```sh
CHECK_NETPOL=1 ./install.sh                      # probe after the install, report only
CHECK_NETPOL=1 REQUIRE_NETPOL=1 ./install.sh     # a FAIL or INCONCLUSIVE makes the installer exit non-zero, after the install is done
```

The probe (`hack/netpol-check.sh`) starts two throwaway pods in the release namespace (restricted security context, image pinned by digest), checks that the client reaches the server, applies a deny-all ingress policy to the server and checks that the client is cut off. PASS means the plugin enforces ingress policy between pods. If the first step fails or a pod does not start, the result is INCONCLUSIVE and never a PASS. Everything it creates carries the label `app.kubernetes.io/name=oa-netpol-probe` and is deleted on every exit path.

Limit: it says nothing about egress to the internet.

## Live scripts refuse a wrong cluster

The scripts that install or change things on a cluster (`hack/ci/*-live.sh`, `hack/ci/lifecycle-test.sh`, `hack/use-case-eval.sh`) refuse a kube context that is not a named throwaway cluster (kind or k3d). `hack/ci/live-scripts.tsv` lists every such script and its guard, and the section on live scripts in `hack/ci/README.md` says how the guard works. Do not point them at a cluster you use.

More: [Install](../features/install.md), [what works](../what-works.md).
