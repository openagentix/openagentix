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
| Mode `two-person` | The author's `Approved` is ignored (`SelfApproval`). It is also ignored when the publisher or the approver has a name that starts with `system:` (a ServiceAccount or a system user), unless both are listed GitOps identities (`SharedIdentity`; the same ServiceAccount on both sides is still `SelfApproval`). `Deprecated` and `Retired` from anyone, the author included, count |
| Any other mode value | Read as `two-person`, the stricter |
| Most restrictive wins | `Retired`, then `Deprecated`, then `Approved`, whatever the order in time. A later `Approved` never brings back a retired or deprecated version. Which approval is the decisive one: the oldest of the winning kind, then by name |
| `Deprecated` needs a basis | A `Deprecated` decision applies only to a version that has a counting `Approved` decision now. Without one the version stays `Draft` (or `Lapsed`) and is not served |
| `Lapsed` | The logic cannot see a deleted approval, so the caller passes `Known`, keyed by kind, name and hash. It changes only the name of a state: a version in `Known` with no counting approval now is `Lapsed`, otherwise `Draft`. No decision reads it. A `Lapsed` version is never served, never a fallback and never a pin for a new use. An agent that runs exactly that name and hash keeps it |
| A mode change | The logic judges by the mode it is given, every time. An approval that no longer passes does not count, so the version is `Lapsed` (when known) and what runs keeps running. A namespace's mode entry may carry a date (`StrictFrom`): an approval is judged under `self` only when both the approval and its version have a creation time and were created before it (a zero time means the stricter mode; a date in the future means `self` until then). `status.evaluatedMode` is information only (ADR 0033 Amendment 3) |
| The deny list | A version whose image digest or remote origin is on the list is blocked, whatever its approvals, under any item name and version string. Origins are compared in normal form: lower case, no trailing dot, canonical IP addresses, the port as a number with the scheme default removed, no path. A source whose origin has no normal form (a `%` in the host, a non-ASCII letter, a leading zero or a short or numeric IPv4 form) is blocked. A deny list entry without a normal form can never match: `InvalidDenyEntries` lists such entries and the evaluation result carries them, so the policy can be refused at load. A spec with an unknown or differently cased key is blocked too |
| A platform approval | Counts only in the platform namespace, and from a listed identity when the caller names the creator. A break-glass approval in a team namespace does not count in slice 1. An empty platform namespace name matches no namespace |
| A version without its item | `ReferenceNotFound` for new use. What runs on it keeps running. A retirement and the deny list still apply to it |
| A namespace being deleted | A version whose approval is gone is a `Draft` with reason `NamespaceTerminating`, never `Lapsed` |
| Seeded versions | A `chart-` version string is accepted only in the platform namespace. Trust comes from the seed list of full hashes: a `chart-` version not in a non-empty list is `Retired`; with an empty or missing list no `chart-` version is served. The suffix is a name only |
| A profile version | It is served only when every server version it pins exists in its own or the platform namespace, has the pinned hash, is not blocked or retired, has a counting approval now (`Approved` or `Deprecated`), and offers the tools named. A pin to a draft or lapsed server version makes new use wait, and the sentence names the way forward; agents that already run it keep it |
| The served version | The newest (creation time, then the version string read as numbers, then the name, then the hash) with a counting approval now (`Approved` or `Deprecated`), not blocked, not held back by a gateway cap and within the cap on versions |
| Never stuck | An agent that runs exactly a version (name and hash) keeps it unless it is retired or blocked (or a pin is). A changed definition that names a version that cannot be used keeps the previous one with `PreviousGenerationRunning`. A new agent with only a draft is `AwaitingApproval` with a sentence that names the mode, the Role and the contact. Narrowing the allow-list keeps what runs and refuses new use. While the reference is unchanged, an unpinned agent moves only forward, to a newer version that can be newly used; it moves back only when its own version must stop. A changed reference that may be used gets what a new agent gets. A missing cache entry is `Unknown`, not a refusal. So is a pin to a server version in a namespace that is not loaded (the input lists the loaded namespaces; an absent object in a loaded one is `ReferenceNotFound`). A stop (retired or blocked) never waits for the running hash |
| A stop comes first | Whether what runs must stop is decided from the running version alone, before anything else. Another version, the running hash, what the caller remembers and the namespaces of other versions cannot delay a stop that is known from the running version itself. When the running version's own pins cannot be read (their namespace is not loaded) and no stop is known, the answer is `Unknown` and nothing is changed. With an unchanged unpinned reference the agent that must stop moves to the version the profile serves now (the newest that counts and whose server pins are all fine; a deprecated one is allowed and is marked not current, code `Deprecated`), or stops (`ToolRetired`, `ToolBlocked`). A pinned agent never moves: it stops. A changed reference gets what a new agent with that reference gets, else the agent stops (ADR 0033 Amendment 3, points 2 and 10) |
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
| `SelfApproval` | approval | mode two-person: the approver is the version's publisher (Approved only) |
| `SharedIdentity` | approval | mode two-person: the publisher or the approver has a name that starts with system: (a ServiceAccount or a system user), and not both are listed GitOps identities (Approved only) |
| `PlatformApprovalNotAllowed` | approval | approver.platform written by an identity that may not write it (Approved only) |
| `PolicyViolation` | approval, version, resolution | the object breaks a rule of the policy or of the schema, or the policy does not admit it; the sentence says which |
| `ReferenceNotFound` | version, resolution | an object it names does not exist in the namespace (its item, a server version, a profile) |
| `Blocked` | version, item | the platform deny list stops it (an image digest or an origin), whatever its approvals |
| `NotConsidered` | approval, version | it is beyond a cap of this package (approvals per version, versions per item) and is not looked at for new use |
| `AwaitingApproval` | version, item, resolution | no approval counts yet; the sentence names the mode, the Role that can approve and the approver contact |
| `Retired` | version | a Retired approval applies (or a chart-seeded version is no longer in the seed list): it stays stopped |
| `Deprecated` | version, resolution | a Deprecated approval applies: what runs keeps it, a new reference is refused |
| `Lapsed` | version, resolution | it was approved and no approval counts now: what runs keeps it, a new reference is refused |
| `NamespaceTerminating` | version | the namespace is being deleted, so a version without an approval is not reported as lapsed |
| `Ready` | item | at least one version can be served |
| `AllRetired` | item | every version is retired or blocked |
| `ServerRetired` | item, version | a server version the profile version pins is retired |
| `NotRendered` | item, version | a cap of the tool gateways holds the version back |
| `ToolRetired` | resolution | the version the agent uses is retired: its tools stop |
| `ToolBlocked` | resolution | the version the agent uses is on the deny list: its tools stop |
| `PreviousGenerationRunning` | resolution | the changed definition is refused and the previous one keeps running |
| `Unknown` | resolution | an object that is needed is not in the cache: nothing is changed, try again (this is not a refusal) |

## What is not built

The controller does not act on these kinds, and nothing calls the decision logic yet. The chart does not seed any item. The console does not show them. The remote source is the only source a team may publish. `spec.sharing` is reserved and refused. See [what works](../what-works.md) for the record.
