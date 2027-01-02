---
title: Registry
sidebar_position: 4
description: Reference for the registry kinds ToolServer, ToolServerVersion, ToolProfile, ToolProfileVersion and RegistryApproval (openagentix.io/v1alpha1) - every field, the admission guard, the roles and the status the controller writes. No effect on agents in this release.
---

# Registry reference

The registry is a governed list of tool servers and tool profiles. A team publishes a version, a person approves it, and agents may use only what is approved. The design is [ADR 0033](https://github.com/openagentix/openagentix/blob/main/docs/decisions/0033-governed-tool-registry.md), with Amendment 1.

Status of this API: **available but off by default. The controller writes status, renders a tool gateway for each served team profile version (ADR 0033 Amendment 7) and, for an agent of the builtin runtime, resolves `spec.toolProfileRef` and gives the agent the tools of that gateway (Amendment 10).** The five kinds, their admission guard and their Roles exist behind the chart value `controlPlane.registry.enabled`. With the registry on, the controller watches the five kinds and writes their status: the state of every version, which approvals count, the Accepted and Ready conditions. **That is all it does.** It does not render a tool gateway object from a version, it does not resolve a reference, and an agent cannot refer to a registry profile: `spec.toolProfileRef` is refused with "not available yet". So an approval or a retirement changes what status says and nothing that runs. Nothing is proven on a cluster beyond the API server tests of the CRDs and the guard and the offline tests listed in [what works](../what-works.md). The version is `v1alpha1`, so fields may change. Read the [API conventions](./api-conventions.md).

Parts of this page are generated from the code, between `generated:begin` and `generated:end` comments. Do not edit them by hand: run `hack/docs/gen-reference.sh`. A test fails when a page and the code differ.

## Switch and policy

It needs `controlPlane.enabled: true`, `mcp.virtual.ownServiceAccounts: true` and `mcp.serversNamespace` set. Without both of the last two the render fails, because every tool gateway pod could then read every team's credential Secret.

<!-- generated:begin rg-switch-defaults -->
| Key | Default |
|---|---|
| `controlPlane.registry.enabled` | `false` |
| `controlPlane.registry.namespaces` | `[]` |
| `controlPlane.registry.maxGatewaysPerNamespace` | `20` |
| `controlPlane.registry.maxGateways` | `200` |
| `controlPlane.registry.agentStatusRate` | `20` |
| `controlPlane.registry.quota` | `{"toolServers":1000,"toolServerVersions":10000,"toolProfiles":2000,"toolProfileVersions":10000,"registryApprovals":50000}` |
<!-- generated:end rg-switch-defaults -->

The platform team sets the approval mode, the identities and the deny list in `controlPlane.policy.registry`. The platform namespace is the controller's namespace. The object counts of a namespace are in `controlPlane.registry.quota`.

<!-- generated:begin rg-policy-defaults -->
| Key | Default |
|---|---|
| `controlPlane.policy.registry.approval.defaultMode` | `"self"` |
| `controlPlane.policy.registry.approval.namespaces` | `{}` |
| `controlPlane.policy.registry.platformApproverIdentities` | `[]` |
| `controlPlane.policy.registry.breakGlassIdentities` | `[]` |
| `controlPlane.policy.registry.gitOpsIdentities` | `[]` |
| `controlPlane.policy.registry.blocked.digests` | `[]` |
| `controlPlane.policy.registry.blocked.origins` | `[]` |
| `controlPlane.policy.registry.allowedRemoteOrigins` | `[]` |
<!-- generated:end rg-policy-defaults -->

The modes are `self` and `two-person`. The mode `policy` follows in release 0.5 and is refused. The controller applies the mode (it is not enforced by the admission guard, which cannot read the author of another object).

Three more things in this policy (ADR 0033 Amendment 4):

- **A date per namespace.** An entry of `approval.namespaces` may carry `strictFrom`, a date such as `"2027-01-15"` (UTC) or an RFC 3339 time, in quotes. In a namespace that is stricter than `self`, an approval is judged under `self` only if both the approval and the version it names were created before that date. Everything created later is judged under the stricter mode. A date in the future means `self` until then. Without a date the stricter mode applies to every approval at once: versions approved under `self` become `Lapsed` (what runs keeps running, a new use waits). The date compares the creation time of each object, so nothing changes when the date passes.
- **The deny list.** `blocked.origins` lists origins: `http://` or `https://`, a plain ASCII host, an optional port, no wildcard, no path and no user name. Only these origins can match the remote URL of a server version (the schema allows `http` and `https` only), so an entry with another scheme such as `ftp://` or `ws://` is refused. `http://host` does not block `https://host`: list both. `blocked.digests` lists image digests as `sha256:` and 64 lower case hex characters. An entry that could never match blocks nothing, so it is a **refusal**, never a warning, in two steps:
  - The **chart** refuses at render, naming the entry: a scheme that is not `http` or `https`, a host that is not plain ASCII letters, digits, dots and dashes (or an IPv6 address in brackets), a port that is not 1 to 65535, an IPv4 host that is not four plain parts from 0 to 255 (no leading zero, no short form), a path, a wildcard or a user name, and a digest that is not `sha256:` and 64 lower case hex characters.
  - The **controller** is the authority. At start it checks every entry with the rules of the decision logic and the same shapes, and exits with a message that names the list and the entry (for example `registry.blocked.origins entry "https://*.evil.example" is refused`). It also refuses what only it can see, such as a host name with a bad label and an impossible `strictFrom` date, so the operator learns of those from the controller's start and not from the render.
- **The origin allow-list** (ADR 0033 Amendment 6). `allowedRemoteOrigins` lists the origins of the remote servers the platform team accepts. A remote server version counts as approved only when its origin is on this list, whatever its approvals. The default is an empty list, so no remote server counts until you list it.
  - An entry has the same form as a deny-list origin, and `http://` is accepted only for a host inside the cluster: a host that ends in `.svc` or `.svc.cluster.local`. Use `https://` for every other host. The chart refuses a bad entry at render and the controller refuses it at start, both naming the list and the entry.
  - A version whose origin is not listed has the reason `OriginNotAllowed`. The message names the origin and the value to set. It keeps the state its approvals give, as a deny-listed version does, and the item is not `Ready`.
  - The deny list wins: a version on both lists is `Blocked`. A server that comes from an image is not touched by this list.
  - This is a third way a running tool can stop, next to a retirement and the deny list: an origin that is removed from the list stops the versions that use it. A seeded remote server gets no exception here; whether a chart-seeded remote server needs its origin listed is for a later change to decide.
- **Modes.** Only `self` and `two-person` are accepted, in the default and in every namespace entry. An empty value is refused (it is not read as `self`), and `policy` is refused with its own message (it follows in release 0.5).
- **Quota.** With the registry on, every served namespace gets a `ResourceQuota` named `openagentix-registry` with an object count for each kind: `controlPlane.registry.quota.toolServers` (1,000), `toolServerVersions` (10,000), `toolProfiles` (2,000), `toolProfileVersions` (10,000) and `registryApprovals` (50,000). The defaults are the design targets of ADR 0033 section 7. A count is a whole number from 1 to 1,000,000. The controller reads no more than the count of a kind (and a tenth and 100 more) in one list, so a namespace within its quota can always be listed. **A full quota means no new object of that kind can be created, a `Retired` approval included.** The operator raises the number, or a break-glass identity deletes what is not needed. The platform deny list still works, because it is policy and not an object. Right after a quota is created, the API server may refuse a create of a counted kind for a few minutes ("status unknown for quota") until its quota controller has counted; wait and try again. With the registry off no quota is rendered.
- **Served namespaces.** The controller's own namespace (the platform namespace) is always served, listed or not: it reads that namespace before it judges any other. It gets its Role there even if `controlPlane.registry.namespaces` does not list it.
- **GitOps identities.** `gitOpsIdentities` lists the user names of Argo CD or Flux appliers, and it matters only in a namespace in mode `two-person` (ADR 0033 section 3 and Amendment 5). A test in the controller (`TestGitOpsIdentitiesInTwoPersonMode`) pins these three outcomes for an `Approved` decision:

  | Publisher and approver | Result |
  |---|---|
  | the same listed identity, a name that starts with `system:` | the approval counts, `approvedVia: GitOps` (the cluster saw one applier identity, not two people) |
  | two different listed identities | the approval counts, `approvedVia: GitOps` (the cluster did not see two people) |
  | one listed identity and one that is not | `SharedIdentity`: the approval does not count |

  One applier that both publishes and approves is the normal GitOps case, so it counts. By listing an applier, the operator accepts that anyone who can act as that ServiceAccount, or can merge into the Git source it applies, can publish and approve. The separation of duties then lives in the Git review. The same person on both sides stays `SelfApproval`, even when listed, and so does a `system:` identity that is not listed. An entry `system:serviceaccount:<namespace>:<name>` whose namespace is a served registry namespace (the platform namespace included) is refused at render and at the controller's start: whoever can act as that ServiceAccount there (for example run a pod with it, make a token for it, read its token Secret or impersonate it) could publish and approve alone. The check knows only the served namespaces: a ServiceAccount in another namespace that a team controls passes it and is as unsafe. List only an applier in a namespace the platform team alone controls.

## Names

Item names are DNS labels of at most 40 characters, with no dots. A version object is named `<item>.<version>`. The version is at most 40 characters and may hold dots. The CRD checks the name, so a wrong name is refused on any API server.

## ToolServer

The item: a tool server that a team owns. It holds only what may change. Its content is in versions.

<!-- generated:begin rg-toolserver-names -->
| Item | Value |
|---|---|
| group | `openagentix.io` |
| version | `v1alpha1` (served: true, storage: true) |
| kind | `ToolServer` |
| plural | `toolservers` |
| short names | `ots` |
| scope | Namespaced |
| subresources | `status` |
<!-- generated:end rg-toolserver-names -->

### Spec

<!-- generated:begin rg-toolserver-spec-fields -->
| Path | Type | Required | Limits and checks | Meaning |
|---|---|---|---|---|
| `spec.description` | string | yes | min length 1; max length 512 | What the server does, in one or two sentences. |
| `spec.owner` | object | yes |  | Who looks after the server. Informational, like the label openagentix.io/team; it never decides access. |
| `spec.owner.team` | string | yes | min length 1; max length 63; pattern `^[a-z0-9]([-a-z0-9]*[a-z0-9])?$` |  |
| `spec.sharing` | object | no |  | Reserved. Which other namespaces may use the server. Not available yet; any value is refused. |
| `spec.sharing.namespaces` | array of string | no | max 50 items |  |
<!-- generated:end rg-toolserver-spec-fields -->

### Status

The controller writes the status. Nobody else can.

<!-- generated:begin rg-toolserver-status-fields -->
| Path | Type | Required | Limits and checks | Meaning |
|---|---|---|---|---|
| `status.observedGeneration` | integer | no | format int64 |  |
| `status.conditions` | array of object | no | max 4 items; list type map | Ready=True means at least one version is Approved, Deprecated or Lapsed and, where the tool gateway can report on it, the gateway reports it reachable. Reasons. Ready: Ready; AwaitingApproval (no version is approved yet); AllRetired (every version is retired); Blocked (the deny list stops it); NotReachable (the tool gateway reports it not ready); ReachabilityUnknown (Unknown: no report). Synced: Synced; TransientError. |
| `status.conditions[].type` | string | yes | max length 32 |  |
| `status.conditions[].status` | string | yes | one of `True`, `False`, `Unknown` |  |
| `status.conditions[].reason` | string | yes | max length 64 |  |
| `status.conditions[].message` | string | no | max length 1024 |  |
| `status.conditions[].observedGeneration` | integer | no | format int64 |  |
| `status.conditions[].lastTransitionTime` | string | no | format date-time |  |
| `status.versions` | object | no |  | How many versions are in each state. Counts only, never a list. |
| `status.versions.approved` | integer | no | min 0; format int32 |  |
| `status.versions.draft` | integer | no | min 0; format int32 |  |
| `status.versions.deprecated` | integer | no | min 0; format int32 |  |
| `status.versions.lapsed` | integer | no | min 0; format int32 |  |
| `status.versions.retired` | integer | no | min 0; format int32 |  |
| `status.usedBy` | object | no |  | How many profile versions and agents use the server. Counts only; the users are a paged console query. |
| `status.usedBy.profiles` | integer | no | min 0; format int32 |  |
| `status.usedBy.agents` | integer | no | min 0; format int32 |  |
<!-- generated:end rg-toolserver-status-fields -->

### Rules of the schema

<!-- generated:begin rg-toolserver-object-rules -->
| Rule (CEL) | Applies to | Refusal sentence |
|---|---|---|
| `self.metadata.name.size() <= 40` | the object | name must be at most 40 characters |
| `self.metadata.name.matches('^[a-z0-9]([-a-z0-9]*[a-z0-9])?$')` | the object | name must be a DNS label: lower case letters, digits and dashes (no dots) |
| `!has(self.sharing)` | `spec` | spec.sharing is not available yet |
<!-- generated:end rg-toolserver-object-rules -->

## ToolServerVersion

One version of a tool server. The name is `<toolserver>.<version>`. It cannot be changed after it is created.

<!-- generated:begin rg-toolserverversion-names -->
| Item | Value |
|---|---|
| group | `openagentix.io` |
| version | `v1alpha1` (served: true, storage: true) |
| kind | `ToolServerVersion` |
| plural | `toolserverversions` |
| short names | `otsv` |
| scope | Namespaced |
| subresources | `status` |
<!-- generated:end rg-toolserverversion-names -->

### Spec

<!-- generated:begin rg-toolserverversion-spec-fields -->
| Path | Type | Required | Limits and checks | Meaning |
|---|---|---|---|---|
| `spec.toolServer` | string | yes | min length 1; max length 40; pattern `^[a-z0-9]([-a-z0-9]*[a-z0-9])?$` | The ToolServer (an item of this namespace) that this is a version of. A DNS label of at most 40 characters. |
| `spec.version` | string | yes | min length 1; max length 40; pattern `^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$` | The version string. Never reused for the same item, because version objects cannot be deleted. |
| `spec.publishedBy` | string | yes | min length 1; max length 256 | The user who published the version. The admission guard requires it to equal the requesting user on create. |
| `spec.source` | object | yes | rule refuses with: "set exactly one of remote and image" | Where the server is. Exactly one member. |
| `spec.source.remote` | object | no |  | An MCP endpoint that already runs. The only source a team may write in slice 1. |
| `spec.source.remote.url` | string | yes | min length 9; max length 1008; pattern `^https?://[^\s/?#@]+([/?#][^\s]*)?$`; rule refuses with: "a URL is http or https followed by 1 to 1000 characters with no space, quote or backslash (the tool gateway cannot use another)"; rule refuses with: "the host of a server inside the cluster is written in lower case with no trailing dot and no underscore, as &lt;service&gt;.&lt;namespace&gt;.svc or &lt;service&gt;.&lt;namespace&gt;.svc.cluster.local" | The MCP endpoint. No user name or password in the address, and no space, quote or backslash. At most 1000 characters after the scheme. A host inside the cluster is written in lower case with no trailing dot. Its origin must match the platform policy and must be https outside the cluster (the controller checks both). |
| `spec.source.remote.transport` | string | yes | one of `streamable-http`, `sse` |  |
| `spec.source.remote.credential` | object | no |  | The header and the Secret key that carry the credential. The Secret's name is derived by the controller and never written here. |
| `spec.source.remote.credential.header` | string | yes | min length 1; max length 64; pattern `^[A-Za-z][A-Za-z0-9-]*$` |  |
| `spec.source.remote.credential.key` | string | yes | min length 1; max length 253; pattern `^[-._a-zA-Z0-9]+$` |  |
| `spec.source.image` | object | no |  | A server image, pinned by digest. In slice 1 the admission guard accepts it only from the platform approver identities in the platform namespace. |
| `spec.source.image.reference` | string | yes | min length 1; max length 512; pattern `^[a-z0-9]+([._-][a-z0-9]+)*(:[0-9]+)?(/[a-z0-9]+([._-][a-z0-9]+)*)+@sha256:[0-9a-f]{64}$` | The image with its digest (repository@sha256:&lt;64 hex&gt;). A tag is refused. |
| `spec.source.image.port` | integer | yes | min 1; max 65535; format int32 |  |
| `spec.tools` | array of object | yes | max 256 items; list type map | The tools the version is expected to offer. A hint for reviewers and a limit for profiles; the tool gateway's report is what is true. |
| `spec.tools[].name` | string | yes | min length 1; max length 64; pattern `^[A-Za-z0-9_.-]+$` |  |
| `spec.tools[].effect` | string | yes | one of `read`, `write`, `unknown` | A hint for reviewers, not enforced. |
<!-- generated:end rg-toolserverversion-spec-fields -->

### Status

The controller writes the status. Nobody else can.

<!-- generated:begin rg-toolserverversion-status-fields -->
| Path | Type | Required | Limits and checks | Meaning |
|---|---|---|---|---|
| `status.observedGeneration` | integer | no | format int64 |  |
| `status.conditions` | array of object | no | max 4 items; list type map | Accepted=True means the version passes the schema, the policy and its reference checks. Reasons. Accepted: Accepted; PolicyViolation; ReferenceNotFound; HashMismatch; Blocked. |
| `status.conditions[].type` | string | yes | max length 32 |  |
| `status.conditions[].status` | string | yes | one of `True`, `False`, `Unknown` |  |
| `status.conditions[].reason` | string | yes | max length 64 |  |
| `status.conditions[].message` | string | no | max length 1024 |  |
| `status.conditions[].observedGeneration` | integer | no | format int64 |  |
| `status.conditions[].lastTransitionTime` | string | no | format date-time |  |
| `status.hash` | string | no | max length 71; pattern `^sha256:[0-9a-f]{64}$` | The content hash of the spec (ADR 0033, "The hash"). An approval and a profile pin it. |
| `status.state` | string | no | one of `Draft`, `Approved`, `Deprecated`, `Lapsed`, `Retired` | Comes from the RegistryApproval objects that name this version, never from its own spec. The most restrictive decision wins. |
| `status.approvals` | array of string | no | max 64 items | Names of the RegistryApproval objects that apply. |
| `status.credentialSecret` | string | no | max length 253 | Opaque. The derived name of the credential Secret in the tools namespace. |
| `status.reachable` | string | no | one of `true`, `false`, `unknown` | From the tool gateway's report; unknown where there is none. |
<!-- generated:end rg-toolserverversion-status-fields -->

### Rules of the schema

<!-- generated:begin rg-toolserverversion-object-rules -->
| Rule (CEL) | Applies to | Refusal sentence |
|---|---|---|
| `self.metadata.name == self.spec.toolServer + '.' + self.spec.version` | the object | the name of a version must be <toolServer>.<version> |
| `self == oldSelf` | `spec` | a version cannot be changed: publish a new version |
<!-- generated:end rg-toolserverversion-object-rules -->

## ToolProfile

The item: a named set of tools for agents. Its content is in versions.

<!-- generated:begin rg-toolprofile-names -->
| Item | Value |
|---|---|
| group | `openagentix.io` |
| version | `v1alpha1` (served: true, storage: true) |
| kind | `ToolProfile` |
| plural | `toolprofiles` |
| short names | `otp` |
| scope | Namespaced |
| subresources | `status` |
<!-- generated:end rg-toolprofile-names -->

### Spec

<!-- generated:begin rg-toolprofile-spec-fields -->
| Path | Type | Required | Limits and checks | Meaning |
|---|---|---|---|---|
| `spec.description` | string | yes | min length 1; max length 512 | What the profile is for, in one or two sentences. |
| `spec.owner` | object | yes |  | Who looks after the profile. Informational, like the label openagentix.io/team; it never decides access. |
| `spec.owner.team` | string | yes | min length 1; max length 63; pattern `^[a-z0-9]([-a-z0-9]*[a-z0-9])?$` |  |
| `spec.sharing` | object | no |  | Reserved. Which other namespaces may use the profile. Not available yet; any value is refused. |
| `spec.sharing.namespaces` | array of string | no | max 50 items |  |
<!-- generated:end rg-toolprofile-spec-fields -->

### Status

The controller writes the status. Nobody else can.

<!-- generated:begin rg-toolprofile-status-fields -->
| Path | Type | Required | Limits and checks | Meaning |
|---|---|---|---|---|
| `status.observedGeneration` | integer | no | format int64 |  |
| `status.conditions` | array of object | no | max 4 items; list type map | Ready=True means status.servedVersion is rendered on the tool gateway, no server version it names is retired or blocked, and the gateway reports it ready. Reasons. Ready: Ready; AwaitingApproval; ServerRetired; Blocked; NotRendered (also: held back by a gateway cap or a name that is taken); RenderRefused; GatewayNotReady; GatewayUnknown (Unknown: no report). Synced: Synced; TransientError. |
| `status.conditions[].type` | string | yes | max length 32 |  |
| `status.conditions[].status` | string | yes | one of `True`, `False`, `Unknown` |  |
| `status.conditions[].reason` | string | yes | max length 64 |  |
| `status.conditions[].message` | string | no | max length 1024 |  |
| `status.conditions[].observedGeneration` | integer | no | format int64 |  |
| `status.conditions[].lastTransitionTime` | string | no | format date-time |  |
| `status.servedVersion` | string | no | max length 40 | The version that agents get when they do not pin one. Absent when none is served. It moves to a new version only after that version is rendered and the gateway reports it ready. |
| `status.usedBy` | object | no |  | How many agents use the profile. A count only; the users are a paged console query. |
| `status.usedBy.agents` | integer | no | min 0; format int32 |  |
<!-- generated:end rg-toolprofile-status-fields -->

### Rules of the schema

<!-- generated:begin rg-toolprofile-object-rules -->
| Rule (CEL) | Applies to | Refusal sentence |
|---|---|---|
| `self.metadata.name.size() <= 40` | the object | name must be at most 40 characters |
| `self.metadata.name.matches('^[a-z0-9]([-a-z0-9]*[a-z0-9])?$')` | the object | name must be a DNS label: lower case letters, digits and dashes (no dots) |
| `!has(self.sharing)` | `spec` | spec.sharing is not available yet |
<!-- generated:end rg-toolprofile-object-rules -->

## ToolProfileVersion

One version of a tool profile. The name is `<toolprofile>.<version>`. It cannot be changed after it is created.

<!-- generated:begin rg-toolprofileversion-names -->
| Item | Value |
|---|---|
| group | `openagentix.io` |
| version | `v1alpha1` (served: true, storage: true) |
| kind | `ToolProfileVersion` |
| plural | `toolprofileversions` |
| short names | `otpv` |
| scope | Namespaced |
| subresources | `status` |
<!-- generated:end rg-toolprofileversion-names -->

### Spec

<!-- generated:begin rg-toolprofileversion-spec-fields -->
| Path | Type | Required | Limits and checks | Meaning |
|---|---|---|---|---|
| `spec.toolProfile` | string | yes | min length 1; max length 40; pattern `^[a-z0-9]([-a-z0-9]*[a-z0-9])?$` | The ToolProfile (an item of this namespace) that this is a version of. A DNS label of at most 40 characters. |
| `spec.version` | string | yes | min length 1; max length 40; pattern `^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$` | The version string. Never reused for the same item, because version objects cannot be deleted. |
| `spec.publishedBy` | string | yes | min length 1; max length 256 | The user who published the version. The admission guard requires it to equal the requesting user on create. |
| `spec.codeMode` | boolean | yes |  | Whether the tool gateway offers the tools as one code-execution tool. Required, so that it is written, never defaulted. |
| `spec.servers` | array of object | yes | max 16 items | The server versions the profile draws its tools from. |
| `spec.servers[].toolServerVersion` | object | yes |  | An exact server version and its content hash. In slice 1 the namespace is the profile's own or the platform namespace. |
| `spec.servers[].toolServerVersion.namespace` | string | yes | min length 1; max length 63; pattern `^[a-z0-9]([-a-z0-9]*[a-z0-9])?$` |  |
| `spec.servers[].toolServerVersion.name` | string | yes | min length 3; max length 81; pattern `^[a-z0-9]([-a-z0-9]*[a-z0-9])?\.[a-z0-9]([a-z0-9.-]*[a-z0-9])?$` | The name of the ToolServerVersion object: &lt;toolServer&gt;.&lt;version&gt;. |
| `spec.servers[].toolServerVersion.hash` | string | yes | max length 71; pattern `^sha256:[0-9a-f]{64}$` | Copied from that version's status.hash. If it does not match, the reference does not resolve. |
| `spec.servers[].tools` | array of string | yes | max 128 items; list type set | A subset of the tools of that server version. |
<!-- generated:end rg-toolprofileversion-spec-fields -->

### Status

The controller writes the status. Nobody else can.

<!-- generated:begin rg-toolprofileversion-status-fields -->
| Path | Type | Required | Limits and checks | Meaning |
|---|---|---|---|---|
| `status.observedGeneration` | integer | no | format int64 |  |
| `status.conditions` | array of object | no | max 4 items; list type map | Accepted=True means the version passes the schema, the policy and its reference checks. Reasons. Accepted: Accepted; PolicyViolation; ReferenceNotFound; HashMismatch; Blocked. |
| `status.conditions[].type` | string | yes | max length 32 |  |
| `status.conditions[].status` | string | yes | one of `True`, `False`, `Unknown` |  |
| `status.conditions[].reason` | string | yes | max length 64 |  |
| `status.conditions[].message` | string | no | max length 1024 |  |
| `status.conditions[].observedGeneration` | integer | no | format int64 |  |
| `status.conditions[].lastTransitionTime` | string | no | format date-time |  |
| `status.hash` | string | no | max length 71; pattern `^sha256:[0-9a-f]{64}$` | The content hash of the spec (ADR 0033, "The hash"). An approval pins it. |
| `status.state` | string | no | one of `Draft`, `Approved`, `Deprecated`, `Lapsed`, `Retired` | Comes from the RegistryApproval objects that name this version, never from its own spec. The most restrictive decision wins. |
| `status.approvals` | array of string | no | max 64 items | Names of the RegistryApproval objects that apply. |
| `status.tools` | array of string | no | max 256 items | The tool names an agent sees (agent-side names). |
| `status.gateway` | string | no | max length 63 | Opaque. The name of the rendered tool gateway. |
<!-- generated:end rg-toolprofileversion-status-fields -->

### Rules of the schema

<!-- generated:begin rg-toolprofileversion-object-rules -->
| Rule (CEL) | Applies to | Refusal sentence |
|---|---|---|
| `self.metadata.name == self.spec.toolProfile + '.' + self.spec.version` | the object | the name of a version must be <toolProfile>.<version> |
| `self == oldSelf` | `spec` | a version cannot be changed: publish a new version |
| `self.servers.map(s, s.tools.size()).sum() <= 256` | `spec` | a profile version may offer at most 256 tools in total |
<!-- generated:end rg-toolprofileversion-object-rules -->

## RegistryApproval

One decision about one version: Approved, Deprecated or Retired. It cannot be changed after it is created.

<!-- generated:begin rg-registryapproval-names -->
| Item | Value |
|---|---|
| group | `openagentix.io` |
| version | `v1alpha1` (served: true, storage: true) |
| kind | `RegistryApproval` |
| plural | `registryapprovals` |
| short names | `ora` |
| scope | Namespaced |
| subresources | `status` |
<!-- generated:end rg-registryapproval-names -->

### Spec

<!-- generated:begin rg-registryapproval-spec-fields -->
| Path | Type | Required | Limits and checks | Meaning |
|---|---|---|---|---|
| `spec.subject` | object | yes |  | The version the decision is about. It must be in the namespace of this object. |
| `spec.subject.kind` | string | yes | one of `ToolServerVersion`, `ToolProfileVersion` |  |
| `spec.subject.name` | string | yes | min length 3; max length 81; pattern `^[a-z0-9]([-a-z0-9]*[a-z0-9])?\.[a-z0-9]([a-z0-9.-]*[a-z0-9])?$` | The name of the version object: &lt;item&gt;.&lt;version&gt;. |
| `spec.subject.hash` | string | no | max length 71; pattern `^sha256:[0-9a-f]{64}$` | The content hash the approval binds. Required for Approved; not allowed for Deprecated and Retired. |
| `spec.state` | string | yes | one of `Approved`, `Deprecated`, `Retired` |  |
| `spec.approver` | object | yes | rule refuses with: "set exactly one of user and platform" | Who decides. Exactly one member. |
| `spec.approver.user` | string | no | min length 1; max length 256 | The approving user. The admission guard requires it to equal the requesting user. |
| `spec.approver.platform` | object | no |  | A decision by the platform itself (the Helm or GitOps applier). Accepted only from the listed platform approver identities, and from a break-glass identity. |
| `spec.reason` | string | yes | min length 1; max length 1024 | Why. Plain text; the console escapes it. Never put a credential in it. |
<!-- generated:end rg-registryapproval-spec-fields -->

### Status

The controller writes the status. Nobody else can.

<!-- generated:begin rg-registryapproval-status-fields -->
| Path | Type | Required | Limits and checks | Meaning |
|---|---|---|---|---|
| `status.observedGeneration` | integer | no | format int64 |  |
| `status.conditions` | array of object | no | max 4 items; list type map | Accepted=True means the approval is valid and counts. Reasons. Accepted: Accepted; SubjectNotFound; HashMismatch; SelfApproval (mode two-person, Approved only); SharedIdentity (mode two-person, Approved only); PlatformApprovalNotAllowed. |
| `status.conditions[].type` | string | yes | max length 32 |  |
| `status.conditions[].status` | string | yes | one of `True`, `False`, `Unknown` |  |
| `status.conditions[].reason` | string | yes | max length 64 |  |
| `status.conditions[].message` | string | no | max length 1024 |  |
| `status.conditions[].observedGeneration` | integer | no | format int64 |  |
| `status.conditions[].lastTransitionTime` | string | no | format date-time |  |
| `status.evaluatedMode` | string | no | one of `self`, `two-person` | The approval mode under which the controller first accepted the approval. A later mode change never revokes it. |
| `status.approvedVia` | string | no | max length 32 | GitOps when the controller accepted the approval because the publisher and the approver are listed GitOps identities, or are one listed system: identity: the cluster did not see two people. |
<!-- generated:end rg-registryapproval-status-fields -->

### Rules of the schema

<!-- generated:begin rg-registryapproval-object-rules -->
| Rule (CEL) | Applies to | Refusal sentence |
|---|---|---|
| `self == oldSelf` | `spec` | a RegistryApproval cannot be changed: create another one (a decision is deprecated or retired by a new approval, and the most restrictive decision wins) |
| `self.state != 'Approved' || has(self.subject.hash)` | `spec` | an Approved decision must carry subject.hash |
| `self.state == 'Approved' || !has(self.subject.hash)` | `spec` | subject.hash is only for an Approved decision: Deprecated and Retired name the version object, whatever its content |
<!-- generated:end rg-registryapproval-object-rules -->

## What the controller does

Only with `controlPlane.registry.enabled`. The policy file then has a `registry` block; with it off the file has none, and the controller starts no registry watch and asks the API server for no registry kind.

**Watches.** One list-and-watch cache per kind per served namespace (paged lists, a new list when the watch version is gone). The controller does not evaluate anything for a namespace until all five of its caches are in sync **and** all five caches of the platform namespace are in sync. `/readyz` waits for the platform namespace and its first evaluation.

**The block of the policy file** the chart renders (the loader checks this example):

<!-- check:policy -->
```json
{
  "maxAgents": 5,
  "registry": {
    "platformNamespace": "openagentix-system",
    "namespaces": ["openagentix-system", "security-tools"],
    "approval": {
      "defaultMode": "self",
      "namespaces": {"security-tools": {"mode": "two-person", "approverContact": "security platform team", "strictFrom": "2027-01-15"}}
    },
    "platformApproverIdentities": ["system:serviceaccount:openagentix-system:applier"],
    "breakGlassIdentities": [],
    "gitOpsIdentities": [],
    "blocked": {"digests": [], "origins": ["https://evil.example"]}
  }
}
```

**Which item is evaluated when.** The unit of work is one item with its versions and the approvals that name them. A change finds its item and nothing else:

| Event | Evaluated |
|---|---|
| a version is added or deleted | its item |
| an approval is added, changed or deleted | the item of the version it names (a stray approval that names no version kind is evaluated on its own) |
| an item is added, changed or deleted | that item |
| the result of a server version changes | the profiles whose versions pin it (an index from server version to profile versions) |
| a profile version is added or deleted | the server items it pins, so that `usedBy.profiles` follows |
| somebody else changes a status | the item, so that the status is computed again |
| the controller's own status write comes back as an event | nothing |
| the controller starts | every item once (the policy is loaded at start, so a policy change is a restart) |

The cost of one evaluation grows with the versions and approvals of that one item. A profile also reads the evaluated server versions it pins, not the whole namespace.

**Status is computed, never trusted.** Every status is built from the specs by the decision logic. A status value found on an object is never an input, except the time a condition last changed (kept while its status value is the same). A wrong value, or a key the controller does not set, is overwritten or removed. A status is patched only when it differs from the one computed. Writes are paced (50 patches a second).

**A status is valid against its schema by construction.** The API server refuses a whole status patch when one field is over a limit of the CRD, and a refused patch hides every later change. So:

- `status.approvals` holds at most 64 names (the limit of the CRDs). With more counting approvals the list keeps the approval that decided the state, then every `Retired`, then every `Deprecated`, then the newest `Approved` among the approvals the decision logic judged, so a stop never falls out. The number left out is in `status.controller.approvalsLeftOut` (a private field, not a contract). The decision logic itself judges at most 64 `Approved` approvals; the others are `NotConsidered`.
- A condition message is cut to the 1,024 characters the schema allows.
- If the API server refuses a status as invalid anyway, the controller does not send it again. It writes the smallest valid status instead: one condition (`Accepted` or `Ready`) with status `Unknown` and reason `Unknown`, and no state, hash, approval, version or served value. A known state, a `Retired` one too, therefore turns into unknown in that case and never into a yes. It logs once, with the kind, the namespace and the name and nothing of the content. The full status is tried again the next time the object is evaluated, which a change of the object causes.
- A failed write (any other error) is tried again after the backoff, with at most one pending retry for each object.

**A cache that cannot be refilled, or whose watch does not deliver, is not in sync.** A list that fails, a list that has more objects than the quota bound, and a watch that fails (it cannot start, it ends with an error event, it breaks, or the server says `410 Gone`) each mark the caches of that kind in that namespace as not in sync at once, and **nothing is evaluated from that namespace** until a list has succeeded **and** the watch that follows it is open (the old content is kept only to compare the next list with). A watch that ends cleanly, as at the server's timeout, is not a failure: the namespace stays in sync and the watch starts again from the last version, without a new list. If that start fails, it is a failure like any other. After a failed watch the controller waits before the next list: the backoff (10 seconds), then twice and three times the backoff for failures in a row, also after a `410`. Only a `410` on a watch that worked for longer than one backoff is followed by a list at once. A watch that cannot start keeps the namespace not in sync, and the log says it once. A watch that opens and then fails each time moves the namespace to in sync and back once for each list, so the log has one pair of lines for each list, at most every backoff. A watch that has been open for five minutes (and up to one minute more) is closed by the controller and opened again from the last version, without a new list, so a stream that stays open but delivers nothing is bounded by that time. If it is the platform namespace, no namespace is evaluated, because a retirement there could be missing. A later good list is compared with the old content, drops the objects deleted in the meantime, and starts a full pass of the namespace. Lists are read in pages of 500. The platform namespace gate of the first pass is as before, and one team namespace that cannot be loaded does **not** make the controller unready.

Where to look: `GET /readyz` on the controller's health port answers `200` and adds one line for each namespace that is not in sync, for example `registry: namespace team-a is not in sync (RegistryApproval)`, and one for each namespace whose phase was never read, for example `registry: namespace team-a phase not read (the Namespace object cannot be read: check the cluster role that grants get on it)`. The controller logs `registry cache not in sync` once when the state changes (not on every retry) and `registry cache in sync again` when it returns. The controller has no metrics endpoint in this release, so there is no gauge.

**What the controller reads about a namespace.** Every evaluation knows the phase of its namespace. The controller reads the Namespace object with one `GET` by name. It never lists or watches namespaces. A `404` means the namespace is gone and counts as terminating. Any other error, including a refusal, means the phase is unknown, and unknown is never read as "not terminating". The controller counts, for each served namespace, the objects its caches lose (a deletion event, an object a new list no longer has, an object that begins to be deleted). An answer "not terminating" counts only when it was read after the last deletion the controller saw in that namespace; no clock takes part in it. An answer "terminating" and an error are kept for 10 seconds. So the cost is: one `GET` for each served namespace after a start, then none until a deletion is seen there; after a deletion, one `GET` for each run of deletions that evaluations fall between; while a namespace is terminating or cannot be read, at most one in 10 seconds. A namespace whose phase has never been read with success since the start is not evaluated: its status is not written, `Profile` and `Lookup` answer "not loaded", and `/readyz` shows `registry: namespace team-a phase not read (...)`. The read is tried again after the backoff. If it is the platform namespace, no namespace is evaluated. After the first good read, an unknown phase holds stops and evaluations go on. With a terminating or an unknown phase, no stop is lifted. When the phase is known to be terminating, no version in the namespace is served, gets new use or is kept running: each is a `Draft` with the reason `NamespaceTerminating`, and a `Retired` version stays `Retired`. A `Resolve` of a running agent in such a namespace gives a stop. A profile version never permits more than a server version it pins: a pinned server version that must stop (retired, blocked, or in such a namespace) stops the profile version with its reason, and one that only waits does not. This also covers a restart on a namespace that is being deleted.

**Calls for the step that resolves a profile.** The controller offers these calls. Nothing in this release uses them from a controller of agents.

| Call | What it does |
|---|---|
| `Served(namespace)` | Says whether the controller serves a namespace |
| `Profile(namespace, name)` | Evaluates a profile and the server versions it pins from the caches, now, with no request. The answer is `NotLoaded` with no result unless the caches and the phase of the namespace and of the platform namespace are loaded. The same key gives the same result object while the caches do not change. A kept answer about a phase is used only when it counts for the state of the caches the call copied, else the phase is unknown for the call and a stop is held. At most 512 answers are kept |
| `OnChange(f)` | Calls `f` with the key of a profile when the evaluated result of the profile differs from the last one, and for its first evaluation |
| `Terminating(namespace)` | The read described above, for the state of the caches now |

### What each kind carries

| Kind | Fields set in this release | Not set, and why |
|---|---|---|
| `ToolServerVersion` | `observedGeneration`; `Accepted`; `hash`; `state`; `approvals` (the names of the approvals that apply); `reachable: unknown`; `controller.stateCode`, `controller.stateMessage`, `controller.decidedBy` | `credentialSecret`: the tools adapter derives it (part 2b) |
| `ToolProfileVersion` | `observedGeneration`; `Accepted`; `hash`; `state`; `approvals`; `controller.*` as above; `tools` is `[]` | `gateway` and the agent-side tool names: nothing renders a gateway yet (part 2b) |
| `ToolServer` | `observedGeneration`; `Ready`; `versions` (counts per state); `usedBy.profiles` (the profiles with a version that pins one of its versions) | `Synced`; `usedBy.agents` is 0 because no agent can name a registry item yet, not because it was counted |
| `ToolProfile` | `observedGeneration`; `Ready`; `servedVersion`; `usedBy.agents` (0, as above) | `Synced` |
| `RegistryApproval` | `observedGeneration`; `Accepted`; `evaluatedMode` and `approvedVia` when it counts | |

`ToolServer` is `Ready=True` when a version can be served. `ToolProfile` is never `Ready=True` in this release: its promise needs a rendered tool gateway that reports ready, so a profile that has a version to serve is `Ready=Unknown`, reason `GatewayUnknown`. `servedVersion` is what the decision logic would serve; no gateway is involved. `evaluatedMode` is the mode of the last evaluation that counted the approval (information only). A `Blocked` version stays in the state its approvals give; its `Accepted` condition is `False` with reason `Blocked`. The controller does not read Namespace objects (it has no cluster-wide right), so it does not know that a namespace is being deleted and `NamespaceTerminating` is not reported. Part 2b must handle this before any state can go from a stop back to a yes. A namespace taken out of `controlPlane.registry.namespaces` keeps its last status: the controller has no rights there any more and does not clear it.

## Conditions and reasons

These are the reasons the controller writes. It checks each reason against this table before it writes it, and logs a bug for one that is not in it.

<!-- generated:begin rg-reasons -->
| Kind | Condition | Reason | Status | Meaning |
|---|---|---|---|---|
| `ToolServer` | `Ready` | `Ready` | True | at least one version is Approved, Deprecated or Lapsed and, where the tool gateway can report on it, the gateway reports it reachable |
| `ToolServer` | `Ready` | `AwaitingApproval` | False | no version is approved yet; the message names the mode, the Role that can approve and the approver contact |
| `ToolServer` | `Ready` | `AllRetired` | False | every version is retired |
| `ToolServer` | `Ready` | `NamespaceTerminating` | False | the namespace is being deleted, so no version in it is served, gets new use or is kept running |
| `ToolServer` | `Ready` | `Blocked` | False | the platform deny list stops it (an image digest or an origin), or, for every version, the origin allow-list does not name the origin (the message names the value to set) |
| `ToolServer` | `Ready` | `NotReachable` | False | the tool gateway reports a backend of it not ready |
| `ToolServer` | `Ready` | `ReachabilityUnknown` | Unknown | no report from the tool gateway |
| `ToolServer` | `Ready` | `Unknown` | Unknown | the controller could not write the full status of this object because the API server refused it: nothing is reported, not even the state. The controller logs it once and writes the full status again when the object changes |
| `ToolServer` | `Synced` | `Synced` | True | the last pass could read everything it needed |
| `ToolServer` | `Synced` | `TransientError` | False | a read failed; the other conditions are the last known state |
| `ToolServerVersion` | `Accepted` | `Accepted` | True | the version passes the schema, the policy and its reference checks |
| `ToolServerVersion` | `Accepted` | `PolicyViolation` | False | the policy refuses it (for example an origin that is not allowed); each refusal is a sentence in the message |
| `ToolServerVersion` | `Accepted` | `OriginNotAllowed` | False | a remote server version whose origin is not in controlPlane.policy.registry.allowedRemoteOrigins, or is http for a host outside the cluster: it cannot count as approved, whatever its approvals. The message names the origin and the value to set. The deny list wins over it (the reason is then Blocked) |
| `ToolServerVersion` | `Accepted` | `ReferenceNotFound` | False | an object it names does not exist (its ToolServer) |
| `ToolServerVersion` | `Accepted` | `HashMismatch` | False | a hash that something pins does not match the version's content |
| `ToolServerVersion` | `Accepted` | `Blocked` | False | the platform deny list stops it |
| `ToolServerVersion` | `Accepted` | `Unknown` | Unknown | the controller could not write the full status of this object because the API server refused it: nothing is reported, not even the state. The controller logs it once and writes the full status again when the object changes |
| `ToolProfile` | `Ready` | `Ready` | True | status.servedVersion is rendered on the tool gateway, no server version it names is retired or blocked, and the gateway reports it ready |
| `ToolProfile` | `Ready` | `AwaitingApproval` | False | no version is approved yet; the message names the mode, the Role that can approve and the approver contact |
| `ToolProfile` | `Ready` | `AllRetired` | False | every version is retired or blocked |
| `ToolProfile` | `Ready` | `ServerRetired` | False | a server version the profile names is retired |
| `ToolProfile` | `Ready` | `NamespaceTerminating` | False | the namespace is being deleted, or a server version the profile names is in a namespace that is being deleted: nothing is served, gets new use or is kept running |
| `ToolProfile` | `Ready` | `Blocked` | False | the platform policy stops a server version the profile names (the deny list, or an origin the allow-list does not name) |
| `ToolProfile` | `Ready` | `ReferenceNotFound` | False | a server version a version of the profile names does not exist |
| `ToolProfile` | `Ready` | `HashMismatch` | False | the hash a version of the profile pins is not the hash of that server version |
| `ToolProfile` | `Ready` | `PolicyViolation` | False | a version of the profile names a server version the policy does not admit, or a tool that server version does not offer; the message says which |
| `ToolProfile` | `Ready` | `Lapsed` | False | a server version a version of the profile names has no approval that counts now, so a new use waits |
| `ToolProfile` | `Ready` | `Unknown` | Unknown | a server version the profile names is in a namespace the controller has not loaded: nothing was decided, it tries again. Also used when the API server refused the full status (see the same reason of the other kinds) |
| `ToolProfile` | `Ready` | `NotRendered` | False | the version is not on a ready tool gateway yet, a gateway cap held it back, or its gateway name is in use by another profile version (the message starts with NameCollision); the message says which |
| `ToolProfile` | `Ready` | `RenderRefused` | False | the cluster refused the tool gateway of the served version when the controller checked it with a dry run, before any write (or refused a write after the check accepted it): an admission policy, a schema or a right, and a name is not taken; the message repeats the chart's own policy sentence when there is one; it is checked again at a longer wait each time (ADR 0033 Amendment 9) |
| `ToolProfile` | `Ready` | `GatewayNotReady` | False | the tool gateway reports it not ready |
| `ToolProfile` | `Ready` | `GatewayUnknown` | Unknown | no report from the tool gateway yet: the controller has not read the gateway of the served version, or the gateway does not report a state. Without the gateway settings in the catalog (the registry on but no gateways) a profile that has a version to serve stays Unknown |
| `ToolProfile` | `Synced` | `Synced` | True | the last pass could read everything it needed |
| `ToolProfile` | `Synced` | `TransientError` | False | a read failed; the other conditions are the last known state |
| `ToolProfileVersion` | `Accepted` | `Accepted` | True | the version passes the schema, the policy and its reference checks |
| `ToolProfileVersion` | `Accepted` | `PolicyViolation` | False | the policy refuses it (for example a server version in another team's namespace); each refusal is a sentence in the message |
| `ToolProfileVersion` | `Accepted` | `ReferenceNotFound` | False | a server version it names does not exist |
| `ToolProfileVersion` | `Accepted` | `HashMismatch` | False | the hash of a reference does not match that server version's hash |
| `ToolProfileVersion` | `Accepted` | `Blocked` | False | the platform policy stops a server version it names (the deny list, or an origin the allow-list does not name) |
| `ToolProfileVersion` | `Accepted` | `Unknown` | Unknown | the controller could not write the full status of this object because the API server refused it: nothing is reported, not even the state. The controller logs it once and writes the full status again when the object changes |
| `RegistryApproval` | `Accepted` | `Accepted` | True | the approval is valid and counts |
| `RegistryApproval` | `Accepted` | `SubjectNotFound` | False | the version it names does not exist in this namespace |
| `RegistryApproval` | `Accepted` | `HashMismatch` | False | an Approved decision whose hash does not equal the version's hash counts as no approval |
| `RegistryApproval` | `Accepted` | `SelfApproval` | False | mode two-person: the approver is the version's publisher, unless that one identity is a listed GitOps identity whose name starts with system: (Approved only) |
| `RegistryApproval` | `Accepted` | `SharedIdentity` | False | mode two-person: the publisher or the approver is a ServiceAccount, and not both are listed GitOps identities (Approved only) |
| `RegistryApproval` | `Accepted` | `PlatformApprovalNotAllowed` | False | approver.platform from an identity that is not listed (the admission guard refuses this first; this is the controller's second check) |
| `RegistryApproval` | `Accepted` | `PolicyViolation` | False | the approval is malformed: the decision is not Approved, Deprecated or Retired, or the approver is not exactly one of a user and the platform |
| `RegistryApproval` | `Accepted` | `NotConsidered` | False | more than 64 Approved decisions name the version: only the oldest 64 are judged |
| `RegistryApproval` | `Accepted` | `Unknown` | Unknown | the controller could not write the full status of this object because the API server refused it: nothing is reported, not even the state. The controller logs it once and writes the full status again when the object changes |
<!-- generated:end rg-reasons -->

## The admission guard

Two policies, both with `failurePolicy: Fail` and the action Deny. They are rendered only with the registry on. Their rules are key allowlists, and they are run with the Kubernetes CEL code in `make test-guard` and on a real API server in `make test-apiserver`.

| Policy | Applies to | What it does |
|---|---|---|
| `openagentix-registry-guard` | every user | Only the documented fields are allowed at every level. `publishedBy` and `approver.user` must be the name of the user who writes. `approver.platform` only from the platform approver identities in the platform namespace, or a break-glass identity. `source.image` only from the platform approver identities in the platform namespace. A profile version names server versions only in its own namespace or the platform namespace. A version and a `RegistryApproval` cannot be changed (the schema says so too, so this holds when the registry switch is off). Version strings that start with `chart-` only from the platform approver identities in the platform namespace. A secret shape in an approval's `reason` is refused. `metadata.generateName` is allowed on an approval only. An `Approved` decision carries `subject.hash`; `Deprecated` and `Retired` do not. No finalizers and no owner references. `spec.sharing` is refused. A status is written by the control plane only. A delete is refused, except when the namespace is being deleted or the user is a break-glass identity. |
| `openagentix-control-plane-guard-registry` | the controller's ServiceAccount | It may write the status of the five kinds and nothing else. It cannot create, change or delete an object, and in this release it cannot create a `RegistryApproval`. The status keys are an allowlist, and `status.controller` holds at most 32 keys. |

The controller's catch-all policy `openagentix-control-plane-guard-other` leaves the five kinds to the second policy.

## Roles

With the registry on, each served namespace gets these Roles. Nothing binds them and they carry no aggregation labels: an operator binds them. The one exception is the ClusterRole in the last row, which the chart binds to the controller.

| Role | Rights |
|---|---|
| `openagentix-registry-publisher` | create and change items; create versions; read approvals and every status |
| `openagentix-registry-approver` | create approvals; read items, versions and every status |
| `openagentix-registry-viewer` | read everything, including status |
| `openagentix-control-plane-registry` | for the controller: read the five kinds and patch their status. No Secret |
| `openagentix-registry-namespaces` (a ClusterRole, bound to the controller) | `get` on `namespaces`, only for the names of the served namespaces (the platform namespace included). No `list` and no `watch`. No Secret |

No Role has a delete verb. A delete is possible only for a break-glass identity or when the namespace is deleted. The delete protection is the guard's alone: with the registry switch off, or after the chart is removed, the kept objects can be deleted by whoever has the rights, and deleting a registry CRD removes its objects. Labels and annotations on registry objects carry no trust: whoever may write the object may set them.

## Decision logic

Part 1 of the controller work (issue #433) is built: a pure Go package, `services/control-plane/internal/registry`, that decides the state of every version, which approval decided it, which version an item serves, and what an agent gets when it names a tool profile. **Nothing calls it yet.** The controller does not read these kinds, no status is written and no agent is resolved through it. It reads no cluster, no file and no clock (the time is an input), and a test checks that. It never trusts a status value found on an object: it takes specs and recomputes. Labels and annotations are not inputs.

### The content hash, spec v1

The package `internal/registry/contenthash` is the one Go function of ADR 0033 "The hash". Fixed vectors for it, which any other implementation can use as they are, are in `services/control-plane/internal/registry/contenthash/testdata/hash-vectors.json` (made by a separate Python implementation). The rules, with the stricter reading where the ADR is open:

- The hashed text is `openagentix.io/registry-hash/v1`, one newline, then the canonical JSON of the version's `spec`. The result is `sha256:` and 64 lower-case hex characters.
- Object keys are sorted by their UTF-8 bytes. No white space outside strings. Lists keep their stored order. Strings are not normalised.
- Strings are escaped as Go's `encoding/json` escapes them: `\"`, `\\`, `\n`, `\r`, `\t`, `\b`, `\f`, `\u00xx` (lower case) for other control characters, `\u003c`, `\u003e` and `\u0026` for `<`, `>` and `&`, and `\u2028` and `\u2029`. The code writes the escapes itself, so a later Go release cannot change a hash. A test compares it with `encoding/json` for every code point.
- Numbers are integers in plain decimal with an absolute value below 2^53. `1.5`, `1.0`, `1e3`, `-0` and `9007199254740992` are refused, whatever their value.
- Refused as well: `null` at any depth, a duplicate key, text that is not valid UTF-8, the character U+FFFD (Go turns a lone surrogate into it without a word), nesting deeper than 64, and a top level that is not an object.

### What it decides

| Input | Output |
|---|---|
| the item, its version objects (spec as stored), the approvals that name them, the mode of the namespace, the identity lists, the deny list, the time | for every version: its state, the approval that decided it, a verdict on every approval, whether a new reference may name it, whether what runs may keep it, whether it is the served version. For the item: the counts, the served version and its Ready reason |
| a reference, the evaluation of the profile and of the versions it pins, what runs today (name and content hash, from objects the controller rendered), and whether the agent is new | use a version, keep the running version, wait (`AwaitingApproval`), refuse, or `Unknown` (a needed object is not in the cache: do nothing, try again) |

States: `Draft` (no approval counts; the reason says why), `Approved`, `Deprecated`, `Lapsed` (named so only by the caller's memory; it counts for nothing), `Retired`. A blocked version keeps the state its approvals give and is never served.

### The rules

| Rule | What the logic does |
|---|---|
| An `Approved` decision binds the content | It counts only when its hash equals the hash the logic computes from the version's spec. A missing or different hash is ignored with `HashMismatch`. A hash found in a status is never read |
| `Deprecated` and `Retired` bind the version | They count whatever the content and whatever the hash field says |
| Mode `self` | The author's `Approved` counts |
| Mode `two-person` | The author's `Approved` is ignored (`SelfApproval`). It is also ignored when the publisher or the approver has a name that starts with `system:` (a ServiceAccount or a system user), unless both are listed GitOps identities (`SharedIdentity`; the same listed `system:` identity on both sides counts, `approvedVia: GitOps`, and an unlisted one is `SelfApproval`). `Deprecated` and `Retired` from anyone, the author included, count |
| Any other mode value | Read as `two-person`, the stricter |
| Most restrictive wins | `Retired`, then `Deprecated`, then `Approved`, whatever the order in time. A later `Approved` never brings back a retired or deprecated version. Which approval is the decisive one: the oldest of the winning kind, then by name |
| `Deprecated` needs a basis | A `Deprecated` decision applies only to a version that has a counting `Approved` decision now. Without one the version stays `Draft` (or `Lapsed`) and is not served |
| `Lapsed` | The logic cannot see a deleted approval, so the caller passes `Known`, keyed by kind, name and hash. It changes only the name of a state: a version in `Known` with no counting approval now is `Lapsed`, otherwise `Draft`. No decision reads it. A `Lapsed` version is never served, never a fallback and never a pin for a new use. An agent that runs exactly that name and hash keeps it |
| A mode change | The logic judges by the mode it is given, every time. An approval that no longer passes does not count, so the version is `Lapsed` (when known) and what runs keeps running. A namespace's mode entry may carry a date (`StrictFrom`): an approval is judged under `self` only when both the approval and its version have a creation time and were created before it (a zero time means the stricter mode; a date in the future means `self` until then). `status.evaluatedMode` is information only (ADR 0033 Amendment 3) |
| The deny list | A version whose image digest or remote origin is on the list is blocked, whatever its approvals, under any item name and version string. Origins are compared in normal form: lower case, no trailing dot, canonical IP addresses, the port as a number with the scheme default removed, no path. A source whose origin has no normal form (a `%` in the host, a non-ASCII letter, a leading zero or a short or numeric IPv4 form) is blocked. A deny list entry without a normal form can never match: `InvalidDenyEntries` lists such entries and the evaluation result carries them, so the policy can be refused at load. A spec with an unknown or differently cased key is blocked too |
| A platform approval | Counts only in the platform namespace, and from a listed identity when the caller names the creator. A break-glass approval in a team namespace does not count in slice 1. An empty platform namespace name matches no namespace |
| A version without its item | `ReferenceNotFound` for new use. What runs on it keeps running. A retirement and the deny list still apply to it |
| A namespace being deleted | While the phase is known to be terminating, every version that is not `Retired` is a `Draft` with reason `NamespaceTerminating`: it is not served, gets no new use and is not kept running. It is never `Lapsed` |
| Seeded versions | A `chart-` version string is accepted only in the platform namespace. Trust comes from the seed list of full hashes: a `chart-` version not in a non-empty list is `Retired`; with an empty or missing list no `chart-` version is served. The suffix is a name only |
| A profile version | It is served only when every server version it pins exists in its own or the platform namespace, has the pinned hash, is not blocked or retired, has a counting approval now (`Approved` or `Deprecated`), and offers the tools named. A pin to a draft or lapsed server version makes new use wait, and the sentence names the way forward; agents that already run it keep it |
| The served version | The newest (creation time, then the version string read as numbers, then the name, then the hash) with a counting approval now (`Approved` or `Deprecated`), not blocked, not held back by a gateway cap and within the cap on versions |
| Never stuck | An agent that runs exactly a version (name and hash) keeps it unless it is retired or blocked (or a pin is), or its namespace, or the namespace of a server version it pins, is being deleted (ADR 0033 Amendment 6, point 8). A changed definition that names a version that cannot be used keeps the previous one with `PreviousGenerationRunning`. A new agent with only a draft is `AwaitingApproval` with a sentence that names the mode, the Role and the contact. Narrowing the allow-list keeps what runs and refuses new use. While the reference is unchanged, an unpinned agent moves only forward, to a newer version that can be newly used; it moves back only when its own version must stop. A changed reference that may be used gets what a new agent gets. A missing cache entry is `Unknown`, not a refusal. So is a pin to a server version in a namespace that is not loaded (the input lists the loaded namespaces; an absent object in a loaded one is `ReferenceNotFound`). A stop (retired or blocked) never waits for the running hash |
| A stop comes first | Whether what runs must stop is decided from the running version alone, before anything else. Another version, the running hash, what the caller remembers and the namespaces of other versions cannot delay a stop that is known from the running version itself. When the running version's own pins cannot be read (their namespace is not loaded) and no stop is known, the answer is `Unknown` and nothing is changed. With an unchanged unpinned reference the agent that must stop moves to the version the profile serves now (the newest that counts and whose server pins are all fine; a deprecated one is allowed and is marked not current, code `Deprecated`), or stops (`ToolRetired`, `ToolBlocked`). A pinned agent never moves: it stops. A changed reference gets what a new agent with that reference gets, else the agent stops (ADR 0033 Amendment 3, points 2 and 10) |
| The order of checks in `Resolve` | The namespace of a reference comes first: a namespace that is not served, or that the allow-list of profiles does not admit, is refused with `PolicyViolation` whether or not the item exists. Then, a cache that is not loaded gives `Unknown`. Only then does the answer depend on the item. A caller therefore cannot learn from the answer whether an item exists in a namespace it may not use |
| A running version that is gone | The caller can say that the version an agent runs does not exist any more (`RunningGone`). That is a stop, with the code `ReferenceNotFound`, like a retirement: nothing can check a gone version for a retirement |
| A held stop | The caller can pass the versions it saw `Retired` or `Deprecated` in this run (`Stopped`, with the state). It only ever says no: the result with it permits no more than the result without it. While the phase is unknown, a version seen `Retired` whose approval is gone stays `Retired`, and a version seen `Deprecated` that the approvals alone would make `Approved` is `Deprecated` (no new use). In every other case the decision without it stands. The memory lives in the controller's process only and is lost on a restart |
| A profile that mixes seeded and team servers | A profile version in a team namespace that pins a chart-seeded server version is refused for new use with `PolicyViolation` and the sentence "not available yet". It is not a stop: what runs keeps running. A profile in the platform namespace may pin a seeded server |
| The string `toolProfile` | Resolves in the platform namespace only, and only to versions whose string starts with `chart-`, never to a team item |

### Limits

The ADR sets size limits and targets per cluster, not caps for this logic. These are chosen here.

| Limit | Value | What happens beyond it |
|---|---|---|
| Versions of one item considered | 500 versions with a counting approval (the newest by creation time, then version string, then name) | An older one is still evaluated, so a retirement and the deny list keep applying, and what runs on it keeps running. A new reference to it is refused (`NotConsidered`) and it is never served. Drafts are not counted |
| Approvals of one version looked at | A search for `Retired` and `Deprecated` over all of them; 64 judged `Approved` ones, oldest first, then by name | The rest of the `Approved` ones are ignored (`NotConsidered`). A malformed approval takes no place. A flood of approvals cannot hide a `Retired` or a `Deprecated` decision |
| Servers in a profile version, tools in a profile version | 16 and 256 (the schema's limits) | `PolicyViolation` |

Cost is stated as allocations and growth, not as time, because the timings were not measured on a quiet machine. One pass over a namespace allocates about 350 times per version (a test fails above 400 and checks that the figure is the same at 100 and at 1,000 versions). A second benchmark builds 10,000 profile versions at the schema maximum (16 pins, 256 tools); a test checks that ten times the objects take about ten times as long.

### Reason codes

These are the reasons the logic returns. When the controller writes them to status they become a public contract. The code lists them in one place, `Codes` in `reasons.go`, and a test compares this table with it.

| Code | Where | Meaning |
|---|---|---|
| `Accepted` | approval, version | it is valid and it counts |
| `SubjectNotFound` | approval | the version it names does not exist in this namespace (or is another kind) |
| `HashMismatch` | approval, version, resolution | an Approved decision, or a reference, carries a hash that is not the version's hash, so it counts as no approval |
| `SelfApproval` | approval | mode two-person: the approver is the version's publisher, unless that one identity is a listed GitOps identity whose name starts with system: (Approved only) |
| `SharedIdentity` | approval | mode two-person: the publisher or the approver has a name that starts with system: (a ServiceAccount or a system user), and not both are listed GitOps identities (Approved only) |
| `PlatformApprovalNotAllowed` | approval | approver.platform written by an identity that may not write it (Approved only) |
| `PolicyViolation` | approval, version, resolution | the object breaks a rule of the policy or of the schema, or the policy does not admit it; the sentence says which |
| `ReferenceNotFound` | version, resolution | an object it names does not exist in the namespace (its item, a server version, a profile) |
| `Blocked` | version, item | the platform deny list stops it (an image digest or an origin), whatever its approvals |
| `OriginNotAllowed` | version | a remote server version whose origin is not in the origin allow-list (controlPlane.policy.registry.allowedRemoteOrigins), or is http outside the cluster, whatever its approvals; the deny list wins over it |
| `NotConsidered` | approval, version | it is beyond a cap of this package (approvals per version, versions per item) and is not looked at for new use |
| `AwaitingApproval` | version, item, resolution | no approval counts yet; the sentence names the mode, the Role that can approve and the approver contact |
| `Retired` | version | a Retired approval applies (or a chart-seeded version is no longer in the seed list): it stays stopped |
| `Deprecated` | version, resolution | a Deprecated approval applies: what runs keeps it, a new reference is refused |
| `Lapsed` | version, resolution | it was approved and no approval counts now: what runs keeps it, a new reference is refused |
| `NamespaceTerminating` | version, item, resolution | the namespace is being deleted, so no version in it is served, gets new use or is kept running (a profile version that pins a server version of such a namespace is stopped with this reason) |
| `Ready` | item | at least one version can be served |
| `AllRetired` | item | every version is retired or blocked |
| `ServerRetired` | item, version | a server version the profile version pins is retired |
| `NotRendered` | item, version | a cap of the tool gateways, a name collision, or a gateway that is not ready yet holds the version back |
| `RenderRefused` | item, version | the cluster refused the tool gateway of the version when the controller checked it with a dry run, before any write (or refused a write after the check accepted it): an admission policy, a schema or a right, and a name is not taken; the message repeats the chart's own policy sentence when there is one; it is checked again at a longer wait each time (ADR 0033 Amendment 9) |
| `ToolRetired` | resolution | the version the agent uses is retired: its tools stop |
| `ToolBlocked` | resolution | the version the agent uses is on the deny list: its tools stop |
| `PreviousGenerationRunning` | resolution | the changed definition is refused and the previous one keeps running |
| `Unknown` | resolution | an object that is needed is not in the cache: nothing is changed, try again (this is not a refusal) |

## What is not built

The controller writes status, renders the tool gateways and resolves `toolProfileRef` for builtin agents (Amendment 10). It creates no approval. The container runtime still refuses `toolProfileRef`. The chart does not seed any item. The console does not show them. The remote source is the only source a team may publish. `spec.sharing` is reserved and refused. The conditions `Synced`, the status fields `credentialSecret`, `gateway` and the agent-side `tools`, and a count of agents are not set. See [what works](../what-works.md) for the record.
