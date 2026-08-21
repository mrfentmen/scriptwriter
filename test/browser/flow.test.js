// @ts-check
const { test, expect } = require('@playwright/test');

// The whole app is client-side: every test starts from a fresh page so each
// gets a clean localStorage.

test('landing page renders without login and shows ads', async ({ page }) => {
  await page.goto('/');
  await expect(page).toHaveTitle(/ScriptWriter/);
  // Ad banner + 4 corners.
  await expect(page.locator('.ad-banner')).toHaveCount(1);
  await expect(page.locator('.ad-corner')).toHaveCount(4);
  await expect(page.getByText('contactae2000@gmail.com').first()).toBeVisible();
  // No login prompt: the create button is immediately available.
  await expect(page.locator('#new-script-link')).toBeVisible();
});

test('create a script from the template dropdown with description', async ({ page }) => {
  await page.goto('/');
  await page.click('#new-script-link');
  const select = page.locator('#tpl-select');
  await expect(select).toBeVisible();
  await expect(select.locator('option')).toHaveCount(12);
  // Selecting a template shows its description.
  await select.selectOption('horror');
  await expect(page.locator('#tpl-desc')).toContainText('dread');
  await page.click('#tpl-create');
  await expect(page).toHaveURL(/\/editor\?id=/);
  await expect(page.locator('#script-editor')).toHaveValue(/FADE IN/);
});

test('typing autosaves; content survives reload', async ({ page }) => {
  await page.goto('/');
  await page.click('#new-script-link');
  await page.selectOption('#tpl-select', 'blank');
  await page.click('#tpl-create');
  const editor = page.locator('#script-editor');
  await editor.fill('INT. ROOM - DAY\n\nJOHN\nHello there.');
  // Status flips to Saved after the debounce.
  await expect(page.locator('#status')).toHaveText(/Saved/, { timeout: 5000 });
  await page.reload();
  await expect(editor).toHaveValue('INT. ROOM - DAY\n\nJOHN\nHello there.');
});

test('insert bar drops a scene heading with the placeholder selected', async ({ page }) => {
  await page.goto('/');
  await page.click('#new-script-link');
  await page.selectOption('#tpl-select', 'blank');
  await page.click('#tpl-create');
  const editor = page.locator('#script-editor');
  await editor.focus();
  await page.click('.btn-insert[data-element="scene"]');
  await expect(editor).toHaveValue(/INT\. LOCATION - DAY/);
  // LOCATION is pre-selected so the writer can type over it.
  const selected = await editor.evaluate((el) => el.value.substring(el.selectionStart, el.selectionEnd));
  expect(selected).toBe('LOCATION');
});

test('floating + button opens the insert menu and inserts', async ({ page }) => {
  await page.goto('/');
  await page.click('#new-script-link');
  await page.selectOption('#tpl-select', 'blank');
  await page.click('#tpl-create');
  await page.click('#floating-insert');
  await expect(page.locator('.insert-menu')).toBeVisible();
  await expect(page.locator('.insert-menu button')).toHaveCount(6);
  await page.locator('.insert-menu button').first().click();
  await expect(page.locator('#script-editor')).toHaveValue(/INT\. LOCATION - DAY/);
  await expect(page.locator('.insert-menu')).toHaveCount(0);
});

test('keyboard shortcut Ctrl+1 inserts a scene heading', async ({ page }) => {
  await page.goto('/');
  await page.click('#new-script-link');
  await page.selectOption('#tpl-select', 'blank');
  await page.click('#tpl-create');
  const editor = page.locator('#script-editor');
  await editor.focus();
  await page.keyboard.press('Control+1');
  await expect(editor).toHaveValue(/INT\. LOCATION - DAY/);
});

