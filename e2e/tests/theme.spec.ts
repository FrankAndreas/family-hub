import { expect, test } from '@playwright/test';
import { ADMIN_PIN, logIn, newPerson, useTheme } from './helpers';

// Themes (design 2026-11-28): the page carries the person's theme from who is logged in; logged out, the default
const remembered = (page: import('@playwright/test').Page) => page.evaluate(() => localStorage.getItem('family-theme'));

test('the page applies the person theme, and the default after logout', async ({ page }) => {
    const html = page.locator('html');
    await page.goto('/');
    await expect(html).toHaveAttribute('data-theme', 'aurora');
    await page.evaluate(() => localStorage.removeItem('family-theme'));
    await logIn(page, 'Admin', ADMIN_PIN);
    await expect(html).toHaveAttribute('data-theme', 'aurora');
    // Applied (and remembered) from who is logged in, not only from the last page load
    await expect.poll(() => remembered(page)).toBe('aurora');
    // The theme's roles reach the page: glass cards with their blur (Settings always has cards; Start may have none)
    await page.getByRole('link', { name: 'Settings' }).click();
    await expect(page.getByRole('heading', { name: 'Settings', level: 1 })).toBeVisible();
    // Asked again until it holds: right after the click a card of the page being left may still be found, and a
    // removed element has no style (CI failure 2026-11-28)
    await expect.poll(() => page.locator('.glass-card').first().evaluate(e => getComputedStyle(e).backdropFilter)).toContain('blur');
    await page.evaluate(() => localStorage.setItem('family-theme', 'stale'));
    await page.getByRole('button', { name: 'Log out', exact: true }).click();
    await expect(page.getByRole('heading', { name: 'Who are you?' })).toBeVisible();
    await expect(html).toHaveAttribute('data-theme', 'aurora');
    await expect.poll(() => remembered(page)).toBe('aurora');
});

// The remembered theme is set before the page renders by a file the page loads first (no inline scripts allowed)
test('the page loads theme-init.js', async ({ request }) => {
    const response = await request.get('/theme-init.js');
    expect(response.status()).toBe(200);
    expect(response.headers()['content-type']).toContain('javascript');
    expect(await response.text()).toContain('family-theme');
});

// The theme's base and component styles sit in Tailwind's layers, so an app's utilities win over them
test('utilities override the theme components', async ({ page }) => {
    await page.goto('/');
    const person = page.getByRole('button', { name: 'Admin', exact: true });
    const background = () => person.evaluate(e => getComputedStyle(e).backgroundColor);
    const before = await background();
    await person.hover();
    await expect.poll(background).not.toBe(before);
});

// The inactive page link is quieter than the active one and lights up on hover
test('the navigation shows which link is active and where the pointer is', async ({ page }) => {
    await logIn(page, 'Admin', ADMIN_PIN);
    const color = (name: string) => page.getByRole('link', { name, exact: true }).evaluate(e => getComputedStyle(e).color);
    const active = await color('Start');
    const inactive = await color('Settings');
    expect(inactive).not.toBe(active);
    await page.getByRole('link', { name: 'Settings', exact: true }).hover();
    await expect.poll(() => color('Settings')).toBe(active);
});

