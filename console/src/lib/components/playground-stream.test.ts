import { render, screen, waitFor, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import axe from 'axe-core';
import { beforeEach, describe, expect, it } from 'vitest';
import { setTransport } from '$lib/api';
import { auth } from '$lib/auth.svelte';
import { ctx } from '$lib/context.svelte';
import { agent, platform } from '$lib/fixtures';
import type { MessageReply } from '$lib/types';
import PlaygroundPage from './PlaygroundPage.svelte';

const UID = 'console:0123456789abcdef';
const enc = new TextEncoder();
const json = (body: unknown, status = 200) =>
    new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });
const frame = (event: string, data: unknown) => `event: ${event}\ndata: ${JSON.stringify(data)}\n\n`;

function reply(over: Partial<MessageReply> = {}): MessageReply {
    return {
        agent: 'researcher',
        caller: 'console',
        userId: UID,
        state: 'completed',
        answer: 'lodash 4.17.20 has 3 known vulnerabilities.',
        contextId: 'ctx-1',
        traceId: 'a'.repeat(32),
        tools: [
            { name: 'osv_query_vulnerability', outcome: 'ok' },
            { name: 'fetch_fetch', outcome: 'error' },
        ],
        tokens: { input: 1200, output: 80, cachedInput: 300, reasoning: 0, total: 1280 },
        durationMs: 1234,
        ...over,
    };
}

/** A response whose body the test writes to, as the console does. */
function live() {
    let c!: ReadableStreamDefaultController<Uint8Array>;
    const body = new ReadableStream<Uint8Array>({
        start(ctrl) {
            c = ctrl;
        },
    });
    return {
        res: new Response(body, { status: 200, headers: { 'Content-Type': 'text/event-stream' } }),
        push: (s: string) => c.enqueue(enc.encode(s)),
        close: () => c.close(),
    };
}

interface Sent {
    accept: string;
    body: Record<string, unknown>;
    signal?: AbortSignal | null;
}

function world(stream: boolean, answers: (() => Response)[]) {
    const sent: Sent[] = [];
    setTransport(async (url, init) => {
        if (url === '/api/v1/session')
            return json({
                subject: 'console',
                role: 'operator',
                canWrite: true,
                demo: false,
                version: 'v',
                edition: 'community',
                namespace: 'kagent',
                context: '',
                playground: { enabled: true, caller: 'console', userId: UID, ...(stream ? { stream: true } : {}) },
            });
        if (url === '/api/v1/platform') return json({ ...platform(), gateEnabled: true, traces: { available: true } });
        if (url === '/api/v1/agents')
            return json({ items: [agent({ name: 'researcher', memory: { enabled: false } })], used: 1, warnings: [] });
        if (url.endsWith('/messages')) {
            const h = init.headers as Record<string, string>;
            sent.push({
                accept: h['Accept'] ?? '',
                body: JSON.parse(String(init.body)) as Record<string, unknown>,
                signal: init.signal,
            });
            return (answers.shift() ?? (() => json(reply())))();
        }
        return new Response('{}', { status: 404 });
    });
    return sent;
}

beforeEach(() => {
    auth.signIn('tok');
    ctx.reset();
});

async function open() {
    await ctx.load();
    const view = render(PlaygroundPage);
    await screen.findByLabelText('Message');
    return view;
}

const log = () => screen.getByTestId('pg-log');

