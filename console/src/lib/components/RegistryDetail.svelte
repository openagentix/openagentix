<script lang="ts">
    // The detail of one registry item (ADR 0033 Amendment 13): its versions, and for a chosen version the approval history and the users. Read-only. Each list is
    // paged by the server and a page can hold fewer rows than asked (the server looks through a bounded part of the namespace), so "Load more" is shown while the
    // server gives a continue token. All text from the cluster is rendered as text.
    import { api, describeError } from '$lib/api';
    import { absoluteTime, formatTime } from '$lib/status';
    import { countWord, cut, shortHash, stateView, yesNoWord } from '$lib/registry';
    import type { RegistryItem, RegistryUser, RegistryVersion, RegistryVersionDetail } from '$lib/types';
    import Button from './Button.svelte';
    import Notice from './Notice.svelte';
    import SideSheet from './SideSheet.svelte';
    import Skeleton from './Skeleton.svelte';
    import StatusBadge from './StatusBadge.svelte';
    import Tag from './Tag.svelte';

    interface Props {
        item: RegistryItem;
        onclose: () => void;
    }
    let { item, onclose }: Props = $props();

    let fresh = $state<RegistryItem | null>(null);
    let itemError = $state('');
    let versions = $state<RegistryVersion[]>([]);
    let vNext = $state('');
    let vScanned = $state(0);
    let vLoading = $state(true);
    let vError = $state('');
    let chosen = $state('');
    let detail = $state<RegistryVersionDetail | null>(null);
    let dError = $state('');
    let users = $state<RegistryUser[]>([]);
    let uNext = $state('');
    let uKind = $state('');
    let uNote = $state('');
    let uScanned = $state(0);
    let uLoading = $state(false);
    let uError = $state('');
    let uDone = $state(false);

    const shown = $derived(fresh ?? item);

    $effect(() => {
        const ac = new AbortController();
        api.registryItem(item.kind, item.namespace, item.name, ac.signal)
            .then((i) => (fresh = i))
            .catch((e) => {
                if (e instanceof DOMException && e.name === 'AbortError') return;
                itemError = describeError('read', 'the item', e);
            });
        void loadVersions(false);
        return () => ac.abort();
    });

    async function loadVersions(more: boolean) {
        vLoading = true;
        vError = '';
        try {
            const l = await api.registryVersions(item.kind, item.namespace, item.name, {
                continue: more ? vNext : undefined,
            });
            versions = more ? [...versions, ...l.items] : l.items;
            vNext = l.continue;
            vScanned = (more ? vScanned : 0) + l.scanned;
        } catch (e) {
            vError = describeError('read', 'the versions', e);
        } finally {
            vLoading = false;
        }
    }

    async function choose(v: string) {
        chosen = v;
        detail = null;
        dError = '';
        users = [];
        uNext = '';
        uDone = false;
        uError = '';
        try {
            detail = await api.registryVersion(item.kind, item.namespace, item.name, v);
        } catch (e) {
            dError = describeError('read', 'the version', e);
        }
    }

    async function loadUsers(more: boolean) {
        uLoading = true;
        uError = '';
        try {
            const l = await api.registryUsers(item.kind, item.namespace, item.name, chosen, {
                continue: more ? uNext : undefined,
            });
            users = more ? [...users, ...l.items] : l.items;
            uNext = l.continue;
            uKind = l.kind;
            uNote = l.note;
            uScanned = (more ? uScanned : 0) + l.scanned;
            uDone = true;
        } catch (e) {
            uError = describeError('read', 'the users', e);
        } finally {
            uLoading = false;
        }
    }

    const when = (iso: string) => formatTime(iso) || 'unknown';
    const desc = $derived(cut(shown.description, 200));
</script>

