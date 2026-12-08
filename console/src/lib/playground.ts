// Helpers of the Playground page (UI-SPEC 6.4). Nothing here keeps a message or an answer.
import { ApiError } from './api';
import { formatMs } from './traces';
import type { Agent, ToolCall, Tokens } from './types';

/** The longest message the API takes (services/console: playground.MaxMessageBytes). */
export const MAX_MESSAGE_BYTES = 16 * 1024;

const enc = new TextEncoder();
export const messageBytes = (s: string): number => enc.encode(s).length;

/** Enter sends, Shift+Enter writes a new line, and Enter that confirms an input method's text sends nothing. */
export function enterSends(e: Pick<KeyboardEvent, 'key' | 'shiftKey' | 'isComposing'>): boolean {
    return e.key === 'Enter' && !e.shiftKey && !e.isComposing;
}

export interface AgentOption {
    value: string;
    label: string;
    disabled?: boolean;
    reason?: string;
}

/** Ready agents first (they can be chosen); every other agent follows, disabled, with the reason it is not Ready. */
export function agentOptions(agents: Agent[]): AgentOption[] {
    const by = (a: Agent, b: Agent) => a.name.localeCompare(b.name);
    const ready = agents.filter((a) => a.state === 'ready').sort(by);
    const rest = agents.filter((a) => a.state !== 'ready').sort(by);
    return [
        ...ready.map((a) => ({ value: a.name, label: a.name })),
        ...rest.map((a) => ({ value: a.name, label: a.name, disabled: true, reason: a.stateReason || a.state })),
    ];
}

export function toolSummary(tools: ToolCall[]): string {
    if (tools.length === 0) return '';
    const failed = tools.filter((t) => t.outcome === 'error').length;
    const head = `${tools.length} tool ${tools.length === 1 ? 'call' : 'calls'}`;
    return failed > 0 ? `${head}, ${failed} failed` : head;
}

/**
 * The footer of a turn: the duration the console measured, and the token counts when the agent runtime reported them. Cost and the
 * number of model calls are not in the answer, so they are not shown and not guessed.
 */
export function turnFooter(r: { durationMs: number; state: string; tokens?: Tokens }): string[] {
    const out = [formatMs(r.durationMs)];
    if (r.tokens) {
        const n = (v: number) => v.toLocaleString('en');
        out.push(`${n(r.tokens.input)} tokens in`, `${n(r.tokens.output)} tokens out`);
        if (r.tokens.cachedInput > 0 && r.tokens.input > 0)
            out.push(`${Math.round((r.tokens.cachedInput / r.tokens.input) * 100)}% of input from cache`);
    }
    if (r.state !== 'completed') out.push(r.state.replaceAll('_', ' '));
    return out;
}

export function describeSendError(e: unknown): string {
    if (!(e instanceof ApiError))
        return 'Could not send the message: something unexpected happened in the browser. Reload the page.';
    const m = e.message.charAt(0).toLowerCase() + e.message.slice(1);
    return `Could not send the message: ${m}`;
}
