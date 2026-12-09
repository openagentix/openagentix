// The streamed turn of the Playground (ADR 0007 Amendment 3): a parser for the console's own event stream, and the state of the live step list.
//
// The console sends six events and no others: started, model, tool, text, final and error. The parser reads server-sent-event frames from text that
// arrives in any split, ignores comment lines (the heartbeat), and returns only events it knows, in the shape it knows. Anything else is dropped. Nothing
// here puts text into the page as HTML: the text of an event is a string for the caller to show as text.

import type { MessageReply } from './types';

export type StreamEvent =
    | { kind: 'started'; traceId: string; contextId?: string }
    | { kind: 'model'; n: number }
    | { kind: 'tool'; n: number; name: string; phase: 'called' | 'done'; outcome?: 'ok' | 'error' | 'unknown' }
    | { kind: 'text'; delta: string }
    | { kind: 'final'; reply: MessageReply }
    | { kind: 'error'; code: string; message: string };

/** The largest frame the console sends is the final event, 2 MiB; a frame over this is not from the console. */
export const MAX_FRAME_CHARS = 4 << 20;

const isObj = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v);

/** One event from its name and its decoded data, or null when the name is not one of the six or the data is not of the right shape. */
export function toEvent(name: string, v: unknown): StreamEvent | null {
    if (!isObj(v)) return null;
    switch (name) {
        case 'started':
            if (typeof v.traceId !== 'string') return null;
            return typeof v.contextId === 'string'
                ? { kind: 'started', traceId: v.traceId, contextId: v.contextId }
                : { kind: 'started', traceId: v.traceId };
        case 'model':
            return typeof v.n === 'number' ? { kind: 'model', n: v.n } : null;
        case 'tool': {
            if (typeof v.n !== 'number' || typeof v.name !== 'string') return null;
            if (v.phase !== 'called' && v.phase !== 'done') return null;
            const o = v.outcome;
            return o === 'ok' || o === 'error' || o === 'unknown'
                ? { kind: 'tool', n: v.n, name: v.name, phase: v.phase, outcome: o }
                : { kind: 'tool', n: v.n, name: v.name, phase: v.phase };
        }
        case 'text':
            return typeof v.delta === 'string' ? { kind: 'text', delta: v.delta } : null;
        case 'final':
            if (typeof v.state !== 'string' || typeof v.answer !== 'string' || !Array.isArray(v.tools)) return null;
            if (typeof v.durationMs !== 'number') return null;
            return { kind: 'final', reply: v as unknown as MessageReply };
        case 'error':
            return typeof v.code === 'string' && typeof v.message === 'string'
                ? { kind: 'error', code: v.code, message: v.message }
                : null;
    }
    return null;
}

/** An incremental reader of server-sent-event frames. Feed it text as it arrives; it returns the events that are complete. */
export class SseParser {
    private parts: string[] = [];
    private partChars = 0;
    private skipLF = false;
    private event = '';
    private data: string[] = [];
    private dataChars = 0;
    private any = false;

    /**
     * Takes the next piece of text. The work is linear in the text: a piece is searched for line ends once, and a line that is not finished is kept as a
     * list of pieces (never joined, never searched again) until its end comes.
     */
    push(chunk: string): StreamEvent[] {
        const out: StreamEvent[] = [];
        let from = 0;
        if (this.skipLF) {
            this.skipLF = false;
            if (chunk.startsWith('\n')) from = 1; // the second half of a \r\n that the last piece ended in the middle of
        }
        const end = /[\r\n]/g;
        for (;;) {
            end.lastIndex = from;
            const m = end.exec(chunk);
            if (!m) {
                const rest = chunk.slice(from);
                if (rest !== '') {
                    this.parts.push(rest);
                    this.partChars += rest.length;
                }
                break;
            }
            const i = m.index;
            const line = this.parts.length > 0 ? this.parts.join('') + chunk.slice(from, i) : chunk.slice(from, i);
            this.parts = [];
            this.partChars = 0;
            if (chunk[i] === '\r') {
                if (chunk[i + 1] === '\n') from = i + 2;
                else {
                    from = i + 1;
                    if (from >= chunk.length) this.skipLF = true;
                }
            } else from = i + 1;
            const e = this.line(line);
            if (e) out.push(e);
        }
        if (this.partChars + this.dataChars > MAX_FRAME_CHARS)
            throw new Error('The stream has a frame that is too large.');
        return out;
    }

    private line(l: string): StreamEvent | null {
        if (l === '') {
            const name = this.event;
            const data = this.data.join('\n');
            const had = this.any;
            this.event = '';
            this.data = [];
            this.dataChars = 0;
            this.any = false;
            if (!had || name === '') return null;
            let v: unknown;
            try {
                v = JSON.parse(data);
            } catch {
                return null;
            }
            return toEvent(name, v);
        }
        if (l.startsWith(':')) return null; // a comment: the heartbeat
        const c = l.indexOf(':');
        const field = c < 0 ? l : l.slice(0, c);
        let value = c < 0 ? '' : l.slice(c + 1);
        if (value.startsWith(' ')) value = value.slice(1);
        if (field === 'event') {
            this.event = value;
            this.any = true;
        } else if (field === 'data') {
            this.data.push(value);
            this.dataChars += value.length;
            this.any = true;
        }
        return null;
    }
}

