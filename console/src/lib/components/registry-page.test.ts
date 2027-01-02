import { render, screen, waitFor, within } from '@testing-library/svelte';
import userEvent from '@testing-library/user-event';
import axe from 'axe-core';
import { beforeEach, describe, expect, it } from 'vitest';
import { setTransport } from '$lib/api';
import { auth } from '$lib/auth.svelte';
import type {
    RegistryInfo,
    RegistryItem,
    RegistryItemList,
    RegistryUserList,
    RegistryVersion,
    RegistryVersionDetail,
    RegistryVersionList,
} from '$lib/types';
import RegistryPage from './RegistryPage.svelte';

const json = (body: unknown, status = 200) =>
    new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

const HASH = 'sha256:' + 'ab'.repeat(32);
const INFO: RegistryInfo = {
    configured: true,
    demo: false,
    platformNamespace: 'openagentix',
    namespaces: ['openagentix', 'security-tools'],
    defaultLimit: 50,
    maxLimit: 500,
};
const item = (over: Partial<RegistryItem> = {}): RegistryItem => ({
    kind: 'toolservers',
    namespace: 'security-tools',
    name: 'vulndb',
    description: 'Looks up known vulnerabilities',
    ownerTeam: 'security-tools',
    created: '2027-01-01T09:00:00Z',
    chartManaged: false,
    ready: 'True',
    readyReason: 'Ready',
    conditions: [],
    versions: { approved: 1, draft: 1, deprecated: 0, lapsed: 0, retired: 1 },
    servedVersion: '',
    usedBy: { profiles: 2, agents: null },
    ...over,
});
const version = (over: Partial<RegistryVersion> = {}): RegistryVersion => ({
    kind: 'toolservers',
    namespace: 'security-tools',
    item: 'vulndb',
    version: '1.4.0',
    hash: HASH,
    state: 'Approved',
    publishedBy: 'user:alice@example.invalid',
    created: '2027-01-02T08:30:00Z',
    accepted: 'True',
    acceptedReason: 'Accepted',
    reachable: 'unknown',
    source: 'remote',
    origin: 'https://mcp.example.invalid',
    transport: 'streamable-http',
    toolsCount: 1,
    approvals: 2,
    chartManaged: false,
    ...over,
});
const detail = (over: Partial<RegistryVersionDetail> = {}): RegistryVersionDetail => ({
    ...version(),
    conditions: [],
    tools: [{ name: 'query_vulnerability', effect: 'read' }],
    servers: [],
    agentTools: [],
    codeMode: false,
    image: '',
    omitted: 0,
    history: [
        {
            name: 'vulndb-1-4-0-stop',
            state: 'Deprecated',
            approver: 'user:carol@example.invalid',
            approverKind: 'user',
            reason: 'Newer version exists',
            created: '2027-01-02T10:00:00Z',
            accepted: 'True',
            acceptedReason: 'Accepted',
            evaluatedMode: 'self',
            approvedVia: '',
        },
        {
            name: 'vulndb-1-4-0-ok',
            state: 'Approved',
            approver: 'user:bob@example.invalid',
            approverKind: 'user',
            reason: 'Reviewed the tool list',
            created: '2027-01-02T09:00:00Z',
            accepted: 'True',
            acceptedReason: 'Accepted',
            evaluatedMode: 'two-person',
            approvedVia: '',
        },
    ],
    ...over,
});

interface Calls {
    urls: string[];
}
function serve(routes: Record<string, () => Response>): Calls {
    const calls: Calls = { urls: [] };
    setTransport(async (url) => {
        calls.urls.push(url);
        const path = url.split('?')[0]!;
        return (
            (routes[url] ?? routes[path])?.() ??
            json({ error: { code: 'not_found', message: 'no route in the test' } }, 404)
        );
    });
    return calls;
}
const list = (items: RegistryItem[], cont = ''): RegistryItemList => ({
    configured: true,
    kind: 'toolservers',
    namespace: 'openagentix',
    items,
    continue: cont,
});

