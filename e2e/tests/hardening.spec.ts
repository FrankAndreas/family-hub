import { expect, test, type Page } from '@playwright/test';
import { ADMIN_PIN, lastLink, logIn, uniqueName } from './helpers';

async function addParent(page: Page, name: string, pin: string) {
    await page.getByRole('link', { name: 'Settings' }).click();
    await page.getByRole('button', { name: '+ Add person' }).click();
    await page.getByLabel('Name', { exact: true }).fill(name);
    await page.getByRole('combobox', { name: /^Role/ }).selectOption('PARENT');
    await page.getByLabel('PIN of the person', { exact: true }).fill(pin);
    // A new parent is asked about: only they change their details afterwards
    page.once('dialog', dialog => void dialog.accept());
    await page.getByRole('button', { name: 'Save person' }).click();
    await expect(page.getByRole('listitem').filter({ hasText: name })).toContainText('Parent');
}

async function logOut(page: Page) {
    await page.getByRole('button', { name: 'Log out', exact: true }).click();
    await expect(page.getByRole('heading', { name: 'Who are you?' })).toBeVisible();
}

// A parent gives themselves an e-mail address (with their PIN), forgets the PIN and sets a new one through the mail
test('forgot PIN by e-mail', async ({ page }) => {
    const mia = uniqueName('Mia');
    const email = `${mia.toLowerCase()}@example.org`;
    await logIn(page, 'Admin', ADMIN_PIN);
    await addParent(page, mia, '3579');
    await logOut(page);

    await logIn(page, mia, '3579');
    await page.getByRole('link', { name: 'Settings' }).click();
    await page.getByRole('button', { name: `Edit ${mia}` }).click();
    await page.getByLabel('E-mail', { exact: true }).fill(email);
    await page.getByLabel('Your current PIN (to change your e-mail address)').fill('3579');
    await page.getByRole('button', { name: 'Save person' }).click();
    await expect(page.getByRole('listitem').filter({ hasText: mia })).toContainText(`${email} (waiting for confirmation)`);
    // The address counts once the link mailed to it is opened
    await page.goto(lastLink(email, 'confirm-email'));
    await expect(page.getByRole('status')).toHaveText('Address confirmed. It counts from now on.');
    await page.getByRole('link', { name: 'To the family hub' }).click();
    await logOut(page);

    await page.getByRole('button', { name: mia, exact: true }).click();
    await page.getByRole('button', { name: 'Forgot PIN?' }).click();
    await expect(page.getByRole('status')).toHaveText('If an e-mail address is registered, a link is on its way.');

    await page.goto(lastLink(email, 'reset-pin'));
    await page.getByLabel('New PIN', { exact: true }).fill('2222');
    await page.getByLabel('New PIN again', { exact: true }).fill('2222');
    await page.getByRole('button', { name: 'Set PIN' }).click();
    await page.getByRole('link', { name: 'To the login' }).click();
    await logIn(page, mia, '2222');
});

// Giving up one's own parent role takes one's PIN: a browser left logged in isn't enough (hub hardening 2026-12-17)
test('giving up the own parent role asks for the PIN', async ({ page }) => {
    const eva = uniqueName('Eva');
    await logIn(page, 'Admin', ADMIN_PIN);
    await addParent(page, eva, '2468');
    await logOut(page);

    await logIn(page, eva, '2468');
    await page.getByRole('link', { name: 'Settings' }).click();
    await page.getByRole('button', { name: `Edit ${eva}` }).click();
    const pin = page.getByLabel('Your current PIN (to give up your parent role)');
    await expect(pin).toHaveCount(0);
    await page.getByRole('combobox', { name: /^Role/ }).selectOption('CHILD');
    await pin.fill('0000');
    await page.getByRole('button', { name: 'Save person' }).click();
    await expect(page.getByRole('alert')).toHaveText("The current PIN isn't right.");
    await pin.fill('2468');
    await page.getByRole('button', { name: 'Save person' }).click();
    await expect(page.getByRole('button', { name: 'Save person' })).toHaveCount(0);
    expect((await (await page.request.get('/api/me')).json()).role).toBe('CHILD');
});

// Deactivating oneself ends every login and only another parent undoes it: it takes one's PIN too
test('deactivating oneself asks for the PIN', async ({ page }) => {
    const ole = uniqueName('Ole');
    await logIn(page, 'Admin', ADMIN_PIN);
    await addParent(page, ole, '1470');
    await logOut(page);

    await logIn(page, ole, '1470');
    await page.getByRole('link', { name: 'Settings' }).click();
    await page.getByRole('button', { name: `Edit ${ole}` }).click();
    const pin = page.getByLabel('Your current PIN (to deactivate yourself)');
    await expect(pin).toHaveCount(0);
    await page.getByRole('checkbox', { name: 'Active', exact: true }).uncheck();
    await pin.fill('0000');
    await page.getByRole('button', { name: 'Save person' }).click();
    await expect(page.getByRole('alert')).toHaveText("The current PIN isn't right.");
    await pin.fill('1470');
    await page.getByRole('button', { name: 'Save person' }).click();
    await expect.poll(async () => (await page.request.get('/api/me')).status()).toBe(401);
});

