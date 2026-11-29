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
