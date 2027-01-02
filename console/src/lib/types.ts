// The JSON of the console API (services/console/internal/model and internal/platform), by hand. Keep in step with the Go side.

export type State = 'ready' | 'pending' | 'refused' | 'error' | 'paused';
export type Source = 'built' | 'chart';
export type ConditionStatus = 'True' | 'False' | 'Unknown';

export interface Memory {
    enabled: boolean;
    ttlDays?: number;
}

export interface Egress {
    allow?: string[];
}

/** knowledge and notify (ADR 0012): the lists belong to planned kinds and are empty for now. */
export interface FeatureSpec {
    enabled: boolean;
    collections?: string[];
    destinations?: string[];
}

export interface SkillRef {
    name: string;
    version?: string;
}

export interface ContainerEnvVar {
    name: string;
    value: string;
}

/** spec.runtime.container (ADR 0015): the user's own image, pinned by digest. */
export interface ContainerRuntime {
    image: string;
    port: number;
    env?: ContainerEnvVar[];
}

export interface Runtime {
    type?: 'builtin' | 'container' | string;
    container?: ContainerRuntime;
}

export interface Spec {
    description?: string;
    model: string;
    /** Absent for a container agent, which is configured in its image. */
    instructions?: string;
    runtime?: Runtime;
    toolProfile?: string;
    tools?: string[];
    knowledge?: FeatureSpec;
    notify?: FeatureSpec;
    memory?: Memory;
    skills?: SkillRef[];
    egress?: Egress;
    suspend?: boolean;
}

export interface Condition {
    type: string;
    status: ConditionStatus;
    reason: string;
    message?: string;
    observedGeneration?: number;
    lastTransitionTime?: string;
}

export interface ObjectRef {
    apiVersion: string;
    kind: string;
    name: string;
}

export interface Endpoint {
    protocol?: string;
    url?: string;
    protocolVersion?: string;
}

/**
 * The public status contract (ADR 0012): conditions (Accepted and Ready are the contract, the rest informational),
 * observedGeneration, endpoint, revision, effectiveTools, effectiveEgress, violations, capabilities, agentRef, budget.
 * `controller` is internal and may change without notice: shown collapsed, never relied on.
 */
export interface Status {
    observedGeneration: number;
    conditions: Condition[];
    endpoint?: Endpoint;
    revision?: string;
    effectiveTools: string[];
    effectiveEgress: string[];
    violations: string[];
    capabilities?: Record<string, unknown>;
    agentRef?: ObjectRef;
    /** status.budget (ADR 0029): the budget class written to the agent's gateway key entry; "default" and "unknown" are not class names. Read only. */
    budget?: { class: string };
    controller?: Record<string, unknown>;
}

export interface Agent {
    name: string;
    namespace: string;
    source: Source;
    description: string;
    model: string;
    toolProfile: string;
    toolsCount: number;
    knowledge: boolean;
    notify: boolean;
    memory?: Memory;
    suspended: boolean;
    runtimeType?: 'builtin' | 'container';
    isolation?: string;
    team?: string;
    project?: string;
    skills: string[];
    egressCount: number;
    /** status.effectiveTools and status.effectiveEgress: what the controller gave the agent. Empty for a chart agent. */
    effectiveTools: string[];
    effectiveEgress: string[];
    state: State;
    stateReason: string;
    deleting: boolean;
    conditions: Condition[];
    generation: number;
    updated: string;
    resourceVersion?: string;
}

export interface AgentList {
    items: Agent[];
    used: number;
    warnings: string[];
    /** True when the cluster holds more objects than the console reads; `cap` is how many it read of each kind. */
    truncated?: boolean;
    cap?: number;
}

export interface OwnedObject {
    kind: string;
    name?: string;
    state?: string;
    note?: string;
}

export interface Detail extends Agent {
    readOnly: boolean;
    spec?: Spec;
    status?: Status;
    yaml: string;
    objects: OwnedObject[];
    /** Spec fields the stored object has and the console cannot edit (instructionsFrom, or a later release's). A save keeps them. */
    unmanaged?: string[];
}

export interface WriteRequest {
    name: string;
    resourceVersion?: string;
    spec: Spec;
}

export interface Prediction {
    field: string;
    message: string;
}

export interface ValidateResult {
    schema: { ok: boolean; skipped: boolean; errors: string[] };
    predicted: Prediction[];
    prediction: boolean;
    note: string;
}

