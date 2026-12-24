import { render, screen, waitFor, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import axe from 'axe-core';
import { beforeEach, describe, expect, it } from 'vitest';
import { setTransport } from '$lib/api';
import { auth } from '$lib/auth.svelte';
import { ctx } from '$lib/context.svelte';
import { agent, platform } from '$lib/fixtures';
import type { Agent, MessageReply } from '$lib/types';
import PlaygroundPage from './PlaygroundPage.svelte';

const json = (body: unknown, status = 200) =>
    new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

const UID = 'console:0123456789abcdef';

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

interface World {
    sent: { url: string; body: Record<string, unknown> }[];
    replies: (Response | MessageReply)[];
}

function world(
    o: {
        enabled?: boolean;
        role?: 'operator' | 'viewer';
        agents?: Agent[];
        replies?: (Response | MessageReply)[];
        traces?: boolean;
        gate?: boolean;
    } = {},
): World {
    const w: World = { sent: [], replies: o.replies ?? [reply()] };
    const agents = o.agents ?? [
        agent({ name: 'researcher', memory: { enabled: true, ttlDays: 15 } }),
        agent({ name: 'release-notes', state: 'pending', stateReason: 'AgentPending: no Ready condition yet' }),
    ];
    setTransport(async (url, init) => {
        if (url === '/api/v1/session')
            return json({
                subject: 'console',
                role: o.role ?? 'operator',
                canWrite: o.role !== 'viewer',
                demo: false,
                version: 'v',
                edition: 'community',
                namespace: 'kagent',
                context: '',
                playground:
                    o.enabled === false ? { enabled: false } : { enabled: true, caller: 'console', userId: UID },
            });
        if (url === '/api/v1/platform')
            return json({ ...platform(), gateEnabled: o.gate !== false, traces: { available: o.traces === true } });
        if (url === '/api/v1/agents') return json({ items: agents, used: 1, warnings: [] });
        if (url.endsWith('/messages') && init.method === 'POST') {
            w.sent.push({ url, body: JSON.parse(String(init.body)) as Record<string, unknown> });
            const r = w.replies.shift() ?? reply();
            return r instanceof Response ? r : json(r);
        }
        return new Response('{}', { status: 404 });
    });
    return w;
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

describe('Playground', () => {
    it('shows the caller and the user id, offers only Ready agents, and warns that the agent remembers', async () => {
        world();
        await open();
        expect(screen.getByTestId('pg-user')).toHaveTextContent(UID);
        expect(screen.getByLabelText('Agent')).toHaveValue('researcher');
        const pending = screen.getByRole('option', { name: /release-notes/ });
        expect(pending).toBeDisabled();
        expect(pending).toHaveTextContent('AgentPending: no Ready condition yet');
        expect(screen.getByText('This agent remembers')).toBeInTheDocument();
        expect(screen.getByText(UID, { selector: 'code' })).toBeInTheDocument();
        expect(screen.getByText(/up to 15 days/)).toBeInTheDocument();
    });

    it('says what the chosen agent is for: its description, model and the tools it can use, before the first message', async () => {
        world({
            agents: [
                agent({
                    name: 'researcher',
                    description: 'Looks up known vulnerabilities of a package',
                    effectiveTools: ['osv_query_vulnerability'],
                    knowledge: true,
                }),
                agent({ name: 'tester', description: '', effectiveTools: [], toolProfile: 'lookup' }),
            ],
        });
        await open();
        const about = await screen.findByTestId('pg-about');
        expect(within(about).getByText('Looks up known vulnerabilities of a package')).toBeInTheDocument();
        expect(within(about).getByText('osv_query_vulnerability')).toBeInTheDocument();
        expect(within(about).getByText('knowledge base')).toBeInTheDocument();
        expect(within(about).getByText(/Ask for something these tools can answer/)).toBeInTheDocument();
        // an agent with no tool list of its own shows the tools of its profile, and says when it has no description
        await userEvent.selectOptions(screen.getByLabelText('Agent'), 'tester');
        const a2 = await screen.findByTestId('pg-about');
        expect(within(a2).getByText('This agent has no description.')).toBeInTheDocument();
        expect(within(a2).getByText('osv_get_vulnerability')).toBeInTheDocument();
    });

    it('renders the answer as Markdown, and keeps HTML in an answer as plain text', async () => {
        world({ replies: [reply({ answer: '## Report\n\n- **Cause:** memory\n\n<img src=x onerror=alert(1)>' })] });
        const { container } = await open();
        await userEvent.type(screen.getByLabelText('Message'), 'hello{Enter}');
        const a = await screen.findByTestId('pg-answer');
        expect(within(a).getByRole('heading', { name: 'Report' })).toBeInTheDocument();
        expect(within(a).getByText('Cause:').tagName).toBe('STRONG');
        expect(within(a).getByText('<img src=x onerror=alert(1)>')).toBeInTheDocument();
        expect(container.querySelector('img')).toBeNull();
    });

    it('sends on Enter, shows the answer, the tool rows collapsed, and the duration; the next turn continues the context', async () => {
        const w = world({ traces: true, replies: [reply(), reply({ answer: 'Second answer.', tools: [] })] });
        const user = userEvent.setup();
        await open();
        const box = screen.getByLabelText('Message');
        await user.type(box, 'check lodash{Enter}');
        const log = screen.getByTestId('pg-log');
        expect(await within(log).findByText('lodash 4.17.20 has 3 known vulnerabilities.')).toBeInTheDocument();
        expect(w.sent).toHaveLength(1);
        expect(w.sent[0]!.url).toBe('/api/v1/agents/researcher/messages');
        expect(w.sent[0]!.body).toEqual({ message: 'check lodash' });
        expect(box).toHaveValue('');
        expect(within(log).getByText('check lodash')).toBeInTheDocument();
        const tools = within(log).getByText('2 tool calls, 1 failed').closest('details')!;
        expect(tools).not.toHaveAttribute('open');
        expect(within(tools).getByText('osv_query_vulnerability')).toBeInTheDocument();
        expect(within(tools).getByText('failed')).toBeInTheDocument();
        expect(log).toHaveTextContent('1.23 s');
        expect(within(log).getByRole('link', { name: /Open trace/ })).toHaveAttribute(
            'href',
            `/traces?trace=${'a'.repeat(32)}`,
        );
        // the token counts the runtime reported are shown, and no cost (the console has no price)
        expect(log).toHaveTextContent('1,200 tokens in');
        expect(log).toHaveTextContent('80 tokens out');
        expect(log).toHaveTextContent('25% of input from cache');
        expect(log).not.toHaveTextContent(/cost|\$/i);
        await user.type(box, 'and now?{Enter}');
        await within(log).findByText('Second answer.');
        expect(within(log).getAllByText(/tokens in/)).toHaveLength(2);
        expect(w.sent[1]!.body).toEqual({ message: 'and now?', contextId: 'ctx-1' });
    });

    it('does not send on Shift+Enter, and a new conversation starts without a context id', async () => {
        const w = world();
        const user = userEvent.setup();
        await open();
        const box = screen.getByLabelText('Message');
        await user.type(box, 'line one{Shift>}{Enter}{/Shift}line two');
        expect(w.sent).toHaveLength(0);
        expect(box).toHaveValue('line one\nline two');
        await user.click(screen.getByRole('button', { name: 'Send' }));
        await screen.findByText('lodash 4.17.20 has 3 known vulnerabilities.');
        expect(w.sent[0]!.body).toEqual({ message: 'line one\nline two' });
        await user.click(screen.getByRole('button', { name: 'New conversation' }));
        expect(screen.queryByText('lodash 4.17.20 has 3 known vulnerabilities.')).toBeNull();
        await user.type(box, 'again{Enter}');
        await waitFor(() => expect(w.sent).toHaveLength(2));
        expect(w.sent[1]!.body).toEqual({ message: 'again' });
    });

    it('does not send an empty message', async () => {
        const w = world();
        const user = userEvent.setup();
        await open();
        await user.type(screen.getByLabelText('Message'), '   {Enter}');
        expect(w.sent).toHaveLength(0);
        expect(screen.getByRole('button', { name: 'Send' })).toHaveAttribute('aria-disabled', 'true');
    });

    it('shows a refusal as an error, takes the turn back and gives the text back', async () => {
        world({
            replies: [
                json(
                    {
                        error: {
                            code: 'budget_or_rate_limit',
                            message: 'The agent is over its budget or its rate limit.',
                        },
                    },
                    429,
                ),
            ],
        });
        const user = userEvent.setup();
        await open();
        await user.type(screen.getByLabelText('Message'), 'hello{Enter}');
        const alert = await screen.findByRole('alert');
        expect(alert).toHaveTextContent('Could not send the message: the agent is over its budget or its rate limit.');
        expect(screen.getByLabelText('Message')).toHaveValue('hello');
        expect(within(screen.getByTestId('pg-log')).queryByText('hello')).toBeNull();
    });

    it('a plain turn cut at the end of the console drain keeps the text out of the box and says the agent may have acted', async () => {
        world({
            replies: [
                json(
                    {
                        error: {
                            code: 'server_shutdown',
                            message:
                                'The console is restarting. The agent may still be working. Send the message again in a moment.',
                        },
                    },
                    503,
                ),
            ],
        });
        const user = userEvent.setup();
        await open();
        await user.type(screen.getByLabelText('Message'), 'hello{Enter}');
        const alert = await screen.findByRole('alert');
        expect(alert).toHaveTextContent('The agent may have acted');
        expect(alert).toHaveTextContent('was not put back in the box');
        expect(screen.getByLabelText('Message')).toHaveValue('');
        const log = screen.getByTestId('pg-log');
        expect(within(log).getByText('hello')).toBeInTheDocument();
        expect(within(log).queryByTestId('pg-waiting')).toBeNull();
    });

    it('a turn refused before it was sent (shutting_down) gives the text back', async () => {
        world({
            replies: [
                json(
                    {
                        error: {
                            code: 'shutting_down',
                            message: 'The console is restarting. Send the message again in a moment.',
                        },
                    },
                    503,
                ),
            ],
        });
        const user = userEvent.setup();
        await open();
        await user.type(screen.getByLabelText('Message'), 'hello{Enter}');
        await screen.findByRole('alert');
        expect(screen.getByLabelText('Message')).toHaveValue('hello');
        expect(within(screen.getByTestId('pg-log')).queryByText('hello')).toBeNull();
    });

    it('after a refused conversation id it forgets the id, says the conversation ended, gives the text back and starts a new one on the next send', async () => {
        const w = world({
            replies: [
                reply({ contextId: 'ctx-1' }),
                json(
                    {
                        error: {
                            code: 'conversation_ended',
                            message:
                                'This conversation can no longer be continued. A new one was started; send the message again.',
                        },
                    },
                    409,
                ),
                reply({ contextId: 'ctx-2' }),
            ],
        });
        const user = userEvent.setup();
        await open();
        await user.type(screen.getByLabelText('Message'), 'first{Enter}');
        await within(screen.getByTestId('pg-log')).findByText('first');
        await user.type(screen.getByLabelText('Message'), 'second{Enter}');
        const alert = await screen.findByRole('alert');
        expect(alert).toHaveTextContent(
            'This conversation can no longer be continued. A new one was started; send the message again.',
        );
        expect(alert).not.toHaveTextContent(/no rule/);
        expect(screen.getByLabelText('Message')).toHaveValue('second');
        expect(w.sent[1]?.body.contextId).toBe('ctx-1');
        await user.click(screen.getByRole('button', { name: 'Send' }));
        await waitFor(() => expect(w.sent).toHaveLength(3));
        expect(w.sent[2]?.body.contextId).toBeUndefined();
    });

    it('shows a task that failed, with its reason and no answer', async () => {
        world({
            replies: [reply({ state: 'failed', answer: '', error: 'The model gateway refused the call.', tools: [] })],
        });
        const user = userEvent.setup();
        await open();
        await user.type(screen.getByLabelText('Message'), 'hello{Enter}');
        const log = screen.getByTestId('pg-log');
        expect(await within(log).findByText(/did not finish \(failed\)/)).toBeInTheDocument();
        expect(log).toHaveTextContent('The model gateway refused the call.');
    });

    it('marks demo data', async () => {
        world({ replies: [reply({ demo: true })] });
        const user = userEvent.setup();
        await open();
        await user.type(screen.getByLabelText('Message'), 'hi{Enter}');
        expect(await within(screen.getByTestId('pg-log')).findByText('Demo data')).toBeInTheDocument();
    });

    it('says the playground is off, with the chart value', async () => {
        world({ enabled: false });
        await ctx.load();
        render(PlaygroundPage);
        expect(await screen.findByText('The playground is off')).toBeInTheDocument();
        expect(screen.getByText('console.playground.enabled')).toBeInTheDocument();
        expect(screen.queryByLabelText('Message')).toBeNull();
    });

    it('says a viewer console cannot send', async () => {
        world({ enabled: false, role: 'viewer' });
        await ctx.load();
        render(PlaygroundPage);
        expect(await screen.findByText('This console is read-only')).toBeInTheDocument();
        expect(screen.queryByLabelText('Message')).toBeNull();
    });

    it('says the gate is off', async () => {
        world({ gate: false });
        await ctx.load();
        render(PlaygroundPage);
        expect(await screen.findByText('The A2A gate is off')).toBeInTheDocument();
    });

    it('says when no agent is Ready', async () => {
        world({ agents: [agent({ name: 'release-notes', state: 'pending', stateReason: 'AgentPending' })] });
        await ctx.load();
        render(PlaygroundPage);
        expect(await screen.findByText('No Ready agent yet')).toBeInTheDocument();
        expect(screen.queryByLabelText('Message')).toBeNull();
    });

    it('has no accessibility violations', async () => {
        world();
        const user = userEvent.setup();
        const { container } = await open();
        await user.type(screen.getByLabelText('Message'), 'hi{Enter}');
        await screen.findByText('lodash 4.17.20 has 3 known vulnerabilities.');
        const r = await axe.run(container, { rules: { 'color-contrast': { enabled: false } } });
        expect(r.violations.map((v) => `${v.id}: ${v.nodes[0]?.html}`)).toEqual([]);
    });
});