beforeEach(() => auth.signIn('tok'));

describe('Registry page', () => {
    it('lists the items of the platform namespace first, with counts and the unknown word', async () => {
        const c = serve({
            '/api/v1/registry': () => json(INFO),
            '/api/v1/registry/toolservers': () => json(list([item({ namespace: 'openagentix' })])),
        });
        render(RegistryPage);
        const row = await screen.findByRole('row', { name: /vulndb/ });
        const region = screen.getByRole('region', { name: /Registry tool servers in openagentix/ });
        expect(region).toContainElement(row);
        expect(row).toHaveTextContent('1 approved, 1 draft, 1 retired');
        expect(row).toHaveTextContent('2 profiles');
        expect(row).toHaveTextContent('unknown agents');
        expect(document.body).toHaveTextContent('Read-only in this release');
        expect(screen.queryByRole('button', { name: /approve/i })).toBeNull();
        expect(c.urls).toContain('/api/v1/registry/toolservers?namespace=openagentix&limit=50');
    });

    it('asks for the next page with the token the server gave, and shows both pages', async () => {
        const seen: string[] = [];
        setTransport(async (url) => {
            seen.push(url);
            if (url === '/api/v1/registry') return json(INFO);
            if (url.includes('continue=tok1')) return json(list([item({ name: 'second' })]));
            return json(list([item({ name: 'first' })], 'tok1'));
        });
        render(RegistryPage);
        await screen.findByRole('button', { name: 'first' });
        await userEvent.click(screen.getByRole('button', { name: 'Load more' }));
        await screen.findByRole('button', { name: 'second' });
        expect(screen.getByRole('button', { name: 'first' })).toBeInTheDocument();
        expect(screen.queryByRole('button', { name: 'Load more' })).toBeNull();
        expect(seen.at(-1)).toBe('/api/v1/registry/toolservers?namespace=openagentix&limit=50&continue=tok1');
    });

    it('offers only the namespaces the registry serves and reads the chosen one', async () => {
        const c = serve({
            '/api/v1/registry': () => json(INFO),
            '/api/v1/registry/toolservers': () => json(list([])),
        });
        render(RegistryPage);
        const sel = await screen.findByLabelText('Namespace');
        expect([...(sel as HTMLSelectElement).options].map((o) => o.value)).toEqual(['openagentix', 'security-tools']);
        await userEvent.selectOptions(sel, 'security-tools');
        await waitFor(() => expect(c.urls.at(-1)).toContain('namespace=security-tools'));
    });

    it('switches to tool profiles', async () => {
        const c = serve({
            '/api/v1/registry': () => json(INFO),
            '/api/v1/registry/toolservers': () => json(list([])),
            '/api/v1/registry/toolprofiles': () =>
                json({
                    ...list([item({ kind: 'toolprofiles', name: 'lookup', servedVersion: '3', versions: null })]),
                    kind: 'toolprofiles',
                }),
        });
        render(RegistryPage);
        await userEvent.click(await screen.findByRole('tab', { name: 'Tool profiles' }));
        const row = await screen.findByRole('row', { name: /lookup/ });
        expect(row).toHaveTextContent('3');
        expect(c.urls.at(-1)).toContain('/api/v1/registry/toolprofiles?namespace=openagentix');
    });

    it('says plainly when the registry is off, when a namespace is empty and when a read fails', async () => {
        serve({
            '/api/v1/registry': () => json({ ...INFO, configured: false, namespaces: [], platformNamespace: '' }),
        });
        const a = render(RegistryPage);
        expect(await screen.findByRole('heading', { name: 'The registry is off' })).toBeInTheDocument();
        a.unmount();
        serve({ '/api/v1/registry': () => json(INFO), '/api/v1/registry/toolservers': () => json(list([])) });
        const b = render(RegistryPage);
        expect(await screen.findByRole('heading', { name: 'No tool servers here' })).toBeInTheDocument();
        b.unmount();
        serve({
            '/api/v1/registry': () => json(INFO),
            '/api/v1/registry/toolservers': () =>
                json(
                    {
                        error: {
                            code: 'namespace_not_served',
                            message: 'The registry does not serve this namespace. Served: a.',
                        },
                    },
                    403,
                ),
        });
        render(RegistryPage);
        expect(await screen.findByText(/does not serve this namespace/)).toBeInTheDocument();
    });

    it('renders text from the cluster as text: a script in a description stays text and is cut with a title', async () => {
        const bad = '<script>window.__pwned = 1</script><img src=x onerror="window.__pwned=1">' + 'x'.repeat(200);
        serve({
            '/api/v1/registry': () => json(INFO),
            '/api/v1/registry/toolservers': () => json(list([item({ description: bad, ownerTeam: '<b>team</b>' })])),
        });
        const { container } = render(RegistryPage);
        const row = await screen.findByRole('row', { name: /vulndb/ });
        expect(container.querySelector('script, img[src="x"]')).toBeNull();
        expect(row).toHaveTextContent('<script>window.__pwned = 1</script>');
        expect(row).toHaveTextContent('<b>team</b>');
        const cell = within(row).getByText(/window.__pwned/);
        expect(cell.getAttribute('title')).toBe(bad);
        expect(cell.textContent!.endsWith('…')).toBe(true);
        expect((window as unknown as { __pwned?: number }).__pwned).toBeUndefined();
    });

    it('has no accessibility violation', async () => {
        serve({ '/api/v1/registry': () => json(INFO), '/api/v1/registry/toolservers': () => json(list([item()])) });
        const { container } = render(RegistryPage);
        await screen.findByRole('row', { name: /vulndb/ });
        const r = await axe.run(container, {
            rules: { 'color-contrast': { enabled: false }, region: { enabled: false } },
        });
        expect(r.violations.map((v) => v.id)).toEqual([]);
    });
});

