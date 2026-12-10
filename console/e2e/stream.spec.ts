import { expect, test, type Page } from '@playwright/test';

// The streamed Playground turn (ADR 0007 Amendment 3), against the Go binary in demo mode with CONSOLE_PLAYGROUND_STREAM=1 (second web server of
// playwright.config.ts). The demo console streams invented steps, marked as demo data. Nothing here proves a cluster.

test.use({ baseURL: 'http://127.0.0.1:18081' });

async function open(page: Page) {
    await page.goto('/');
    await page.getByLabel('Console token').fill('demo-token');
    await page.getByRole('button', { name: 'Sign in' }).click();
    const menu = page.getByRole('button', { name: 'Open navigation' });
    if (await menu.isVisible()) await menu.click();
    await page.locator('nav[aria-label="Main"] a[href="/agents"]').first().click();
    if (await menu.isVisible()) await menu.click();
    await page.locator('nav[aria-label="Main"] a[href="/agents/playground"]').first().click();
    await page.locator('#pg-agent').selectOption('researcher');
}

test('a streamed turn shows its steps before the answer, then the same answer as a plain turn', async ({ page }) => {
    await open(page);
    const log = page.getByTestId('pg-log');
    await page.getByLabel('Message').fill('check lodash');
    await page.getByLabel('Message').press('Enter');
    // steps first: a model call and a tool, while the agent is still working
    await expect(log.getByText('Model call 1')).toBeVisible();
    await expect(log.getByText(/^Tool osv_query_vulnerability: (running|done)$/)).toBeVisible();
    await expect(log.getByTestId('pg-answer')).toHaveCount(0);
    await expect(log.getByTestId('pg-waiting')).toContainText('researcher is working');
    // the steps list is not a live region; the one summary is
    await expect(log.getByTestId('pg-live')).toHaveAttribute('aria-live', 'off');
    // then the answer, rendered as today, with the tool rows collapsed
    await expect(log.getByTestId('pg-answer')).toContainText('lodash 4.17.20 has 3 known vulnerabilities', {
        timeout: 15_000,
    });
    await expect(log).toContainText('Demo data');
    await expect(log.getByText('Model call 1')).toHaveCount(0);
    const tools = log.locator('details.pg-tools');
    await expect(tools).not.toHaveAttribute('open', '');
    await tools.getByText('2 tool calls').click();
    await expect(log.locator('[data-tool="osv_query_vulnerability"]')).toBeVisible();
    await expect(log).toContainText('tokens in');
});

test('Stop ends the turn and a refusal before the stream keeps the text', async ({ page }) => {
    await open(page);
    const box = page.getByLabel('Message');
    await box.fill('demo:budget');
    await box.press('Enter');
    await expect(page.getByRole('alert')).toContainText('over its budget or its rate limit');
    await expect(box).toHaveValue('demo:budget');
    // Stop after a step: the steps stay and the text is not put back
    await box.fill('a long one');
    await box.press('Enter');
    await expect(page.getByTestId('pg-log').getByText('Model call 1')).toBeVisible();
    await page.getByRole('button', { name: 'Stop' }).click();
    await expect(page.getByText('Stopped', { exact: true })).toBeVisible();
    await expect(box).toHaveValue('');
    await expect(page.getByTestId('pg-log').getByText('Model call 1')).toBeVisible();
});

test('a broken stream keeps the steps and says the agent may have acted', async ({ page }) => {
    await open(page);
    const box = page.getByLabel('Message');
    await box.fill('demo:broken');
    await box.press('Enter');
    const alert = page.getByRole('alert');
    await expect(alert).toContainText('may have acted');
    await expect(box).toHaveValue('');
    await expect(page.getByTestId('pg-log').getByText('Model call 1')).toBeVisible();
});

test('the turn falls back to the plain answer when the demo cannot stream it', async ({ page }) => {
    await open(page);
    await page.getByLabel('Message').fill('demo:nostream');
    await page.getByLabel('Message').press('Enter');
    await expect(page.getByTestId('pg-answer')).toContainText('Demo data', { timeout: 15_000 });
});
