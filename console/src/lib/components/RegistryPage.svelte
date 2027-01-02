<script lang="ts">
    // Tool registry (ADR 0033 Amendment 13), read-only: the tool servers and tool profiles of the namespaces the registry serves, with the versions, the state the
    // registry controller reported and the approval history of each version. The console decides nothing here and has no button that approves. Every list is paged
    // by the server, and all text that comes from a cluster object is shown as text, cut with a title.
    import { untrack } from 'svelte';
    import { api, describeError } from '$lib/api';
    import { countWord, cut, yesNoWord } from '$lib/registry';
    import type { RegistryInfo, RegistryItem, RegistryKind } from '$lib/types';
    import Button from './Button.svelte';
    import EmptyState from './EmptyState.svelte';
    import Notice from './Notice.svelte';
    import PageHeader from './PageHeader.svelte';
    import RegistryDetail from './RegistryDetail.svelte';
    import SelectField from './SelectField.svelte';
    import Skeleton from './Skeleton.svelte';
    import StatusBadge from './StatusBadge.svelte';
    import Tabs from './Tabs.svelte';
    import Tag from './Tag.svelte';

    let info = $state<RegistryInfo | null>(null);
    let infoError = $state('');
    let kind = $state<RegistryKind>('toolservers');
    let ns = $state('');
    let items = $state<RegistryItem[]>([]);
    let next = $state('');
    let loading = $state(false);
    let listError = $state('');
    let picked = $state<RegistryItem | null>(null);
    let generation = 0;

    $effect(() => {
        const ac = new AbortController();
        api.registryInfo(ac.signal)
            .then((i) => {
                info = i;
                ns = i.platformNamespace || i.namespaces[0] || '';
            })
            .catch((e) => {
                if (e instanceof DOMException && e.name === 'AbortError') return;
                infoError = describeError('read', 'the registry', e);
            });
        return () => ac.abort();
    });

    async function load(more: boolean) {
        const k = kind;
        const n = ns;
        const my = ++generation;
        loading = true;
        listError = '';
        try {
            const page = await api.registryItems(k, n, {
                limit: info?.defaultLimit,
                continue: more ? next : undefined,
            });
            if (my !== generation) return;
            items = more ? [...items, ...page.items] : page.items;
            next = page.continue;
        } catch (e) {
            if (my !== generation) return;
            listError = describeError('read', 'the registry items', e);
            if (!more) items = [];
            if (!more) next = '';
        } finally {
            if (my === generation) loading = false;
        }
    }

    $effect(() => {
        // the list starts again when the kind or the namespace changes
        void kind;
        if (!ns) return;
        untrack(() => {
            items = [];
            next = '';
            void load(false);
        });
    });

    const tabs = [
        { id: 'toolservers', label: 'Tool servers' },
        { id: 'toolprofiles', label: 'Tool profiles' },
    ];
    const nsOptions = $derived((info?.namespaces ?? []).map((n) => ({ value: n, label: n })));
    const word = $derived(kind === 'toolservers' ? 'tool servers' : 'tool profiles');
</script>

<svelte:head><title>Tool registry · OpenAgentix console</title></svelte:head>

