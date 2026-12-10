<script lang="ts">
    // Renders an agent answer as Markdown without ever producing HTML from it: the text is parsed into plain data
    // ($lib/markdown) and shown with ordinary elements, so a tag, a link or a script in an answer stays visible text.
    import { parseMarkdown, type Inline } from '$lib/markdown';

    let { text }: { text: string } = $props();
    const blocks = $derived(parseMarkdown(text));
</script>

{#snippet run(inline: Inline[])}
    {#each inline as x, i (i)}{#if x.type === 'strong'}<strong>{x.text}</strong>{:else if x.type === 'em'}<em
                >{x.text}</em
            >{:else if x.type === 'code'}<code>{x.text}</code>{:else}{x.text}{/if}{/each}
{/snippet}

<div class="md">
    {#each blocks as b, i (i)}
        {#if b.type === 'heading'}
            <p class="md-h md-h{Math.min(b.level, 4)}" role="heading" aria-level={Math.min(b.level + 2, 6)}>
                {@render run(b.inline)}
            </p>
        {:else if b.type === 'paragraph'}
            <p class="md-p">{@render run(b.inline)}</p>
        {:else if b.type === 'list' && b.ordered}
            <ol>
                {#each b.items as it, j (j)}<li>{@render run(it)}</li>{/each}
            </ol>
        {:else if b.type === 'list'}
            <ul>
                {#each b.items as it, j (j)}<li>{@render run(it)}</li>{/each}
            </ul>
        {:else if b.type === 'codeblock'}
            <pre><code>{b.text}</code></pre>
        {:else if b.type === 'table'}
            <div class="md-tw">
                <table>
                    <thead>
                        <tr>
                            {#each b.head as c, j (j)}<th scope="col">{@render run(c)}</th>{/each}
                        </tr>
                    </thead>
                    <tbody>
                        {#each b.rows as r, j (j)}
                            <tr>
                                {#each r as c, k (k)}<td>{@render run(c)}</td>{/each}
                            </tr>
                        {/each}
                    </tbody>
                </table>
            </div>
        {:else}
            <hr />
        {/if}
    {/each}
</div>
