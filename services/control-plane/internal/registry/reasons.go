package registry

// Every reason code this package can return, in one place. When part 2 writes them to status they become a public
// contract, so a code is added here only when no code of the ADR (or of internal/api/registry.go) fits.
const (
	// The Accepted condition of a version, and of an approval.
	CodeAccepted                   = "Accepted"
	CodeSubjectNotFound            = "SubjectNotFound"
	CodeHashMismatch               = "HashMismatch"
	CodeSelfApproval               = "SelfApproval"
	CodeSharedIdentity             = "SharedIdentity"
	CodePlatformApprovalNotAllowed = "PlatformApprovalNotAllowed"
	CodePolicyViolation            = "PolicyViolation"
	CodeReferenceNotFound          = "ReferenceNotFound"
	CodeBlocked                    = "Blocked"
	CodeOriginNotAllowed           = "OriginNotAllowed"
	CodeNotConsidered              = "NotConsidered"

	// Why a version is in its state, and why it may not be used.
	CodeAwaitingApproval     = "AwaitingApproval"
	CodeRetired              = "Retired"
	CodeDeprecated           = "Deprecated"
	CodeLapsed               = "Lapsed"
	CodeNamespaceTerminating = "NamespaceTerminating"

	// The Ready condition of an item.
	CodeReady         = "Ready"
	CodeAllRetired    = "AllRetired"
	CodeServerRetired = "ServerRetired"
	CodeNotRendered   = "NotRendered"
	// CodeRenderRefused is a version that the cluster refused to write a tool gateway for (ADR 0033 Amendment 8): not a taken name.
	CodeRenderRefused = "RenderRefused"

	// What an agent gets from a resolution.
	CodeToolRetired               = "ToolRetired"
	CodeToolBlocked               = "ToolBlocked"
	CodePreviousGenerationRunning = "PreviousGenerationRunning"
	CodeUnknown                   = "Unknown"
)

// CodeDoc documents one code: where it can appear, and what it means in one sentence.
type CodeDoc struct {
	Code     string
	Where    string // "approval", "version", "item", "resolution", or several joined with a comma
	Sentence string
	// APIReason names the condition of internal/api/registry.go whose table already holds the code ("" when the code is new
	// in this package and part 2 adds it to that table).
	APIReason string
}

// Codes is the whole vocabulary, in the order the reference page prints it.
var Codes = []CodeDoc{
	{CodeAccepted, "approval,version", "it is valid and it counts", "RegistryApproval/Accepted"},
	{CodeSubjectNotFound, "approval", "the version it names does not exist in this namespace (or is another kind)", "RegistryApproval/Accepted"},
	{CodeHashMismatch, "approval,version,resolution", "an Approved decision, or a reference, carries a hash that is not the version's hash, so it counts as no approval", "RegistryApproval/Accepted"},
	{CodeSelfApproval, "approval", "mode two-person: the approver is the version's publisher, unless that one identity is a listed GitOps identity whose name starts with system: (Approved only)", "RegistryApproval/Accepted"},
	{CodeSharedIdentity, "approval", "mode two-person: the publisher or the approver has a name that starts with system: (a ServiceAccount or a system user), and not both are listed GitOps identities (Approved only)", "RegistryApproval/Accepted"},
	{CodePlatformApprovalNotAllowed, "approval", "approver.platform written by an identity that may not write it (Approved only)", "RegistryApproval/Accepted"},
	{CodePolicyViolation, "approval,version,resolution", "the object breaks a rule of the policy or of the schema, or the policy does not admit it; the sentence says which", "ToolServerVersion/Accepted"},
	{CodeReferenceNotFound, "version,resolution", "an object it names does not exist in the namespace (its item, a server version, a profile)", "ToolServerVersion/Accepted"},
	{CodeBlocked, "version,item", "the platform deny list stops it (an image digest or an origin), whatever its approvals", "ToolServerVersion/Accepted"},
	{CodeOriginNotAllowed, "version", "a remote server version whose origin is not in the origin allow-list (controlPlane.policy.registry.allowedRemoteOrigins), or is http outside the cluster, whatever its approvals; the deny list wins over it", "ToolServerVersion/Accepted"},
	{CodeNotConsidered, "approval,version", "it is beyond a cap of this package (approvals per version, versions per item) and is not looked at for new use", ""},
	{CodeAwaitingApproval, "version,item,resolution", "no approval counts yet; the sentence names the mode, the Role that can approve and the approver contact", "ToolServer/Ready"},
	{CodeRetired, "version", "a Retired approval applies (or a chart-seeded version is no longer in the seed list): it stays stopped", ""},
	{CodeDeprecated, "version,resolution", "a Deprecated approval applies: what runs keeps it, a new reference is refused", ""},
	{CodeLapsed, "version,resolution", "it was approved and no approval counts now: what runs keeps it, a new reference is refused", ""},
	{CodeNamespaceTerminating, "version,item,resolution", "the namespace is being deleted, so no version in it is served, gets new use or is kept running (a profile version that pins a server version of such a namespace is stopped with this reason)", "ToolServer/Ready"},
	{CodeReady, "item", "at least one version can be served", "ToolServer/Ready"},
	{CodeAllRetired, "item", "every version is retired or blocked", "ToolServer/Ready"},
	{CodeServerRetired, "item,version", "a server version the profile version pins is retired", "ToolProfile/Ready"},
	{CodeNotRendered, "item,version", "a cap of the tool gateways, a name collision, or a gateway that is not ready yet holds the version back", "ToolProfile/Ready"},
	{CodeRenderRefused, "item,version", "the cluster refused the tool gateway of the version when the controller checked it with a dry run, before any write (or refused a write after the check accepted it): an admission policy, a schema or a right, and a name is not taken; the message repeats the chart's own policy sentence when there is one; it is checked again at a longer wait each time (ADR 0033 Amendment 9)", "ToolProfile/Ready"},
	{CodeToolRetired, "resolution", "the version the agent uses is retired: its tools stop", ""},
	{CodeToolBlocked, "resolution", "the version the agent uses is on the deny list: its tools stop", ""},
	{CodeUnknown, "resolution", "an object that is needed is not in the cache: nothing is changed, try again (this is not a refusal)", ""},
	{CodePreviousGenerationRunning, "resolution", "the changed definition is refused and the previous one keeps running", "Applied (internal/api/reasons.go)"},
}

// codeKnown is used by the tests: every code the package returns is in Codes.
func codeKnown(code string) bool {
	for _, d := range Codes {
		if d.Code == code {
			return true
		}
	}
	return false
}

// renderRefusedMark is what a held sentence of a refused render starts with. The sentence of a hold is a string, and the reason of the status is read from it.
const renderRefusedMark = "RenderRefused: "

// HeldCode is the reason of a version that a hold keeps back: RenderRefused for the sentence of a refused render, NotRendered for every other (a cap, a taken
// name, a gateway that is not ready).
func HeldCode(sentence string) string {
	if len(sentence) >= len(renderRefusedMark) && sentence[:len(renderRefusedMark)] == renderRefusedMark {
		return CodeRenderRefused
	}
	return CodeNotRendered
}