<section class="view max-form">
    <PageHeader
        title="Tool registry"
        strip="ToolServer, ToolProfile, their versions and RegistryApproval · ADR 0033 · namespaces the registry serves"
    />
    <Notice kind="ro" title="Read-only in this release">
        <p class="sm">
            This page shows what the registry controller decided. It does not decide anything and it cannot approve.
            Items are published and approved with <code>kubectl</code> or Git, with the Roles
            <code>openagentix-registry-publisher</code> and <code>openagentix-registry-approver</code>.
        </p>
    </Notice>
    {#if infoError}
        <Notice kind="error" title="Could not read the registry"><p class="sm">{infoError}</p></Notice>
    {:else if !info}
        <div class="panel" aria-busy="true">
            <div class="bd stack">
                <span class="sr-only">Loading</span>
                <Skeleton class="w-[40%]" /><Skeleton class="w-full" /><Skeleton class="w-[70%]" />
            </div>
        </div>
    {:else if !info.configured}
        <div class="panel">
            <EmptyState icon="i-tool" title="The registry is off">
                <p>
                    The platform has no registry. Turn it on with <code>controlPlane.registry.enabled</code> in chart values.
                    Until then tools come from chart values, and the Tools page shows them.
                </p>
            </EmptyState>
        </div>
    {:else}
        <div class="flex flex-wrap items-end gap-4">
            <Tabs
                {tabs}
                selected={kind}
                label="Kind of registry item"
                prefix="reg"
                onselect={(id) => (kind = id as RegistryKind)}
            />
            <div class="ml-auto min-w-[16rem]">
                <SelectField label="Namespace" bind:value={ns} options={nsOptions} />
            </div>
        </div>
        {#if listError}
            <Notice kind="error" title="Could not read the registry items"><p class="sm">{listError}</p></Notice>
        {/if}
        <div id="reg-panel-{kind}" role="tabpanel" aria-labelledby="reg-tab-{kind}">
            <section class="panel" aria-labelledby="reg-h">
                <div class="hd">
                    <h2 id="reg-h">Registry {word} in {ns}</h2>
                    <span class="sm t3">{items.length} shown{next ? ', more available' : ''}</span>
                </div>
                {#if loading && items.length === 0}
                    <div class="bd stack" aria-busy="true">
                        <span class="sr-only">Loading</span>
                        <Skeleton class="w-[40%]" /><Skeleton class="w-full" /><Skeleton class="w-[70%]" />
                    </div>
                {:else if items.length === 0 && !listError}
                    <EmptyState icon="i-tool" title="No {word} here">
                        <p>
                            The namespace <code>{ns}</code> holds no {word}. Publish one with a person's Role
                            <code>openagentix-registry-publisher</code>.
                        </p>
                    </EmptyState>
                {:else}
                    <div class="tw">
                        <table>
                            <thead>
                                <tr
                                    ><th>Name</th><th>Description</th><th>Owner</th><th>Ready</th>
                                    <th>{kind === 'toolservers' ? 'Versions' : 'Served version'}</th><th>Used by</th
                                    ></tr
                                >
                            </thead>
                            <tbody>
                                {#each items as it (it.name)}
                                    {@const d = cut(it.description, 60)}
                                    <tr>
                                        <td>
                                            <button class="rowbtn mono" type="button" onclick={() => (picked = it)}
                                                >{it.name}</button
                                            >
                                            {#if it.chartManaged}<Tag title="Seeded by the chart; read-only">Chart</Tag
                                                >{/if}
                                        </td>
                                        <td title={d.cut ? it.description : undefined}>{d.text}</td>
                                        <td>{it.ownerTeam || '—'}</td>
                                        <td
                                            ><StatusBadge
                                                state={it.ready === 'True'
                                                    ? 'ready'
                                                    : it.ready === 'False'
                                                      ? 'pending'
                                                      : 'paused'}
                                                word={it.ready === 'unknown' ? 'Unknown' : yesNoWord(it.ready)}
                                                title={it.readyReason || undefined}
                                            /></td
                                        >
                                        <td>
                                            {#if kind === 'toolservers'}
                                                {#if it.versions}
                                                    {it.versions.approved} approved, {it.versions.draft} draft, {it
                                                        .versions.retired} retired
                                                {:else}unknown{/if}
                                            {:else}
                                                <span class="mono">{it.servedVersion || 'none'}</span>
                                            {/if}
                                        </td>
                                        <td>
                                            {#if kind === 'toolservers'}{countWord(it.usedBy.profiles)} profiles,
                                            {/if}{countWord(it.usedBy.agents)} agents
                                        </td>
                                    </tr>
                                {/each}
                            </tbody>
                        </table>
                    </div>
                    {#if next}
                        <div class="bd">
                            <Button onclick={() => load(true)} busy={loading}>Load more</Button>
                        </div>
                    {/if}
                {/if}
            </section>
        </div>
        <p class="sm t3">
            The counts are the ones the controller wrote. A count it did not write is shown as unknown. Lists are paged
            by the server: {info.defaultLimit} items a page, at most {info.maxLimit}.
        </p>
    {/if}
</section>

{#if picked}
    <RegistryDetail item={picked} onclose={() => (picked = null)} />
{/if}