// Each parent changes only themselves and the children
test('other parents are read-only', async ({ page }) => {
    const ben = uniqueName('Ben');
    await logIn(page, 'Admin', ADMIN_PIN);
    await addParent(page, ben, '4680');
    await expect(page.getByRole('button', { name: `Edit ${ben}` })).toHaveCount(0);
    await expect(page.getByRole('listitem').filter({ hasText: ben })).toContainText('changes their own details');
    await expect(page.getByRole('button', { name: 'Edit Admin' })).toBeVisible();
});

// An app's "Log out" goes to /logout?next=<app>: the login ends, and the next login goes back to the app
test('logout with next', async ({ page, baseURL }) => {
    const app = uniqueName('Back');
    await logIn(page, 'Admin', ADMIN_PIN);
    await page.getByRole('link', { name: 'Settings' }).click();
    await page.getByRole('button', { name: '+ Add app' }).click();
    await page.getByLabel('App name', { exact: true }).fill(app);
    await page.getByLabel('Address at home', { exact: true }).fill(`${baseURL}/`);
    await page.getByRole('button', { name: 'Save app' }).click();
    await expect(page.getByRole('listitem').filter({ hasText: app })).toBeVisible();

    await page.goto(`/logout?next=${encodeURIComponent(`${baseURL}/settings`)}`);
    await expect(page.getByRole('heading', { name: 'Who are you?' })).toBeVisible();
    await page.getByRole('button', { name: 'Admin', exact: true }).click();
    await page.getByLabel('PIN', { exact: true }).fill(ADMIN_PIN);
    await expect(page).toHaveURL(`${baseURL}/settings`);
});

// App integration review 2026-11-07: an app sends a person who is still logged in through the hub (to renew a login in
// its last week): back they go at once, without the start page; an address that isn't an app's is dropped
test('logged in already: straight back to the app', async ({ page, baseURL }) => {
    const app = uniqueName('Renew');
    await logIn(page, 'Admin', ADMIN_PIN);
    await page.getByRole('link', { name: 'Settings' }).click();
    await page.getByRole('button', { name: '+ Add app' }).click();
    await page.getByLabel('App name', { exact: true }).fill(app);
    await page.getByLabel('Address at home', { exact: true }).fill(`${baseURL}/`);
    await page.getByRole('button', { name: 'Save app' }).click();
    await expect(page.getByRole('listitem').filter({ hasText: app })).toBeVisible();

    await page.goto(`/?next=${encodeURIComponent(`${baseURL}/settings`)}`);
    await expect(page).toHaveURL(`${baseURL}/settings`);
    await page.goto('/?next=https://evil.example.com/');
    await expect(page.getByRole('heading', { name: 'Hello Admin' })).toBeVisible();
    await expect(page).toHaveURL(`${baseURL}/`);
});

// Security review 2026-10-30, finding 7: who-is-logged-in, asked as the logout page opens, may answer after the logout;
// it must not bring the person back
test('a late answer doesn\'t undo the logout', async ({ page }) => {
    await logIn(page, 'Admin', ADMIN_PIN);
    // The server answers "who is logged in" before the logout reaches it, and the answer arrives only after it
    await page.route('**/api/logout', async route => {
        await new Promise(resolve => setTimeout(resolve, 500));
        await route.continue();
    });
    await page.route('**/api/me', async route => {
        const response = await route.fetch();
        await new Promise(resolve => setTimeout(resolve, 1500));
        await route.fulfill({ response });
    });
    await page.goto('/logout');
    await expect(page.getByRole('heading', { name: 'Who are you?' })).toBeVisible();
    await page.waitForTimeout(2000);
    await expect(page.getByRole('heading', { name: 'Who are you?' })).toBeVisible();
});

// Security review 2026-10-30, finding 2: a child made a parent with a new PIN in one save gets both
test('promote a child and set the PIN in one save', async ({ page }) => {
    const kid = uniqueName('Kid');
    await logIn(page, 'Admin', ADMIN_PIN);
    await page.getByRole('link', { name: 'Settings' }).click();
    await page.getByRole('button', { name: '+ Add person' }).click();
    await page.getByLabel('Name', { exact: true }).fill(kid);
    await page.getByLabel('PIN of the person', { exact: true }).fill('1357');
    await page.getByRole('button', { name: 'Save person' }).click();
    await page.getByRole('button', { name: `Edit ${kid}` }).click();
    await page.getByRole('combobox', { name: /^Role/ }).selectOption('PARENT');
    await page.getByLabel('New PIN (empty: unchanged)', { exact: true }).fill('8642');
    // Making someone a parent asks first; "Cancel" saves nothing and keeps the form
    let asked = '';
    page.once('dialog', dialog => { asked = dialog.message(); void dialog.dismiss(); });
    await page.getByRole('button', { name: 'Save person' }).click();
    await expect.poll(() => asked).toContain(`${kid} becomes a parent`);
    await expect(page.getByRole('button', { name: 'Save person' })).toBeVisible();
    page.once('dialog', dialog => void dialog.accept());
    await page.getByRole('button', { name: 'Save person' }).click();
    await expect(page.getByRole('listitem').filter({ hasText: kid })).toContainText('Parent');
    await logOut(page);
    await logIn(page, kid, '8642');
});

