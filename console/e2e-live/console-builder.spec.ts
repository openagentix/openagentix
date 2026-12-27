// Live check of the agent builder and the Playground in a real browser against a real cluster (issue #1).
// Run it only through hack/ci/console-builder-live.sh: it sets CONSOLE_URL and CONSOLE_TOKEN, checks that the console is the real one, and reads the
// report. The seven tests are stages of one story, run in order. The first words of each title ("01 sign in", ...) are what the script looks for.
// Everything the stub model answers is scripted, so the answer text is exact. Nothing here calls a paid model.
import { execFileSync } from 'node:child_process';
import { expect, test, type APIRequestContext, type Page } from '@playwright/test';

const TOKEN = process.env.CONSOLE_TOKEN ?? '';
const NAME = process.env.BUILDER_AGENT ?? 'live-builder';
const AGENTS_NS = process.env.BUILDER_NAMESPACE ?? 'kagent';
const GATE_NS = process.env.GATE_NAMESPACE ?? 'openagentix-gateway';
const KUBECTL = process.env.KUBECTL ?? 'kubectl';
const RULE = `console-${NAME}`;
const STUB_ANSWER = 'I am a scripted stand-in for a language model';
const NOT_ALLOWED = 'not in console.playground.agents';
const FIRST = 'Answer in one sentence.';
const SECOND = 'Answer in one short sentence, and say hello first.';
const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

test.describe.configure({ mode: 'serial' });
test.beforeAll(() => {
    if (!TOKEN) throw new Error('CONSOLE_TOKEN is not set: run this through hack/ci/console-builder-live.sh');
});

// ---- the cluster side (kubectl as the CI cluster's admin: the operator's view) ----

function kube(args: string[], input?: string): string {
    return execFileSync(KUBECTL, args, { encoding: 'utf8', input, timeout: 60_000 });
}
type Cond = { type: string; status: string; reason?: string; message?: string };
type Def = {
    metadata: { generation: number };
    spec: { instructions?: string; suspend?: boolean };
    status?: { observedGeneration?: number; conditions?: Cond[] };
};
const def = (): Def => JSON.parse(kube(['get', 'agentdefinition', NAME, '-n', AGENTS_NS, '-o', 'json'])) as Def;
const cond = (d: Def, type: string): Cond | undefined => d.status?.conditions?.find((c) => c.type === type);
const rule = () =>
    JSON.parse(kube(['get', 'agentaccess', RULE, '-n', AGENTS_NS, '-o', 'json'])) as {
        status?: { conditions?: Cond[] };
    };

/** Waits until check() returns '' (done) and says what was last wrong when the time is up. */
async function until(what: string, ms: number, check: () => string): Promise<void> {
    const end = Date.now() + ms;
    let last = 'never checked';
    while (Date.now() < end) {
        try {
            last = check();
            if (last === '') return;
        } catch (e) {
            last = String(e).split('\n')[0] ?? 'error';
        }
        await sleep(2000);
    }
    throw new Error(`${what}: not within ${Math.round(ms / 1000)} s (last: ${last})`);
}
/** The definition is Ready and its status is for generation `gen`. */
const readyAt = (gen: number) => () => {
    const d = def();
    if (d.metadata.generation !== gen) return `generation ${d.metadata.generation}, want ${gen}`;
    if (d.status?.observedGeneration !== gen) return `status is for generation ${d.status?.observedGeneration}`;
    const r = cond(d, 'Ready');
    return r?.status === 'True' ? '' : `Ready ${r?.status}/${r?.reason}`;
};
const ruleReady = () => {
    const r = rule().status?.conditions?.find((c) => c.type === 'Ready');
    return r?.status === 'True' ? '' : `AgentAccess Ready ${r?.status}/${r?.reason}`;
};

// ---- the browser side ----

