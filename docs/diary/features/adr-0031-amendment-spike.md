---
title: Servers namespace spike for ADR 0031, Amendment 1
sidebar_position: 15.98
description: What a throwaway-cluster spike showed about moving the mcp.servers MCPServer objects (osv, fetch) to a namespace of their own and reaching them through an MCPServerEntry of the same name (ADR 0031 Amendment 1, proposed).
---

# Servers namespace spike for ADR 0031, Amendment 1

Issue [#229](https://github.com/openagentix/openagentix/issues/229), ADR 0031 Amendment 1 (proposed, PR #288), section "Spike", and the questions its review added. This page is the record of one spike. It does not describe a feature of the product. Nothing in the chart, the CRDs or the services was changed.

## What was run

The job `e2e (adr 0031 amendment spike, servers namespace)` of `.github/workflows/e2e.yml` (start it by hand with the input `adr0031_amendment`; it never runs on a pull request and never gates a merge) installs the quick start on a kind cluster of a hosted runner with `hack/spikes/adr0031-amendment-values.yaml`: the servers `fetch` and `osv` as the chart's defaults have them, the profile `lookup` (`osv: [query_vulnerability]`), and the tool servers trusting the API server's own tokens so the spike can call them (as `hack/ci/endpoints-ci-values.yaml` does). Then `hack/spikes/adr0031-amendment-spike.sh` (the shared guard `hack/ci/lib/require-ci-context.sh`, a row in `hack/ci/live-scripts.tsv`) runs `hack/spikes/adr0031_amendment_spike.py`.

What the script does, by hand, on top of the install (ToolHive operator `v0.67.1`):

1. Label a namespace `spike-mcp-servers` Pod Security `restricted` and apply a copy of each live `MCPServer` (`osv`, `fetch`) there, with no `groupRef`.
2. In `mcp-tools`, apply an `MCPExternalAuthConfig` (`type: unauthenticated`) and an `MCPServerEntry` of the same name for each server in the shared group, with `remoteUrl: http://mcp-<name>-proxy.spike-mcp-servers.svc.cluster.local:8080/mcp`, `transport: streamable-http`, `allowPrivateEndpoint: true`. While the old `MCPServer` of the same name is still in the group, watch. Then `kubectl delete mcpserver osv fetch -n mcp-tools` and watch.
3. Compare `tools/list`, one allowed call (`osv_query_vulnerability` through `tools-lookup`) and one refused call (`osv_get_vulnerability`, not in the profile) before the move, during the overlap, after the move, and after a restart of the tool servers.
4. Apply hand-written NetworkPolicies (below) and probe from pods.

Runs on the pull request (all `ubuntu-24.04`):

| Run | What it was |
|---|---|
| [46172598468](https://github.com/openagentix/openagentix/actions/runs/46172598468) | First run, with the policies applied before the move. The tool servers could not reach the new proxies; this run is not used for the answers. |
| [46173811120](https://github.com/openagentix/openagentix/actions/runs/46173811120) | Same order. Recovery steps added. Not used. |
| [46175753325](https://github.com/openagentix/openagentix/actions/runs/46175753325) | Policies applied after the functional checks. First run whose functional answers are used. |
| [46176797536](https://github.com/openagentix/openagentix/actions/runs/46176797536) | Adds the restart of the tool servers after the move. |
| [46177925260](https://github.com/openagentix/openagentix/actions/runs/46177925260) | Adds the step-by-step widening of the policies. |
| [46179185561](https://github.com/openagentix/openagentix/actions/runs/46179185561) | The last run: a probe with every label of the tool server pod, and the policies dumped. The answers below come from the last three runs, which agree. |

The full results with every request are the artifact `adr0031-amendment-spike` of each run.

The hand-written policies, applied after the functional checks: in `spike-mcp-servers`, a default deny for ingress; an allow to the proxy pods (`app: mcpserver`) on port 8080 from the shared tool servers (`app: virtualmcpserver` with `toolhive-name` in `tools`, `tools-lookup`) of `mcp-tools` and from the `toolhive-system` namespace; an allow to each server pod (`statefulset.kubernetes.io/pod-name: <name>-0`) from the proxy pods. In `mcp-tools`, one `Egress` policy for the same two tool servers that allows only `spike-mcp-servers` on port 8080.

## Answers

Stop-rule questions first (the amendment's stop rule is 1, 2, 3 and 5; question 16 was added to it by the review).

| # | Question | Answer |
|---|---|---|
| 1 | An `MCPServer` with no `groupRef`, Ready in another namespace, with its proxy Service? | Yes. `osv` and `fetch` both reached `Ready` in `spike-mcp-servers` within 10 s, each with its Service `mcp-<name>-proxy` (and `mcp-<name>`, `mcp-<name>-headless`). |
| 2 | An entry of the same name shows the backend `ready` on the shared tool server and on each profile tool server that lists it? | Yes. `status.discoveredBackends` of `tools` and of `tools-lookup` showed `osv` and `fetch` `ready`, during the overlap and after the old servers were deleted. (This install has the profiles `tools-lookup` only; there is no `tools-lookup-cm`.) Caveat in question 4: this status is the operator's view; a tool server that was running during the move kept calling the old URL. |
| 3 | Tool names unchanged, and the profile filter on `osv` works unchanged? | Yes. `tools-lookup` lists `osv_query_vulnerability` only, before and after. `tools` lists `fetch_fetch`, `osv_get_vulnerability`, `osv_query_vulnerabilities_batch`, `osv_query_vulnerability`, before and after. No name is listed twice during the overlap. |
| 5 | Each runner account: `create statefulsets` yes in the new namespace and no in `mcp-tools`; `get secrets` no in both? | Yes. For `osv-proxy-runner` and `fetch-proxy-runner`: create statefulsets yes in `spike-mcp-servers`, no in `mcp-tools`; get secrets no in both. The full table is question 14. |
| 16 (A) | Overlap, then the names and decisions before and after | **Differs after the move, until the tool servers restart.** During the overlap (the old `MCPServer` and the entry of the same name both in the group): backends `ready`, no condition False, no tool listed twice, no conflict line in the log, and `tools/list` and both decisions through `tools-lookup` identical to before. After the old servers were deleted: `tools/list` through `tools-lookup` and `tools` identical, the refused call refused as before (`403 call denied by authorization policy`), but the **allowed call failed on the tool servers that had been running through the move**: `backend unavailable: tool call failed on backend osv: modern backend returned a transient error`, for a request to `http://mcp-osv-proxy.mcp-tools...` (the old URL). Their logs show both URLs. This held in the three runs, at once and again about 20 s after the delete. After `kubectl rollout restart` of `tools` and `tools-lookup`, the names, the allowed call and the refused call were identical to before the move. A tool server created after the move (the `-workload` variant of question 4) answered the allowed call at once. |

The other questions, in the amendment's order:

| # | Question | Answer |
|---|---|---|
| 4 | `tools/list` and a call through the shared server, `tools-lookup` and its `-workload` variant | Partly. `tools/list` worked through all three. The call through `tools` and `tools-lookup` failed on the running tool servers after the move and worked after their restart (question 16). The `-workload` variant, a copy of `tools-lookup` with a Kubernetes service account issuer config and a Cedar policy for pod-bound tokens of one namespace, created after the move, listed `osv_query_vulnerability` and answered the call with a pod-bound token. |
| 6 | Does the operator create a Secret in the new namespace? | No. `kubectl get secret -n spike-mcp-servers` listed none. |
| 7 | Do the pods start under Pod Security `restricted`? | Yes. See question 13. `baseline` was not needed. |
| 8 | With the policies on, do pods that are not tool servers time out against the proxy, while the tool servers reach it? | Inconclusive on this plugin, and a finding about the policy set. A pod in `default` and a pod in `mcp-tools` that is not a tool server did not reach the proxy after the move (the pod in `mcp-tools` did reach it before the move, so the policy and not the plugin stopped it). A probe pod labelled like a tool server (and one with every label of the tool server pod) reached the proxy (`initialize` HTTP 200), because the policy admits by label, so a pod that carries those labels is admitted. But the real tool servers did **not** work with this policy set: right after it was applied their sessions answered `404 Session terminated` and `tools/list` was empty, and the logs showed discovery timeouts to the new URL. Widening one rule at a time (the server pods accept any pod of their namespace; the proxies accept any pod of `mcp-tools`) did not restore them: widening the ingress rules one at a time did not bring the tool servers back. **The rule that stopped the tool servers was not found.** The only egress policy in `mcp-tools` is the one the spike wrote (`Egress` type for the two tool servers, allowing only the new namespace on 8080), and its isolation of other egress (DNS, the API server) is the first suspect, not proven. The chart slice needs this rule right and must test it on a plugin that enforces egress. |
| 9 | Do discovery and health reach the proxy with no credential, and does the proxy require none? | Yes, before the policies: the entries use an unauthenticated auth config, the backends were `ready` and the tools answered, and `initialize` to the proxy with no `Authorization` header gave HTTP 200. With the hand-written policies on, inconclusive (question 8). |
| 10 | Does `fetch` reach the internet as before? | Partly. The `fetch` tool call through the proxy returned a result before and after the move, but the check for the text of the fetched page ("Example Domain") found it zero times in both, so a fetched page is not shown. Whether the egress rules of a cluster that enforces egress still allow it is inconclusive on this plugin (kind's default plugin does not enforce egress). |
| 11 | One upgrade that moves the servers | Partly. The status of the shared tool server showed both backends `ready` 0.5 s after the delete, and the old runner account, Role, StatefulSet and Service in `mcp-tools` were removed. The tool servers that kept running used the old URL for calls until restarted (question 16), so calls through them failed from the delete until the restart. The time to recover with no restart was not seen within the test (more than 20 s). |
| 12 | Node memory before and after | The runner showed 3344 MiB used and the kind node container 2.432 GiB before; 3336 MiB and 2.437 GiB after. |
| 13 | Pods under `restricted` | Created: for each server a StatefulSet pod (`osv-0`, `fetch-0`, the server) and a Deployment pod (`osv-<hash>`, `fetch-<hash>`, the proxy runner). All four reached Running and ready. No pod was rejected and no event named PodSecurity. `baseline` was not tried. |
| 14 | Runner accounts, can-i, both namespaces | See the table below. |
| 15 | Is the fetch proxy reachable from a pod in `default` and from a pod in `mcp-tools` that is not a tool server? | Before the move: from `default`, not reachable (the chart's default policy in `mcp-tools` admits only its own namespace and the operator namespace); from a pod in `mcp-tools` that is not a tool server, reachable (`initialize` HTTP 200 and a tool call answered). After the move with the policies on: from `default`, not reachable; from a pod in `mcp-tools` that is not a tool server, not reachable. A pod labelled like a tool server: reachable. |
| 17 (B) | Every ServiceAccount left in `mcp-tools` after the move: create pods, statefulsets, deployments, jobs, daemonsets | No for all five resources for each account: `default`, `tools-vmcp`, `tools-lookup-vmcp`, `tools-lookup-workload-vmcp`. The runner accounts of `osv` and `fetch` are gone from `mcp-tools` (the move removed them). |
| 18 (C) | Server-side dry run of Pod Security on `mcp-tools` | `baseline`: no warning. `restricted`: no warning. (`kubectl label --dry-run=server --overwrite namespace mcp-tools pod-security.kubernetes.io/enforce=<level>`.) |
| 19 (D) | An `MCPServer` made by hand in `mcp-tools` after the move | The operator made a ServiceAccount `spike-hand-proxy-runner`, a ServiceAccount `spike-hand-sa`, a Role `spike-hand-proxy-runner` (get, list, watch, create, update, patch, delete on `statefulsets` and `services`; get, list, watch on `pods` and `configmaps`; get on `pods/log`) and a RoleBinding `spike-hand-proxy-runner`, and a StatefulSet and a Deployment. |

Question 14, `kubectl auth can-i <verb> <resource> -n <namespace> --as=system:serviceaccount:spike-mcp-servers:<account>`:

| Account | Namespace | create pods | create statefulsets | create services | get secrets |
|---|---|---|---|---|---|
| `osv-proxy-runner` | `spike-mcp-servers` | no | yes | yes | no |
| `osv-proxy-runner` | `mcp-tools` | no | no | no | no |
| `fetch-proxy-runner` | `spike-mcp-servers` | no | yes | yes | no |
| `fetch-proxy-runner` | `mcp-tools` | no | no | no | no |

## Limits of this spike

- One ToolHive version (0.67.1), one single-node kind cluster, one run of each check after the order of steps was fixed (three runs agree on the answers used).
- kind's default plugin enforces only part of NetworkPolicy. A result of "not reachable" after the policies were applied stands because the same pod reached the proxy before; a result of "reachable" or "works" does not show the policy holds. Egress rules were not shown to be enforced at all. Question 10 and the egress part of question 8 are inconclusive on this plugin.
- The hand-written policy set stopped the real tool servers and the cause was not isolated (question 8). The amendment's policy shape is therefore not shown to work.
- The spike ran with `mcp.virtual.ownServiceAccounts` off, so the tool servers ran under the operator's `<name>-vmcp` accounts.
- The `-workload` variant was a hand copy of `tools-lookup`, not the chart's own variant.
- The shared group has only `osv` and `fetch`; the profile is `tools-lookup`. The profile `tools-lookup-cm` of the full demo, the knowledge base and notify entries, and the endpoint groups are not in this cluster.
- The call used for the decisions is `osv_query_vulnerability` against the real OSV service. The fetched page of `fetch` was not read back (question 10).
- Question 11 was not timed to the end: no recovery without a restart was seen in the time of the test.
- The spike deleted the old servers and applied the entries in two steps, with the entries first. A Helm upgrade may order them differently.
- Mapping to the amendment's own list: 16, 17, 18 and 19 are the four questions the independent review added (A to D); numbers 13, 14 and 15 are the three added by the coordinator.