export interface Session {
    subject: string;
    role: 'operator' | 'viewer';
    canWrite: boolean;
    /** What the Authorizer allows for a bare resource, per action: create, update, delete, validate. */
    capabilities?: Record<string, boolean>;
    demo: boolean;
    version: string;
    edition: string;
    namespace: string;
    context: string;
    /** Whether this sign-in can send messages to agents (the Playground), and as whom. */
    playground?: {
        enabled: boolean;
        caller?: string;
        userId?: string;
        /** The agents (namespace/name) the gate lets the console call. Absent: the console does not know, so every Ready agent is offered. */
        agents?: string[];
        /** Set only when the console streams a turn (ADR 0007 Amendment 3): the page then shows the steps while the agent works. */
        stream?: boolean;
    };
}

/** POST /api/v1/agents/{name}/messages (the Playground). Tool calls are names and outcomes only. */
export interface ToolCall {
    name: string;
    outcome: 'ok' | 'error' | 'unknown';
}

export interface Tokens {
    input: number;
    output: number;
    cachedInput: number;
    reasoning: number;
    total: number;
}

export interface MessageReply {
    agent: string;
    caller: string;
    userId: string;
    /** completed, failed, rejected, canceled, input_required or auth_required. */
    state: string;
    answer: string;
    error?: string;
    contextId?: string;
    traceId?: string;
    tools: ToolCall[];
    /** What the agent runtime reported for the turn. Absent when it reported none. There is no cost: the console has no price. */
    tokens?: Tokens;
    durationMs: number;
    demo?: boolean;
}

export interface Profile {
    name: string;
    toolServer: string;
    codeMode: boolean;
    tools: string[];
    /** The operator opened this profile to container agents (ADR 0019). */
    containerAccess?: boolean;
}

export interface Feature {
    available: boolean;
    tools: string[];
    prompt: string;
}

export interface PlatformPolicy {
    maxAgents: number;
    allowedModels: string[];
    requireToolProfile: boolean;
    allowedProfiles: string[];
    allowKnowledge: boolean;
    allowNotify: boolean;
    allowedSkills: string[];
    memory: { allowed: boolean; maxTtlDays: number; requireExpiry: boolean };
    egress: { allowedOrigins: string[]; inClusterDestinations?: string[] };
    reservedNames: string[];
    /** The operator's stop switch: every definition is treated as suspended. */
    suspendAll: boolean;
    /** Runtime types a definition may use; absent means builtin only. */
    allowedRuntimes?: string[];
}

/** What the builder needs for "bring your own agent" (GET /api/v1/platform, field container). */
export interface ContainerInfo {
    /** The platform has the container runtime installed. */
    available: boolean;
    /** The policy lists the container runtime in allowedRuntimes. */
    allowed: boolean;
    /** Registry prefixes an image must start with. Empty: no image is allowed. */
    images: string[];
    /** Most container agents in the namespace; 0 means no extra limit. */
    maxAgents: number;
}

/** Already formatted headline numbers of the metrics row (the metrics route is a later pull request; absent today). */
export interface MetricsHeadline {
    spendToday: string;
    spendNote: string;
    tokensToday: string;
    tokensNote: string;
    turns24h: string;
    turnsNote: string;
}

export interface Platform {
    demo: boolean;
    /** Present only when the console API can read a metrics store. */
    metrics?: { available: boolean };
    /** Present only when the console API can read a trace store. */
    traces?: { available: boolean };
    adapters: { runtime: string; modelGateway: string; tools: string };
    namespaces: { agents: string; gateway: string; tools: string };
    gatewayBaseUrl: string;
    gateEnabled: boolean;
    models: string[];
    profiles: Profile[];
    /** Profiles only chart agents use (a tool group of their own, or diagnostics). Read-only: never a choice of the builder. */
    chartProfiles: Profile[];
    knowledge: Feature;
    notify: Feature;
    memory: { available: boolean; expiryEnabled: boolean; defaultTtlDays: number; prompt: string };
    skills: { name: string; ref: string }[];
    reservedNames: string[];
    policy: PlatformPolicy;
    container: ContainerInfo;
}

/** GET /api/v1/schedules (services/console/internal/govern). No prompt, token or user id. */
export interface Schedule {
    name: string;
    agent: string;
    cron: string;
    timeZone: string;
    concurrencyPolicy: string;
    timeout: string;
    state: 'active' | 'suspended';
    active: number;
    lastScheduled: string;
    lastSucceeded: string;
    created: string;
}
export interface ScheduleList {
    configured: boolean;
    namespace: string;
    items: Schedule[];
}

