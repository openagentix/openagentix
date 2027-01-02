package api

// Reason is one documented value of a condition's reason. The table below is the whole vocabulary: a test of the core
// fails when the code sets a reason that is not here, and the README prints this table.
type Reason struct {
	Reason  string
	Status  string // the condition status it goes with
	Meaning string
}

// Reasons by condition type. Ready=True means: callable at status.endpoint, at status.revision. The other conditions
// are informational.
var reasons = map[string][]Reason{
	CondAccepted: {
		{"Accepted", "True", "the definition passes the catalog and the policy"},
		{"PolicyViolation", "False", "one or more rules refused it; each is one sentence in status.violations"},
	},
	CondKeyReady: {
		{"KeyReady", "True", "the agent's gateway key exists and its hash is registered"},
		{"KeyFailed", "False", "the key could not be created or registered; the message says why"},
		{"KeySuspended", "False", "the definition is suspended: the key exists but the gateway does not know it, so it opens nothing; it is registered again on resume"},
		{"NotAccepted", "Unknown", "the definition is refused, so no key is made"},
		{"NotApplied", "Unknown", "an earlier step (the name check) stopped the pass before the key"},
	},
	CondApplied: {
		{"Applied", "True", "the runtime objects of this generation were written"},
		{"PreviousGenerationRunning", "True", "this generation is refused; the previously applied one keeps running"},
		{"NotAccepted", "False", "the definition is refused and nothing is running"},
		{"NotApplied", "False", "a step before the write failed or is waiting (the key)"},
		{"NameConflict", "False", "an object with a target name exists and is not owned by this definition; nothing was written"},
		{"CheckFailed", "False", "the name check could not read the cluster"},
		{"RenderFailed", "False", "the runtime adapter could not turn the plan into objects"},
		{"ApplyFailed", "False", "writing an object failed"},
		{"PruneFailed", "False", "removing an object that is no longer wanted failed"},
		{"RemoveFailed", "False", "removing the objects or the key of a definition that is no longer allowed failed"},
		{"PolicyRemoved", "False", "the catalog or the policy changed and what ran is no longer allowed: objects and key were removed"},
	},
	CondReady: {
		{"Ready", "True", "the agent is callable at status.endpoint at status.revision"},
		{"Suspended", "False", "suspended by spec.suspend or by the operator (policy suspendAll): the runtime agent is removed (running conversations end) and the key is cut; nothing is wrong"},
		{"ResumeDelayed", "False", "resumed too soon after the runtime agent was created: it stays stopped until the minimum time between two creations has passed; the message says until when"},
		{"NotAccepted", "False", "the definition is refused (or its objects were removed)"},
		{"NotApplied", "False", "the objects of this generation are not written yet or could not be"},
		{"ReadinessUnknown", "False", "the runtime's state could not be read"},
		{"NoEndpoint", "False", "the runtime reports the agent ready but the platform advertises no endpoint for it (the A2A gate is off), so it is not callable at status.endpoint"},
		{"RuntimeNotCreated", "False", "the runtime has not created the agent yet"},
		{"RuntimeStale", "False", "the runtime has not caught up with the latest spec yet"},
		{"RuntimePending", "False", "the runtime reports no verdict yet"},
		{"RuntimeNotReady", "False", "the runtime reports the agent not ready; its own words are in the message"},
		{"RuntimeRejected", "False", "the runtime refused the agent; its own words are in the message"},
		{"AwaitingApproval", "False", "the definition names a registry tool profile whose version is not approved yet (or its approval does not count): nothing is written and no key is made; the message names the mode, the Role that can approve and the contact (ADR 0033 Amendment 10)"},
		{"ToolGatewayNotReady", "False", "the approved version's tool gateway is not ready yet: nothing is written until it is, so the agent never starts with its tools missing"},
		{"RegistryUnknown", "False", "the registry's caches are not in sync, or a fact is missing: nothing is changed, and the pass is tried again (an answer that is not an answer is neither a yes nor a stop)"},
	},
	CondToolsAvailable: {
		{"ToolsAvailable", "True", "the profile's tool server is ready and every backend the profile draws its tools from is ready, or the runtime reports that its tool server offers every tool the definition declares"},
		{"ToolsMissing", "False", "a backend of the profile's tool server is not ready, or the runtime lists no tool for the profile's tool server or lists it without a declared tool; the message names what is missing (the agent can still be Ready and answers without those tools)"},
		{"ToolServerNotReady", "False", "the profile's tool server reports that it is not ready, or the runtime reports that it does not accept it"},
		{"ToolServerStatusStale", "Unknown", "the profile's tool server reports a status that is older than its spec, or that carries no generation, so it says nothing about the current spec"},
		{"ToolsUnknown", "Unknown", "it could not be verified: neither the profile's tool server nor the runtime gave a report that could be read and understood"},
		{"ToolRetired", "False", "the registry retired the version of the tool profile the agent used: its profile tools are removed at the next pass (the agent and its key stay)"},
		{"ToolBlocked", "False", "the platform deny list or the origin allow-list stops the version of the tool profile the agent used: its profile tools are removed"},
		{"ToolStopped", "False", "the registry stops the profile tools for another reason (the version is gone, the namespace is being deleted, or its content is not the content the agent ran); the message says which"},
	},
	CondRegistryCurrent: {
		{"Current", "True", "the agent uses a version of its tool profile that the registry still offers for new use"},
		{"Deprecated", "False", "the version the agent uses is deprecated: it keeps working and a new reference to it is refused; move to a newer version"},
		{"Lapsed", "False", "the version the agent uses has no approval that counts now, or the allow-list no longer admits the profile: the agent keeps what runs and a new reference is refused"},
		{"ToolRetired", "False", "the version the agent used is retired: its profile tools stop"},
		{"ToolBlocked", "False", "the version the agent used is stopped by the deny list or the origin allow-list: its profile tools stop"},
		{"ToolStopped", "False", "the registry stops the profile tools for another reason, named in the message"},
		{"ReferenceNotFound", "False", "the tool profile or its version the agent uses does not exist any more"},
		{"PolicyViolation", "False", "the policy allow-list does not admit the profile now: what runs keeps running and a new reference is refused"},
		{"RegistryUnknown", "Unknown", "the registry's caches are not in sync, or a fact is missing, so it is not known"},
	},
	CondSynced: {
		{"Synced", "True", "the last pass could read everything it needed"},
		{"TransientError", "False", "a read failed; the other conditions are the last known state, not a new verdict"},
	},
}

// ReasonsFor returns the documented reasons of a condition type, in table order.
func ReasonsFor(condType string) []Reason { return append([]Reason(nil), reasons[condType]...) }

// ValidReason reports whether reason is documented for the condition type.
func ValidReason(condType, reason string) bool {
	for _, r := range reasons[condType] {
		if r.Reason == reason {
			return true
		}
	}
	return false
}