// A parent can't untick another parent who used an app, delete it or change its key; while they never used it, they can
test("another parent's app: greyed out once they used it", async ({ page, browser }) => {
    const ida = uniqueName('Ida');
    const app = uniqueName('Kalender');
    await logIn(page, 'Admin', ADMIN_PIN);
    // No reload: the app form knows a person as soon as they are added
    await addParent(page, ida, '5791');
    await page.getByRole('button', { name: '+ Add app' }).click();
    await page.getByLabel('App name', { exact: true }).fill(app);
    await page.getByLabel('Address at home', { exact: true }).fill('https://kalender.local.example.ch');
    const key = page.getByLabel('App key', { exact: true });
    await key.fill(uniqueName('kalender').toLowerCase());
    const idaBox = page.getByRole('checkbox', { name: ida, exact: true });
    await idaBox.check();
    await page.getByRole('button', { name: 'Save app' }).click();

    // Never used: a wrong key can be corrected
    await expect(page.getByRole('button', { name: `Delete ${app}` })).toBeEnabled();
    await page.getByRole('button', { name: `Edit ${app}` }).click();
    await expect(idaBox).toBeEnabled();
    await expect(page.getByText('(never used)')).toBeVisible();
    const fixed = uniqueName('planner').toLowerCase();
    await key.fill(fixed);
    await page.getByRole('button', { name: 'Save app' }).click();

    // Ida opens the app: it asks the hub with her login
    const idaContext = await browser.newContext();
    const idaPage = await idaContext.newPage();
    await logIn(idaPage, ida, '5791');
    expect((await (await idaPage.request.get(`/api/session?app=${fixed}`)).json()).access).toBe(true);
    await idaContext.close();

    await page.reload();
    await expect(page.getByRole('button', { name: `Delete ${app}` })).toBeDisabled();
    await page.getByRole('button', { name: `Edit ${app}` }).click();
    await expect(idaBox).toBeDisabled();
    await expect(page.getByText(/\(last used /)).toBeVisible();
    await expect(key).toHaveValue(fixed);
    await expect(key).toBeDisabled();
    await expect(page.getByText(`${ida} already uses this app, so you can't change its key.`)).toBeVisible();
});

// A browser without the manage cookie (logged in before it existed, or it got lost) can't manage: the hub says so,
// and one more login fixes it (tests review 2026-11-07)
test('log in again when the manage cookie is missing', async ({ page, context }) => {
    await logIn(page, 'Admin', ADMIN_PIN);
    await context.clearCookies({ name: 'hub_manage' });
    // Settings lists people and apps only for someone who may manage them
    await page.getByRole('link', { name: 'Settings' }).click();
    const banner = page.getByRole('alert').filter({ has: page.getByRole('link', { name: 'Log in again' }) });
    await expect(banner).toContainText('Log in again to change this.');
    await expect(page.getByRole('button', { name: 'Edit Admin' })).toHaveCount(0);

    await banner.getByRole('link', { name: 'Log in again' }).click();
    await expect(page.getByRole('heading', { name: 'Who are you?' })).toBeVisible();
    await logIn(page, 'Admin', ADMIN_PIN);
    await page.getByRole('link', { name: 'Settings' }).click();
    await expect(page.getByRole('button', { name: 'Edit Admin' })).toBeVisible();
    await expect(page.getByRole('alert')).toHaveCount(0);
});

// While the hub restarts the page says so and keeps asking; the login still counts afterwards, so nobody types their PIN
// again (operations review 2026-11-07)
test('a restarting hub is not a logout', async ({ page }) => {
    await logIn(page, 'Admin', ADMIN_PIN);
    let refused = 0;
    await page.route('**/api/me', async route => {
        if (refused < 2) {
            refused += 1;
            await route.fulfill({ status: 502, body: 'Bad Gateway' });
        } else await route.fallback();
    });
    await page.reload();
    await expect(page.getByRole('status')).toHaveText("The family hub can't be reached right now (it may be restarting). Trying again …");
    await expect(page.getByRole('heading', { name: 'Who are you?' })).toHaveCount(0);
    await expect(page.getByRole('heading', { name: 'Hello Admin' })).toBeVisible({ timeout: 15_000 });
});
