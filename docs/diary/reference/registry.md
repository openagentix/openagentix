---
title: Registry
sidebar_position: 4
description: Reference for the registry kinds ToolServer, ToolServerVersion, ToolProfile, ToolProfileVersion and RegistryApproval (openagentix.io/v1alpha1) - every field, the admission guard and the roles. Kinds and guard only in this release.
---

# Registry reference

The registry is a governed list of tool servers and tool profiles. A team publishes a version, a person approves it, and agents may use only what is approved. The design is [ADR 0033](https://github.com/openagentix/openagentix/blob/main/docs/decisions/0033-governed-tool-registry.md), with Amendment 1.

Status of this API: **available but off by default, kinds and guard only**. The five kinds, their admission guard and their Roles exist behind the chart value `controlPlane.registry.enabled`. **The controller does not act on them yet.** It does not render a tool gateway object from a version, it does not set a status, and an agent cannot refer to a registry profile: `spec.toolProfileRef` is refused with "not available yet". Nothing is proven on a cluster beyond the API server tests of the CRDs and the guard. The version is `v1alpha1`, so fields may change. Read the [API conventions](./api-conventions.md).

Parts of this page are generated from the code, between `generated:begin` and `generated:end` comments. Do not edit them by hand: run `hack/docs/gen-reference.sh`. A test fails when a page and the code differ.

## Switch and policy

It needs `controlPlane.enabled: true`, `mcp.virtual.ownServiceAccounts: true` and `mcp.serversNamespace` set. Without both of the last two the render fails, because every tool gateway pod could then read every team's credential Secret.

<!-- generated:begin rg-switch-defaults -->
| Key | Default |
|---|---|
| `controlPlane.registry.enabled` | `false` |
| `controlPlane.registry.namespaces` | `[]` |
<!-- generated:end rg-switch-defaults -->

The platform team sets the approval mode and the identities in `controlPlane.policy.registry`. The platform namespace is the controller's namespace.

<!-- generated:begin rg-policy-defaults -->
| Key | Default |
|---|---|
| `controlPlane.policy.registry.approval.defaultMode` | `"self"` |
| `controlPlane.policy.registry.approval.namespaces` | `{}` |
| `controlPlane.policy.registry.platformApproverIdentities` | `[]` |
| `controlPlane.policy.registry.breakGlassIdentities` | `[]` |
<!-- generated:end rg-policy-defaults -->

The modes are `self` and `two-person`. The mode `policy` follows in release 0.5 and is refused. The controller applies the mode (it is not enforced by the admission guard, which cannot read the author of another object).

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
| `spec.source.remote.url` | string | yes | min length 9; max length 2048; pattern `^https?://[^\s/?#@]+([/?#][^\s]*)?$` | The MCP endpoint. No user name or password in the address. Its origin must match the platform policy and must be https outside the cluster (the controller checks both). |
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
| `status.conditions` | array of object | no | max 4 items; list type map | Ready=True means status.servedVersion is rendered on the tool gateway, no server version it names is retired or blocked, and the gateway reports it ready. Reasons. Ready: Ready; AwaitingApproval; ServerRetired; Blocked; NotRendered (also: held back by a gateway cap); GatewayNotReady; GatewayUnknown (Unknown: no report). Synced: Synced; TransientError. |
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
| `status.approvedVia` | string | no | max length 32 | GitOps when the controller accepted the approval because both the publisher and the approver are listed GitOps identities: the cluster did not see two people. |
<!-- generated:end rg-registryapproval-status-fields -->

### Rules of the schema

<!-- generated:begin rg-registryapproval-object-rules -->
| Rule (CEL) | Applies to | Refusal sentence |
|---|---|---|
| `self == oldSelf` | `spec` | a RegistryApproval cannot be changed: create another one (a decision is deprecated or retired by a new approval, and the most restrictive decision wins) |
| `self.state != 'Approved' || has(self.subject.hash)` | `spec` | an Approved decision must carry subject.hash |
| `self.state == 'Approved' || !has(self.subject.hash)` | `spec` | subject.hash is only for an Approved decision: Deprecated and Retired name the version object, whatever its content |
<!-- generated:end rg-registryapproval-object-rules -->

## Conditions and reasons

These are the reasons the controller will use. The controller does not set them yet.

<!-- generated:begin rg-reasons -->
| Kind | Condition | Reason | Status | Meaning |
|---|---|---|---|---|
| `ToolServer` | `Ready` | `Ready` | True | at least one version is Approved, Deprecated or Lapsed and, where the tool gateway can report on it, the gateway reports it reachable |
| `ToolServer` | `Ready` | `AwaitingApproval` | False | no version is approved yet; the message names the mode, the Role that can approve and the approver contact |
| `ToolServer` | `Ready` | `AllRetired` | False | every version is retired |
| `ToolServer` | `Ready` | `Blocked` | False | the platform deny list stops it (an image digest or an origin) |
| `ToolServer` | `Ready` | `NotReachable` | False | the tool gateway reports a backend of it not ready |
| `ToolServer` | `Ready` | `ReachabilityUnknown` | Unknown | no report from the tool gateway |
| `ToolServer` | `Synced` | `Synced` | True | the last pass could read everything it needed |
| `ToolServer` | `Synced` | `TransientError` | False | a read failed; the other conditions are the last known state |
| `ToolServerVersion` | `Accepted` | `Accepted` | True | the version passes the schema, the policy and its reference checks |
| `ToolServerVersion` | `Accepted` | `PolicyViolation` | False | the policy refuses it (for example an origin that is not allowed); each refusal is a sentence in the message |
| `ToolServerVersion` | `Accepted` | `ReferenceNotFound` | False | an object it names does not exist (its ToolServer) |
| `ToolServerVersion` | `Accepted` | `HashMismatch` | False | a hash that something pins does not match the version's content |
| `ToolServerVersion` | `Accepted` | `Blocked` | False | the platform deny list stops it |
| `ToolProfile` | `Ready` | `Ready` | True | status.servedVersion is rendered on the tool gateway, no server version it names is retired or blocked, and the gateway reports it ready |
| `ToolProfile` | `Ready` | `AwaitingApproval` | False | no version is approved yet; the message names the mode, the Role that can approve and the approver contact |
| `ToolProfile` | `Ready` | `ServerRetired` | False | a server version the profile names is retired |
| `ToolProfile` | `Ready` | `Blocked` | False | the platform deny list stops a server version the profile names |
| `ToolProfile` | `Ready` | `NotRendered` | False | the served version is not on the tool gateway yet, or a gateway cap held it back; the message names the cap |
| `ToolProfile` | `Ready` | `GatewayNotReady` | False | the tool gateway reports it not ready |
| `ToolProfile` | `Ready` | `GatewayUnknown` | Unknown | no report from the tool gateway |
| `ToolProfile` | `Synced` | `Synced` | True | the last pass could read everything it needed |
| `ToolProfile` | `Synced` | `TransientError` | False | a read failed; the other conditions are the last known state |
| `ToolProfileVersion` | `Accepted` | `Accepted` | True | the version passes the schema, the policy and its reference checks |
| `ToolProfileVersion` | `Accepted` | `PolicyViolation` | False | the policy refuses it (for example a server version in another team's namespace); each refusal is a sentence in the message |
| `ToolProfileVersion` | `Accepted` | `ReferenceNotFound` | False | a server version it names does not exist |
| `ToolProfileVersion` | `Accepted` | `HashMismatch` | False | the hash of a reference does not match that server version's hash |
| `ToolProfileVersion` | `Accepted` | `Blocked` | False | the platform deny list stops a server version it names |
| `RegistryApproval` | `Accepted` | `Accepted` | True | the approval is valid and counts |
| `RegistryApproval` | `Accepted` | `SubjectNotFound` | False | the version it names does not exist in this namespace |
| `RegistryApproval` | `Accepted` | `HashMismatch` | False | an Approved decision whose hash does not equal the version's hash counts as no approval |
| `RegistryApproval` | `Accepted` | `SelfApproval` | False | mode two-person: the approver is the version's publisher (Approved only) |
| `RegistryApproval` | `Accepted` | `SharedIdentity` | False | mode two-person: the publisher or the approver is a ServiceAccount, and not both are listed GitOps identities (Approved only) |
| `RegistryApproval` | `Accepted` | `PlatformApprovalNotAllowed` | False | approver.platform from an identity that is not listed (the admission guard refuses this first; this is the controller's second check) |
<!-- generated:end rg-reasons -->

## The admission guard

Two policies, both with `failurePolicy: Fail` and the action Deny. They are rendered only with the registry on. Their rules are key allowlists, and they are run with the Kubernetes CEL code in `make test-guard` and on a real API server in `make test-apiserver`.

| Policy | Applies to | What it does |
|---|---|---|
| `openagentix-registry-guard` | every user | Only the documented fields are allowed at every level. `publishedBy` and `approver.user` must be the name of the user who writes. `approver.platform` only from the platform approver identities in the platform namespace, or a break-glass identity. `source.image` only from the platform approver identities in the platform namespace. A profile version names server versions only in its own namespace or the platform namespace. A version and a `RegistryApproval` cannot be changed (the schema says so too, so this holds when the registry switch is off). Version strings that start with `chart-` only from the platform approver identities in the platform namespace. A secret shape in an approval's `reason` is refused. `metadata.generateName` is allowed on an approval only. An `Approved` decision carries `subject.hash`; `Deprecated` and `Retired` do not. No finalizers and no owner references. `spec.sharing` is refused. A status is written by the control plane only. A delete is refused, except when the namespace is being deleted or the user is a break-glass identity. |
| `openagentix-control-plane-guard-registry` | the controller's ServiceAccount | It may write the status of the five kinds and nothing else. It cannot create, change or delete an object, and in this release it cannot create a `RegistryApproval`. The status keys are an allowlist, and `status.controller` holds at most 32 keys. |

The controller's catch-all policy `openagentix-control-plane-guard-other` leaves the five kinds to the second policy.

## Roles

With the registry on, each served namespace gets these Roles. Nothing binds them and they carry no aggregation labels: an operator binds them.

| Role | Rights |
|---|---|
| `openagentix-registry-publisher` | create and change items; create versions; read approvals and every status |
| `openagentix-registry-approver` | create approvals; read items, versions and every status |
| `openagentix-registry-viewer` | read everything, including status |
| `openagentix-control-plane-registry` | for the controller: read the five kinds and patch their status. No Secret |

No Role has a delete verb. A delete is possible only for a break-glass identity or when the namespace is deleted. The delete protection is the guard's alone: with the registry switch off, or after the chart is removed, the kept objects can be deleted by whoever has the rights, and deleting a registry CRD removes its objects. Labels and annotations on registry objects carry no trust: whoever may write the object may set them.

## What is not built

The controller does not act on these kinds. The chart does not seed any item. The console does not show them. The remote source is the only source a team may publish. `spec.sharing` is reserved and refused. See [what works](../what-works.md) for the record.
