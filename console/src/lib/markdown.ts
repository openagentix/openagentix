// A small, strict Markdown reader for agent answers in the Playground. An answer is untrusted text, so this never produces
// HTML: it returns a tree of plain data (blocks and inline runs) and Markdown.svelte renders that tree with ordinary elements.
// Raw HTML, links and images are not interpreted: they stay visible as the text the agent wrote. Supported: headings, paragraphs,
// bullet and numbered lists (one level), fenced code, tables, a horizontal rule, and inline bold, italic and code.

export type Inline = { type: 'text' | 'strong' | 'em' | 'code'; text: string };

export type Block =
    | { type: 'heading'; level: number; inline: Inline[] }
    | { type: 'paragraph'; inline: Inline[] }
    | { type: 'list'; ordered: boolean; items: Inline[][] }
    | { type: 'codeblock'; text: string }
    | { type: 'table'; head: Inline[][]; rows: Inline[][][] }
    | { type: 'rule' };

const INLINE = /(`[^`\n]+`)|(\*\*[^\s*](?:[^*\n]*[^\s*])?\*\*)|(\*[^\s*](?:[^*\n]*[^\s*])?\*)/g;

export function parseInline(s: string): Inline[] {
    const out: Inline[] = [];
    let last = 0;
    const push = (text: string) => {
        if (!text) return;
        const prev = out[out.length - 1];
        if (prev && prev.type === 'text') prev.text += text;
        else out.push({ type: 'text', text });
    };
    for (const m of s.matchAll(INLINE)) {
        const i = m.index ?? 0;
        push(s.slice(last, i));
        const t = m[0];
        if (m[1]) out.push({ type: 'code', text: t.slice(1, -1) });
        else if (m[2]) out.push({ type: 'strong', text: t.slice(2, -2) });
        else out.push({ type: 'em', text: t.slice(1, -1) });
        last = i + t.length;
    }
    push(s.slice(last));
    return out;
}

const HEADING = /^(#{1,6})\s+(.*?)\s*#*$/;
const BULLET = /^\s{0,3}(?:[-*+]\s+|-(?=\*))(.*)$/; // also `-**Label:** text`, which models write
const NUMBER = /^\s{0,3}\d{1,3}[.)]\s+(.*)$/;
const FENCE = /^\s{0,3}```/;
const RULE = /^\s{0,3}(-{3,}|\*{3,}|_{3,})\s*$/;
const TABLE_SEP = /^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)*\|?\s*$/;
const BOLD_LINE = /^\*\*([^*\n]+)\*\*:?$/;

function cells(line: string): Inline[][] {
    let t = line.trim();
    if (t.startsWith('|')) t = t.slice(1);
    if (t.endsWith('|')) t = t.slice(0, -1);
    return t.split('|').map((c) => parseInline(c.trim()));
}

export function parseMarkdown(src: string): Block[] {
    const lines = src.replace(/\r\n?/g, '\n').split('\n');
    const out: Block[] = [];
    const at = (k: number): string => lines[k] ?? '';
    let i = 0;
    while (i < lines.length) {
        const line = at(i);
        if (line.trim() === '') {
            i++;
            continue;
        }
        if (FENCE.test(line)) {
            const body: string[] = [];
            i++;
            while (i < lines.length && !FENCE.test(at(i))) body.push(at(i++));
            i++; // the closing fence, or the end
            out.push({ type: 'codeblock', text: body.join('\n') });
            continue;
        }
        const h = HEADING.exec(line);
        if (h) {
            out.push({ type: 'heading', level: (h[1] ?? '').length, inline: parseInline(h[2] ?? '') });
            i++;
            continue;
        }
        if (RULE.test(line)) {
            out.push({ type: 'rule' });
            i++;
            continue;
        }
        const bl = BOLD_LINE.exec(line.trim());
        if (bl) {
            out.push({ type: 'heading', level: 4, inline: [{ type: 'text', text: bl[1] ?? '' }] });
            i++;
            continue;
        }
        if (line.includes('|') && i + 1 < lines.length && TABLE_SEP.test(at(i + 1)) && at(i + 1).includes('-')) {
            const head = cells(line);
            const rows: Inline[][][] = [];
            i += 2;
            while (i < lines.length && at(i).includes('|') && at(i).trim() !== '') rows.push(cells(at(i++)));
            out.push({ type: 'table', head, rows });
            continue;
        }
        const ordered = NUMBER.test(line);
        if (ordered || BULLET.test(line)) {
            const re = ordered ? NUMBER : BULLET;
            const items: Inline[][] = [];
            while (i < lines.length) {
                const m = re.exec(at(i));
                if (m) {
                    items.push(parseInline(m[1] ?? ''));
                    i++;
                } else if (/^\s{2,}\S/.test(at(i)) && items.length > 0) {
                    // a continuation line of the item above
                    const lastItem = items[items.length - 1] ?? [];
                    items[items.length - 1] = parseInline(lastItem.map(raw).join('') + ' ' + at(i).trim());
                    i++;
                } else break;
            }
            out.push({ type: 'list', ordered, items });
            continue;
        }
        const para: string[] = [];
        while (
            i < lines.length &&
            at(i).trim() !== '' &&
            !FENCE.test(at(i)) &&
            !HEADING.test(at(i)) &&
            !BULLET.test(at(i)) &&
            !NUMBER.test(at(i)) &&
            !(para.length > 0 && BOLD_LINE.test(at(i).trim()))
        )
            para.push(at(i++));
        out.push({ type: 'paragraph', inline: parseInline(para.join('\n')) });
    }
    return out;
}

function raw(x: Inline): string {
    return x.type === 'strong'
        ? `**${x.text}**`
        : x.type === 'em'
          ? `*${x.text}*`
          : x.type === 'code'
            ? `\`${x.text}\``
            : x.text;
}
