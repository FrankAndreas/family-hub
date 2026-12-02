import AxeBuilder from '@axe-core/playwright';
import { expect, test, type Page } from '@playwright/test';
import { ADMIN_PIN, logIn } from './helpers';

// The wall (spec 2026-12-02 wall view): no login, a rotation of clock & weather and photos (no planner in the tests),
// a tap holds, night is black. Its settings are the family's one row, so these tests run one after another
test.describe.configure({ mode: 'serial' });

const BASE = {
    latitude: null, longitude: null, calendar_seconds: 30, clock_seconds: 5, photo_seconds: 5, photos_per_round: 1,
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

test.afterAll(async ({ browser }) => {
    const page = await browser.newPage();
    await wallSettings(page);
    await page.close();
});

test('rotates from the clock to a photo, without a login', async ({ page }) => {
    await wallSettings(page);
    await page.goto('/wall');
    const wall = page.getByRole('main', { name: 'Wall' });
    await expect(wall.getByText(TIME)).toBeVisible();
    await expect(wall.locator('img')).toBeVisible({ timeout: 10_000 });
    expect(await wall.locator('img').evaluate((img: HTMLImageElement) => img.naturalWidth)).toBe(800);
});

test('a tap holds the screen', async ({ page }) => {
    await wallSettings(page);
    await page.goto('/wall');
    const wall = page.getByRole('main', { name: 'Wall' });
    await expect(wall.locator('img')).toBeVisible({ timeout: 10_000 });
    await wall.click();
    // Longer than a screen's 5 s, checked all along (an assertion that retries would wait for the next round's photo)
    for (let i = 0; i < 14; i++) {
        await page.waitForTimeout(500);
        expect(await wall.locator('img').count(), `after ${(i + 1) / 2} s`).toBe(1);
    }
});

test('black at night, a tap wakes it', async ({ page }) => {
    await wallSettings(page, { night_from: '00:00', night_to: '23:59', night_style: 'black' });
    await page.goto('/wall');
    const wall = page.getByRole('main', { name: 'Wall' });
    await expect(wall).toBeVisible();
    await expect(wall.getByText(TIME)).toHaveCount(0);
    await wall.click();
    await expect(wall.getByText(TIME)).toBeVisible();
});

test('no accessibility violations on the wall', async ({ page }) => {
    await wallSettings(page);
    await page.goto('/wall');
    await expect(page.getByRole('main', { name: 'Wall' }).getByText(TIME)).toBeVisible();
    const { violations } = await new AxeBuilder({ page })
        .withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice'])
        .analyze();
    expect(violations.map(v => `${v.id}: ${v.nodes.map(n => n.target.join(' ')).join(', ')}`)).toEqual([]);
});
