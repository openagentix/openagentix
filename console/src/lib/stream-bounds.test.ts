import { describe, expect, it } from 'vitest';
import { MAX_LIVE_ROWS, SseParser, applyEvent, emptyLive, liveRows } from './stream';

const frame = (event: string, data: unknown) => `event: ${event}\ndata: ${JSON.stringify(data)}\n\n`;

describe('a stream that does not end', () => {
    it('does a linear amount of work on one very long line that arrives in small chunks', () => {
        const p = new SseParser();
        const t0 = performance.now();
        p.push('event: text\ndata: {"delta":"');
        const piece = 'a'.repeat(500);
        for (let i = 0; i < 6000; i++) p.push(piece); // 3 MB in one line, no line end yet
        const out = p.push('"}\n\n');
        expect(out).toHaveLength(1);
        expect(performance.now() - t0).toBeLessThan(2000);
    });

    it('keeps the page state bounded under 200,000 events', () => {
        const p = new SseParser();
        let live = emptyLive();
        let seen = 0;
        for (let i = 1; i <= 200_000; i++) {
            const kind = i % 3;
            const f =
                kind === 0
                    ? frame('model', { n: i })
                    : kind === 1
                      ? frame('tool', { n: i, name: 'tool', phase: 'called' })
                      : frame('text', { delta: 'x'.repeat(100) });
            for (const e of p.push(f)) {
                live = applyEvent(live, e);
                seen++;
            }
        }
        expect(seen).toBe(200_000);
        expect(live.steps.length).toBeLessThanOrEqual(500);
        expect(live.note.length).toBeLessThanOrEqual(400);
        expect(liveRows(live).length).toBeLessThanOrEqual(MAX_LIVE_ROWS + 1);
        expect(live.total).toBeGreaterThan(100_000);
    });
});
