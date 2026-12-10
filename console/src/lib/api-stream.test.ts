import { beforeEach, describe, expect, it } from 'vitest';
import { ApiError, api, setTransport } from './api';
import { auth } from './auth.svelte';
import type { StreamEvent } from './stream';

const enc = new TextEncoder();
const frame = (event: string, data: unknown) => `event: ${event}\ndata: ${JSON.stringify(data)}\n\n`;
const reply = {
    agent: 'a',
    caller: 'console',
    userId: 'console:x',
    state: 'completed',
    answer: 'ok',
    tools: [],
    durationMs: 1,
};

function sse(chunks: string[], init: ResponseInit = {}): Response {
    const body = new ReadableStream<Uint8Array>({
        start(c) {
            for (const s of chunks) c.enqueue(enc.encode(s));
            c.close();
        },
    });
    return new Response(body, { status: 200, headers: { 'Content-Type': 'text/event-stream' }, ...init });
}

beforeEach(() => auth.signIn('tok'));

async function run(res: Response | (() => Response)) {
    const seen: { url: string; init: RequestInit }[] = [];
    setTransport(async (url, init) => {
        seen.push({ url, init });
        return typeof res === 'function' ? res() : res;
    });
    const events: StreamEvent[] = [];
    let err: unknown;
    try {
        await api.messageStream('researcher', 'hi', 'ctx-1', (e) => events.push(e));
    } catch (e) {
        err = e;
    }
    return { seen, events, err };
}

describe('api.messageStream', () => {
    it('asks for the event stream with the bearer token, and hands over the events as they come', async () => {
        const { seen, events, err } = await run(
            sse([
                frame('started', { traceId: 't' }) + ': hb\n\n',
                frame('model', { n: 1 }).slice(0, 10),
                frame('model', { n: 1 }).slice(10),
                frame('final', reply),
            ]),
        );
        expect(err).toBeUndefined();
        expect(events.map((e) => e.kind)).toEqual(['started', 'model', 'final']);
        expect(seen[0]?.url).toBe('/api/v1/agents/researcher/messages');
        const h = seen[0]?.init.headers as Record<string, string>;
        expect(h['Accept']).toBe('text/event-stream');
        expect(h['Authorization']).toBe('Bearer tok');
        expect(JSON.parse(String(seen[0]?.init.body))).toEqual({ message: 'hi', contextId: 'ctx-1' });
        expect(seen[0]?.init.credentials).toBe('omit');
    });

    it('reads a JSON answer as today (the feature is off on the server): one final event', async () => {
        const { events, err } = await run(
            new Response(JSON.stringify(reply), { status: 200, headers: { 'Content-Type': 'application/json' } }),
        );
        expect(err).toBeUndefined();
        expect(events).toEqual([{ kind: 'final', reply }]);
    });

    it('turns a JSON error before the stream into the same ApiError as a plain send', async () => {
        const { err } = await run(
            new Response(JSON.stringify({ error: { code: 'budget_or_rate_limit', message: 'Over budget.' } }), {
                status: 429,
                headers: { 'Content-Type': 'application/json' },
            }),
        );
        expect(err).toBeInstanceOf(ApiError);
        expect((err as ApiError).status).toBe(429);
        expect((err as ApiError).code).toBe('budget_or_rate_limit');
    });

    it('signs out on 401', async () => {
        const { err } = await run(new Response('{}', { status: 401 }));
        expect((err as ApiError).status).toBe(401);
        expect(auth.token).toBeFalsy();
    });

    it('a stream that ends with no final and no error is a broken connection', async () => {
        const { events, err } = await run(sse([frame('started', { traceId: 't' }), frame('model', { n: 1 })]));
        expect(events.map((e) => e.kind)).toEqual(['started', 'model']);
        expect(err).toBeInstanceOf(ApiError);
        expect((err as ApiError).code).toBe('stream_broken');
        expect((err as ApiError).message).toMatch(/may still be working/);
    });

    it('stops reading after the final event', async () => {
        const { events } = await run(sse([frame('final', reply) + frame('model', { n: 9 })]));
        expect(events.map((e) => e.kind)).toEqual(['final']);
    });

    it('a failed fetch is the network error, an abort stays an abort', async () => {
        setTransport(async () => {
            throw new TypeError('network down');
        });
        await expect(api.messageStream('a', 'hi', undefined, () => {})).rejects.toMatchObject({
            status: 0,
            code: 'network',
        });
        const ac = new AbortController();
        setTransport(
            async (_u, init) =>
                new Response(
                    new ReadableStream({
                        start(c) {
                            c.enqueue(enc.encode(frame('started', { traceId: 't' })));
                            init.signal?.addEventListener('abort', () =>
                                c.error(new DOMException('aborted', 'AbortError')),
                            );
                        },
                    }),
                    { headers: { 'Content-Type': 'text/event-stream' } },
                ),
        );
        const p = api.messageStream('a', 'hi', undefined, () => ac.abort(), ac.signal);
        await expect(p).rejects.toMatchObject({ name: 'AbortError' });
    });

    it('a frame that is too large ends the turn as a broken stream', async () => {
        const { err } = await run(sse(['data: ' + 'a'.repeat(5 << 20)]));
        expect((err as ApiError).code).toBe('stream_broken');
    });
});