/** GET /api/v1/knowledge. Names, counts, times and type labels only: no document, chunk, title, source address, entity name or search result. */
export interface KnowledgeCollection {
    name: string;
    documents: number;
    chunks: number;
    /** RFC 3339, or '' when the collection holds no document. */
    lastIngest: string;
}
export interface KnowledgeTypeCount {
    name: string;
    count: number;
}
export interface KnowledgeGraphCollection {
    name: string;
    entities: number;
    relations: number;
    jobs: { pending: number; done: number; failed: number };
    /** The collection has a declared graph schema. Labels are listed only then. */
    schema: boolean;
    entityTypes: KnowledgeTypeCount[];
    relationTypes: KnowledgeTypeCount[];
}
export interface KnowledgeOverview {
    /** false: the console was not told where the knowledge base is (console.knowledge.enabled is off). */
    configured: boolean;
    demo: boolean;
    /** More collections than the console lists. */
    truncated: boolean;
    collections: KnowledgeCollection[];
    graph: { enabled: boolean; collections: KnowledgeGraphCollection[] };
}

/** GET /api/v1/access. The user id value, keys and hashes are never in it. */
export interface Caller {
    name: string;
    source: 'chart' | 'values' | 'resource';
    serviceAccount: string;
    key: boolean;
    agents: string[];
    userIdRule: 'exact' | 'prefix' | 'fixed' | '';
    methods: string[];
    memory: boolean;
    /** Only for source "resource" (an AgentAccess, ADR 0016): the resource, where it stands and the controller's reason word. */
    resource?: string;
    state?: 'ready' | 'pending' | 'refused';
    reason?: string;
}
export interface AccessList {
    configured: boolean;
    namespace: string;
    items: Caller[];
}

/** The registry routes (ADR 0033 Amendment 13). Read-only. A fact the controller did not write is the word unknown or null. */
export type RegistryKind = 'toolservers' | 'toolprofiles';
export interface RegistryInfo {
    configured: boolean;
    demo: boolean;
    platformNamespace: string;
    namespaces: string[];
    defaultLimit: number;
    maxLimit: number;
}
export interface RegistryCondition {
    type: string;
    status: string;
    reason: string;
    message: string;
    lastTransitionTime: string;
}
export interface RegistryItem {
    kind: RegistryKind;
    namespace: string;
    name: string;
    description: string;
    ownerTeam: string;
    created: string;
    chartManaged: boolean;
    ready: 'True' | 'False' | 'unknown';
    readyReason: string;
    conditions: RegistryCondition[];
    versions: { approved: number; draft: number; deprecated: number; lapsed: number; retired: number } | null;
    servedVersion: string;
    usedBy: { profiles: number | null; agents: number | null };
}
export interface RegistryItemList {
    configured: boolean;
    kind: RegistryKind;
    namespace: string;
    items: RegistryItem[];
    continue: string;
}
export interface RegistryVersion {
    kind: RegistryKind;
    namespace: string;
    item: string;
    version: string;
    hash: string;
    state: string;
    publishedBy: string;
    created: string;
    accepted: 'True' | 'False' | 'unknown';
    acceptedReason: string;
    reachable: string;
    source: string;
    origin: string;
    transport: string;
    toolsCount: number;
    approvals: number;
    chartManaged: boolean;
}
export interface RegistryVersionList {
    kind: RegistryKind;
    namespace: string;
    item: string;
    items: RegistryVersion[];
    continue: string;
    scanned: number;
}
export interface RegistryApproval {
    name: string;
    state: string;
    approver: string;
    approverKind: 'user' | 'platform';
    reason: string;
    created: string;
    accepted: 'True' | 'False' | 'unknown';
    acceptedReason: string;
    evaluatedMode: string;
    approvedVia: string;
}
export interface RegistryVersionDetail extends RegistryVersion {
    conditions: RegistryCondition[];
    tools: { name: string; effect: string }[];
    servers: { namespace: string; name: string; hash: string; toolsCount: number }[];
    agentTools: string[];
    codeMode: boolean;
    image: string;
    history: RegistryApproval[];
    omitted: number;
}
export interface RegistryUser {
    kind: 'agent' | 'toolprofileversion';
    namespace: string;
    name: string;
    version: string;
    via: 'pinned' | 'served';
    current: string;
    currentReason: string;
    currentMessage: string;
    ready: string;
    state: string;
}
export interface RegistryUserList {
    kind: 'agents' | 'toolprofileversions';
    scope: string;
    scanned: number;
    items: RegistryUser[];
    continue: string;
    note: string;
}

export const CONDITION_ORDER = ['Accepted', 'KeyReady', 'Applied', 'Ready'] as const;