describe('Playground, streamed', () => {
    it('shows the steps while the agent works, then the answer exactly as the JSON route shows it', async () => {
        const l = live();
        const sent = world(true, [() => l.res]);
        const user = userEvent.setup();
        await open();
        await user.type(screen.getByLabelText('Message'), 'check lodash{Enter}');
        await waitFor(() => expect(sent).toHaveLength(1));
        expect(sent[0]?.accept).toBe('text/event-stream');
        expect(sent[0]?.body).toEqual({ message: 'check lodash' });
        l.push(frame('started', { traceId: 'a'.repeat(32), contextId: 'ctx-1' }));
        l.push(frame('model', { n: 1 }));
        l.push(frame('tool', { n: 1, name: 'cluster-read_pods_get', phase: 'called' }));
        expect(await within(log()).findByText('Model call 1')).toBeInTheDocument();
        expect(within(log()).getByText('Tool cluster-read_pods_get: running')).toBeInTheDocument();
        l.push(frame('tool', { n: 1, name: 'cluster-read_pods_get', phase: 'done', outcome: 'ok' }));
        l.push(frame('model', { n: 2 }));
        expect(await within(log()).findByText('Tool cluster-read_pods_get: done')).toBeInTheDocument();
        expect(within(log()).getByText('Model call 2')).toBeInTheDocument();
        // still working: no answer, the seconds that exist today, and Stop
        expect(within(log()).queryByTestId('pg-answer')).toBeNull();
        expect(within(log()).getByTestId('pg-waiting')).toHaveTextContent('researcher is working');
        expect(screen.getByRole('button', { name: 'Stop' })).toBeInTheDocument();
        l.push(frame('final', { ...reply(), agent: 'researcher' }));
        l.close();
        const a = await within(log()).findByTestId('pg-answer');
        expect(a).toHaveTextContent('lodash 4.17.20 has 3 known vulnerabilities.');
        expect(within(log()).queryByText('Model call 1')).toBeNull();
        expect(within(log()).getByText('2 tool calls, 1 failed')).toBeInTheDocument();
        expect(within(log()).getByRole('link', { name: /Open trace/ })).toBeInTheDocument();
        expect(screen.getByRole('button', { name: 'Send' })).toBeInTheDocument();
        // the next message continues the conversation
        await user.type(screen.getByLabelText('Message'), 'again{Enter}');
        await waitFor(() => expect(sent).toHaveLength(2));
        expect(sent[1]?.body).toEqual({ message: 'again', contextId: 'ctx-1' });
    });

    it('ends in the same markup as a turn sent as plain JSON (the final event carries the same reply)', async () => {
        const r = reply({ answer: '## Report\n\n- **Cause:** memory' });
        world(false, [() => json(r)]);
        const user = userEvent.setup();
        const plain = await open();
        await user.type(screen.getByLabelText('Message'), 'hi{Enter}');
        await screen.findByTestId('pg-answer');
        const jsonHTML = plain.container.querySelector('.msg.agent')?.outerHTML;
        plain.unmount();
        ctx.reset();

        const l = live();
        world(true, [() => l.res]);
        const streamed = await open();
        await user.type(screen.getByLabelText('Message'), 'hi{Enter}');
        l.push(frame('started', { traceId: 'a'.repeat(32) }) + frame('model', { n: 1 }) + frame('final', r));
        l.close();
        await screen.findByTestId('pg-answer');
        expect(streamed.container.querySelector('.msg.agent')?.outerHTML).toBe(jsonHTML);
    });

    it('without the stream flag in the session it sends a plain JSON request', async () => {
        const sent = world(false, [() => json(reply())]);
        const user = userEvent.setup();
        await open();
        await user.type(screen.getByLabelText('Message'), 'hi{Enter}');
        await screen.findByTestId('pg-answer');
        expect(sent[0]?.accept).toBe('application/json');
    });

    it('reads a JSON answer when the server did not stream (the session said it would)', async () => {
        world(true, [() => json(reply({ answer: 'Plain answer.' }))]);
        const user = userEvent.setup();
        await open();
        await user.type(screen.getByLabelText('Message'), 'hi{Enter}');
        expect(await screen.findByText('Plain answer.')).toBeInTheDocument();
    });

    it('an error after steps keeps the steps, does not put the text back, and says the agent may have acted', async () => {
        const l = live();
        world(true, [() => l.res]);
        const user = userEvent.setup();
        await open();
        await user.type(screen.getByLabelText('Message'), 'delete the pods{Enter}');
        l.push(frame('started', { traceId: 'a'.repeat(32), contextId: 'ctx-9' }) + frame('model', { n: 1 }));
        l.push(frame('tool', { n: 1, name: 'pods_delete', phase: 'called' }));
        l.push(
            frame('error', {
                code: 'gate_unreachable',
                message: 'The connection to the A2A gate broke while the answer was coming.',
            }),
        );
        l.close();
        const alert = await screen.findByRole('alert');
        expect(alert).toHaveTextContent('The connection to the A2A gate broke while the answer was coming.');
        expect(alert).toHaveTextContent(/may have acted/);
        expect(alert).toHaveTextContent(/not put back in the box/);
        expect(screen.getByLabelText('Message')).toHaveValue('');
        expect(within(log()).getByText('delete the pods')).toBeInTheDocument();
        expect(within(log()).getByText('Tool pods_delete: running')).toBeInTheDocument();
        expect(within(log()).queryByText(/is working/)).toBeNull();
        expect(screen.getByRole('button', { name: 'Send' })).toBeInTheDocument();
    });

    it('an error right after started because of a refusal gives the text back, as a refused send does', async () => {
        const l = live();
        world(true, [() => l.res]);
        const user = userEvent.setup();
        await open();
        await user.type(screen.getByLabelText('Message'), 'hello{Enter}');
        l.push(
            frame('started', { traceId: 'a'.repeat(32) }) +
                frame('error', { code: 'budget_or_rate_limit', message: 'The agent is over its budget.' }),
        );
        l.close();
        expect(await screen.findByRole('alert')).toHaveTextContent('over its budget');
        expect(screen.getByLabelText('Message')).toHaveValue('hello');
        expect(within(log()).queryByText('hello')).toBeNull();
    });

    it('a stream that breaks says so, keeps the steps and the conversation id, and does not put the text back', async () => {
        const l = live();
        const sent = world(true, [() => l.res, () => json(reply({ answer: 'Second.' }))]);
        const user = userEvent.setup();
        await open();
        await user.type(screen.getByLabelText('Message'), 'work{Enter}');
        l.push(frame('started', { traceId: 'a'.repeat(32), contextId: 'ctx-7' }) + frame('model', { n: 1 }));
        l.close(); // no final, no error
        const alert = await screen.findByRole('alert');
        expect(alert).toHaveTextContent(/may still be working/);
        expect(screen.getByLabelText('Message')).toHaveValue('');
        expect(within(log()).getByText('Model call 1')).toBeInTheDocument();
        await user.type(screen.getByLabelText('Message'), 'next{Enter}');
        await screen.findByText('Second.');
        expect(sent[1]?.body).toEqual({ message: 'next', contextId: 'ctx-7' });
    });

    it('a refusal before the stream is a plain error and gives the text back', async () => {
        world(true, [
            () =>
                json(
                    {
                        error: {
                            code: 'busy',
                            message: 'Several messages are waiting for agents. Wait for one to finish.',
                        },
                    },
                    429,
                ),
        ]);
        const user = userEvent.setup();
        await open();
        await user.type(screen.getByLabelText('Message'), 'hello{Enter}');
        expect(await screen.findByRole('alert')).toHaveTextContent('several messages are waiting');
        expect(screen.getByLabelText('Message')).toHaveValue('hello');
    });

    it('Stop aborts the request; with steps seen the steps stay and the text stays out of the box', async () => {
        const l = live();
        const sent = world(true, [() => l.res]);
        const user = userEvent.setup();
        await open();
        await user.type(screen.getByLabelText('Message'), 'long job{Enter}');
        l.push(frame('started', { traceId: 'a'.repeat(32) }) + frame('model', { n: 1 }));
        await within(log()).findByText('Model call 1');
        await user.click(screen.getByRole('button', { name: 'Stop' }));
        expect(sent[0]?.signal?.aborted).toBe(true);
        expect(await screen.findByText('Stopped')).toBeInTheDocument();
        expect(screen.getByLabelText('Message')).toHaveValue('');
        expect(within(log()).getByText('Model call 1')).toBeInTheDocument();
        expect(screen.getByText(/may still finish/)).toBeInTheDocument();
    });

    it('Stop before any step takes the turn back and gives the text back, as today', async () => {
        const l = live();
        world(true, [() => l.res]);
        const user = userEvent.setup();
        await open();
        await user.type(screen.getByLabelText('Message'), 'oops{Enter}');
        l.push(frame('started', { traceId: 'a'.repeat(32) }));
        await user.click(await screen.findByRole('button', { name: 'Stop' }));
        expect(await screen.findByText('Stopped')).toBeInTheDocument();
        expect(screen.getByLabelText('Message')).toHaveValue('oops');
        expect(within(log()).queryByText('oops')).toBeNull();
    });

    it('shows the last 50 steps and counts the earlier ones', async () => {
        const l = live();
        world(true, [() => l.res]);
        const user = userEvent.setup();
        await open();
        await user.type(screen.getByLabelText('Message'), 'many{Enter}');
        let s = frame('started', { traceId: 'a'.repeat(32) });
        for (let i = 1; i <= 80; i++) s += frame('tool', { n: i, name: `tool_${i}`, phase: 'done', outcome: 'ok' });
        l.push(s);
        expect(await within(log()).findByText('and 30 earlier steps')).toBeInTheDocument();
        expect(within(log()).getByText('Tool tool_80: done')).toBeInTheDocument();
        expect(within(log()).queryByText('Tool tool_1: done')).toBeNull();
        expect(within(log()).getAllByRole('listitem').length).toBe(51);
    });

    it('marks a failed tool and a tool with no result, in words and not only in colour', async () => {
        const l = live();
        world(true, [() => l.res]);
        const user = userEvent.setup();
        await open();
        await user.type(screen.getByLabelText('Message'), 'x{Enter}');
        l.push(
            frame('started', { traceId: 'a'.repeat(32) }) +
                frame('tool', { n: 1, name: 'a', phase: 'done', outcome: 'error' }) +
                frame('tool', { n: 2, name: 'b', phase: 'done', outcome: 'unknown' }),
        );
        expect(await within(log()).findByText('Tool a: failed')).toBeInTheDocument();
        expect(within(log()).getByText('Tool b: no result seen')).toBeInTheDocument();
    });

    it('shows interim text as plain dimmed text, never as HTML', async () => {
        const l = live();
        world(true, [() => l.res]);
        const user = userEvent.setup();
        const { container } = await open();
        await user.type(screen.getByLabelText('Message'), 'x{Enter}');
        l.push(
            frame('started', { traceId: 'a'.repeat(32) }) +
                frame('model', { n: 1 }) +
                frame('text', { delta: '<img src=x onerror=alert(1)> **bold**' }),
        );
        const note = await screen.findByTestId('pg-note');
        expect(note).toHaveTextContent('<img src=x onerror=alert(1)> **bold**');
        expect(container.querySelector('img')).toBeNull();
        expect(container.querySelector('strong')).toBeNull();
    });

    it('does not announce every step: the list is not live and the one summary does not change with each event', async () => {
        const l = live();
        world(true, [() => l.res]);
        const user = userEvent.setup();
        await open();
        await user.type(screen.getByLabelText('Message'), 'x{Enter}');
        l.push(frame('started', { traceId: 'a'.repeat(32) }));
        const summary = await screen.findByTestId('pg-live-summary');
        expect(summary).toHaveAttribute('role', 'status');
        expect(summary).toHaveAttribute('aria-live', 'polite');
        expect(screen.getByTestId('pg-live')).toHaveAttribute('aria-live', 'off');
        const before = summary.textContent;
        for (let i = 1; i <= 10; i++) l.push(frame('model', { n: i }));
        await within(log()).findByText('Model call 10');
        expect(summary.textContent).toBe(before);
    });

    it('has no accessibility violations while it streams', async () => {
        const l = live();
        world(true, [() => l.res]);
        const user = userEvent.setup();
        const { container } = await open();
        await user.type(screen.getByLabelText('Message'), 'x{Enter}');
        l.push(
            frame('started', { traceId: 'a'.repeat(32) }) +
                frame('model', { n: 1 }) +
                frame('tool', { n: 1, name: 'a', phase: 'done', outcome: 'ok' }) +
                frame('tool', { n: 2, name: 'b', phase: 'called' }) +
                frame('text', { delta: 'Thinking.' }),
        );
        await within(log()).findByText('Tool b: running');
        const r = await axe.run(container, { rules: { 'color-contrast': { enabled: false } } });
        expect(r.violations.map((v) => `${v.id}: ${v.nodes[0]?.html}`)).toEqual([]);
    });
});