// The light themes' rounded font ships in the package and loads from the page's own origin
test('the light themes load their font', async ({ page }) => {
    const name = await newPerson(page, 'Fonta');
    await logIn(page, name, '4826');
    await useTheme(page, 'pastel');
    await expect.poll(() => page.evaluate(() => document.fonts.load('16px Nunito').then(f => f.length))).toBeGreaterThan(0);
    expect(await page.evaluate(() => getComputedStyle(document.body).fontFamily)).toMatch(/^"?Nunito/);
});

// The phone's browser bar follows the theme, from the first paint on (theme-init) and on a change (applyTheme)
test('the browser bar takes the theme colour', async ({ page }) => {
    const name = await newPerson(page, 'Bara');
    await logIn(page, name, '4826');
    const bar = page.locator('meta[name="theme-color"]');
    await expect(bar).toHaveAttribute('content', '#0f172a');
    await useTheme(page, 'pastel');
    await expect(bar).toHaveAttribute('content', '#fbf7f1');
});

// A person picks their look in Settings: it applies at once, holds after a reload from the first paint (theme-init),
// and the login screen after them is the default again (a shared iPad)
test('a person picks a theme in Settings', async ({ page }) => {
    const name = await newPerson(page, 'Pia');
    await logIn(page, name, '4826');
    const html = page.locator('html');
    await page.getByRole('link', { name: 'Settings' }).click();
    await page.getByLabel('Theme').selectOption({ label: 'Pastel' });
    await expect(html).toHaveAttribute('data-theme', 'pastel');
    await page.reload({ waitUntil: 'domcontentloaded' });
    expect(await html.getAttribute('data-theme')).toBe('pastel');
    await expect(page.getByLabel('Theme')).toHaveValue('pastel');
    await page.getByRole('button', { name: 'Log out', exact: true }).click();
    await expect(page.getByRole('heading', { name: 'Who are you?' })).toBeVisible();
    await expect(html).toHaveAttribute('data-theme', 'aurora');
    await expect.poll(() => remembered(page)).toBe('aurora');
});

// On a white card a 1px border changing colour is hard to see: a focused field also gets a ring (review 2026-11-29)
test('a focused field shows a ring in the light themes', async ({ page }) => {
    const name = await newPerson(page, 'Fia');
    await logIn(page, name, '4826');
    await useTheme(page, 'light');
    await page.getByRole('link', { name: 'Settings' }).click();
    const field = page.getByLabel('Current PIN', { exact: true });
    await field.focus();
    await expect.poll(() => field.evaluate(e => getComputedStyle(e).boxShadow)).toMatch(/rgb.*\dpx/);
});

// Contrast of a colour on what is behind it, as the browser paints it (translucent colours laid over the card)
async function contrastOn(locator: import('@playwright/test').Locator, prop: 'color' | 'borderTopColor') {
    return locator.evaluate((e, p) => {
        const parse = (c: string) => (c.match(/[\d.]+/g) ?? []).map(Number);
        const over = (f: number[], b: number[]) => { const a = f[3] ?? 1; return [0, 1, 2].map(i => f[i] * a + b[i] * (1 - a)); };
        const lum = (c: number[]) => { const l = c.map(v => { v /= 255; return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4; }); return 0.2126 * l[0] + 0.7152 * l[1] + 0.0722 * l[2]; };
        // The first opaque background up the tree, then each translucent one laid over it, down to the element
        const chain: number[][] = [];
        for (let n: Element | null = e; n; n = n.parentElement) chain.push(parse(getComputedStyle(n).backgroundColor));
        let ground = [255, 255, 255];
        for (const c of chain.reverse()) if ((c[3] ?? 1) > 0) ground = over(c, ground);
        const fg = over(parse(getComputedStyle(e)[p]), ground);
        const [x, y] = [lum(fg), lum(ground)].sort((m, n) => n - m);
        return (x + 0.05) / (y + 0.05);
    }, prop);
}

for (const theme of ['light', 'pastel']) {
    // A disabled main button (Change PIN before anything is typed) stays readable: it is greyed, not faded away
    test(`a disabled main button is readable (${theme})`, async ({ page }) => {
        const name = await newPerson(page, 'Dia');
        await logIn(page, name, '4826');
        await useTheme(page, theme);
        await page.getByRole('link', { name: 'Settings' }).click();
        const button = page.getByRole('button', { name: 'Change PIN' });
        await expect(button).toBeDisabled();
        expect(await contrastOn(button, 'color')).toBeGreaterThanOrEqual(4.5);
    });

    // A secondary button is a button: its outline reaches 3:1 on the card
    test(`secondary buttons have a visible outline (${theme})`, async ({ page }) => {
        await page.route('**/api/me', async route => {
            if (route.request().method() !== 'GET') return route.fallback();
            const response = await route.fetch();
            await route.fulfill({ response, json: { ...(await response.json()), theme } });
        });
        await logIn(page, 'Admin', ADMIN_PIN);
        await page.getByRole('link', { name: 'Settings' }).click();
        const add = page.getByRole('button', { name: '+ Add person' });
        await expect(add).toBeVisible();
        expect(await contrastOn(add, 'borderTopColor')).toBeGreaterThanOrEqual(3);
    });
}

// The browser bar has the theme's colour from the first paint, not only once the hub said who is logged in
test('the browser bar has the remembered theme at once', async ({ page }) => {
    const name = await newPerson(page, 'Bea');
    await logIn(page, name, '4826');
    await useTheme(page, 'pastel');
    let release = () => {};
    const held = new Promise<void>(resolve => { release = resolve; });
    await page.route('**/api/me', async route => { await held; await route.fallback(); });
    try {
        await page.reload({ waitUntil: 'domcontentloaded' });
        await expect(page.locator('meta[name="theme-color"]')).toHaveAttribute('content', '#fbf7f1');
    } finally {
        release();
    }
});

// Two picks in a row: the page ends with the second, even when the first one's answer comes later
test('two quick theme picks end with the second', async ({ page }) => {
    const name = await newPerson(page, 'Qui');
    await logIn(page, name, '4826');
    await page.getByRole('link', { name: 'Settings' }).click();
    let first = true;
    await page.route('**/api/me', async route => {
        if (route.request().method() === 'PATCH' && first) { first = false; await new Promise(r => setTimeout(r, 800)); }
        await route.fallback();
    });
    const select = page.getByLabel('Theme');
    // Both saves answered, then the page's own reload of who is logged in
    const settled = new Promise<void>(resolve => {
        let answered = 0;
        page.on('response', r => {
            if (!r.url().endsWith('/api/me')) return;
            if (r.request().method() === 'PATCH') answered += 1;
            else if (answered === 2) resolve();
        });
    });
    await select.selectOption({ label: 'Pastel' });
    await select.selectOption({ label: 'Light' });
    await settled;
    await expect(page.locator('html')).toHaveAttribute('data-theme', 'light');
    await expect(select).toHaveValue('light');
});

// A person's own colour (design 2026-11-29): picked in Settings, saved once after the picker stops, reset via the API
const COLOUR = (page: import('@playwright/test').Page) => page.getByLabel('My colour');
const patchesOfMe = (page: import('@playwright/test').Page) => {
    const bodies: unknown[] = [];
    page.on('request', r => { if (r.method() === 'PATCH' && r.url().endsWith('/api/me')) bodies.push(r.postDataJSON()); });
    return bodies;
};

test('a person picks their colour in Settings', async ({ page }) => {
    const name = await newPerson(page, 'Cora');
    await logIn(page, name, '4826');
    await page.getByRole('link', { name: 'Settings' }).click();
    const patches = patchesOfMe(page);
    // Dragging: several changes in a row are one save, with the last colour
    for (const colour of ['#110000', '#ff0000', '#ff8800']) await COLOUR(page).fill(colour);
    await expect.poll(() => patches.length, { timeout: 2000 }).toBe(1);
    await page.waitForTimeout(1000);
    expect(patches).toEqual([{ color: '#ff8800' }]);
    await page.reload();
    await page.getByRole('link', { name: 'Settings' }).click();
    await expect(COLOUR(page)).toHaveValue('#ff8800');
    const reset = await page.request.patch('/api/me', { data: { color: null }, headers: { 'X-Requested-With': 'hub' } });
    expect(reset.ok()).toBe(true);
});

test('a person without a colour sees the default', async ({ page }) => {
    const name = await newPerson(page, 'Dora');
    await logIn(page, name, '4826');
    await page.getByRole('link', { name: 'Settings' }).click();
    const patches = patchesOfMe(page);
    await expect(COLOUR(page)).toHaveValue('#64748b');
    await page.waitForTimeout(1000);
    expect(patches).toEqual([]);
});

test('a failed colour save shows the hub\'s colour', async ({ page }) => {
    const name = await newPerson(page, 'Fela');
    await logIn(page, name, '4826');
    await page.getByRole('link', { name: 'Settings' }).click();
    await page.route('**/api/me', async route => {
        if (route.request().method() === 'PATCH') return route.fulfill({ status: 500, json: { detail: 'boom' } });
        await route.fallback();
    });
    await COLOUR(page).fill('#00aa00');
    await expect(page.getByRole('alert')).toBeVisible();
    await expect(COLOUR(page)).toHaveValue('#64748b');
});

// Two saves while the first is still in flight: the hub ends with the second, and the input never goes back
test('two colour saves end with the second', async ({ page }) => {
    const name = await newPerson(page, 'Sera');
    await logIn(page, name, '4826');
    await page.getByRole('link', { name: 'Settings' }).click();
    const patches = patchesOfMe(page);
    let first = true;
    await page.route('**/api/me', async route => {
        if (route.request().method() === 'PATCH' && first) { first = false; await new Promise(r => setTimeout(r, 1500)); }
        await route.fallback();
    });
    await COLOUR(page).fill('#111111');
    await expect.poll(() => patches.length, { timeout: 2000 }).toBe(1);
    await COLOUR(page).fill('#222222');
    // Never back on the first colour while the first save's answer arrives
    const seen: string[] = [];
    for (let i = 0; i < 25; i++) { seen.push(await COLOUR(page).inputValue()); await page.waitForTimeout(100); }
    expect(seen).not.toContain('#111111');
    await expect.poll(() => patches.length, { timeout: 5000 }).toBe(2);
    await expect(COLOUR(page)).toHaveValue('#222222');
    expect(patches.at(-1)).toEqual({ color: '#222222' });
    await page.reload();
    await page.getByRole('link', { name: 'Settings' }).click();
    await expect(COLOUR(page)).toHaveValue('#222222');
});
