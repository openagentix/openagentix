import { describe, expect, it } from 'vitest';
import { parseInline, parseMarkdown } from './markdown';

describe('parseMarkdown', () => {
    it('reads headings, paragraphs, lists and bold, italic and code', () => {
        const b = parseMarkdown(
            '## Title\n\nSome **bold** and *it* and `code`.\n\n- one\n- **two**\n\n1. first\n2. second',
        );
        expect(b.map((x) => x.type)).toEqual(['heading', 'paragraph', 'list', 'list']);
        expect(b[0]).toMatchObject({ type: 'heading', level: 2 });
        expect(b[1]).toMatchObject({ type: 'paragraph' });
        expect((b[1] as { inline: unknown }).inline).toEqual([
            { type: 'text', text: 'Some ' },
            { type: 'strong', text: 'bold' },
            { type: 'text', text: ' and ' },
            { type: 'em', text: 'it' },
            { type: 'text', text: ' and ' },
            { type: 'code', text: 'code' },
            { type: 'text', text: '.' },
        ]);
        expect(b[2]).toMatchObject({ type: 'list', ordered: false });
        expect((b[2] as { items: unknown[] }).items).toHaveLength(2);
        expect(b[3]).toMatchObject({ type: 'list', ordered: true });
    });

    it('treats a line that is only bold as a small heading, and a list item right after it without a blank line', () => {
        const b = parseMarkdown('**What I checked**\n- **Charge:** T-1, 2,750 cents\n- Other');
        expect(b.map((x) => x.type)).toEqual(['heading', 'list']);
        expect(b[0]).toMatchObject({ level: 4 });
    });

    it('reads a bullet that has no space before a bold label', () => {
        const b = parseMarkdown('-**Charge:** T-1\n-*Policy:* text');
        expect(b).toMatchObject([{ type: 'list', ordered: false }]);
        expect((b[0] as { items: unknown[][] }).items[0]?.[0]).toEqual({ type: 'strong', text: 'Charge:' });
    });

    it('keeps a fenced block as code, untouched', () => {
        const b = parseMarkdown('```yaml\na: **b**\n```');
        expect(b).toEqual([{ type: 'codeblock', text: 'a: **b**' }]);
    });

    it('reads a table', () => {
        const b = parseMarkdown('| a | b |\n|---|---|\n| 1 | **2** |');
        expect(b[0]).toMatchObject({ type: 'table' });
        expect((b[0] as { rows: unknown[] }).rows).toHaveLength(1);
    });

    it('never makes markup of its own: HTML, links and images stay plain text', () => {
        const src = '<img src=x onerror=alert(1)> [click](javascript:alert(1)) <script>x</script>';
        const b = parseMarkdown(src);
        expect(b).toEqual([{ type: 'paragraph', inline: [{ type: 'text', text: src }] }]);
    });

    it('leaves unbalanced marks as text', () => {
        expect(parseInline('2 * 3 and **open')).toEqual([{ type: 'text', text: '2 * 3 and **open' }]);
        expect(parseInline('snake_case_name')).toEqual([{ type: 'text', text: 'snake_case_name' }]);
    });
});