async function watch(page: Page) {
    await page.addInitScript(() => {
        (window as unknown as { __csp: string[] }).__csp = [];
        document.addEventListener('securitypolicyviolation', (e) => {
            (window as unknown as { __csp: string[] }).__csp.push(`${e.violatedDirective} ${e.blockedURI}`);
        });
    });
    const errors: string[] = [];
    page.on('pageerror', (e) => errors.push(e.message));
    return async () => {
        expect(
            await page.evaluate(() => (window as unknown as { __csp: string[] }).__csp),
            'securitypolicyviolation events',
        ).toEqual([]);
        expect(errors, 'uncaught errors in the page').toEqual([]);
    };
}
async function signIn(page: Page) {
    await page.goto('/');
    await page.getByLabel('Console token').fill(TOKEN);
    await page.getByRole('button', { name: 'Sign in' }).click();
    await expect(page.getByRole('heading', { name: 'Sign in' })).toHaveCount(0);
}
async function goTo(page: Page, href: string) {
    const menu = page.getByRole('button', { name: 'Open navigation' });
    if (await menu.isVisible()) await menu.click();
    await page.locator(`nav[aria-label="Main"] a[href="${href}"]`).first().click();
}
async function openAgent(page: Page) {
    await signIn(page);
    await goTo(page, '/agents');
    await page.locator(`tr[data-agent="${NAME}"] a`).click();
    await expect(page.getByRole('heading', { level: 1, name: NAME })).toBeVisible();
}
/** A fresh page load, because the console reads the list of agents it may call when you sign in. */
async function openPlayground(page: Page) {
    await signIn(page);
    await goTo(page, '/agents');
    await goTo(page, '/agents/playground');
    await expect(page.getByRole('heading', { level: 1, name: 'Playground' })).toBeVisible();
    await expect(page.getByText('Demo data')).toHaveCount(0);
}
const option = (page: Page) => page.getByRole('option', { name: new RegExp(NAME) });

async function say(request: APIRequestContext, agent: string, message = 'Say hello') {
    const r = await request.post(`/api/v1/agents/${agent}/messages`, {
        headers: { Authorization: `Bearer ${TOKEN}`, 'Content-Type': 'application/json' },
        data: { message },
        timeout: 120_000,
    });
    const body = (await r.json().catch(() => ({}))) as {
        error?: { code?: string; message?: string };
        answer?: string;
        caller?: string;
    };
    return { status: r.status(), body };
}
/** The grant is in force at the gate when this agent answers 200 through the console. */
async function untilAnswers(request: APIRequestContext, ms: number) {
    const end = Date.now() + ms;
    let last = 0;
    while (Date.now() < end) {
        const r = await say(request, NAME);
        last = r.status;
        if (r.status === 200) {
            expect(r.body.answer ?? '').toContain(STUB_ANSWER);
            return;
        }
        await sleep(5000);
    }
    throw new Error(`${NAME} did not answer 200 within ${Math.round(ms / 1000)} s (last status ${last})`);
}
async function ask(page: Page, text: string) {
    const log = page.getByTestId('pg-log');
    await expect(log).toContainText('No messages yet'); // nothing from an earlier turn can satisfy the answer below
    const box = page.getByLabel('Message');
    await box.fill(text);
    await box.press('Enter');
    await expect(log).toContainText(text);
    await expect(log).toContainText(STUB_ANSWER, { timeout: 120_000 });
    await expect(log).toContainText('built-in stub model');
    await expect(page.getByRole('alert')).toHaveCount(0);
}

