// The one module that talks to the console API. It adds the bearer token, turns failures into the sentence pattern of
// the UI contract (what happened, why, what to do) and signs out on 401.

import { auth } from './auth.svelte';
import type { MetricsSummary } from './metrics';
import { SseParser, type StreamEvent } from './stream';
import type { TraceDetail, Turn } from './traces';
import type {
    AccessList,
    AgentList,
    Detail,
    KnowledgeOverview,
    Platform,
    MessageReply,
    RegistryInfo,
    RegistryItem,
    RegistryItemList,
    RegistryKind,
    RegistryUserList,
    RegistryVersionDetail,
    RegistryVersionList,
    ScheduleList,
    Session,
    Spec,
    ValidateResult,
    WriteRequest,
} from './types';

export class ApiError extends Error {
    constructor(
        public readonly status: number,
        public readonly code: string,
        message: string,
    ) {
        super(message);
        this.name = 'ApiError';
    }
    /** 0 means the request never got an answer. */
    get network(): boolean {
        return this.status === 0;
    }
}

interface ErrorBody {
    error?: { code?: string; message?: string };
}

export interface Transport {
    (input: string, init: RequestInit): Promise<Response>;
}

let transport: Transport = (input, init) => fetch(input, init);

/** Tests replace the transport; nothing else should. */
export function setTransport(t: Transport): void {
    transport = t;
}

/** Sends one request and returns the response when it is a success. Failures become the ApiError of the UI contract; 401 signs out. */
async function send(
    method: string,
    path: string,
    body: unknown,
    signal: AbortSignal | undefined,
    accept: string,
): Promise<Response> {
    const headers: Record<string, string> = { Accept: accept };
    if (auth.token) headers['Authorization'] = `Bearer ${auth.token}`;
    let payload: string | undefined;
    if (body !== undefined) {
        headers['Content-Type'] = 'application/json';
        payload = JSON.stringify(body);
    }
    let res: Response;
    try {
        res = await transport(path, {
            method,
            headers,
            body: payload,
            signal,
            cache: 'no-store',
            credentials: 'omit',
            referrerPolicy: 'no-referrer',
        });
    } catch (e) {
        if (e instanceof DOMException && e.name === 'AbortError') throw e;
        throw new ApiError(
            0,
            'network',
            'The console API did not answer. Check that the port-forward to the console is still running.',
        );
    }
    if (res.status === 401) {
        auth.signOut();
        throw new ApiError(
            401,
            'unauthenticated',
            'The console token was not accepted. Sign in again with the token from the console Secret.',
        );
    }
    if (!res.ok) {
        let e: ErrorBody = {};
        try {
            e = (await res.json()) as ErrorBody;
        } catch {
            /* not JSON: use the status */
        }
        throw new ApiError(
            res.status,
            e.error?.code ?? 'error',
            e.error?.message ?? `The console API returned ${res.status}.`,
        );
    }
    return res;
}

async function request<T>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
    const res = await send(method, path, body, signal, 'application/json');
    return (await res.json()) as T;
}

const BROKEN =
    'The connection to the console broke while the agent was working. The agent may still be working or may already have acted. Check the trace before you send the message again.';

/**
 * The Playground, streamed (ADR 0007 Amendment 3): one turn, answered as the console's events. onEvent gets each event as it comes and the last one is
 * a `final` or an `error`. When the console answers plain JSON (the feature is off there), that answer is handed over as one `final` event, so the caller
 * has one code path. A refusal before the stream is an ApiError, as for message(). A stream that ends with neither final nor error is an ApiError
 * 'stream_broken'. An abort rejects with the AbortError.
 */
async function messageStream(
    name: string,
    message: string,
    contextId: string | undefined,
    onEvent: (e: StreamEvent) => void,
    signal?: AbortSignal,
): Promise<void> {
    const res = await send(
        'POST',
        `/api/v1/agents/${encodeURIComponent(name)}/messages`,
        contextId ? { message, contextId } : { message },
        signal,
        'text/event-stream',
    );
    if (!(res.headers.get('Content-Type') ?? '').toLowerCase().startsWith('text/event-stream') || !res.body) {
        onEvent({ kind: 'final', reply: (await res.json()) as MessageReply });
        return;
    }
    const reader = res.body.getReader();
    const dec = new TextDecoder();
    const parser = new SseParser();
    // an abort ends the read at once, whatever the transport does with the signal
    const onAbort = () => void reader.cancel().catch(() => {});
    signal?.addEventListener('abort', onAbort, { once: true });
    try {
        for (;;) {
            let chunk: ReadableStreamReadResult<Uint8Array>;
            try {
                chunk = await reader.read();
            } catch (e) {
                if (e instanceof DOMException && e.name === 'AbortError') throw e;
                if (signal?.aborted) throw new DOMException('aborted', 'AbortError');
                throw new ApiError(0, 'stream_broken', BROKEN);
            }
            if (signal?.aborted) throw new DOMException('aborted', 'AbortError');
            let events: StreamEvent[];
            try {
                events = parser.push(dec.decode(chunk.value, { stream: !chunk.done }));
            } catch {
                throw new ApiError(0, 'stream_broken', BROKEN);
            }
            for (const e of events) {
                onEvent(e);
                if (e.kind === 'final' || e.kind === 'error') return;
            }
            if (chunk.done) throw new ApiError(0, 'stream_broken', BROKEN);
        }
    } finally {
        signal?.removeEventListener('abort', onAbort);
        void reader.cancel().catch(() => {});
    }
}

