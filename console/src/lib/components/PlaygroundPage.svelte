<script lang="ts">
    // Playground (UI-SPEC 6.4): one conversation with one Ready agent, through the A2A gate, as the caller `console`.
    // The message and the answer live in this page's memory only: nothing is stored in the browser, and the console API keeps
    // neither. A turn shows what the console measured (its duration) and the names and outcomes of the tools the agent used;
    // tool arguments and results are never passed on. Token counts are shown when the agent runtime reports them; a cost is not (the console has no price).
    import { untrack } from 'svelte';
    import { page } from '$app/state';
    import { api, ApiError } from '$lib/api';
    import { ctx } from '$lib/context.svelte';
    import {
        MAX_MESSAGE_BYTES,
        agentOptions,
        describeSendError,
        NOT_ALLOWED_REASON,
        enterSends,
        messageBytes,
        toolSummary,
        turnFooter,
    } from '$lib/playground';
    import { applyEvent, emptyLive, liveRows, liveSummary, type Live } from '$lib/stream';
    import { useAgents } from '$lib/useagents.svelte';
    import type { MessageReply } from '$lib/types';
    import Button from './Button.svelte';
    import EmptyState from './EmptyState.svelte';
    import Markdown from './Markdown.svelte';
    import Notice from './Notice.svelte';
    import PageHeader from './PageHeader.svelte';
    import SelectField from './SelectField.svelte';
    import Skeleton from './Skeleton.svelte';
    import Tag from './Tag.svelte';
    import TextArea from './TextArea.svelte';

    interface Turn {
        id: number;
        user: string;
        reply: MessageReply | null;
        /** The steps of a streamed turn, while it runs and after it broke. null: not a streamed turn. */
        live: Live | null;
        /** A streamed turn that stopped before its answer: the steps stay, and nothing is working any more. */
        ended?: boolean;
    }

    const agents = useAgents();
    const pg = $derived(ctx.session?.playground);
    const viewer = $derived(ctx.session?.role === 'viewer');
    const gateOff = $derived(ctx.platform !== null && ctx.platform.gateEnabled === false);
    const tracesOn = $derived(ctx.platform?.traces?.available === true);
    const options = $derived(agentOptions(agents.items, pg?.agents));
    const notAllowed = $derived(options.filter((o) => o.reason === NOT_ALLOWED_REASON).map((o) => o.value));
    const hasReady = $derived(options.some((o) => !o.disabled));
    const userId = $derived(pg?.userId ?? '');

    let agent = $state('');
    let turns = $state<Turn[]>([]);
    let contextId = $state('');
    let draft = $state('');
    let busy = $state(false);
    let error = $state('');
    let errorTitle = $state('The message was not sent');
    let stopped = $state(false);
    let waited = $state(0);
    // what a screen reader is told about a streamed turn: one short summary, at most every 5 s, never one line per step
    let announced = $state('');
    let seq = 0;
    let ac: AbortController | null = null;
    let box: HTMLTextAreaElement | undefined = $state();
    let end: HTMLElement | undefined = $state();

    const streaming = $derived(pg?.stream === true);
    const picked = $derived(agents.items.find((a) => a.name === agent));
    const bytes = $derived(messageBytes(draft));
    const over = $derived(bytes > MAX_MESSAGE_BYTES);
    // What the chosen agent can use: the tools the controller gave it, or (a chart agent) the tools of its profile.
    const aboutTools = $derived.by(() => {
        if (!picked) return [];
        if (picked.effectiveTools.length > 0) return picked.effectiveTools;
        const all = [...(ctx.platform?.profiles ?? []), ...(ctx.platform?.chartProfiles ?? [])];
        return all.find((p) => p.name === picked.toolProfile)?.tools ?? [];
    });
    const aboutExtras = $derived(
        picked
            ? [
                  picked.knowledge ? 'knowledge base' : '',
                  picked.notify ? 'notify' : '',
                  picked.memory?.enabled ? 'memory' : '',
                  ...picked.skills.map((s) => `skill ${s}`),
              ].filter(Boolean)
            : [],
    );
    const memory = $derived(picked?.memory?.enabled === true ? picked.memory : null);

    $effect(() => {
        if (pg?.enabled) void agents.load();
    });

    // The agent to start with: ?agent=<name> when that agent is Ready, otherwise the first Ready one.
    $effect(() => {
        if (agent || options.length === 0) return;
        const want = page.url.searchParams.get('agent');
        const ok = options.find((o) => o.value === want && !o.disabled) ?? options.find((o) => !o.disabled);
        if (ok) agent = ok.value;
    });

    // seconds since the turn started, so a long turn does not look stuck
    $effect(() => {
        if (!busy) return;
        waited = 0;
        const t0 = Date.now();
        const h = setInterval(() => (waited = Math.round((Date.now() - t0) / 1000)), 1000);
        return () => clearInterval(h);
    });

    $effect(() => {
        if (!busy) {
            announced = '';
            return;
        }
        if (waited % 5 !== 0) return;
        const l = untrack(() => turns.at(-1)?.live);
        if (l) announced = liveSummary(l);
    });

    $effect(() => {
        void turns.length;
        void busy;
        end?.scrollIntoView?.({ block: 'end' });
    });

    const blocked = $derived(
        busy
            ? 'A turn is running.'
            : !agent
              ? 'Choose a Ready agent first.'
              : draft.trim() === ''
                ? 'Write a message first.'
                : over
                  ? 'The message is longer than 16 KiB.'
                  : '',
    );

    function changeAgent() {
        // a conversation belongs to one agent
        ac?.abort();
        turns = [];
        contextId = '';
        error = '';
        stopped = false;
    }

    function newConversation() {
        changeAgent();
        draft = '';
        box?.focus();
    }

    // An error that says the agent may not have got the message (a refusal) gives the text back. One that says the connection broke does not.
    const MAYBE_ACTED = new Set(['gate_unreachable', 'timeout', 'server_shutdown', 'stream_broken']);

    function liveOf(id: number): Live | null {
        return turns.find((t) => t.id === id)?.live ?? null;
    }

    /**
     * The gate refused the conversation id (a restart without its key, a key change, an old id): nothing reached the agent. The page forgets the id,
     * takes the turn back and gives the text back. The message is not resent by itself: the person reads that a new conversation starts, and sends it.
     */
    function conversationEnded(id: number, text: string, message: string) {
        contextId = '';
        turns = turns.filter((t) => t.id !== id);
        if (draft === '') draft = text;
        errorTitle = 'This conversation ended';
        error = message;
    }

    /** The turn broke: with steps seen (or an error that says the agent may be working) it stays, with its steps, and the text is not given back. */
    function endTurn(id: number, text: string, code: string, message: string) {
        if (code === 'conversation_ended') {
            conversationEnded(id, text, message);
            return;
        }
        const l = liveOf(id);
        const acted = l?.acted === true || MAYBE_ACTED.has(code);
        if (acted && l) {
            turns = turns.map((t) => (t.id === id ? { ...t, ended: true } : t));
            if (l.contextId && !contextId) contextId = l.contextId;
            errorTitle = 'The turn did not finish';
            error = `${message} The agent may have acted, so your message was not put back in the box. Check the trace before you send it again.`;
        } else {
            turns = turns.filter((t) => t.id !== id);
            if (draft === '') draft = text;
            errorTitle = 'The message was not sent';
            error = message;
        }
    }

    async function send() {
        if (blocked) return;
        const text = draft.trim();
        const id = ++seq;
        error = '';
        errorTitle = 'The message was not sent';
        stopped = false;
        busy = true;
        draft = '';
        turns = [...turns, { id, user: text, reply: null, live: streaming ? emptyLive() : null }];
        ac = new AbortController();
        try {
            if (streaming) {
                let final: MessageReply | undefined;
                let failure: { code: string; message: string } | undefined;
                await api.messageStream(
                    agent,
                    text,
                    contextId || undefined,
                    (e) => {
                        if (e.kind === 'final') final = e.reply;
                        else if (e.kind === 'error') failure = e;
                        else
                            turns = turns.map((t) =>
                                t.id === id && t.live ? { ...t, live: applyEvent(t.live, e) } : t,
                            );
                    },
                    ac.signal,
                );
                if (failure) endTurn(id, text, failure.code, failure.message);
                else if (final) {
                    const r = final;
                    turns = turns.map((t) => (t.id === id ? { ...t, reply: r, live: null } : t));
                    if (r.contextId) contextId = r.contextId;
                }
            } else {
                const r = await api.message(agent, text, contextId || undefined, ac.signal);
                turns = turns.map((t) => (t.id === id ? { ...t, reply: r } : t));
                if (r.contextId) contextId = r.contextId;
            }
        } catch (e) {
            const l = liveOf(id);
            if (e instanceof DOMException && e.name === 'AbortError') {
                stopped = true;
                if (l?.acted) turns = turns.map((t) => (t.id === id ? { ...t, ended: true } : t));
                else {
                    // nothing of the agent was seen: the turn did not happen as far as the page knows; give the text back, so it can be sent again
                    turns = turns.filter((t) => t.id !== id);
                    if (draft === '') draft = text;
                }
            } else if (e instanceof ApiError && e.status === 401) {
                turns = turns.filter((t) => t.id !== id);
                if (draft === '') draft = text;
                error = '';
            } else if (e instanceof ApiError && e.code === 'conversation_ended') {
                conversationEnded(id, text, e.message);
            } else if (e instanceof ApiError && e.code === 'stream_broken') {
                endTurn(id, text, e.code, e.message);
            } else if (e instanceof ApiError && e.code === 'server_shutdown') {
                // a plain turn that was sent and cut at the end of the console drain: the agent may have acted, so the text is not given back
                turns = turns.map((t) => (t.id === id ? { ...t, ended: true } : t));
                errorTitle = 'The turn did not finish';
                error = `${e.message} The agent may have acted, so your message was not put back in the box. Check the trace before you send it again.`;
            } else {
                // the turn did not happen: take it back and give the text back, so it can be sent again
                turns = turns.filter((t) => t.id !== id);
                if (draft === '') draft = text;
                errorTitle = 'The message was not sent';
                error = describeSendError(e);
            }
        } finally {
            busy = false;
            ac = null;
            box?.focus();
        }
    }

    function stop() {
        ac?.abort();
    }

    function keydown(e: KeyboardEvent) {
        if (enterSends(e)) {
            e.preventDefault();
            void send();
        }
    }