test('clicking a line in the editor explains the element', async ({ page }) => {
  await page.goto('/');
  await page.click('#new-script-link');
  await page.selectOption('#tpl-select', 'blank');
  await page.click('#tpl-create');
  const editor = page.locator('#script-editor');
  await editor.fill('FADE IN:\n\nINT. ROOM - DAY\n\nJOHN\nHello.');
  // Click on the FADE IN line area.
  await editor.click({ position: { x: 20, y: 5 } });
  await expect(page.locator('.explain-popup')).toBeVisible();
  await expect(page.locator('.explain-popup')).toContainText(/Transition|Scene heading/);
});

test('delete sends a script to trash; restore brings it back', async ({ page }) => {
  await page.goto('/');
  await page.click('#new-script-link');
  await page.selectOption('#tpl-select', 'feature');
  await page.click('#tpl-create');
  await page.goto('/');
  const row = page.locator('#table-wrap tbody tr').first();
  await expect(row).toBeVisible();
  page.once('dialog', (d) => d.accept());
  await row.locator('a.btn-danger').click();
  await expect(row).toHaveCount(0);
  // Trash page shows it.
  await page.goto('/trash');
  await expect(page.locator('#trash-wrap tbody tr')).toHaveCount(1);
  await page.locator('#trash-wrap a.btn').first().click(); // restore
  await expect(page.locator('#trash-wrap tbody tr')).toHaveCount(0);
  await page.goto('/');
  await expect(page.locator('#table-wrap tbody tr')).toHaveCount(1);
});

test('backup all (.zip) produces a downloadable zip', async ({ page }) => {
  await page.goto('/');
  await page.click('#new-script-link');
  await page.selectOption('#tpl-select', 'short');
  await page.click('#tpl-create');
  await page.goto('/');
  const downloadPromise = page.waitForEvent('download');
  await page.click('#export-all-link');
  const download = await downloadPromise;
  expect(download.suggestedFilename()).toBe('scriptwriter-backup.zip');
});

test('editor survives reload and keeps the script listed', async ({ page }) => {
  await page.goto('/');
  await page.click('#new-script-link');
  await page.selectOption('#tpl-select', 'stage');
  await page.click('#tpl-create');
  await page.goto('/');
  await expect(page.locator('#table-wrap tbody tr')).toHaveCount(1);
  await expect(page.locator('#table-wrap tbody tr').first()).toContainText('Stage Play');
});

test('privacy and terms pages render with ads', async ({ page }) => {
  for (const path of ['/privacy', '/terms']) {
    await page.goto(path);
    await expect(page.locator('.ad-banner')).toHaveCount(1);
    await expect(page.locator('.ad-corner')).toHaveCount(4);
  }
});

test('unknown page shows the 404 page', async ({ page }) => {
  await page.goto('/definitely-not-a-page');
  await expect(page.locator('body')).toContainText('404');
});

test('Ctrl+D duplicates the current line', async ({ page }) => {
  await page.goto('/');
  await page.click('#new-script-link');
  await page.selectOption('#tpl-select', 'blank');
  await page.click('#tpl-create');
  const editor = page.locator('#script-editor');
  await editor.fill('JOHN\nHello there.\n');
  // Put the caret on the first line.
  await editor.evaluate((el) => { el.focus(); el.setSelectionRange(1, 1); });
  await page.keyboard.press('Control+d');
  await expect(editor).toHaveValue('JOHN\nJOHN\nHello there.\n');
});

test('Ctrl+D duplicates a selection', async ({ page }) => {
  await page.goto('/');
  await page.click('#new-script-link');
  await page.selectOption('#tpl-select', 'blank');
  await page.click('#tpl-create');
  const editor = page.locator('#script-editor');
  await editor.fill('ABC\n');
  await editor.evaluate((el) => { el.focus(); el.setSelectionRange(0, 3); });
  await page.keyboard.press('Control+d');
  await expect(editor).toHaveValue('ABC\nABC\n');
});

test('Escape closes the floating insert menu', async ({ page }) => {
  await page.goto('/');
  await page.click('#new-script-link');
  await page.selectOption('#tpl-select', 'blank');
  await page.click('#tpl-create');
  await page.click('#floating-insert');
  await expect(page.locator('.insert-menu')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.locator('.insert-menu')).toHaveCount(0);
});