test.describe('agent builder on a cluster', () => {
    test('01 sign in: no data before the token, a wrong token is refused, the real token shows the real cluster', async ({
        page,
    }) => {
        const done = await watch(page);
        await page.goto('/');
        await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible();
        await expect(page.locator('body')).not.toContainText('quickstart');
        await page.getByLabel('Console token').fill('not-the-console-token');
        await page.getByRole('button', { name: 'Sign in' }).click();
        await expect(page.getByRole('alert')).toContainText('The console token was not accepted');
        await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible();
        await signIn(page);
        await expect(page.getByText('Demo data')).toHaveCount(0); // the real backend, not the demo mode
        await goTo(page, '/agents');
        await expect(page.locator('tr[data-agent="quickstart"]')).toContainText('Ready');
        await expect(page.locator(`tr[data-agent="${NAME}"]`)).toHaveCount(0); // the agent of this run is not there yet
        await done();
    });

    test('02 create: the builder makes an agent and it becomes Ready, in the page and in its status', async ({
        page,
    }) => {
        const done = await watch(page);
        await signIn(page);
        await goTo(page, '/agents');
        await page.getByRole('button', { name: /New agent/ }).click();
        await page.getByLabel('Name', { exact: true }).fill(NAME);
        await page.getByLabel('Description').fill('Made by the live check of the builder');
        await page.getByLabel('Instructions').fill(FIRST);
        await page.getByLabel('Model').selectOption('quickstart-model');
        await page.getByLabel('Tool profile').selectOption('lookup');
        const tool = page.getByRole('checkbox', { name: /osv_query_vulnerability/ });
        if (!(await tool.isChecked())) await tool.check();
        await page.getByRole('button', { name: 'Create agent' }).click();
        await expect(page.getByRole('heading', { level: 1, name: NAME })).toBeVisible();
        await expect(page.locator('.ph .badge')).toHaveText('Ready', { timeout: 420_000 });
        await expect(page.getByText('Status is for generation 1, the current one.')).toBeVisible();
        await until('the definition is Ready at generation 1', 60_000, readyAt(1));
        const d = def();
        expect(cond(d, 'Accepted')?.status).toBe('True');
        expect(d.spec.instructions?.trim()).toBe(FIRST);
        await goTo(page, '/agents');
        await expect(page.locator(`tr[data-agent="${NAME}"]`)).toContainText('Ready');
        await done();
    });

    test('03 before the grant: the Playground does not offer the agent and the gate refuses the console', async ({
        page,
        request,
    }) => {
        const done = await watch(page);
        // no AgentAccess exists for the console yet
        expect(() => kube(['get', 'agentaccess', RULE, '-n', AGENTS_NS, '-o', 'name'])).toThrow();
        await openPlayground(page);
        await expect(option(page)).toBeDisabled();
        await expect(option(page)).toContainText(NOT_ALLOWED);
        await expect(page.getByTestId('pg-not-allowed')).toContainText(NAME);
        const refused = await say(request, NAME);
        expect(refused.status).toBe(403);
        expect(refused.body.error?.code).toBe('gate_forbidden');
        expect(refused.body.error?.message).toContain('The gate has no rule that lets the console call this agent');
        // control: the same route and token reach the chart's agent, so the 403 above is the missing grant and not a broken console
        const control = await say(request, 'quickstart');
        expect(control.status, JSON.stringify(control.body.error ?? {})).toBe(200);
        expect(control.body.caller).toBe('console');
        await done();
    });

    test('04 grant: an AgentAccess for the console, then an answer in the Playground, with the rule in the gate audit line', async ({
        page,
        request,
    }) => {
        const done = await watch(page);
        // the product path of docs/diary/guide/let-the-console-call-an-agent-you-built.md: the operator makes the rule, the builder has no grant control
        kube(
            ['apply', '-f', '-'],
            [
                'apiVersion: openagentix.io/v1alpha1',
                'kind: AgentAccess',
                `metadata: {name: ${RULE}, namespace: ${AGENTS_NS}}`,
                'spec:',
                '  caller: {serviceAccount: {namespace: openagentix-system, name: openagentix-console}}',
                `  agents: [{name: ${NAME}}]`,
                '  userId: {prefix: "console:"}',
                '  methods: [SendMessage]',
                '',
            ].join('\n'),
        );
        await until('the AgentAccess is Accepted and Ready', 120_000, () => {
            const c = rule().status?.conditions ?? [];
            const a = c.find((x) => x.type === 'Accepted');
            if (a?.status !== 'True') return `Accepted ${a?.status}/${a?.reason}: ${a?.message ?? ''}`;
            const r = c.find((x) => x.type === 'Ready');
            return r?.status === 'True' ? '' : `Ready ${r?.status}/${r?.reason}`;
        });
        await untilAnswers(request, 240_000); // the gate loads the list within about a minute
        // a fresh page load: the agent is offered now
        let offered = false;
        for (let i = 0; i < 20 && !offered; i++) {
            await openPlayground(page);
            offered = await option(page).isEnabled();
            if (!offered) await sleep(6000);
        }
        expect(offered, 'the Playground offers the agent after the grant').toBe(true);
        await page.locator('#pg-agent').selectOption(NAME);
        await ask(page, 'Say hello to the builder');
        // the gate says which rule let the call in
        await until('the gate audit line names the AgentAccess', 60_000, () => {
            const logs = kube(['logs', '-n', GATE_NS, '-l', 'app=a2a-gate', '--tail=500']);
            const hit = logs.split('\n').some((l) => {
                try {
                    const o = JSON.parse(l) as { caller?: string; access?: string; status?: number };
                    return o.caller === 'console' && o.access === `${AGENTS_NS}/${RULE}` && o.status === 200;
                } catch {
                    return false;
                }
            });
            return hit ? '' : 'no audit line with caller console and the rule';
        });
        // the Access page lists the rule as in force
        await goTo(page, '/access');
        const row = page.getByRole('row', { name: new RegExp(RULE) });
        await expect(row).toContainText('AgentAccess');
        await expect(row).toContainText('In force');
        await done();
    });

    test('05 edit: the builder saves new instructions and the controller observes the new generation', async ({
        page,
        request,
    }) => {
        const done = await watch(page);
        await openAgent(page);
        await expect(page.getByText('Status is for generation 1, the current one.')).toBeVisible();
        await page.getByLabel('Instructions').fill(SECOND);
        await page.getByRole('button', { name: 'Save', exact: true }).click();
        await expect(page.getByRole('status').filter({ hasText: `Saved ${NAME}` })).toBeVisible();
        await expect(page.getByText('Status is for generation 2, the current one.')).toBeVisible({ timeout: 240_000 });
        await expect(page.locator('.ph .badge')).toHaveText('Ready', { timeout: 420_000 });
        await until('the definition is Ready at generation 2', 120_000, readyAt(2));
        expect(def().spec.instructions?.trim()).toBe(SECOND);
        await until('the AgentAccess is still Ready after the edit', 120_000, ruleReady);
        await untilAnswers(request, 240_000);
        await done();
    });

    test('06 pause: the builder suspends the agent, the Playground refuses with the documented message', async ({
        page,
        request,
    }) => {
        const done = await watch(page);
        await openAgent(page);
        await page.getByRole('button', { name: 'Pause', exact: true }).click();
        await expect(page.locator('.ph .badge')).toHaveText('Paused', { timeout: 60_000 });
        await until('the definition is suspended at generation 3', 180_000, () => {
            const d = def();
            if (d.spec.suspend !== true) return 'spec.suspend is not true';
            if (d.metadata.generation !== 3 || d.status?.observedGeneration !== 3)
                return `generation ${d.metadata.generation}, observed ${d.status?.observedGeneration}`;
            const r = cond(d, 'Ready');
            return r?.status === 'False' && r.reason === 'Suspended' ? '' : `Ready ${r?.status}/${r?.reason}`;
        });
        await openPlayground(page);
        await expect(option(page)).toBeDisabled();
        await expect(option(page)).toContainText('Paused');
        const refused = await say(request, NAME);
        expect(refused.status).toBe(409);
        expect(refused.body.error?.code).toBe('not_ready');
        expect(refused.body.error?.message).toContain(`${NAME} is not Ready (Paused`);
        expect(refused.body.error?.message).toContain('Messages are sent once it is.');
        await done();
    });

    test('07 resume: the builder resumes the agent and the Playground answers again', async ({ page, request }) => {
        const done = await watch(page);
        await openAgent(page);
        await page.getByRole('button', { name: 'Resume', exact: true }).click();
        await expect(page.locator('.ph .badge')).not.toHaveText('Paused', { timeout: 60_000 });
        // a resume inside two minutes of the last creation of the runtime agent waits for them, so the time here is long
        // while it waits the badge may say Pending, never Failed (the key is cut on purpose until the agent is made again)
        const badge = page.locator('.ph .badge');
        const end = Date.now() + 420_000;
        for (;;) {
            const word = (await badge.textContent())?.trim();
            expect(word, 'the badge while the resume waits').not.toBe('Failed');
            if (word === 'Ready') break;
            if (Date.now() > end) throw new Error(`the badge is still ${word} after 420 s`);
            await sleep(1000);
        }
        await until('the definition is Ready at generation 4, not suspended', 120_000, () => {
            const d = def();
            if (d.spec.suspend === true) return 'spec.suspend is still true';
            return readyAt(4)();
        });
        await until('the AgentAccess is still Ready after Pause and Resume', 120_000, ruleReady);
        await untilAnswers(request, 300_000);
        let offered = false;
        for (let i = 0; i < 20 && !offered; i++) {
            await openPlayground(page);
            offered = await option(page).isEnabled();
            if (!offered) await sleep(6000);
        }
        expect(offered, 'the Playground offers the agent after the resume').toBe(true);
        await page.locator('#pg-agent').selectOption(NAME);
        await ask(page, 'Say hello again');
        await done();
    });
});
