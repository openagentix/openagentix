import { describe, expect, it } from 'vitest';
import { ApiError } from './api';
import { agent } from './fixtures';
import {
    MAX_MESSAGE_BYTES,
    agentOptions,
    describeSendError,
    enterSends,
    messageBytes,
    toolSummary,
    turnFooter,
} from './playground';

describe('enterSends', () => {
    const key = (o: Partial<KeyboardEvent>) => ({ key: 'Enter', shiftKey: false, isComposing: false, ...o });
    it('sends on Enter', () => expect(enterSends(key({}))).toBe(true));
    it('writes a new line on Shift+Enter', () => expect(enterSends(key({ shiftKey: true }))).toBe(false));
    it('does not send while an input method is composing', () =>
        expect(enterSends(key({ isComposing: true }))).toBe(false));
    it('ignores other keys', () => expect(enterSends(key({ key: 'a' }))).toBe(false));
});

describe('messageBytes', () => {
    it('counts bytes, not characters', () => {
        expect(messageBytes('abc')).toBe(3);
        expect(messageBytes('é')).toBe(2);
        expect(messageBytes('€')).toBe(3);
    });
    it('knows the limit the API has', () => expect(MAX_MESSAGE_BYTES).toBe(16384));
});

describe('agentOptions', () => {
    const list = [
        agent({ name: 'researcher' }),
        agent({ name: 'release-notes', state: 'pending', stateReason: 'AgentPending: no Ready condition yet' }),
        agent({ name: 'cve-triage', state: 'refused', stateReason: 'a tool is not in the profile' }),
        agent({ name: 'napper', state: 'paused', suspended: true, stateReason: 'suspended' }),
    ];
    it('puts Ready agents first, lets only them be chosen and gives each other one its reason', () => {
        const o = agentOptions(list);
        expect(o.map((x) => [x.value, !!x.disabled])).toEqual([
            ['researcher', false],
            ['cve-triage', true],
            ['napper', true],
            ['release-notes', true],
        ]);
        expect(o.find((x) => x.value === 'release-notes')?.reason).toBe('AgentPending: no Ready condition yet');
    });
    it('is empty for no agents', () => expect(agentOptions([])).toEqual([]));

    const two = [
        agent({ name: 'researcher' }),
        agent({ name: 'dispute-agent' }),
        agent({ name: 'built', namespace: 'team' }),
    ];
    it('with the list of the gate rule, lets only Ready agents of that list be chosen and says why for the others', () => {
        const o = agentOptions(two, ['kagent/researcher', 'team/built']);
        expect(o.map((x) => [x.value, !!x.disabled])).toEqual([
            ['built', false],
            ['researcher', false],
            ['dispute-agent', true],
        ]);
        expect(o.find((x) => x.value === 'dispute-agent')?.reason).toBe('not in console.playground.agents');
    });
    it('an agent that is not Ready keeps its own reason even when it is not in the list', () => {
        const o = agentOptions([agent({ name: 'p', state: 'pending', stateReason: 'AgentPending' })], ['kagent/other']);
        expect(o[0]?.reason).toBe('AgentPending');
    });
    it('with no list (the console does not know it) offers every Ready agent, and the gate decides', () => {
        expect(agentOptions(two, undefined).every((x) => !x.disabled)).toBe(true);
    });
    it('an empty list allows none', () => expect(agentOptions(two, []).every((x) => x.disabled)).toBe(true));
});

describe('toolSummary', () => {
    it('is empty without tools', () => expect(toolSummary([])).toBe(''));
    it('counts calls', () => expect(toolSummary([{ name: 'a', outcome: 'ok' }])).toBe('1 tool call'));
    it('names the failures', () =>
        expect(
            toolSummary([
                { name: 'a', outcome: 'ok' },
                { name: 'b', outcome: 'error' },
            ]),
        ).toBe('2 tool calls, 1 failed'));
});

describe('turnFooter', () => {
    it('shows the duration the console measured and nothing it did not measure', () => {
        expect(turnFooter({ durationMs: 1234, state: 'completed' })).toEqual(['1.23 s']);
    });
    it('adds the tokens the runtime reported, with a thousands separator and the share read from cache', () => {
        expect(
            turnFooter({
                durationMs: 1234,
                state: 'completed',
                tokens: { input: 1200, output: 80, cachedInput: 300, reasoning: 0, total: 1280 },
            }),
        ).toEqual(['1.23 s', '1,200 tokens in', '80 tokens out', '25% of input from cache']);
    });
    it('leaves the cache share out when nothing came from the cache', () => {
        expect(
            turnFooter({
                durationMs: 900,
                state: 'completed',
                tokens: { input: 10, output: 5, cachedInput: 0, reasoning: 0, total: 15 },
            }),
        ).toEqual(['900 ms', '10 tokens in', '5 tokens out']);
    });
    it('says when the task did not complete', () => {
        expect(turnFooter({ durationMs: 400, state: 'failed' })).toEqual(['400 ms', 'failed']);
    });
});

describe('describeSendError', () => {
    it('uses the sentence of the API for a refusal', () => {
        const e = new ApiError(429, 'budget_or_rate_limit', 'The agent is over its budget.');
        expect(describeSendError(e)).toBe('Could not send the message: the agent is over its budget.');
    });
    it('names viewer mode', () => {
        const e = new ApiError(403, 'forbidden', 'This console is read-only (viewer mode).');
        expect(describeSendError(e)).toContain('read-only');
    });
    it('says a lost connection plainly', () => {
        const e = new ApiError(0, 'network', 'The console API did not answer.');
        expect(describeSendError(e)).toBe('Could not send the message: the console API did not answer.');
    });
    it('does not guess for an unknown error', () => {
        expect(describeSendError(new Error('x'))).toContain('unexpected');
    });
});
