import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page } from '@playwright/test';
import { ADMIN_PIN, logIn } from './helpers';

// The wall (spec 2026-12-02 wall view): no login, a rotation of calendar, chores and menu (fake-planner.mjs), clock and photos,
// a tap holds, night is black. Its settings are the family's one row, so these tests run one after another
test.describe.configure({ mode: 'serial' });

const BASE = {
    latitude: null, longitude: null, calendar_seconds: 5, today_seconds: 5, clock_seconds: 5, photo_seconds: 5, photos_per_round: 1,
    hold_minutes: 1, night_from: null, night_to: null, night_style: 'dim', theme: 'aurora',
};

async function wallSettings(page: Page, change: Partial<typeof BASE> = {}) {
    await logIn(page, 'Admin', ADMIN_PIN);
    const answer = await page.request.put('/api/wall/settings', {
        data: { ...BASE, ...change }, headers: { 'X-Requested-With': 'hub' },
    });
    expect(answer.ok()).toBe(true);
    await page.context().clearCookies();
}

const TIME = /^\d\d:\d\d$/;
const hhmm = (moment: Date) => `${String(moment.getHours()).padStart(2, '0')}:${String(moment.getMinutes()).padStart(2, '0')}`;

test.afterAll(async ({ browser }) => {
    const page = await browser.newPage();
    await wallSettings(page);
    await page.close();
});

test('rotates from the calendar to the chores and the menu, the clock and a photo, without a login', async ({ page }) => {
    await wallSettings(page);
    await page.goto('/wall');
    const wall = page.getByRole('main', { name: 'Wall' });
    await expect(wall.getByRole('heading', { name: /^Today · / })).toBeVisible();
    await expect(wall.getByRole('heading', { name: 'Chores today' })).toBeVisible({ timeout: 8_000 });
    await expect(wall.getByRole('heading')).toHaveCount(0, { timeout: 8_000 });
    await expect(wall.getByText(TIME)).toBeVisible();
    await expect(wall.locator('img')).toBeVisible({ timeout: 10_000 });
    expect(await wall.locator('img').evaluate((img: HTMLImageElement) => img.naturalWidth)).toBe(800);
});

test('a tap holds the screen', async ({ page }) => {
    await wallSettings(page);
    await page.goto('/wall');
    const wall = page.getByRole('main', { name: 'Wall' });
    await expect(wall.locator('img')).toBeVisible({ timeout: 20_000 });
    await wall.click();
    // Longer than a screen's 5 s, checked all along (an assertion that retries would wait for the next round's photo)
    for (let i = 0; i < 14; i++) {
        await page.waitForTimeout(500);
        expect(await wall.locator('img').count(), `after ${(i + 1) / 2} s`).toBe(1);
    }
});

test('black at night, a tap wakes it', async ({ page }) => {
    // An hour either side of now: night at any time of day (a window across midnight included)
    const now = Date.now();
    await wallSettings(page, { night_from: hhmm(new Date(now - 3_600_000)), night_to: hhmm(new Date(now + 3_600_000)), night_style: 'black' });
    await page.goto('/wall');
    const wall = page.getByRole('main', { name: 'Wall' });
    await expect(wall).toBeVisible();
    await expect(wall.getByText(TIME)).toHaveCount(0);
    await wall.click();
    // Awake: the rotation's first screen (the calendar, with its corner clock and event times)
    await expect(wall.getByText(TIME).first()).toBeVisible();
});