// --- the live step list ---

/** Most steps kept in memory for one turn. A turn has at most 2,000 events; the list shows far fewer. */
const KEEP_STEPS = 500;
/** Most rows the page shows; the rest is counted ("and N earlier steps"). */
export const MAX_LIVE_ROWS = 50;
const NOTE_CHARS = 400;

export interface LiveStep {
    /** The number of the step in the turn, from 0: a stable key for the page. */
    id: number;
    kind: 'model' | 'tool';
    n: number;
    name?: string;
    status: 'model' | 'running' | 'ok' | 'error' | 'unknown';
}

export interface Live {
    /** The stream began (a started event came). */
    started: boolean;
    /** An event after started came: the agent has begun, so a message that failed from here on may have acted and is not put back in the box. */
    acted: boolean;
    steps: LiveStep[];
    /** Steps ever seen, kept or not. */
    total: number;
    modelN: number;
    tools: number;
    toolsDone: number;
    /** The last text of the agent, cut: shown dimmed, as plain text. */
    note: string;
    traceId: string;
    /** The conversation id of the started event, so a turn that breaks later can still be continued. */
    contextId: string;
}

export function emptyLive(): Live {
    return {
        started: false,
        acted: false,
        steps: [],
        total: 0,
        modelN: 0,
        tools: 0,
        toolsDone: 0,
        note: '',
        traceId: '',
        contextId: '',
    };
}

function add(l: Live, step: LiveStep): Live {
    const steps = l.steps.length >= KEEP_STEPS ? [...l.steps.slice(-(KEEP_STEPS - 1)), step] : [...l.steps, step];
    return { ...l, steps, total: l.total + 1 };
}

/** The new state after one event. A final or an error event changes nothing here: the page handles those. */
export function applyEvent(l: Live, e: StreamEvent): Live {
    switch (e.kind) {
        case 'started':
            return { ...l, started: true, traceId: e.traceId, contextId: e.contextId ?? '' };
        case 'model':
            return add(
                { ...l, acted: true, modelN: e.n, note: '' },
                { id: l.total, kind: 'model', n: e.n, status: 'model' },
            );
        case 'text':
            return { ...l, acted: true, note: (l.note + e.delta).slice(-NOTE_CHARS) };
        case 'tool': {
            const status = e.phase === 'called' ? 'running' : (e.outcome ?? 'ok');
            for (let i = l.steps.length - 1; i >= 0; i--) {
                const s = l.steps[i];
                if (s && s.kind === 'tool' && s.n === e.n) {
                    if (e.phase === 'called') return { ...l, acted: true };
                    const steps = l.steps.slice();
                    steps[i] = { ...s, status };
                    return { ...l, acted: true, steps, toolsDone: l.toolsDone + 1 };
                }
            }
            const next = add(
                { ...l, acted: true, tools: l.tools + 1 },
                { id: l.total, kind: 'tool', n: e.n, name: e.name, status },
            );
            return e.phase === 'done' ? { ...next, toolsDone: next.toolsDone + 1 } : next;
        }
    }
    return l;
}

export interface LiveRow {
    key: string;
    text: string;
    status: LiveStep['status'] | 'more';
}

const TOOL_WORD = { running: 'running', ok: 'done', error: 'failed', unknown: 'no result seen' } as const;

/** The rows to show: the last MAX_LIVE_ROWS steps, with a first row that counts the earlier ones. */
export function liveRows(l: Live): LiveRow[] {
    const shown = l.steps.slice(-MAX_LIVE_ROWS);
    const rows: LiveRow[] = shown.map((s) => ({
        key: `${s.id}`,
        text:
            s.kind === 'model'
                ? `Model call ${s.n}`
                : `Tool ${s.name ?? ''}: ${TOOL_WORD[s.status as keyof typeof TOOL_WORD]}`,
        status: s.status,
    }));
    const earlier = l.total - shown.length;
    if (earlier > 0)
        rows.unshift({
            key: 'more',
            text: `and ${earlier} earlier ${earlier === 1 ? 'step' : 'steps'}`,
            status: 'more',
        });
    return rows;
}

/** One short sentence for a screen reader. The page says it at most every few seconds, never once per step. */
export function liveSummary(l: Live): string {
    if (l.total === 0) return 'Waiting for the first step.';
    const parts: string[] = [];
    if (l.modelN > 0) parts.push(`Model call ${l.modelN}`);
    if (l.tools > 0) parts.push(`${l.toolsDone} of ${l.tools} tool ${l.tools === 1 ? 'call' : 'calls'} done`);
    return parts.join(', ') + '.';
}