</script>

<svelte:head><title>Playground · OpenAgentix console</title></svelte:head>

<section class="view max-form">
    <PageHeader title="Playground" strip="A2A gate · caller console" />

    {#if !pg}
        <div aria-busy="true">
            <span class="sr">Loading</span>
            <Skeleton class="w-[320px]" />
        </div>
    {:else if !pg.enabled}
        {#if viewer}
            <Notice kind="ro" title="This console is read-only">
                <p class="sm">
                    Sending a message makes an agent act, so a console in viewer mode does not do it. Ask an operator to
                    turn off
                    <code>console.viewer</code> in chart values.
                </p>
            </Notice>
        {:else}
            <Notice kind="ro" title="The playground is off">
                <p class="sm">
                    Turn on <code>console.playground.enabled</code> in chart values and name the agents it may reach in
                    <code>console.playground.agents</code>. It needs <code>governance.a2a.enabled</code>. Until then,
                    call an agent through the A2A gate with a caller rule from <code>governance.a2a.callers</code>.
                </p>
            </Notice>
        {/if}
    {:else if gateOff}
        <Notice kind="ro" title="The A2A gate is off">
            <p class="sm">
                The console cannot call agents without it. Turn on <code>governance.a2a.enabled</code> in chart values.
            </p>
        </Notice>
    {:else}
        {#snippet howTo()}
            <p class="sm">
                The gate has no rule that lets the console call {notAllowed.join(', ')}
                ({NOT_ALLOWED_REASON}). To allow one, add its name (a chart agent) or <code>namespace/name</code> (an
                agent built in the console) to <code>console.playground.agents</code> in chart values, or set
                <code>console.playground.allChartAgents=true</code> for every chart agent, then upgrade the chart. With
                <code>controlPlane.agentAccess.consolePlayground</code> on, an <code>AgentAccess</code> resource for the console's
                ServiceAccount adds an agent with no upgrade.
            </p>
        {/snippet}
        <div class="pg">
            <div class="pg-bar">
                {#if agents.loading && !agents.list}
                    <div aria-busy="true"><span class="sr">Loading the agents</span><Skeleton class="w-[240px]" /></div>
                {:else if options.length > 0}
                    <SelectField
                        label="Agent"
                        id="pg-agent"
                        bind:value={agent}
                        {options}
                        onchange={changeAgent}
                        hint="Only Ready agents the gate lets the console call can be chosen."
                    />
                {/if}
                <dl class="pg-who" aria-label="Who the agent sees">
                    <div>
                        <dt>Caller</dt>
                        <dd class="mono">{pg.caller ?? 'console'}</dd>
                    </div>
                    <div>
                        <dt>User id</dt>
                        <dd class="mono" data-testid="pg-user">{userId}</dd>
                    </div>
                </dl>
                <p class="sm t3 pg-shared">
                    One console token is one user to the agent: everyone who signs in with it shares this user id, can
                    continue the same conversation, and sees the same agent memory. The id changes when the console
                    token is rotated.
                </p>
                <Button
                    variant="ghost"
                    onclick={newConversation}
                    disabledReason={turns.length === 0 && !draft ? 'There is no conversation yet.' : undefined}
                    >New conversation</Button
                >
            </div>

            {#if agents.error}
                <Notice kind="error" title="Could not read the agents">
                    <p class="sm">{agents.error}</p>
                    {#snippet action()}<Button small onclick={() => agents.load()}>Retry</Button>{/snippet}
                </Notice>
            {:else if !agents.loading && !hasReady}
                <EmptyState
                    icon="i-agent"
                    title={notAllowed.length > 0 ? 'No agent the console may call' : 'No Ready agent yet'}
                >
                    {#if notAllowed.length > 0}
                        <div data-testid="pg-not-allowed">{@render howTo()}</div>
                    {:else}
                        <p>
                            An agent can be called once it is Ready. Create one in <a href="/agents/new">New agent</a>,
                            or wait for a pending one to settle.
                        </p>
                    {/if}
                </EmptyState>
            {:else if agents.list}
                {#if notAllowed.length > 0}
                    <div data-testid="pg-not-allowed">
                        <Notice kind="info" title="Some Ready agents cannot be chosen">
                            {@render howTo()}
                        </Notice>
                    </div>
                {/if}
                {#if picked && picked.state !== 'ready'}
                    <Notice kind="warn" title="{picked.name} is not Ready ({picked.stateReason || picked.state})">
                        <p class="sm">Messages are sent once it is.</p>
                    </Notice>
                {/if}
                {#if memory}
                    <Notice kind="warn" title="This agent remembers">
                        <p class="sm">
                            Facts saved here are stored for user <code>{userId}</code> for up to {memory.ttlDays ?? 30} days.
                        </p>
                    </Notice>
                {/if}

                {#if picked}
                    <section class="panel pg-about" aria-labelledby="pg-about-h" data-testid="pg-about">
                        <div class="hd">
                            <h2 id="pg-about-h">About {picked.name}</h2>
                            <span class="sm t3"
                                >{picked.model}{picked.toolProfile ? ` · tool profile ${picked.toolProfile}` : ''}</span
                            >
                        </div>
                        <div class="pg-about-bd">
                            <p class="pg-desc">{picked.description || 'This agent has no description.'}</p>
                            {#if aboutTools.length > 0}
                                <div class="pg-chips" aria-label="Tools this agent can use">
                                    <span class="sm t3">Tools</span>
                                    {#each aboutTools as t (t)}<Tag mono>{t}</Tag>{/each}
                                </div>
                            {/if}
                            {#if aboutExtras.length > 0}
                                <div class="pg-chips" aria-label="What else this agent has">
                                    <span class="sm t3">Also</span>
                                    {#each aboutExtras as x (x)}<Tag>{x}</Tag>{/each}
                                </div>
                            {/if}
                            <p class="sm t3">
                                {aboutTools.length > 0
                                    ? 'Ask for something these tools can answer. The agent says so when a question is outside them.'
                                    : 'This agent has no tools: it answers from the model alone.'}
                                <a href="/agents/{encodeURIComponent(picked.name)}">Open the agent</a>
                            </p>
                        </div>
                    </section>
                {/if}

                <section class="panel" aria-labelledby="pg-conv">
                    <div class="hd">
                        <h2 id="pg-conv">Conversation</h2>
                        <span class="sm t3">Kept in this page only. Nothing is stored.</span>
                    </div>
                    <div
                        class="pg-log"
                        role="log"
                        aria-live="polite"
                        aria-relevant="additions text"
                        aria-label="Turns so far"
                        data-testid="pg-log"
                    >
                        {#if turns.length === 0}
                            <p class="t3 pg-empty">
                                No messages yet. Write one below. {agent
                                    ? `${agent} answers through the A2A gate.`
                                    : ''}
                            </p>
                        {/if}
                        {#each turns as t (t.id)}
                            <div class="msg user">
                                <div class="who">You</div>
                                <div class="txt">{t.user}</div>
                            </div>
                            {#if t.reply}
                                {@const r = t.reply}
                                <div class="msg agent" data-state={r.state}>
                                    <div class="who">
                                        <span class="mono">{r.agent}</span>
                                        {#if r.demo}<Tag variant="accent">Demo data</Tag>{/if}
                                    </div>
                                    {#if r.tools.length > 0}
                                        <details class="pg-tools">
                                            <summary>{toolSummary(r.tools)}</summary>
                                            <ul>
                                                {#each r.tools as tc, i (i)}
                                                    <li data-tool={tc.name}>
                                                        <span class="mono">{tc.name}</span>
                                                        <Tag variant={tc.outcome === 'error' ? 'refused' : 'neutral'}
                                                            >{tc.outcome === 'ok'
                                                                ? 'done'
                                                                : tc.outcome === 'error'
                                                                  ? 'failed'
                                                                  : 'no result seen'}</Tag
                                                        >
                                                    </li>
                                                {/each}
                                            </ul>
                                            <p class="sm t3">Arguments and results are not shown.</p>
                                        </details>
                                    {/if}
                                    {#if r.answer}
                                        <div class="txt md-wrap" data-testid="pg-answer">
                                            <Markdown text={r.answer} />
                                        </div>
                                    {/if}
                                    {#if r.error}
                                        <Notice
                                            kind="error"
                                            title="The agent did not finish ({r.state.replaceAll('_', ' ')})"
                                        >
                                            <p class="sm">{r.error}</p>
                                        </Notice>
                                    {/if}
                                    <div class="foot">
                                        {#each turnFooter(r) as f (f)}<span>{f}</span>{/each}
                                        {#if tracesOn && r.traceId}
                                            <a href="/traces?trace={r.traceId}"
                                                >Open trace<span class="sr"> {r.traceId}</span></a
                                            >
                                        {/if}
                                    </div>
                                </div>
                            {:else if t.live}
                                {@const lv = t.live}
                                <div class="msg agent waiting streaming" data-ended={t.ended ? 'true' : undefined}>
                                    <div class="who"><span class="mono">{agent}</span></div>
                                    <div class="txt t3" data-testid="pg-waiting">
                                        {#if t.ended}
                                            The turn stopped here. These are the steps the console saw.
                                        {:else}
                                            <span class="pg-dots" aria-hidden="true"><i></i><i></i><i></i></span>
                                            {agent} is working: {waited} s
                                        {/if}
                                    </div>
                                    <ol
                                        class="pg-steps"
                                        data-testid="pg-live"
                                        aria-live="off"
                                        aria-label="Steps so far"
                                    >
                                        {#each liveRows(lv) as row (row.key)}
                                            <li class="step" data-status={row.status}>
                                                <span class="mark" aria-hidden="true"></span>
                                                <span class={row.status === 'model' ? 'mono model' : 'mono'}
                                                    >{row.text}</span
                                                >
                                            </li>
                                        {/each}
                                    </ol>
                                    {#if lv.note && !t.ended}
                                        <p class="sm t3 pg-note" data-testid="pg-note">{lv.note}</p>
                                    {/if}
                                    {#if !t.ended}
                                        <span class="sr" role="status" aria-live="polite" data-testid="pg-live-summary"
                                            >{announced}</span
                                        >
                                    {/if}
                                </div>
                            {:else if !t.ended}
                                <div class="msg agent waiting" aria-live="polite">
                                    <div class="who"><span class="mono">{agent}</span></div>
                                    <div class="txt t3" data-testid="pg-waiting">
                                        <span class="pg-dots" aria-hidden="true"><i></i><i></i><i></i></span>
                                        {agent} is working: {waited} s
                                    </div>
                                    <div class="sm t3">
                                        The agent reads, calls its tools and writes the answer in one turn. A turn with
                                        many tool calls takes 30 to 60 seconds. The tool calls and the trace appear with
                                        the answer.
                                    </div>
                                </div>
                            {/if}
                        {/each}
                        <span bind:this={end} class="pg-end"></span>
                    </div>
                </section>

                {#if error}
                    <Notice kind="error" title={errorTitle}><p class="sm">{error}</p></Notice>
                {/if}
                {#if stopped}
                    <Notice kind="info" title="Stopped">
                        <p class="sm">
                            The turn was stopped. The agent may still finish; nothing of it is shown. {draft
                                ? 'Your message is back in the box.'
                                : 'The agent had begun, so your message was not put back in the box.'}
                        </p>
                    </Notice>
                {/if}

                <div class="pg-compose">
                    <TextArea
                        label="Message"
                        id="pg-message"
                        bind:value={draft}
                        bind:textarea={box}
                        rows={3}
                        onkeydown={keydown}
                        hint="Enter sends. Shift+Enter adds a new line."
                        counter={bytes > MAX_MESSAGE_BYTES * 0.8
                            ? `${bytes.toLocaleString('en')} of ${MAX_MESSAGE_BYTES.toLocaleString('en')} bytes`
                            : undefined}
                        counterOver={over}
                        counterLive={bytes > MAX_MESSAGE_BYTES * 0.8}
                    />
                    <div class="pg-act">
                        {#if busy}
                            <span class="sm t3" role="status">Waiting for the agent</span>
                            <Button onclick={stop}>Stop</Button>
                        {:else}
                            <Button variant="primary" onclick={() => void send()} disabledReason={blocked || undefined}
                                >Send</Button
                            >
                        {/if}
                    </div>
                </div>
            {/if}
        </div>
    {/if}
</section>
