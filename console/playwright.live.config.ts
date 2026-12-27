import { defineConfig, devices } from '@playwright/test';

// The live check of the agent builder and the Playground (hack/ci/console-builder-live.sh): Chromium against the REAL console of a cluster,
// reached by port-forward. No web server is started here and nothing is faked. CONSOLE_URL and CONSOLE_TOKEN come from the script.
// No trace and no video: a trace keeps what is typed into a field, and the sign-in field holds the console token.
const url = process.env.CONSOLE_URL;
if (!url) throw new Error('CONSOLE_URL is not set: run this through hack/ci/console-builder-live.sh');

export default defineConfig({
    testDir: './e2e-live',
    workers: 1,
    fullyParallel: false,
    retries: 0,
    timeout: 900_000, // one stage can wait for an agent to start, twice (a resume waits out the two minutes between two creations)
    reporter: [['list'], ['json']],
    use: { baseURL: url, trace: 'off', video: 'off', screenshot: 'only-on-failure' },
    projects: [{ name: 'chromium', use: { ...devices['Desktop Chrome'] } }],
});
