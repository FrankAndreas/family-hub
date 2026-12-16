import { defineConfig, devices } from '@playwright/test';
import path from 'node:path';
import { OUTBOX, PYTHON as python } from './tests/helpers';

// The tests start their own backend (fresh SQLite database, Admin PIN 1111) and frontend on ports of their own, so a
// dev server on 8000/5173 and its data are never touched. E2E_PYTHON: the Python with the backend's packages.
// E2E_BACKEND=go tests the Go backend (backend-go/) instead of the Python one: its runtime image (E2E_IMAGE, built from
// backend-go/Dockerfile unless given) runs as the host user, with the data folder mounted. Its port is published on
// 127.0.0.1 alone: the Admin PIN is known, so nobody else on the network may reach it.
export const BACKEND = 'http://localhost:8110';
export const FRONTEND = 'http://localhost:3110';
const PLANNER = 'http://127.0.0.1:8111';
const data = path.resolve(__dirname, '.tmp');
const chosen = process.env.E2E_BACKEND || 'python';
if (!['python', 'go'].includes(chosen)) throw new Error(`E2E_BACKEND is "${chosen}", not python or go`);
const photos = chosen === 'go' ? path.resolve(__dirname, 'photos') : `${data}/photos`;

const backendEnv: Record<string, string> = {
    DATABASE_URL: `sqlite:///${data}/e2e.db`,
    DATA_DIR: data,
    INITIAL_ADMIN_PIN: '1111',
    DEFAULT_LANGUAGE: 'en',
    // Plain http in the tests: a Secure cookie would never come back
    COOKIE_INSECURE: '1',
    // "Forgot PIN" on, with the mails written to a file the tests read instead of sent (never on the NAS)
    RESEND_API_KEY: 'test',
    MAIL_FROM: 'hub@example.org',
    HUB_PUBLIC_URL: FRONTEND,
    MAIL_OUTBOX: OUTBOX,
    // The wall's photos (serve.py puts two there; for Go the same two are in e2e/photos) and a fake planner (serve.py
    // runs it; for Go fake-planner.mjs)
    PHOTO_DIR: photos,
    PLANNER_URL: PLANNER,
};

const fresh = `rm -rf "${data}" && mkdir -p "${data}"`;
const pythonBackend = {
    command: `${fresh} && "${python}" ../e2e/serve.py`,
    cwd: path.resolve(__dirname, '..', 'backend'),
    url: `${BACKEND}/health`,
    env: backendEnv,
    reuseExistingServer: false,
    timeout: 60_000,
};

const container = 'hub-e2e-backend-go';
const image = process.env.E2E_IMAGE || 'family-hub-backend-go:e2e';
const build = process.env.E2E_IMAGE ? '' : `docker build -q -t ${image} "${path.resolve(__dirname, '..', 'backend-go')}" >/dev/null && `;
// The container has no time zone of its own: the wall's "today" must be the browser's and the planner's
const goEnv: Record<string, string> = {
    ...backendEnv, PLANNER_URL: 'http://host.docker.internal:8111', TZ: process.env.TZ || Intl.DateTimeFormat().resolvedOptions().timeZone,
};
const goBackend = {
    // exec: Playwright's SIGTERM reaches docker run, which stops the container (--rm removes it); a container left over
    // from an aborted run is removed first
    command: `docker rm -f ${container} >/dev/null 2>&1; ${fresh} && ${build}`
        + `exec docker run --rm --name ${container} -p 127.0.0.1:8110:8000 --user "$(id -u):$(id -g)" `
        // This machine as Docker's default network sees it, where the planner listens too. And no request may leave it
        + '--add-host host.docker.internal:host-gateway --add-host api.open-meteo.com:127.0.0.1 --add-host api.resend.com:127.0.0.1 '
        + `-v "${data}:${data}" -v "${photos}:${photos}:ro" `
        + Object.keys(goEnv).map(name => `-e ${name} `).join('')
        + image,
    cwd: __dirname,
    url: `${BACKEND}/health`,
    env: goEnv,
    reuseExistingServer: false,
    gracefulShutdown: { signal: 'SIGTERM' as const, timeout: 10_000 },
    // A first build of the image takes minutes
    timeout: process.env.E2E_IMAGE ? 60_000 : 900_000,
};
const planner = {
    command: "ALSO_AT=$(docker network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}') exec node fake-planner.mjs",
    cwd: __dirname,
    url: `${PLANNER}/health`,
    reuseExistingServer: false,
    timeout: 30_000,
};

export default defineConfig({
    testDir: './tests',
    // One backend and database for all tests, four at a time: each test makes its own people and apps (uniqueName)
    // and never changes the Admin, whom they all share
    workers: 4,
    fullyParallel: true,
    retries: process.env.CI ? 1 : 0,
    reporter: process.env.CI ? [['list'], ['html', { open: 'never' }]] : 'list',
    use: {
        baseURL: FRONTEND,
        // The tests find elements by their English texts
        locale: 'en-US',
        trace: 'retain-on-failure',
        screenshot: 'only-on-failure',
    },
    projects: [
        { name: 'tablet', use: { ...devices['Desktop Chrome'], viewport: { width: 1180, height: 820 } } },
        { name: 'phone', use: { ...devices['Pixel 7'] }, testMatch: /phone\.spec\.ts/ },
    ],
    webServer: [
        ...(chosen === 'go' ? [planner, goBackend] : [pythonBackend]),
        {
            // Vite forwards /api to the test backend, so the login cookie is the page's own (as with nginx)
            // theme:copy as predev does: the page loads /theme-init.js first
            command: 'npm run theme:copy && npx vite --port 3110 --strictPort',
            cwd: path.resolve(__dirname, '..', 'frontend'),
            url: FRONTEND,
            env: { API_PROXY: BACKEND },
            reuseExistingServer: false,
            timeout: 60_000,
        },
    ],
});
