# ADR 0031: credentials of tool endpoints, and tool servers that cannot read the Secrets of the tools namespace

Status: Accepted (2026-11-28)
Date: 2026-11-28
Issue: https://github.com/openagentix/openagentix/issues/229 (reference use cases; the follow-up named in ADR 0026 decision 12)
Replaces: none. The follow-up record that ADR 0026 A3 and decision 12 name for the Secret reach of every tool server in `mcp.namespace`. Builds on ADR 0025 section 4 and Amendment 1, and ADR 0026 A3 and A4. Closes one open row of ADR 0030 (accepted, PR #275). See "Relation to other records".

The 7-day review period was waived by the maintainer on 2026-11-28; an independent review was done and its changes are in this text. The owner's decisions on the open questions are at the end, under "Decisions on the open questions".

> **Note (2026-12-27), from [ADR 0033](0033-governed-registry.md).** With the governed registry on, the control plane writes tool gateway objects, ServiceAccounts and RoleBindings in `mcp.namespace` (never a Secret right), so "it writes nothing in `mcp.namespace`" below no longer holds then. The registry requires `mcp.virtual.ownServiceAccounts: true` and `mcp.serversNamespace` set.

Today every tool server (the ToolHive `VirtualMCPServer` pods) in `mcp.namespace` runs under a ServiceAccount whose Role, made by the ToolHive operator, can get, list and watch every Secret in that namespace. So the header credential of one use case's endpoint is readable by the tool server of another use case. This record gives each tool server a ServiceAccount and a Role that the chart writes, with no right on Secrets, so the tool server accounts lose their Secret reach, and names it in the tool server's spec, which makes the operator create no ServiceAccount and no Role for it. Credentials still reach the tool server as environment values from Secret references, which the kubelet resolves; the pod never needs to read a Secret through the API. Off by default; with the new value unset, the chart renders byte for byte what it renders today. A spike on a throwaway cluster answered the fifteen questions of "Spike" as expected, with one partial answer (the ConfigMap rule stays); see "Spike results". The chart render, the install check and the use cases are not built and stay *unverified* until the slices below are done.

## Context

### What the platform shows today

- **The live answer.** The bank and equipment live runs (`docs/diary/what-works.md`, rows "Bank use case on `mcp.endpoints`" and "Equipment use case on `mcp.endpoints`") recorded that `kubectl auth can-i get secret` for the shared tool server's ServiceAccount answers yes. ADR 0026 decision 12 accepted that as a stated risk for the reference use cases, with this record as the follow-up.
- **What lives in `mcp.namespace` as Secrets.** The header Secrets of `mcp.endpoints[].auth` (the records services of the bank and equipment use cases), the bearer values of the diagnostics servers (ADR 0025 section 5), the per-caller values of ADR 0030 once built, and Secrets the ToolHive operator makes for each tool server's own use.
- **How a credential reaches a tool server.** The chart renders `headerForward.addHeadersFromSecret` on an `MCPServerEntry` next to an `MCPExternalAuthConfig` of `type: unauthenticated` (`charts/openagentix/templates/endpoints.yaml`). The ADR 0025 spike showed that the operator puts the value into every tool server pod of the group as an environment value **by Secret reference**, which the kubelet resolves when it starts the container.
- **What the chart renders on every tool server.** `outgoingAuth: {source: discovered}` and no `serviceAccount` (`charts/openagentix/templates/mcp.yaml`, which renders all tool servers: the shared one, one per profile, and the `-workload` variants of ADR 0019).
- **Network policy** already keeps a tool server of another group from reaching an endpoint (ADR 0026 A5). The gap is the credential, not the connection.

### What ToolHive 0.67.1 does

The version is pinned by `components/tools/install.sh` (`TOOLHIVE_VERSION=0.67.1`). The CRDs and the operator are not vendored in this repository; `make test-apiserver` fetches the CRDs at that version. The facts below were read on 2026-11-28 in a clean checkout of the ToolHive source at tag v0.67.1 (tag object 807cace, commit 2d33d6b; Apache-2.0), files named relative to its root. They are readings of code, not runs.

- **The Role of a tool server.** `cmd/thv-operator/controllers/virtualmcpserver_deployment.go` defines two rule sets. `vmcpDiscoveredRBACRules`, used for `outgoingAuth.source: discovered` (our case): get, list and watch on `configmaps` and `secrets`; get, list and watch on `mcpgroups`, `mcpservers`, `mcpremoteproxies`, `mcpserverentries`, `mcpexternalauthconfigs`, `mcptoolconfigs`; get on `virtualmcpservers`; update and patch on `virtualmcpservers/status`. `vmcpInlineRBACRules`, used for `source: inline`: only the last two.
- **Who owns it.** `ensureRBACResources` in `virtualmcpserver_controller.go` creates the ServiceAccount `<name>-vmcp`, a Role and a RoleBinding with "create or update" calls (`cmd/thv-operator/pkg/kubernetes/rbac/rbac.go`), on every reconcile, with a periodic requeue as a safety net. The operator does not watch Roles, so **an edit to that Role is put back** at the next reconcile of the tool server (an event, or the 30 s requeue). The chart cannot narrow it in place.
- **The way out the CRD offers.** `VirtualMCPServer.spec.serviceAccount`: "the name of an already existing service account to use by the Virtual MCP server". When it is set, `ensureRBACResources` returns at once: the operator creates no ServiceAccount, Role or RoleBinding, and the Deployment runs under the named account (`serviceAccountNameForVmcp`).
- **What the tool server reads at run time.** In discovered mode the tool server watches its group's entries with a cache limited to its namespace (`pkg/vmcp/k8s/manager.go`), and watches ConfigMaps for the CA bundles of entries (`pkg/vmcp/k8s/backend_reconciler.go`). Header values of `headerForward.addHeadersFromSecret` are taken from environment names (`pkg/vmcp/workloads/k8s.go`), not read from the API. The tool server reads a Secret through the API only for auth types that need one at run time (`headerInjection`, `tokenExchange`, `xaa`, in `pkg/vmcp/auth/converters/`), and the chart renders none of these. The session key is an environment value from a Secret reference too (`virtualmcpserver_deployment.go`).
- **Other ToolHive pods.** The proxy of an `MCPServer` (the `fetch` and `osv` servers) gets a Role with no rule on Secrets, but with create on StatefulSets and Services in its namespace (`defaultRBACRules` in `mcpserver_controller.go`), which is pod creation. The operator itself has get, list and watch on Secrets (its RBAC markers) and, in the operator chart's default `operator.rbac.scope: cluster`, in every namespace.
- **Outgoing auth types.** The `MCPExternalAuthConfig` type is one of `tokenExchange`, `headerInjection`, `bearerToken`, `unauthenticated`, `embeddedAuthServer`, `awsSts`, `upstreamInject`, `obo`, `xaa` (`cmd/thv-operator/api/v1beta1/mcpexternalauthconfig_types.go`). None sends the tool server's own Kubernetes ServiceAccount token to a backend. `tokenExchange` exchanges the caller's incoming token at a token endpoint, with a client secret from a Secret.

## Options

| Option | What it gives | What it costs | Checked how |
|---|---|---|---|
| A. Do nothing (ADR 0026 decision 12) | Nothing to build | A compromise of any tool server pod gives every credential in `mcp.namespace` | Live `auth can-i` answers |
| B. A namespace per credentialed tool group | Each tool server's Secret reach is its own group's Secrets, whatever the operator grants; the structural answer named in ADR 0026 | Moves tool servers out of `mcp.namespace`, which about 50 references in the chart templates key on (refusal lists, ingress and egress policies, the kb and notify ingress, the guard, the runtime's tool URLs); one OIDC config, telemetry config and default policy per namespace; every tool URL of a moved group changes | Read in the templates; nothing run |
| C1. Narrow the operator's Role in place | Small | The operator puts the Role back on the next reconcile. Rejected | Source, `ensureRBACResources` |
| C2. A ServiceAccount and Role the chart writes per tool server, named in `spec.serviceAccount`, with no rule on Secrets | Same pods, same namespace, same URLs; the operator creates no Role for it; the reach to every Secret goes | The chart owns rights that upstream defined; an upstream change of what the tool server reads can break it, so the spike and the install check are needed on every ToolHive version bump | Source, `ensureRBACResources` and the runtime readers; the spike (run 46131733146), Role applied by hand |
| C3. `outgoingAuth.source: inline` | The operator's own minimal Role, no Secret rule | A different upstream path than the one shown in the ADR 0025 spike and the two live use cases: backends are written statically by the operator, and every backend's auth is listed in each tool server's spec | Source; nothing run |
| D. No shared credential: the endpoint checks the tool server's own projected token (audience-bound), by TokenReview or by the cluster's keys | No header Secret at all; tokens expire and rotate | ToolHive 0.67.1 cannot send it. It would need an upstream auth type, or an extra container in each tool server pod that reads a token file and adds the header (not checked that the pod template accepts one); and every endpoint must check tokens: TokenReview needs a cluster-wide grant for the endpoint, the keys need egress to the API server. A third-party endpoint cannot do it at all | CRD enum; nothing run |

### Cost on an 8 GB single node

| Option | Pods | Memory | Objects |
|---|---|---|---|
| B | None new (tool servers move) | None new | Per moved group: a namespace, its default policies, an OIDC config and a telemetry config; the moved tool servers restart with new URLs |
| C2 | None | None | One ServiceAccount, one Role and one RoleBinding per tool server; tool servers restart once when the switch is turned on |
| C3 | None | None | None; tool servers restart once |
| D | One more container per tool server pod of a credentialed group | Not measured | A token audience per endpoint; a grant for each endpoint that uses TokenReview |

## Decision

**Option C2**, confirmed by the spike ("Spike results"). D stays the direction for later, together with the gate token of ADR 0021 (proposed, PR #142) and identity in 0.4.

Why C2: the tool server accounts lose their reach to every Secret, with no new pod, no move, no new URL and no change to the policies, the guard or the catalog. It uses a field the CRD offers for this purpose, and the upstream code skips its own Role when the field is set. It keeps the discovered mode that the spike and the live use cases run on. Its weakness is that the chart now owns the list of rights, so a future ToolHive version that needs more would fail; the install check below makes that loud instead of silent.

### Chart value

```yaml
mcp:
  virtual:
    ownServiceAccounts: false    # true: the chart writes a ServiceAccount, a Role with no right on Secrets and a RoleBinding for every
                                 # tool server in mcp.namespace, and names the account in it. false (default): the tool group operator
                                 # makes them, and every tool server can read every Secret in mcp.namespace
```

One boolean. No new field on a resource. The words are the chart's own; no upstream word is in the value name.

### Render with `ownServiceAccounts: true`

For every tool server the chart renders (the shared one, each profile, each `-workload` variant):

- a ServiceAccount `openagentix-<tool server name>` with `automountServiceAccountToken` left to the pod (the tool server needs its token for the API);
- a Role of the same name with exactly these rules: get, list and watch on the ToolHive resources the upstream discovered rules name (`mcpgroups`, `mcpservers`, `mcpremoteproxies`, `mcpserverentries`, `mcpexternalauthconfigs`, `mcptoolconfigs`); get on `virtualmcpservers` and update and patch on `virtualmcpservers/status`, both limited by `resourceNames` to its own object; get, list and watch on `configmaps` (the CA bundle watch; without it the spike saw repeated `configmaps is forbidden` watch errors). Nothing on `secrets`. Nothing else;
- a RoleBinding of the same name to that ServiceAccount;
- `spec.serviceAccount: openagentix-<tool server name>` on the tool server.

While it is on, the chart refuses an entry whose auth type reads a Secret at run time (`tokenExchange`, `headerInjection`, `xaa` in 0.67.1); such a type needs `get` on exactly its Secrets by `resourceNames`, in a later amendment.

Chart tests: the default, quick start and full demo renders byte-identical with the value false; with true, every tool server names an account of the chart, and no Role, ClusterRole or binding in the render gives such an account any verb on Secrets; a Role names only its own tool server in `resourceNames`; no rendered ConfigMap in `mcp.namespace` carries a value from a Secret; an entry with one of the three auth types above is refused while the switch is on.

### Install check and clean-up

- After the apply, `install.sh` runs `kubectl auth can-i get secrets`, `list secrets`, `create pods`, `create statefulsets` and `create deployments` in `mcp.namespace` as each tool server's account, and fails the install when any answers yes, with the account's name. It also runs the ADR 0026 A4 check (every backend `ready`, no `DiscoveredAuthConfig-*` False), because a missing right shows up as a dropped backend, not as a tool server that is not Ready.
- After the tool servers run under the new accounts, `install.sh` deletes the operator's old ServiceAccount, Role and RoleBinding of each (`<name>-vmcp`), which otherwise stay until the tool server is deleted (they carry an owner reference to it). With Helm alone, the operator's old `<name>-vmcp` objects stay until deleted; nothing runs as them. Turning the switch back to false makes the operator create them again.
- Turning the value from true to false on a live release is refused by `install.sh` unless `ALLOW_TOOL_SECRET_READ=1`, so a values file left out of a run cannot silently give the reach back.

### What this closes, and what stays

| Threat | After this record |
|---|---|
| A tool server pod of group A reads the header Secret of group B's endpoint through the API | Closed for the tool server accounts: they have no right on Secrets. Workloads whose upstream Role may create pods in `mcp.namespace` stay under the operator trust row |
| A tool server reads ADR 0025's bearer values or ADR 0030's per-caller values of another group | Closed for the tool server accounts, the same way |
| A tool server pod of group A reaches group B's endpoint | Already stopped by the egress and ingress policies (ADR 0026 A5) |
| Every tool server pod of a group holds, as environment values, the header values of every entry of the group | Stays (upstream behaviour, spike). The group is the unit of trust |
| Anyone who can create pods, or read Secrets, in `mcp.namespace` | Stays. That is operator trust |
| The proxies of `mcp.servers[]` can create pods in `mcp.namespace` (upstream Role) | Stays; a namespace of their own is a later step |
| The ToolHive operator reads Secrets in every namespace | Stays. It is trusted like a cluster component |
| The header value is static and needs a tool server restart to change | Stays (ADR 0026) |
| The endpoint cannot tell agents apart | Stays (ADR 0026 A8, until 0.4 identity) |

### Not added

- **No admission policy** that refuses a tool server in `mcp.namespace` without `spec.serviceAccount`. Whoever can create such an object there can also create a pod that mounts any Secret there, so the policy would add a rule without a boundary.
- **No status field.** The controller does not read RBAC of tool servers and cannot verify it; no status says the tool servers lack Secret reach. The evidence is the install check and the live proof, recorded in `what-works.md`.
- The control plane is not touched. It never reads Secrets, and it writes nothing in `mcp.namespace`.

### What must not be claimed

- that no one in the tools namespace can read a credential (operators, pods created there and the ToolHive operator can);
- that no workload in `mcp.namespace` can reach a credential (the `mcp.servers[]` proxies may create pods there);
- that credentials are isolated per tool server or per profile (they are per tool group, held as environment values by every pod of the group);
- that credentials are short-lived or rotated;
- that the endpoint knows which agent called;
- that the tool server accounts lack Secret reach on an install where the install check did not run, or on a ToolHive version other than the one the spike ran on.

### Migration: the three use cases beside a full demo

- The value is a platform switch. A file `components/tools/own-service-accounts-values.yaml` sets it; it goes into the full demo's `VALUES_FILE` list once and then on every run of every installer, the use case installers with `--beside-full-demo` and `ALSO_COMPOSE` included. `mcp.virtual.ownServiceAccounts` joins the security keys of `hack/compose-values.sh`, and the use case installers' release-values guard accepts it when it is in `VALUES_FILE`.
- Turning it on restarts every tool server once (a new account in the pod template). Agents in a run at that moment may see a failed tool call. Turn it on between runs.
- The use case live scripts (`hack/ci/endpoints-live.sh`, `hack/ci/bank-live.sh`, `hack/ci/equipment-live.sh`, `hack/ci/diagnostics-live.sh` and `hack/ci/rca-live.sh`) change their `auth can-i get secret` step from "yes, the accepted risk" to "no". The software organisation's diagnostics group is covered the same way, because its tool servers are rendered by the same template.
- `docs/diary/what-works.md` rows for the bank, equipment and diagnostics tool servers change "every tool server can read every header Secret" to the result of the live proof, with the limits above. ADR 0026 and ADR 0025 get a short dated note pointing here, each in its own pull request.

## Spike

On a throwaway kind cluster with its own kubeconfig (never the maintainer's cluster), ToolHive 0.67.1, the stub model, no paid call: the full demo values plus one endpoint group with a header credential, the diagnostics group, and one `-workload` variant, with `spec.serviceAccount` and the Role above applied by hand (the chart slice comes after). Each question is answered yes or no in the diary, with the commands and outputs.

1. With `spec.serviceAccount` set, does the operator create no ServiceAccount, Role or RoleBinding for that tool server, and leave the chart's alone across a reconcile, a spec change and an operator restart? (expected yes)
2. With a Role that has no rule on Secrets, does each tool server become Ready and list every backend of its group as `ready` in `status.discoveredBackends`: the endpoint with a header from a Secret, the kb mirror, notify, and in the shared group the `fetch` and `osv` servers? (expected yes)
3. Does `tools/list` and a call work through each, and does the endpoint receive the header value? (expected yes)
4. Do `kubectl auth can-i get secrets` and `list secrets` in `mcp.namespace`, as each account, answer no, and does a pod that runs as that account get 403 on a Secret read? (expected yes)
5. Does any log line of a tool server show a refused read (forbidden) during start, discovery, an entry added while it runs and a backend restart? (expected no)
6. Does the `-workload` variant still accept a pod-bound token of a container agent and refuse one with another audience? (expected yes)
7. Is the Role enough without the ConfigMap rule? (if yes, the chart drops it)
8. Does the status of the tool server keep updating with `virtualmcpservers/status` limited by `resourceNames` to its own object? (expected yes)
9. Do the operator's old `<name>-vmcp` account, Role and binding stay after the switch, and does deleting them make the operator create them again? (expected: they stay; not created again)
10. Node memory before and after, and the restart time of the tool servers when the switch is turned on.
11. As each tool server account: do `can-i create pods`, `create statefulsets`, `create deployments`, `get pods/exec` and `create pods/attach` in `mcp.namespace` all answer no? (expected yes)
12. As each account of an `mcp.servers[]` proxy: what does `can-i create statefulsets` answer? (recorded; expected yes, the upstream Role)
13. Is each tool server's own session Secret still created, and does the pod start? Does a session continue across a tool server restart, or fail cleanly?
14. Do a `helm upgrade` with the switch on, an operator restart and a re-install of the operator at the same version leave the chart's ServiceAccount, Role and RoleBinding as Helm wrote them?
15. Under the new account, are the pod's volumes and environment sources the same as today, with nothing new?

Stop rule: if question 1, 2, 3 or 4 is answered against the expectation, the chart slice does not start. (They were not; see "Spike results".)

## Spike results

Run [46131733146](https://github.com/openagentix/openagentix/actions/runs/46131733146) of the `e2e` workflow (input `adr0031`, job `e2e (adr 0031 spike, tool server accounts)`, PR #277), recorded in `docs/diary/features/adr-0031-tool-server-spike.md`. A kind cluster on a hosted runner, the quick start with the CI values of the endpoints job, the stub model, no paid call. ToolHive as running: operator image, both charts and the tool server image all v0.67.1. Four tool servers (`tools`, `tools-lookup`, `tools-lookup-cm` and `tools-disputes` with two endpoints that take a header from a Secret), each switched by hand to a ServiceAccount and the Role of "Render with `ownServiceAccounts: true`".

| # | Answer |
|---|---|
| 1 | Yes. No operator ServiceAccount, Role or RoleBinding for a tool server with the field set; the hand-written objects unchanged across an event, a spec change and an operator restart |
| 2 | Yes. Every backend `ready` on each tool server (`osv`, and both endpoints on `tools-disputes`) |
| 3 | Yes. Tool lists and answers identical before and after; the endpoint received its header on every request |
| 4 | Yes. `can-i get` and `list secrets` answered no for each account (yes for the operator's accounts before); a pod as the new account got 403 on a Secret read, a pod as the old account got 200 |
| 5 | No forbidden or RBAC line in any tool server log at start, with an entry added while running, and with a backend restart |
| 6 | Yes. A `-workload` variant accepted a pod-bound token with its audience and refused another audience (401 `invalid audience`) |
| 7 | Partly. Without the ConfigMap rule the tool server kept working, but its log filled with repeated `configmaps is forbidden` watch errors. The rule stays |
| 8 | Yes. Status kept updating with `resourceNames` on the own object; `can-i` no for another tool server's name |
| 9 | The old `<name>-vmcp` objects stay after the switch and are not created again once deleted |
| 10 | Node 2.479 GiB before, 2.537 GiB after (whole node, one more test tool server running); each tool server Ready with all backends about 16 s after the switch |
| 11 | No for create pods, statefulsets, deployments, `pods/exec` and `pods/attach`, for each account |
| 12 | Recorded for the one `mcp.servers[]` proxy of that install, as the upstream Role says |
| 13 | The session Secret is still made and reaches the pod as an environment value from a Secret reference; a session ends cleanly on a restart (404) and a new one works |
| 14 | A Helm upgrade and an operator restart changed nothing in the hand-written objects |
| 15 | No new or missing volume or environment source |

The stop rule did not trigger, so `outgoingAuth.source: inline` was not tried. **Limits:** one ToolHive version, one single-node kind cluster, one complete run; one shared-group server (`osv`) and one endpoint group, with no knowledge base mirror, notify or diagnostics group in the cluster; the incoming side used the API server's own tokens, not the identity provider of a real install; the Role was applied by hand, so the chart render, the admission policies and the install check were not exercised; memory is for the whole node; no `osv` tool call was made (the header was tested on `echo` only); question 7 ran with no CA bundle ConfigMap on any entry; in question 14 `spec.serviceAccount` survived a Helm upgrade only through the three-way merge of a field patched by hand, since the chart does not render it yet.

**If a later ToolHive version breaks this,** the fallbacks stay on record: `outgoingAuth.source: inline` (C3), then a namespace per credentialed group (B). Each would need its own amendment.

## Consequences

- Possible: credentials of several use cases in one tools namespace, where a compromise of one group's tool server does not give another group's credential through the API.
- Harder: the chart owns the rights of tool servers; each ToolHive version bump re-runs the spike's questions 2 to 5 and the install check.
- Ruled out for now: a shared credential that tool servers do not hold at all (option D); per-agent credentials.
- Security impact: narrows what every tool server account may read in `mcp.namespace` when the value is on. No new pod, no new network path, nothing new leaves the cluster, nothing new is logged. The control plane is unchanged and reads no Secret. Security-relevant: the chart slice gets an independent review before merge.
- Compatibility: none with the default. With the value on, every tool server restarts once; the old operator objects are removed by the installer.
- Proof needed: the spike (done, with the limits in "Spike results"), then the tests and live checks of the slices.

## Relation to other records

| Record | Relation |
|---|---|
| ADR 0026 | The follow-up of A3 and decision 12. This record narrows the reach in place; the namespace per credentialed group stays on record as a fallback |
| ADR 0025 | Amendment 1's note on Secret reach applies to the diagnostics bearer values; they are covered by the same switch |
| ADR 0030 (accepted, PR #275) | Its per-caller values for the knowledge base live in `mcp.namespace`; this record removes their reach from other groups' tool server accounts (row 5 of its section 7) |
| ADR 0021 (proposed, PR #142) | Its gate token and option D are the way to a credential the tool server does not hold as a static value |
| ADR 0019 | The `-workload` variants get accounts like every other tool server |

## Slices

Each slice is one pull request that `Refs #229`, tests first, off by default, with a changelog line when users can see it.

1. **This record.** Docs build.
2. **Spike** (done, PR #277, run 46131733146). Diary entry with each answer, the commands, the outputs and the limits; this record amended with the result. The chart slice's live check covers what the spike did not: the knowledge base mirror, notify and the diagnostics group.
3. **Chart and installer** (security-relevant, independent review). The value, the three objects per tool server, `spec.serviceAccount`, the install check, the clean-up of the operator's objects, the refusal to turn it off, the compose security key. Chart tests as above. `make test-apiserver`: the rendered objects pass a server-side dry run against the ToolHive CRDs at the pinned version, and `kubectl auth can-i` as each rendered account answers no for Secrets on the real API server. Installer tests with fakes: a yes from `can-i` fails the install with the account's name; the clean-up deletes only `<name>-vmcp` objects of tool servers the chart renders. Live, in CI on kind (the `e2e` workflow with endpoints and diagnostics, the knowledge base and notify on): every backend `ready` on every tool server the chart renders, the knowledge base mirror, notify and the diagnostics entries included, and on one `-workload` variant; the install check runs and passes; a call through each group reaches its endpoint with its header, `can-i` no for every account, no forbidden line in any tool server log.
4. **The use cases.** The switch in the full demo list; the bank, equipment and software organisation live scripts with it on, beside a full demo (`--beside-full-demo`, `ALSO_COMPOSE`), on a throwaway cluster, with the incoming side through the full demo's identity provider; `can-i` steps flipped to no; `what-works.md`, the use case READMEs and the diary with the limits.

## Not checked / open points

- *Unverified*: the chart render and install check; the knowledge base mirror, notify and the diagnostics group under the new accounts; the incoming side with the identity provider of a real install; whether a later ToolHive version adds a run-time read that this Role lacks; whether the pod template of a tool server accepts an extra container (option D).
- Read again before quoting: the ToolHive version in `components/tools/install.sh`, its discovered and inline rules, `spec.serviceAccount`, and the list of auth types.

### Settled by the spike

- **C2 or B.** C2: the spike answered questions 1 to 4 as expected.
- **The ConfigMap rule.** It stays (question 7).
- **Fallback order.** Not needed now; C3 and B stay on record in "Spike results".

## Decisions on the open questions

These were the open questions of the proposed record. The owner decided them on 2026-11-28, as below.

1. **Default.** Decided, as recommended: off in this record, as every new switch is. The reference use cases and the full demo turn it on in slice 4. A later record makes it the default after one release with the use cases on it.
2. **Refuse `mcp.endpoints[].auth`, the diagnostics bearer values and ADR 0030's values while the switch is off?** Decided, as recommended: not now; `install.sh` and the chart's `NOTES.txt` print a warning naming the credentials that every tool server can read. A refusal comes with the record that makes the switch the default.
3. **Option D upstream.** Decided: the maintainer may raise it upstream; not part of this record's slices. It stays the direction, with ADR 0021.

## Review notes

An independent review (2026-11-28) confirmed the ToolHive facts in a clean checkout of tag v0.67.1 and agreed with C2 and with every recommended answer. It asked for these changes, all taken: the threat rows say the tool server **accounts** lose Secret reach, not that the namespace is closed, because the proxies of `mcp.servers[]` have an upstream Role that may create pods there (a new row and a new item under "What must not be claimed"); while the switch is on, the chart refuses an entry whose auth type reads a Secret at run time; the operator does not watch Roles, so an edit returns at the next reconcile; the install check also asks about pod, StatefulSet and Deployment creation; the old operator objects stay with Helm alone; a chart test that no ConfigMap in `mcp.namespace` carries a Secret value; the warning also in `NOTES.txt`; spike questions 11 to 15; the status line says a spike is required. No point of the review was rejected.

## Amendment 1 (2026-11-28), the proxies of `mcp.servers[]` in a namespace of their own

Status of this amendment: Accepted (2026-11-29). The 7-day review period was waived by the maintainer on 2026-11-29; an independent review was done and its changes are in this text. The owner's decisions on the open questions are at the end of this amendment, under "Decisions on the open questions". The decision above does not change. This amendment closes the row "The proxies of `mcp.servers[]` can create pods in `mcp.namespace` (upstream Role) | Stays; a namespace of their own is a later step". Nothing here is built. A spike answered its questions ("Spike results" below); the chart render, the installer steps and the network policies are *unverified* until the slices are done.

### What is true today

- The chart renders each `mcp.servers[]` entry (the `fetch` and `osv` servers) as an `MCPServer` in `mcp.namespace`, in the shared group (`charts/openagentix/templates/mcp.yaml`).
- In ToolHive v0.67.1 (the same clean checkout of tag v0.67.1 as above), the operator gives each `MCPServer` a proxy runner account `<name>-proxy-runner` with a Role that may create StatefulSets and Services in its namespace (`defaultRBACRules`, `cmd/thv-operator/controllers/mcpserver_controller.go`). The runner needs that right: it starts the server's own container as a StatefulSet. The spike of this record recorded `create statefulsets` yes for the `osv` runner (question 12). So the runner can create pods in the namespace that holds the header credentials of endpoints, the diagnostics bearer values and the knowledge base caller values.
- `mcp.servers[]` hold no credentials of their own: ADR 0026 decision C keeps settings and Secrets out of them.

### Upstream facts that decide the shape

Read in the v0.67.1 source:

- **A group and its servers share a namespace.** `MCPServer.spec.groupRef`: "The referenced MCPGroup must be in the same namespace." A tool server watches its group with a cache limited to its own namespace (`pkg/vmcp/k8s/manager.go`). So an `MCPServer` in another namespace cannot be a member of the shared group.
- **A server outside the group can be reached as an entry.** An `MCPServerEntry` in the shared group can point at any in-cluster URL, as the knowledge base and notify entries do. The operator names the proxy Service of an `MCPServer` `mcp-<name>-proxy` (`CreateProxyServiceName`, `cmd/thv-operator/pkg/controllerutil/resources.go`).
- **The runner's Role cannot be replaced.** `ensureRBACResources` of the `MCPServer` controller creates or updates the runner's account, Role and RoleBinding on every reconcile, whatever the spec says. `MCPServer.spec.serviceAccount` names the account of the server's own container, not the runner's. An edit to the runner's Role is put back, and the runner needs the StatefulSet right to work at all.

### Options

| Option | What it gives | What it costs | Holds? |
|---|---|---|---|
| (a) The `MCPServer` objects in a namespace of their own, with no credentials in it; the shared group reaches each through an `MCPServerEntry` with the same name | The runners keep their upstream Role, but only in a namespace that holds no credential. No new pod. Tool names stay the same if the entry keeps the server's name (spike) | One namespace, made and labelled by the installer; one entry and one auth config per server; network policies in both directions; the shared tool server restarts once, and the servers move | Yes, by construction: the right to create pods stays where nothing is to be read |
| (a') The reverse: move the credential-holding groups and their Secrets out of `mcp.namespace` | The same separation | Option B of this record: about 50 references to `mcp.namespace` in the templates, new URLs for every tool server of those groups | Yes, but much larger |
| (b) Replace or narrow the runner's Role | Small | The operator puts it back on every reconcile, and the runner needs create on StatefulSets to start its server | No. Rejected |
| (c) An admission policy in `mcp.namespace` that refuses a StatefulSet or pod whose template uses a Secret, unless a platform account made it | No move | It is a deny list over pod templates (Secret volumes, projected sources, env and envFrom references, the account a pod runs as, and every field Kubernetes adds later), where the house rule for guards is a key allow list; it must leave alone the tool server Deployments the operator writes and the pods the controllers make from them; a gap fails open | Only as well as its list. A possible second layer later, not the fix |

**Recommended: (a).** It is the smallest change that holds by construction. It moves only the servers that hold no credentials, keeps every credential where it is, keeps the tool names, and needs no new upstream feature.

### The change

```yaml
mcp:
  serversNamespace: ""     # "" (default): mcp.servers[] stay in mcp.namespace, as today
                           # a name (for example openagentix-mcp-servers): the MCPServer objects live there, and the shared group reaches each through an entry
```

With a name set:

- **The namespace.** `install.sh` creates it before the chart is applied and labels it for Pod Security `restricted` (the spike showed the runner and server pods start under it), as it does for the diagnostics namespace. The chart does not create a namespace it does not own. The name is refused when it is `mcp.namespace`, another platform namespace, or the namespace of an endpoint (the ADR 0026 A2 refusal list; the value ends in `Namespace`, so the chart test that walks the namespace values covers it).
- **The servers.** Each `mcp.servers[]` entry renders its `MCPServer` there, with no `groupRef`, and nothing else of the platform lives there.
- **The entries.** For each server, the chart renders in `mcp.namespace` an `MCPExternalAuthConfig` `<name>-noauth` (`type: unauthenticated`) and an `MCPServerEntry` `<name>` in the shared group, with the URL of `mcp-<name>-proxy` in the new namespace on the server's `proxyPort`, the same transport and `allowPrivateEndpoint: true`, like the knowledge base entry. The entry keeps the server's name, so profiles (`tools: {osv: [...]}`), filters and tool names do not change.
- **Network.** In the new namespace: (i) ingress: a default deny for ingress; to the proxy pods (`app: mcpserver`), on the proxy port, only the tool server pods of the shared group in `mcp.namespace` (the shared one, each profile on it and their `-workload` variants, by `app: virtualmcpserver` and `toolhive-name`), and the ToolHive operator's namespace, as `openagentix-mcp-tools-default` admits it today (whether the operator calls the proxy is not shown; slice 3 drops the peer if every check passes without it); to each server pod, only the proxy pods of the same server (the spike needed this rule). (ii) Egress: no egress policy in the new namespace in this amendment, as today; one that is added later must allow DNS, the API server for the runners, and each server's own destinations. This keeps `fetch`'s egress unchanged. The chart renders no egress policy for the shared group's tool servers, and the endpoint groups' egress policies do not list `mcp.servers[]` (ADR 0026 A3 refuses that mix), so no tool server egress rule changes. A later record that adds one must allow the new namespace. This amendment adds no egress policy for the tool servers: the spike's hand-written set with one stopped the real tool servers ("Spike results"). The chart slice must show the policy set live on a network plugin that enforces policy: the repository's k3s job (`e2e-k3s`), whose plugin enforced ingress and internet egress in `hack/ci/netpol-test.sh`; if that cannot be run, the policy set is named as not proven.
- **Nothing else moves.** Endpoint groups, the diagnostics group, the knowledge base and notify entries, every Secret and every tool server stay in `mcp.namespace`.
- **Installer.** The ADR 0026 A4 install check covers the new entries (backend `ready`, no `DiscoveredAuthConfig-*` False). The install check of this record gains `can-i create statefulsets` and `create pods` in `mcp.namespace` as each runner account: no. Setting the value back to `""` on a live release is refused unless `ALLOW_SERVERS_IN_TOOLS_NAMESPACE=1`. The install check fails when an `MCPServer` exists in `mcp.namespace` while `mcp.serversNamespace` is set. The refusal to set the value back to `""` reads the live release and stops when it cannot tell. **Right after the upgrade that moves the servers, `install.sh` restarts every tool server whose group holds a moved server**, as it already restarts tool servers for other changes: the spike showed that a tool server running through the move keeps calling the old proxy URL until it restarts. The ADR 0026 A4 status check does not show the stale URL: the operator's status showed the backends `ready` 0.5 s after the delete while calls through running tool servers failed (spike 11, 13). So the restart is unconditional after a move, and it comes before the install checks. Slice 3 checks it with a real call, not with status.
- **Default.** With `mcp.serversNamespace: ""`, the chart renders byte for byte what it renders today; a chart test compares the default, quick start and full demo renders.

### What stays, and what must not be claimed

After this amendment, with the value set:

- the runners can still create pods, in their own namespace, which holds no credential;
- the entry between the shared group and the servers has no credential: the network policy is its boundary, as for the knowledge base and notify entries today;
- `fetch` still reaches the internet, as today.
- On a cluster whose network plugin does not enforce NetworkPolicy, every pod can call the proxies, as today; run the install with `CHECK_NETPOL=1 REQUIRE_NETPOL=1`.

Must not be claimed:

- that no platform account can create pods (the runners can, in their own namespace);
- that the servers' namespace is closed to the internet or to other services in the cluster (fetch's egress does not change);
- that the tools namespace has no other way in (operators, anyone who may create pods there, the ToolHive operator);
- that it covers an `MCPServer` that someone creates by hand in `mcp.namespace`;
- that the shared group authenticates to the servers;
- that only the tool servers can use `fetch`: where the plugin does not enforce policy, any pod can call the unauthenticated proxy;
- that the move has no downtime: calls to `fetch` and `osv` fail from the move until the tool servers restart, and with Helm alone until the operator restarts them;
- that the network policy set is proven, until the chart slice has shown it on a plugin that enforces policy.

### Cost on an 8 GB single node

No new pod: the runner and server pods move, and their number stays the same. New objects: one namespace, two or three NetworkPolicies in it, and one entry and one auth config per server. Every server and the shared group's tool servers restart once when the value is set. The spike saw no change of node memory (2.432 GiB before, 2.437 GiB after).

### Migration

- **An existing install.** One upgrade with the value set, through `install.sh`: it creates and labels the namespace, then Helm deletes each `MCPServer` in `mcp.namespace` (its runner, Role, StatefulSet and Service go with it by owner reference) and creates it in the new namespace, with the entry in its place. Then it restarts every tool server whose group holds a moved server. Calls to `fetch` and `osv` fail from the move until that restart. **With Helm alone** (no `install.sh`), the tool servers keep calling the old URL and those calls keep failing until the operator restarts them (`kubectl rollout restart` of their Deployments). Turn it on between runs.
- **The three use cases beside a full demo.** Their own groups use no `mcp.servers[]` (ADR 0026 A3 refuses a profile that mixes an endpoint group with an `MCPServer`), so their profiles, agents and Secrets do not change. The quick start profile `lookup`, which the use case values restate, keeps the name `osv` and its tool names. The value goes into the full demo's `VALUES_FILE` list once and then on every run; `mcp.serversNamespace` is a ratchet in `hack/compose-values.sh`, like `ownServiceAccounts`: `""` to a name is allowed and reported; a name to `""` is always refused, also through a parent replaced with null, and checked on the composed result; a name to another name is refused without `--later-wins`. The use case installers' release-values guard accepts it when it is in `VALUES_FILE`, and `ALLOW_SERVERS_IN_TOOLS_NAMESPACE=1` adds exactly that one key to its ignore list, as `ALLOW_TOOL_SECRET_READ` does. Their live scripts add one `osv` call through `tools-lookup` after the move.

### Spike

On a throwaway kind cluster with its own kubeconfig, ToolHive v0.67.1, the stub model, no paid call, the quick start (`osv`) plus `fetch`, with the objects applied by hand. Each question is answered yes or no in the diary.

1. Does an `MCPServer` with no `groupRef` become Ready in a namespace other than `mcp.namespace`, with its proxy Service `mcp-<name>-proxy`? (expected yes)
2. Does an `MCPServerEntry` named like the server, in the shared group, pointing at that Service, show the backend `ready` on the shared tool server and on each profile tool server that lists it? (expected yes)
3. Are the tool names the model sees unchanged (`osv_query_vulnerability`), and does a profile filter on `osv` work unchanged? (expected yes)
4. Do `tools/list` and a call work through the shared tool server, `tools-lookup` and its `-workload` variant? (expected yes)
5. Does each runner account answer `can-i create statefulsets` yes in the new namespace and no in `mcp.namespace`, and `can-i get secrets` no in both? (expected yes)
6. Does the operator create any Secret in the new namespace for an `MCPServer`? (expected no; list them)
7. Do the runner and server pods start in a namespace labelled Pod Security `restricted`? If not, which fields fail, and does `baseline` pass?
8. With the policies on, do a pod in `mcp.namespace` that is not a tool server and a pod in `default` time out against the proxy port, while the tool servers reach it? (expected yes)
9. Do the discovery and health calls of the entry reach the proxy with no credential, and does the proxy require none? (expected yes)
10. Does `fetch` reach the internet as before (on a cluster that enforces egress, under the same rules)? (expected yes)
11. In one Helm upgrade that moves the servers: does the shared tool server drop and regain the backend, how long are calls refused, and are the old runner account, Role, StatefulSet and Service in `mcp.namespace` removed, and while an `MCPServer` and an entry of the same name are both in the group? (expected: regained, removed)
12. Node memory before and after.
13. During the upgrade of question 11: the vMCP's log and status while an `MCPServer` and an `MCPServerEntry` of the same name are both in the group, and whether the tool names and Cedar decisions afterwards equal those before.
14. After the move: `can-i create pods`, `statefulsets`, `deployments`, `jobs` and `daemonsets` in `mcp.namespace` for every ServiceAccount there. Expected: no for all.
15. `kubectl label --dry-run=server namespace <mcp.namespace> pod-security.kubernetes.io/enforce=baseline` (then `restricted`): the warnings for the running tool server pods. Recorded only, for a later change.
16. A hand-made `MCPServer` in `mcp.namespace` is reported by the install check.

Questions 8 and 10 need a network plugin that enforces policy; kindnet's enforcement is partial, so run them on Calico, or record "inconclusive on kindnet".

Stop rule: if question 1, 2, 3, 5 or 13 is answered against the expectation (a name conflict that changes tool names would break profiles), the chart slice does not start, and this amendment is changed before anything is built.

### Spike results

Runs [46175753325](https://github.com/openagentix/openagentix/actions/runs/46175753325), [46176797536](https://github.com/openagentix/openagentix/actions/runs/46176797536), [46177925260](https://github.com/openagentix/openagentix/actions/runs/46177925260) and [46179185561](https://github.com/openagentix/openagentix/actions/runs/46179185561) of the `e2e` workflow (input `adr0031_amendment`, PR #290), which agree; notes in `docs/diary/features/adr-0031-amendment-spike.md`. A kind cluster on a hosted runner, the quick start with `osv`, `fetch` and the profile `lookup`, ToolHive v0.67.1, no paid call. The servers were copied by hand into a namespace labelled Pod Security `restricted`, the entries applied in the shared group, then the old servers deleted. The stop rule held: questions 1, 2, 3, 5 and 13 came out as expected, with 13 as below.

| Question | Answer |
|---|---|
| 1 | Yes. Both servers Ready in the new namespace within 10 s, each with `mcp-<name>-proxy` |
| 2 | Yes. `osv` and `fetch` `ready` on `tools` and `tools-lookup`, during the overlap and after the old servers were deleted (the operator's view; see 13) |
| 3 | Yes. Tool names and the profile filter unchanged; no tool listed twice |
| 4 | Partly. `tools/list` worked through all three. Calls through `tools` and `tools-lookup` failed after the move until those tool servers restarted (13). A `-workload` variant made after the move answered a call with a pod-bound token |
| 5 | Yes. The runner accounts can create StatefulSets and Services only in the new namespace, and read no Secret in either |
| 6 | No Secret in the new namespace |
| 7 | Yes. All four pods (two runners, two servers) started under `restricted` |
| 8 | Inconclusive on kind's plugin, and the spike's hand-written policy set stopped the real tool servers (sessions ended, discovery timed out). The rule at fault was not isolated; the first suspect is that set's egress policy for the tool servers, which allowed only the new namespace and so cut their other backends, DNS, the identity provider and the API server. Pods that are not tool servers did not reach the proxy once the policies were applied. A probe pod labelled like a tool server was admitted (the policy admits by label). Widening the ingress rules one at a time did not bring the tool servers back, which points at the egress policy |
| 9 | Yes, before the policies: the proxy needs no credential and the backends were `ready` |
| 10 | Partly. The `fetch` tool returned a result before and after, but the fetched page text was not confirmed; egress is inconclusive on this plugin |
| 11 | Partly. The status showed both backends `ready` 0.5 s after the delete, and the old runner objects in `mcp.namespace` were removed; calls through running tool servers failed until they restarted |
| 12 | Node 2.432 GiB before, 2.437 GiB after |
| 13 | During the overlap nothing broke: no duplicate tool, no conflict line, decisions identical. After the old servers were removed, tool servers that ran through the move kept calling the **old** proxy URL: the allowed call failed with the backend unavailable until the tool server restarted. After a restart, tool names and both decisions (one allowed, one refused) equal the state before the move |
| 14 | No for pods, StatefulSets, Deployments, Jobs and DaemonSets, for every account left in `mcp.namespace` |
| 15 | Server-side dry runs of `baseline` and `restricted` on `mcp.namespace` printed no warning. An input for a later change, not part of this amendment |
| 16 | A hand-made `MCPServer` in `mcp.namespace` after the move still gets a runner Role that can create pods. It stays a named limit; the install check of "Installer" reports it (not built yet) |

What this changes in the text above: the installer restarts the affected tool servers after the move, and a Helm-only upgrade leaves calls failing until they restart ("Installer", "Migration", "Must not be claimed"); the network part specifies only the new namespace's ingress, with no new egress policy in either namespace, and must be shown on a plugin that enforces policy ("Network"); Pod Security `restricted` for the new namespace.

**Limits:** one ToolHive version, one single-node kind cluster; kind's plugin enforces only part of NetworkPolicy, so a "reachable" or "works" under a policy proves nothing, and egress was not shown enforced at all; the policy set used was not the one specified here and broke the tool servers; one shared group with `osv` and `fetch` and one profile, with no knowledge base or notify entry and no endpoint group; recovery without a restart was not seen within the test (more than 20 s); the spike applied the entries before deleting the old servers, and a Helm upgrade may order them differently; the fetched page of `fetch` was not read back; the spike ran with `mcp.virtual.ownServiceAccounts` off (the operator's `<name>-vmcp` accounts), so the move was not shown with the chart's tool server accounts; the `-workload` variant was a hand copy, not the chart's; the numbering in the notes differs (the mapping is in the notes' last limit).

### Slices

1. **This amendment.** Docs build.
2. **Spike** (done, PR #290; "Spike results"), with a diary entry; this amendment changed with the results.
3. **Chart and installer** (security-relevant, independent review): the value, the refusals, the entries, the policies, the namespace step, the install check, the refusal to turn it off, the compose security key. Chart tests: default renders byte-identical; with a name set, no `MCPServer` in `mcp.namespace`, one entry per server with the server's name, no Secret reference in the new namespace, the policies' peers exact. `make test-apiserver`: the objects pass a server-side dry run. Live: questions 2 to 5 and 11 again through the chart; calls through `tools` and `tools-lookup` work after the installer's restart, and fail before it (recorded); the policy set of "Network" on the k3s job (`e2e-k3s`), with every backend of every tool server `ready` and a pod that is not a tool server refused, or, if that job cannot run it, named as not proven.
4. **Full demo and use cases.** The value in the full demo list; the bank, equipment and software organisation live scripts beside a full demo, with an `osv` call through `tools-lookup`; `what-works.md` rows with the limits above.

### Decisions on the open questions

These were the open questions of the proposed amendment. The spike settled the Pod Security level of the new namespace (`restricted`). The owner decided the rest on 2026-11-29, taking every recommended answer, as below.

1. **(a) or (c)?** Decided, as recommended: (a). (c) can come later as a second layer, written as an allow list, if a review asks for it.
2. **Default.** Decided, as recommended: off in this amendment; the full demo and the use cases turn it on in slice 4; the record that makes `ownServiceAccounts` the default makes this the default too.
3. **Warn while it is off and credentials exist in `mcp.namespace`?** Decided, as recommended: yes, in `install.sh` and `NOTES.txt`, as for `ownServiceAccounts`; no refusal yet.
4. **An unauthenticated entry to the servers.** Decided, as recommended: accepted, with the network policy as the boundary, because the servers hold no credential and the shared group reaches them with none today. A header can follow if a server needs one.
5. **The restart after the move.** Decided, as recommended: `install.sh` restarts the affected tool servers itself, and the docs tell Helm-only users to do the same restart by hand. A tool server that follows a changed entry URL without a restart is an upstream question, not part of this amendment.
