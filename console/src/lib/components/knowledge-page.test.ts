import { render, screen, within } from '@testing-library/svelte';
import axe from 'axe-core';
import { beforeEach, describe, expect, it } from 'vitest';
import { setTransport } from '$lib/api';
import { auth } from '$lib/auth.svelte';
import type { KnowledgeOverview } from '$lib/types';
import KnowledgePage from './KnowledgePage.svelte';

const json = (body: unknown, status = 200) =>
    new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

const FULL: KnowledgeOverview = {
    configured: true,
    demo: false,
    truncated: false,
    collections: [
        { name: 'runbooks', documents: 12, chunks: 1480, lastIngest: '2026-12-01T10:00:00Z' },
        { name: 'empty-one', documents: 0, chunks: 0, lastIngest: '' },
    ],
    graph: {
        enabled: true,
        collections: [
            {
                name: 'runbooks',
                entities: 57,
                relations: 83,
                jobs: { pending: 2, done: 31, failed: 1 },
                schema: true,
                entityTypes: [
                    { name: 'service', count: 24 },
                    { name: 'other', count: 17 },
                ],
                relationTypes: [{ name: 'depends_on', count: 41 }],
            },
            {
                name: 'notes',
                entities: 9,
                relations: 4,
                jobs: { pending: 0, done: 3, failed: 0 },
                schema: false,
                entityTypes: [],
                relationTypes: [],
            },
        ],
    },
};

function serve(body: () => Response) {
    setTransport(async (url) => (url === '/api/v1/knowledge' ? body() : new Response('{}', { status: 404 })));
}

beforeEach(() => auth.signIn('tok'));

describe('Knowledge', () => {
    it('lists each collection with documents, chunks and the last ingest', async () => {
        serve(() => json(FULL));
        render(KnowledgePage);
        const region = await screen.findByRole('region', { name: 'Collections in the knowledge base' });
        const row = within(region).getByRole('row', { name: /runbooks/ });
        expect(row).toHaveTextContent('12');
        expect(row).toHaveTextContent('1,480');
        expect(row).not.toHaveTextContent('Never');
        const empty = within(region).getByRole('row', { name: /empty-one/ });
        expect(empty).toHaveTextContent('Never');
        expect(document.body).toHaveTextContent('Read-only in this release');
    });

    it('shows graph statistics where the graph is on, as counts and type labels', async () => {
        serve(() => json(FULL));
        render(KnowledgePage);
        const g = await screen.findByRole('region', { name: 'Graph statistics' });
        expect(g).toHaveTextContent('runbooks');
        expect(g).toHaveTextContent('57');
        expect(g).toHaveTextContent('83');
        expect(g).toHaveTextContent('service');
        expect(g).toHaveTextContent('depends_on');
        expect(g).toHaveTextContent('1 failed');
    });

    it('lists type labels only for a collection with a graph schema, and says why not for the rest', async () => {
        serve(() => json(FULL));
        render(KnowledgePage);
        const g = await screen.findByRole('region', { name: 'Graph statistics' });
        const notes = within(g).getByText('notes').closest('.tile') as HTMLElement;
        expect(notes).toHaveTextContent('9');
        expect(notes).not.toHaveTextContent('Entity types');
        expect(notes).toHaveTextContent('no graph schema');
        const runbooks = within(g).getByText('runbooks').closest('.tile') as HTMLElement;
        expect(runbooks).toHaveTextContent('Entity types');
        expect(runbooks).not.toHaveTextContent('no graph schema');
    });

    it('says the graph is off when it is, and shows no graph card', async () => {
        serve(() => json({ ...FULL, graph: { enabled: false, collections: [] } }));
        render(KnowledgePage);
        await screen.findByRole('region', { name: 'Collections in the knowledge base' });
        expect(screen.queryByRole('region', { name: 'Graph statistics' })).toBeNull();
        expect(document.body).toHaveTextContent('The graph is off');
    });

    it('says what it does not show, and never names a thing it cannot read', async () => {
        serve(() => json(FULL));
        render(KnowledgePage);
        await screen.findByRole('region', { name: 'Collections in the knowledge base' });
        const text = document.body.textContent ?? '';
        for (const w of ['sources and their sync schedules', 'graph path view', 'Not shown']) expect(text).toContain(w);
    });

    it('says the page is not switched on, and how, when the console is not configured', async () => {
        serve(() =>
            json({
                configured: false,
                demo: false,
                truncated: false,
                collections: [],
                graph: { enabled: false, collections: [] },
            }),
        );
        render(KnowledgePage);
        expect(
            await screen.findByRole('heading', { name: 'The Knowledge page is not switched on' }),
        ).toBeInTheDocument();
        expect(document.body).toHaveTextContent('console.knowledge.enabled');
        expect(screen.queryByRole('table')).toBeNull();
    });

    it('says a configured but empty knowledge base has no collection', async () => {
        serve(() => json({ ...FULL, collections: [], graph: { enabled: false, collections: [] } }));
        render(KnowledgePage);
        expect(await screen.findByRole('heading', { name: 'No collection yet' })).toBeInTheDocument();
        expect(document.body).toHaveTextContent('hack/kb-ingest.sh');
    });

    it('marks demo data as demo', async () => {
        serve(() => json({ ...FULL, demo: true }));
        render(KnowledgePage);
        await screen.findByRole('region', { name: 'Collections in the knowledge base' });
        expect(document.body).toHaveTextContent('Demo data');
    });

    it('says when the list was cut', async () => {
        serve(() => json({ ...FULL, truncated: true }));
        render(KnowledgePage);
        await screen.findByRole('region', { name: 'Collections in the knowledge base' });
        expect(document.body).toHaveTextContent('more collections than the console lists');
    });

    it('shows the error in plain words and no table', async () => {
        serve(() =>
            json(
                {
                    error: {
                        code: 'knowledge_unavailable',
                        message: 'The knowledge base did not answer. Check that it is running. Request id: abc.',
                    },
                },
                503,
            ),
        );
        render(KnowledgePage);
        const alert = await screen.findByRole('alert');
        expect(alert).toHaveTextContent('The knowledge base did not answer');
        expect(screen.queryByRole('table')).toBeNull();
    });

    it('has no accessibility violations', async () => {
        serve(() => json(FULL));
        const { container } = render(KnowledgePage);
        await screen.findByRole('region', { name: 'Graph statistics' });
        const r = await axe.run(container, { rules: { 'color-contrast': { enabled: false } } });
        expect(r.violations.map((v) => v.id)).toEqual([]);
    });
});