<SideSheet title={item.name} {onclose}>
    {#if itemError}<Notice kind="error" title="Could not read the item"><p class="sm">{itemError}</p></Notice>{/if}
    <dl class="kv sm">
        <dt>Namespace</dt>
        <dd class="mono">{shown.namespace}</dd>
        <dt>Description</dt>
        <dd title={desc.cut ? shown.description : undefined}>{desc.text || '—'}</dd>
        <dt>Owner team</dt>
        <dd>{shown.ownerTeam || '—'}</dd>
        <dt>Managed by</dt>
        <dd>
            {#if shown.chartManaged}<Tag>Chart</Tag> Seeded by the chart. It is read-only.{:else}A person, through
                kubectl or Git{/if}
        </dd>
        <dt>Ready</dt>
        <dd>
            {yesNoWord(shown.ready)}{shown.readyReason ? ` (${shown.readyReason})` : ''}
        </dd>
        {#if shown.kind === 'toolprofiles'}
            <dt>Served version</dt>
            <dd class="mono">{shown.servedVersion || 'none'}</dd>
        {:else}
            <dt>Versions</dt>
            <dd>
                {#if shown.versions}{shown.versions.approved} approved, {shown.versions.draft} draft, {shown.versions
                        .deprecated} deprecated, {shown.versions.lapsed} lapsed, {shown.versions.retired} retired{:else}unknown{/if}
            </dd>
        {/if}
        <dt>Used by</dt>
        <dd>
            {#if shown.kind === 'toolservers'}{countWord(shown.usedBy.profiles)} profile versions,
            {/if}{countWord(shown.usedBy.agents)} agents
        </dd>
    </dl>
    {#each shown.conditions.filter((c) => c.message) as c (c.type)}
        {@const m = cut(c.message, 240)}
        <p class="sm t3 mt-2" title={m.cut ? c.message : undefined}>{c.type}: {m.text}</p>
    {/each}

    <section class="mt-4" aria-labelledby="rv-h">
        <h3 id="rv-h" class="sm t3 upper">Versions</h3>
        {#if vError}
            <Notice kind="error" title="Could not read the versions"><p class="sm">{vError}</p></Notice>
        {:else if vLoading && versions.length === 0}
            <div class="stack" aria-busy="true">
                <span class="sr-only">Loading</span><Skeleton class="w-full" /><Skeleton class="w-[70%]" />
            </div>
        {:else if versions.length === 0}
            <p class="sm t2">
                No version was found{vNext ? ' in the part of the namespace looked through so far' : ''}.
            </p>
        {:else}
            <div class="tw">
                <table>
                    <thead
                        ><tr><th>Version</th><th>State</th><th>Published by</th><th>Hash</th><th>Created</th></tr
                        ></thead
                    >
                    <tbody>
                        {#each versions as v (v.version)}
                            {@const sv = stateView(v.state)}
                            {@const pb = cut(v.publishedBy, 28)}
                            <tr aria-current={chosen === v.version ? 'true' : undefined}>
                                <td
                                    ><button class="rowbtn mono" type="button" onclick={() => choose(v.version)}
                                        >{v.version}</button
                                    ></td
                                >
                                <td><StatusBadge state={sv.state} word={sv.word} /></td>
                                <td title={pb.cut ? v.publishedBy : undefined}>{pb.text || 'unknown'}</td>
                                <td class="mono" title={v.hash || undefined}>{shortHash(v.hash)}</td>
                                <td title={absoluteTime(v.created)}>{when(v.created)}</td>
                            </tr>
                        {/each}
                    </tbody>
                </table>
            </div>
        {/if}
        <p class="sm t3 mt-1">
            {#if vNext}More versions may follow. There is no selector for the versions of one item, so the server looks
                through a bounded part of the namespace at a time (looked through {vScanned} objects so far).{:else if versions.length > 0}
                All versions are listed.{/if}
        </p>
        {#if vNext}<Button small onclick={() => loadVersions(true)} busy={vLoading}>Load more versions</Button>{/if}
    </section>

    {#if chosen}
        <section class="mt-4" aria-labelledby="rd-h">
            <h3 id="rd-h" class="sm t3 upper">Version {chosen}</h3>
            {#if dError}
                <Notice kind="error" title="Could not read the version"><p class="sm">{dError}</p></Notice>
            {:else if !detail}
                <div class="stack" aria-busy="true">
                    <span class="sr-only">Loading</span><Skeleton class="w-full" />
                </div>
            {:else}
                {@const sv = stateView(detail.state)}
                <dl class="kv sm">
                    <dt>State</dt>
                    <dd><StatusBadge state={sv.state} word={sv.word} /> as the controller reports it</dd>
                    <dt>Accepted</dt>
                    <dd>
                        {yesNoWord(detail.accepted)}{detail.acceptedReason ? ` (${detail.acceptedReason})` : ''}
                    </dd>
                    <dt>Hash</dt>
                    <dd class="mono break-all">{detail.hash || 'unknown'}</dd>
                    <dt>Published by</dt>
                    <dd class="break-all">{detail.publishedBy || 'unknown'}</dd>
                    <dt>Created</dt>
                    <dd title={absoluteTime(detail.created)}>{when(detail.created)}</dd>
                    {#if detail.kind === 'toolservers'}
                        <dt>Source</dt>
                        <dd>
                            {detail.source || 'unknown'}{#if detail.origin}
                                , <span class="mono break-all">{detail.origin}</span>{/if}{#if detail.transport}, {detail.transport}{/if}{#if detail.image}
                                <span class="mono break-all">{detail.image}</span>{/if}
                        </dd>
                        <dt>Reachable</dt>
                        <dd>{detail.reachable || 'unknown'}</dd>
                        <dt>Tools</dt>
                        <dd>
                            <span class="tags"
                                >{#each detail.tools as t (t.name)}<Tag title={`effect: ${t.effect}`}>{t.name}</Tag
                                    >{/each}</span
                            >
                        </dd>
                    {:else}
                        <dt>Servers</dt>
                        <dd>
                            {#each detail.servers as s (s.namespace + '/' + s.name)}
                                <div class="mono break-all">{s.namespace}/{s.name} ({s.toolsCount} tools)</div>
                            {/each}
                        </dd>
                        <dt>Agent tools</dt>
                        <dd>
                            <span class="tags"
                                >{#each detail.agentTools as t (t)}<Tag>{t}</Tag>{/each}</span
                            >
                        </dd>
                    {/if}
                </dl>

                <h4 class="sm t3 upper mt-3" id="rh-h">Approval history</h4>
                {#if detail.history.length === 0}
                    <p class="sm t2">
                        The controller lists no approval for this version{detail.omitted
                            ? `, and ${detail.omitted} listed name${detail.omitted === 1 ? ' is' : 's are'} not shown`
                            : ''}.
                    </p>
                {:else}
                    <ol class="sm stack" aria-labelledby="rh-h">
                        {#each [...detail.history].sort((x, y) => x.created.localeCompare(y.created)) as a (a.name)}
                            {@const av = stateView(a.state)}
                            {@const why = cut(a.reason, 160)}
                            <li>
                                <StatusBadge state={av.state} word={av.word} />
                                <span title={absoluteTime(a.created)}>{when(a.created)}</span>, by
                                <b class="break-all">{a.approver || 'unknown'}</b>
                                {#if a.evaluatedMode}<span class="t3"
                                        >(mode {a.evaluatedMode}{a.approvedVia ? `, via ${a.approvedVia}` : ''})</span
                                    >{/if}
                                <div class="t2" title={why.cut ? a.reason : undefined}>
                                    {why.text || 'No reason given'}
                                </div>
                                <div class="t3 mono">{a.name}</div>
                            </li>
                        {/each}
                    </ol>
                    {#if detail.omitted}
                        <p class="sm t3">
                            {detail.omitted} name{detail.omitted === 1 ? '' : 's'} in the controller's list {detail.omitted ===
                            1
                                ? 'is'
                                : 'are'} not shown: the object is gone, names another version, or is an Approved decision
                            with another hash.
                        </p>
                    {/if}
                {/if}

                <h4 class="sm t3 upper mt-3" id="ru-h">Users of this version</h4>
                {#if !uDone}
                    <Button small onclick={() => loadUsers(false)} busy={uLoading}>
                        {detail.kind === 'toolprofiles'
                            ? 'Find agents that use this version'
                            : 'Find profile versions that use this version'}
                    </Button>
                    <p class="sm t3 mt-1">
                        {detail.kind === 'toolprofiles'
                            ? 'This looks through the agent definitions, a bounded part at a time.'
                            : 'This looks through the profile versions of this namespace, a bounded part at a time.'}
                    </p>
                {/if}
                {#if uError}<Notice kind="error" title="Could not read the users"><p class="sm">{uError}</p></Notice
                    >{/if}
                {#if uDone}
                    <p class="sm t3">{uNote}</p>
                    {#if users.length === 0}
                        <p class="sm t2">None found{uNext ? ' in the part looked through so far' : ''}.</p>
                    {:else}
                        <ul class="sm stack" aria-labelledby="ru-h">
                            {#each users as u (u.namespace + '/' + u.name + '/' + u.version)}
                                <li>
                                    <b class="mono">{u.name}</b>
                                    {u.kind === 'agent'
                                        ? u.via === 'pinned'
                                            ? `pins version ${u.version}`
                                            : 'follows the served version'
                                        : `version ${u.version}`}
                                    {#if u.kind === 'agent'}
                                        <span class="t3"
                                            >· RegistryCurrent: {u.current === 'unknown'
                                                ? 'unknown'
                                                : u.current}{u.currentReason ? ` (${u.currentReason})` : ''}</span
                                        >
                                    {:else}
                                        <span class="t3">· {stateView(u.state).word}</span>
                                    {/if}
                                </li>
                            {/each}
                        </ul>
                    {/if}
                    <p class="sm t3 mt-1">
                        Looked through {uScanned}
                        {uKind === 'agents' ? 'agent definitions' : 'profile versions'}.{uNext
                            ? ' More may follow.'
                            : ''}
                    </p>
                    {#if uNext}<Button small onclick={() => loadUsers(true)} busy={uLoading}>Load more</Button>{/if}
                {/if}
            {/if}
        </section>
    {/if}
    <p class="sm t3 mt-4">
        Approvals are made with <code>kubectl</code> or Git, not here. A credential, the name of a Secret and the name of
        a tool gateway are never shown.
    </p>
</SideSheet>