/** The paging of a registry list: the limit and the token the last answer gave. The server sets the bounds (default 50, at most 500). */
export interface RegistryPage {
    limit?: number;
    continue?: string;
}
const pageQuery = (p: RegistryPage): Record<string, string> => ({
    ...(p.limit ? { limit: String(p.limit) } : {}),
    ...(p.continue ? { continue: p.continue } : {}),
});
const query = (q: Record<string, string>): string => {
    const e = Object.entries(q);
    return e.length ? '?' + e.map(([k, v]) => `${encodeURIComponent(k)}=${encodeURIComponent(v)}`).join('&') : '';
};
const itemPath = (kind: RegistryKind, ns: string, item: string): string =>
    `/api/v1/registry/${kind}/${encodeURIComponent(ns)}/${encodeURIComponent(item)}`;

export const api = {
    session: (signal?: AbortSignal) => request<Session>('GET', '/api/v1/session', undefined, signal),
    platform: (signal?: AbortSignal) => request<Platform>('GET', '/api/v1/platform', undefined, signal),
    schedules: (signal?: AbortSignal) => request<ScheduleList>('GET', '/api/v1/schedules', undefined, signal),
    knowledge: (signal?: AbortSignal) => request<KnowledgeOverview>('GET', '/api/v1/knowledge', undefined, signal),
    access: (signal?: AbortSignal) => request<AccessList>('GET', '/api/v1/access', undefined, signal),
    registryInfo: (signal?: AbortSignal) => request<RegistryInfo>('GET', '/api/v1/registry', undefined, signal),
    registryItems: (kind: RegistryKind, namespace: string, page: RegistryPage = {}, signal?: AbortSignal) =>
        request<RegistryItemList>(
            'GET',
            `/api/v1/registry/${kind}${query({ namespace, ...pageQuery(page) })}`,
            undefined,
            signal,
        ),
    registryItem: (kind: RegistryKind, ns: string, item: string, signal?: AbortSignal) =>
        request<RegistryItem>('GET', `${itemPath(kind, ns, item)}`, undefined, signal),
    registryVersions: (kind: RegistryKind, ns: string, item: string, page: RegistryPage = {}, signal?: AbortSignal) =>
        request<RegistryVersionList>(
            'GET',
            `${itemPath(kind, ns, item)}/versions${query(pageQuery(page))}`,
            undefined,
            signal,
        ),
    registryVersion: (kind: RegistryKind, ns: string, item: string, version: string, signal?: AbortSignal) =>
        request<RegistryVersionDetail>(
            'GET',
            `${itemPath(kind, ns, item)}/versions/${encodeURIComponent(version)}`,
            undefined,
            signal,
        ),
    registryUsers: (
        kind: RegistryKind,
        ns: string,
        item: string,
        version: string,
        page: RegistryPage = {},
        signal?: AbortSignal,
    ) =>
        request<RegistryUserList>(
            'GET',
            `${itemPath(kind, ns, item)}/versions/${encodeURIComponent(version)}/users${query(pageQuery(page))}`,
            undefined,
            signal,
        ),
    metrics: (window: '24h' | '7d', signal?: AbortSignal) =>
        request<MetricsSummary>('GET', `/api/v1/metrics/summary?window=${window}`, undefined, signal),
    traces: (signal?: AbortSignal) => request<{ items: Turn[] }>('GET', '/api/v1/traces', undefined, signal),
    trace: (id: string, signal?: AbortSignal) =>
        request<TraceDetail>('GET', `/api/v1/traces/${encodeURIComponent(id)}`, undefined, signal),
    agents: (signal?: AbortSignal) => request<AgentList>('GET', '/api/v1/agents', undefined, signal),
    agent: (name: string, signal?: AbortSignal) =>
        request<Detail>('GET', `/api/v1/agents/${encodeURIComponent(name)}`, undefined, signal),
    create: (req: WriteRequest) => request<Detail>('POST', '/api/v1/agents', req),
    update: (name: string, req: WriteRequest) =>
        request<Detail>('PUT', `/api/v1/agents/${encodeURIComponent(name)}`, req),
    remove: (name: string) =>
        request<{ name: string; deleting: boolean }>('DELETE', `/api/v1/agents/${encodeURIComponent(name)}`),
    /** The Playground: one turn. The message and the answer pass through this call and are kept nowhere. */
    message: (name: string, message: string, contextId: string | undefined, signal?: AbortSignal) =>
        request<MessageReply>(
            'POST',
            `/api/v1/agents/${encodeURIComponent(name)}/messages`,
            contextId ? { message, contextId } : { message },
            signal,
        ),
    messageStream,
    validate: (name: string, spec: Spec, signal?: AbortSignal) =>
        request<ValidateResult>(
            'POST',
            '/api/v1/agents/validate',
            { name, spec } satisfies Pick<WriteRequest, 'name' | 'spec'>,
            signal,
        ),
};

/**
 * The error message pattern of UI-SPEC section 7: what happened, then why, then what to do. The API already writes its
 * messages that way; this adds the "Could not <action>" head and the hint for statuses that have a known next step.
 */
export function describeError(action: string, subject: string, e: unknown): string {
    if (!(e instanceof ApiError))
        return `Could not ${action} ${subject}: something unexpected happened in the browser. Reload the page.`;
    const head = `Could not ${action} ${subject}`;
    if (e.code === 'platform_starting') return `${head}: ${e.message}`;
    switch (e.status) {
        case 0:
            return `${head}: ${e.message}`;
        case 401:
            return `${head}: ${e.message}`;
        case 403:
            if (e.code === 'forbidden') return `${head}: the console API returned 403. ${e.message}`;
            if (e.code === 'cross_origin')
                return `${head}: the console API returned 403. ${e.message} Open the console from its own address.`;
            return `${head}: the console API returned 403. ${e.message}`;
        case 409:
            return `${head}: the console API returned 409. ${e.message}`;
        default:
            return `${head}: the console API returned ${e.status}. ${e.message}`;
    }
}