test('a long title is cut on one line, and a full day ends with "+ n more"', async ({ page }) => {
    await wallSettings(page, { calendar_seconds: 60 });
    await page.goto('/wall');
    const wall = page.getByRole('main', { name: 'Wall' });
    const title = wall.getByText(/^Elternabend in der Schule/);
    await expect(title).toBeVisible();
    const box = await title.evaluate(el => ({ cut: el.scrollWidth > el.clientWidth, lines: Math.round(el.getBoundingClientRect().height / parseFloat(getComputedStyle(el).lineHeight)) }));
    expect(box).toEqual({ cut: true, lines: 1 });
    // The end below the start, smaller
    const start = wall.getByText('18:00', { exact: true });
    const end = wall.getByText('–19:00', { exact: true });
    await expect(end).toBeVisible();
    const [startBox, endBox] = [await start.boundingBox(), await end.boundingBox()];
    expect(endBox!.y).toBeGreaterThan(startBox!.y + startBox!.height - 1);
    expect(endBox!.height).toBeLessThan(startBox!.height);
    await expect(wall.getByText('+ 4 more')).toBeVisible();
    await expect(wall.getByText(/^Termin \d$/)).toHaveCount(5);
});

test("today's chores with who has done all, and the menu of today and tomorrow", async ({ page }) => {
    await wallSettings(page, { today_seconds: 60 });
    await page.goto('/wall');
    const wall = page.getByRole('main', { name: 'Wall' });
    const chores = wall.locator('section', { has: page.getByRole('heading', { name: 'Chores today' }) });
    const menu = wall.locator('section', { has: page.getByRole('heading', { name: 'Menu' }) });
    // The calendar first: until its events are there, the rotation begins with the chores for a moment
    await expect(wall.getByRole('heading', { name: /^Today · / })).toBeVisible();
    await expect(chores).toBeVisible({ timeout: 8_000 });
    await expect(chores.getByRole('listitem')).toHaveCount(9);
    await expect(chores.getByRole('listitem').filter({ hasText: 'Mama' })).toContainText('all done');
    await expect(chores.getByRole('listitem').filter({ hasText: 'Max' })).toContainText('Abfall');
    // Lena's ten chores have the other seven lines
    await expect(chores.getByText('+ 3', { exact: true })).toBeVisible();
    const title = chores.getByText(/^Die ganze Küche/);
    expect(await title.evaluate(el => el.scrollWidth > el.clientWidth)).toBe(true);
    await expect(menu.getByRole('heading', { level: 3 })).toHaveText(['Today', 'Tomorrow']);
    await expect(menu.getByRole('listitem')).toHaveText([/Lunch\s*Resten/, /Dinner\s*Älplermagronen/, /Dinner\s*Gemüsesuppe/]);
    // All of it on the screen, which doesn't scroll
    for (const item of await wall.getByRole('listitem').all()) {
        const box = (await item.boundingBox())!;
        expect(box.y + box.height).toBeLessThanOrEqual(page.viewportSize()!.height);
    }
    const { violations } = await new AxeBuilder({ page })
        .withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice'])
        .analyze();
    expect(violations.map(v => `${v.id}: ${v.nodes.map(n => n.target.join(' ')).join(', ')}`)).toEqual([]);
});

test('the settings refuse a location that is no number', async ({ page }) => {
    await logIn(page, 'Admin', ADMIN_PIN);
    await page.getByRole('link', { name: 'Settings' }).click();
    const section = page.locator('section', { has: page.getByRole('heading', { name: 'Wall', exact: true }) });
    await section.getByLabel('Latitude').fill('abc');
    await section.getByLabel('Longitude').fill('8.54');
    await section.getByRole('button', { name: 'Save' }).click();
    await expect(section.getByRole('alert')).toHaveText(/as numbers/);
    await expect(section.getByRole('status')).toHaveCount(0);
});

test('no accessibility violations on the wall', async ({ page }) => {
    await wallSettings(page, { calendar_seconds: 60 });
    await page.goto('/wall');
    await expect(page.getByRole('main', { name: 'Wall' }).getByText('+ 4 more')).toBeVisible();
    const { violations } = await new AxeBuilder({ page })
        .withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice'])
        .analyze();
    expect(violations.map(v => `${v.id}: ${v.nodes.map(n => n.target.join(' ')).join(', ')}`)).toEqual([]);
});