describe('Registry detail', () => {
    function world(extra: Record<string, () => Response> = {}) {
        const vl: RegistryVersionList = {
            kind: 'toolservers',
            namespace: 'security-tools',
            item: 'vulndb',
            items: [
                version(),
                version({ version: '1.6.0', state: 'unknown', hash: '', accepted: 'unknown', publishedBy: '' }),
            ],
            continue: '',
            scanned: 2,
        };
        return serve({
            '/api/v1/registry': () => json(INFO),
            '/api/v1/registry/toolservers': () => json(list([item()])),
            '/api/v1/registry/toolservers/security-tools/vulndb': () => json(item()),
            '/api/v1/registry/toolservers/security-tools/vulndb/versions': () => json(vl),
            '/api/v1/registry/toolservers/security-tools/vulndb/versions/1.4.0': () => json(detail()),
            ...extra,
        });
    }
    async function open() {
        render(RegistryPage);
        await userEvent.click(await screen.findByRole('button', { name: 'vulndb' }));
        return screen.getByRole('dialog');
    }

    it('lists the versions with the state the controller reported, and unknown for a version without one', async () => {
        world();
        const dlg = await open();
        const good = await within(dlg).findByRole('row', { name: /1\.4\.0/ });
        expect(good).toHaveTextContent('Approved');
        expect(good).toHaveTextContent('sha256:abababababab');
        const unk = within(dlg).getByRole('row', { name: /1\.6\.0/ });
        expect(unk).toHaveTextContent('Unknown');
        expect(unk).toHaveTextContent('unknown');
    });

    it('shows the approval history in time order, oldest first, as the objects carry it', async () => {
        world();
        const dlg = await open();
        await userEvent.click(await within(dlg).findByRole('button', { name: '1.4.0' }));
        const hist = await within(dlg).findByRole('list', { name: 'Approval history' });
        const rows = within(hist).getAllByRole('listitem');
        expect(rows).toHaveLength(2);
        expect(rows[0]).toHaveTextContent('Approved');
        expect(rows[0]).toHaveTextContent('user:bob@example.invalid');
        expect(rows[0]).toHaveTextContent('mode two-person');
        expect(rows[0]).toHaveTextContent('Reviewed the tool list');
        expect(rows[1]).toHaveTextContent('Deprecated');
        expect(rows[1]).toHaveTextContent('user:carol@example.invalid');
        expect(dlg).toHaveTextContent('https://mcp.example.invalid');
        expect(dlg).not.toHaveTextContent(/Authorization|header|token=|toolserver\./i);
    });

    it('says when a listed approval is not shown, and when none is listed', async () => {
        world({
            '/api/v1/registry/toolservers/security-tools/vulndb/versions/1.4.0': () => json(detail({ omitted: 2 })),
            '/api/v1/registry/toolservers/security-tools/vulndb/versions/1.6.0': () =>
                json(detail({ version: '1.6.0', state: 'unknown', hash: '', history: [], omitted: 0 })),
        });
        const dlg = await open();
        await userEvent.click(await within(dlg).findByRole('button', { name: '1.4.0' }));
        expect(await within(dlg).findByText(/2 names in the controller's list are not shown/)).toBeInTheDocument();
        await userEvent.click(within(dlg).getByRole('button', { name: '1.6.0' }));
        expect(await within(dlg).findByText(/lists no approval for this version/)).toBeInTheDocument();
    });

    it("finds the users of a version on request, pages them, and shows the controller's RegistryCurrent", async () => {
        const users = (items: RegistryUserList['items'], cont: string): RegistryUserList => ({
            kind: 'toolprofileversions',
            scope: 'namespace',
            scanned: 40,
            items,
            continue: cont,
            note: 'Profile versions of this namespace that name this server version.',
        });
        const seen: string[] = [];
        setTransport(async (url) => {
            seen.push(url);
            const p = url.split('?')[0]!;
            if (p === '/api/v1/registry') return json(INFO);
            if (p === '/api/v1/registry/toolservers') return json(list([item()]));
            if (p.endsWith('/vulndb')) return json(item());
            if (p.endsWith('/versions'))
                return json({
                    kind: 'toolservers',
                    namespace: 'security-tools',
                    item: 'vulndb',
                    items: [version()],
                    continue: '',
                    scanned: 1,
                });
            if (p.endsWith('/versions/1.4.0')) return json(detail());
            if (url.includes('continue=u1'))
                return json(
                    users(
                        [
                            {
                                kind: 'toolprofileversion',
                                namespace: 'security-tools',
                                name: 'second',
                                version: '4',
                                via: 'pinned',
                                current: '',
                                currentReason: '',
                                currentMessage: '',
                                ready: '',
                                state: 'Draft',
                            },
                        ],
                        '',
                    ),
                );
            return json(
                users(
                    [
                        {
                            kind: 'toolprofileversion',
                            namespace: 'security-tools',
                            name: 'lookup',
                            version: '3',
                            via: 'pinned',
                            current: '',
                            currentReason: '',
                            currentMessage: '',
                            ready: '',
                            state: 'Approved',
                        },
                    ],
                    'u1',
                ),
            );
        });
        const dlg = await open();
        await userEvent.click(await within(dlg).findByRole('button', { name: '1.4.0' }));
        // nothing is searched until the person asks
        expect(seen.some((u) => u.includes('/users'))).toBe(false);
        await userEvent.click(await within(dlg).findByRole('button', { name: /Find profile versions/ }));
        expect(await within(dlg).findByText('lookup')).toBeInTheDocument();
        await userEvent.click(within(dlg).getByRole('button', { name: 'Load more' }));
        expect(await within(dlg).findByText('second')).toBeInTheDocument();
        expect(seen.at(-1)).toContain('/users?continue=u1');
    });

    it('shows an agent with its RegistryCurrent condition, and unknown when it has none', async () => {
        const pv = detail({
            kind: 'toolprofiles',
            item: 'lookup',
            version: '3',
            tools: [],
            servers: [{ namespace: 'security-tools', name: 'vulndb.1.4.0', hash: HASH, toolsCount: 1 }],
            agentTools: ['vulndb_query'],
        });
        serve({
            '/api/v1/registry': () => json(INFO),
            '/api/v1/registry/toolservers': () => json(list([])),
            '/api/v1/registry/toolprofiles': () =>
                json({
                    ...list([item({ kind: 'toolprofiles', name: 'lookup', servedVersion: '3', versions: null })]),
                    kind: 'toolprofiles',
                }),
            '/api/v1/registry/toolprofiles/security-tools/lookup': () =>
                json(item({ kind: 'toolprofiles', name: 'lookup', servedVersion: '3', versions: null })),
            '/api/v1/registry/toolprofiles/security-tools/lookup/versions': () =>
                json({
                    kind: 'toolprofiles',
                    namespace: 'security-tools',
                    item: 'lookup',
                    items: [version({ kind: 'toolprofiles', item: 'lookup', version: '3' })],
                    continue: '',
                    scanned: 1,
                }),
            '/api/v1/registry/toolprofiles/security-tools/lookup/versions/3': () => json(pv),
            '/api/v1/registry/toolprofiles/security-tools/lookup/versions/3/users': () =>
                json({
                    kind: 'agents',
                    scope: 'agents-namespace',
                    scanned: 2,
                    continue: '',
                    note: 'Agents whose spec names this profile version.',
                    items: [
                        {
                            kind: 'agent',
                            namespace: 'kagent',
                            name: 'triage-bot',
                            version: '3',
                            via: 'pinned',
                            current: 'True',
                            currentReason: 'Current',
                            currentMessage: '',
                            ready: 'True',
                            state: '',
                        },
                        {
                            kind: 'agent',
                            namespace: 'kagent',
                            name: 'researcher',
                            version: '',
                            via: 'served',
                            current: 'unknown',
                            currentReason: '',
                            currentMessage: '',
                            ready: 'True',
                            state: '',
                        },
                    ],
                }),
        });
        render(RegistryPage);
        await userEvent.click(await screen.findByRole('tab', { name: 'Tool profiles' }));
        await userEvent.click(await screen.findByRole('button', { name: 'lookup' }));
        const dlg = screen.getByRole('dialog');
        await userEvent.click(await within(dlg).findByRole('button', { name: '3' }));
        expect(await within(dlg).findByText('vulndb.1.4.0', { exact: false })).toBeInTheDocument();
        await userEvent.click(await within(dlg).findByRole('button', { name: /Find agents/ }));
        const bot = await within(dlg).findByText('triage-bot');
        expect(bot.closest('li')).toHaveTextContent('pins version 3');
        expect(bot.closest('li')).toHaveTextContent('RegistryCurrent: True (Current)');
        expect(within(dlg).getByText('researcher').closest('li')).toHaveTextContent('follows the served version');
        expect(within(dlg).getByText('researcher').closest('li')).toHaveTextContent('RegistryCurrent: unknown');
    });

    it('renders hostile text in a reason and an identity as text', async () => {
        const bad = '<img src=x onerror="window.__pwned=1">';
        world({
            '/api/v1/registry/toolservers/security-tools/vulndb/versions/1.4.0': () =>
                json(detail({ history: [{ ...detail().history[0]!, reason: bad, approver: bad }] })),
        });
        const dlg = await open();
        await userEvent.click(await within(dlg).findByRole('button', { name: '1.4.0' }));
        const hist = await within(dlg).findByRole('list', { name: 'Approval history' });
        expect(hist.querySelector('img')).toBeNull();
        expect(hist).toHaveTextContent(bad);
        expect((window as unknown as { __pwned?: number }).__pwned).toBeUndefined();
    });

    it('shows a plain sentence when the versions cannot be read', async () => {
        world({
            '/api/v1/registry/toolservers/security-tools/vulndb/versions': () =>
                json(
                    { error: { code: 'cluster_error', message: 'Could not read the versions. Request id: abc.' } },
                    502,
                ),
        });
        const dlg = await open();
        expect(await within(dlg).findByRole('alert')).toHaveTextContent(/Could not read the versions/);
    });
});
