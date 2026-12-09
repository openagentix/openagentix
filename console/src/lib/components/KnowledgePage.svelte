<script lang="ts">
    // Knowledge (UI-SPEC 6.5), read-only: the collections of the knowledge base with documents, chunks and the last ingest, and graph statistics where
    // the graph is on. The console API sends counts, times, collection names and type labels only. No document, chunk, title, source address,
    // entity name or search result is read, so none can be shown. Sources, sync schedules and the graph path view have no resource behind them yet.
    import { api, describeError } from '$lib/api';
    import { READONLY, segments } from '$lib/planned';
    import { absoluteTime, formatTime } from '$lib/status';
    import type { KnowledgeOverview } from '$lib/types';
    import EmptyState from './EmptyState.svelte';
    import Notice from './Notice.svelte';
    import PageHeader from './PageHeader.svelte';
    import Skeleton from './Skeleton.svelte';

    const c = READONLY['knowledge']!;
    let data = $state<KnowledgeOverview | null>(null);
    let error = $state('');

    $effect(() => {
        const ac = new AbortController();
        api.knowledge(ac.signal)
            .then((l) => {
                data = l;
                error = '';
            })
            .catch((e) => {
                if (e instanceof DOMException && e.name === 'AbortError') return;
                error = describeError('read', 'the knowledge base', e);
            });
        return () => ac.abort();
    });
    const num = (n: number) => n.toLocaleString('en-GB');
    const rows = $derived(data?.collections ?? []);
    const graphs = $derived(data?.graph.collections ?? []);
</script>

<svelte:head><title>{c.title} · OpenAgentix console</title></svelte:head>

<section class="view max-form">
    <PageHeader title={c.title} strip={c.strip} />
    <Notice kind="ro" title={c.noticeTitle}>
        <p class="sm">
            {#each segments(c.notice) as seg, i (i)}{#if seg.code}<code>{seg.text}</code>{:else}{seg.text}{/if}{/each}
        </p>
    </Notice>
    {#if data?.demo}
        <Notice kind="info" title="Demo data">
            <p class="sm">These collections and counts are invented for the demo. No knowledge base was asked.</p>
        </Notice>
    {/if}
    {#if error}
        <Notice kind="error" title="Could not read the knowledge base"><p class="sm">{error}</p></Notice>
    {:else if !data}
        <div class="panel" aria-busy="true">
            <div class="bd stack">
                <span class="sr-only">Loading</span>
                <Skeleton class="w-[40%]" /><Skeleton class="w-full" /><Skeleton class="w-[70%]" />
            </div>
        </div>
    {:else if !data.configured}
        <div class="panel">
            <EmptyState icon="i-book" title="The Knowledge page is not switched on">
                <p>
                    The console was not told where the knowledge base is. Set <code>console.knowledge.enabled</code> to
                    <code>true</code> in chart values (it needs <code>knowledge.enabled</code>), then run
                    <code>install.sh</code>. The page then shows counts and times only.
                </p>
            </EmptyState>
        </div>
    {:else}
        {#if rows.length === 0}
            <div class="panel">
                <EmptyState icon="i-book" title="No collection yet">
                    <p>
                        The knowledge base holds no document. Add some with <code
                            >hack/kb-ingest.sh &lt;dir&gt; &lt;collection&gt;</code
                        >.
                    </p>
                </EmptyState>
            </div>
        {:else}
            <section class="panel" aria-labelledby="kb-h">
                <div class="hd">
                    <h2 id="kb-h">Collections in the knowledge base</h2>
                    <span class="sm t3">{rows.length} in total</span>
                </div>
                <div class="tw">
                    <table>
                        <thead>
                            <tr>
                                <th>Collection</th>
                                <th class="num">Documents</th>
                                <th class="num">Chunks</th>
                                <th>Last ingest</th>
                            </tr>
                        </thead>
                        <tbody>
                            {#each rows as r (r.name)}
                                <tr>
                                    <td class="mono">{r.name}</td>
                                    <td class="num">{num(r.documents)}</td>
                                    <td class="num">{num(r.chunks)}</td>
                                    <td title={absoluteTime(r.lastIngest)}
                                        >{r.lastIngest ? formatTime(r.lastIngest) : 'Never'}</td
                                    >
                                </tr>
                            {/each}
                        </tbody>
                    </table>
                </div>
            </section>
            {#if data.truncated}
                <p class="sm t3">
                    The knowledge base has more collections than the console lists. The first ones are shown.
                </p>
            {/if}
        {/if}

        {#if data.graph.enabled}
            <section class="panel" aria-labelledby="kg-h">
                <div class="hd">
                    <h2 id="kg-h">Graph statistics</h2>
                    <span class="sm t3"
                        >counts per collection · type labels only where a graph schema declares them, never an entity
                        name</span
                    >
                </div>
                <div class="bd stack">
                    {#each graphs as g (g.name)}
                        <div class="tile">
                            <div class="lbl mono">{g.name}</div>
                            <div class="val">
                                {num(g.entities)}<small>entities</small> · {num(g.relations)}<small>relations</small>
                            </div>
                            <div class="cmp">
                                Extraction: {num(g.jobs.pending)} pending · {num(g.jobs.done)} done · {num(
                                    g.jobs.failed,
                                )} failed
                            </div>
                            {#if !g.schema}
                                <div class="sm t3">
                                    This collection has no graph schema, so only totals are shown. Labels chosen by a
                                    model can name a person, so they are listed only when a schema declares them.
                                </div>
                            {/if}
                            {#if g.entityTypes.length}
                                <div class="sm">
                                    <span class="t3">Entity types:</span>
                                    {#each g.entityTypes as t, i (t.name)}{i ? ', ' : ' '}<code>{t.name}</code>
                                        {num(t.count)}{/each}
                                </div>
                            {/if}
                            {#if g.relationTypes.length}
                                <div class="sm">
                                    <span class="t3">Relation types:</span>
                                    {#each g.relationTypes as t, i (t.name)}{i ? ', ' : ' '}<code>{t.name}</code>
                                        {num(t.count)}{/each}
                                </div>
                            {/if}
                        </div>
                    {:else}
                        <p class="sm t3">No collection has graph rows yet.</p>
                    {/each}
                </div>
            </section>
        {:else}
            <p class="sm t3">
                The graph is off, so there are no graph statistics. Turn it on with <code
                    >knowledge.kb.graph.enabled</code
                > in chart values.
            </p>
        {/if}
        <p class="sm t3">
            Not shown, because nothing in the platform stands behind it yet: sources and their sync schedules, and the
            graph path view. Documents, chunks and search results are not shown either: the console is not allowed to
            read them. Every console user, viewers included, sees the names of all collections, their counts and the
            time of their last write.
        </p>
    {/if}
</section>
