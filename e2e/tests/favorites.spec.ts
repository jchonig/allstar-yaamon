import { test, expect } from '@playwright/test';
import { addFavorites, deleteFavorites, goToTestNodeDashboard, loginAsAdmin } from './fixtures';

// Favorites these tests add to Test Node. Each describe that adds them
// deletes them afterwards, so later tests (such as the mobile layout
// checks in dashboard.spec.ts) don't depend on test order.
const ADDED = ['77777', '55555', '44444', '66666'];

test.describe('Favorites — Add modal', () => {
  test.beforeEach(async ({ page }) => {
    await goToTestNodeDashboard(page);
  });

  test.afterEach(async ({ page }) => {
    await deleteFavorites(page, ADDED);
  });

  test('+ button in card header opens modal', async ({ page }) => {
    await page.locator('button[title="Add Favorite"]').click();
    await expect(page.locator('#addFavModal')).toBeVisible();
    await expect(page.locator('#fav-modal-title')).toHaveText('Add Favorite');
    await expect(page.locator('#fav-node-number')).not.toBeDisabled();
  });

  test('clicking + does not collapse the favorites card', async ({ page }) => {
    await page.locator('button[title="Add Favorite"]').click();
    await expect(page.locator('#favorites-collapse')).toHaveClass(/show/);
  });

  test('modal has required fields', async ({ page }) => {
    await page.locator('button[title="Add Favorite"]').click();
    await expect(page.locator('#fav-node-number')).toBeVisible();
    await expect(page.locator('#fav-callsign')).toBeVisible();
    await expect(page.locator('#fav-description')).toBeVisible();
    await expect(page.locator('#fav-location')).toBeVisible();
  });

  test('can add and see a new favorite', async ({ page }) => {
    await page.locator('button[title="Add Favorite"]').click();
    await page.locator('#fav-node-number').fill('77777');
    await page.locator('#fav-callsign').fill('W1TEST');
    await page.locator('#fav-description').fill('E2E Test Node');
    await page.locator('#fav-modal-save-btn').click();

    // Modal closes and row appears.
    await expect(page.locator('#addFavModal')).not.toBeVisible();
    await expect(page.locator('#favs-tbody')).toContainText('77777');
  });

  test('cancel closes modal without adding', async ({ page }) => {
    const rowsBefore = await page.locator('#favs-tbody tr').count();
    await page.locator('button[title="Add Favorite"]').click();
    await page.locator('#addFavModal .btn-secondary', { hasText: 'Cancel' }).click();
    await expect(page.locator('#addFavModal')).not.toBeVisible();
    const rowsAfter = await page.locator('#favs-tbody tr').count();
    expect(rowsAfter).toBe(rowsBefore);
  });
});

test.describe('Favorites — Edit and Delete from row', () => {
  test.beforeEach(async ({ page }) => {
    await goToTestNodeDashboard(page);
    await page.locator('button[title="Add Favorite"]').click();
    await page.locator('#fav-node-number').fill('55555');
    await page.locator('#fav-callsign').fill('K1EDIT');
    await page.locator('#fav-modal-save-btn').click();
    await expect(page.locator('#addFavModal')).not.toBeVisible();
    await expect(page.locator('#favs-tbody')).toContainText('55555');
  });

  test.afterEach(async ({ page }) => {
    await deleteFavorites(page, ADDED);
  });

  test('... dropdown on favorites row contains Edit and Delete', async ({ page }) => {
    const row = page.locator('#favs-tbody tr', { hasText: '55555' });
    await row.locator('button[title="More actions"]').last().click();
    await expect(row.locator('.dropdown-menu').last()).toContainText('Edit');
    await expect(row.locator('.dropdown-menu').last()).toContainText('Delete');
  });

  test('Edit opens modal pre-populated with node data, node number disabled', async ({ page }) => {
    const row = page.locator('#favs-tbody tr', { hasText: '55555' });
    await row.locator('button[title="More actions"]').last().click();
    // Use the visible (open) dropdown to avoid strict-mode violations when multiple rows match.
    await page.locator('.dropdown-menu.show .dropdown-item', { hasText: 'Edit' }).click();
    await expect(page.locator('#addFavModal')).toBeVisible();
    await expect(page.locator('#fav-modal-title')).toHaveText('Edit Favorite');
    await expect(page.locator('#fav-node-number')).toBeDisabled();
    await expect(page.locator('#fav-node-number')).toHaveValue('55555');
    await expect(page.locator('#fav-callsign')).toHaveValue('K1EDIT');
  });

  test('Edit saves changes and updates table', async ({ page }) => {
    const row = page.locator('#favs-tbody tr', { hasText: '55555' });
    await row.locator('button[title="More actions"]').last().click();
    await page.locator('.dropdown-menu.show .dropdown-item', { hasText: 'Edit' }).click();
    await page.locator('#fav-callsign').fill('K1UPDATED');
    await page.locator('#fav-modal-save-btn').click();
    await expect(page.locator('#addFavModal')).not.toBeVisible();
    await expect(page.locator('#favs-tbody')).toContainText('K1UPDATED');
  });

  test('Delete removes the row', async ({ page }) => {
    const rows = page.locator('#favs-tbody tr', { hasText: '55555' });
    const countBefore = await rows.count();
    await rows.locator('button[title="More actions"]').last().click();
    page.once('dialog', d => d.accept());
    await page.locator('.dropdown-menu.show .dropdown-item', { hasText: 'Delete' }).click();
    await expect(rows).toHaveCount(countBefore - 1);
  });
});

// The sort headers only update when there are favorites to sort.
test.describe('Favorites — Sort', () => {
  test.beforeEach(async ({ page }) => {
    await goToTestNodeDashboard(page);
    await addFavorites(page, [
      { node_number: '66666', callsign: 'W1SORTB' },
      { node_number: '44444', callsign: 'W1SORTA' },
    ]);
    await page.reload();
    await expect(page.locator('#favs-tbody')).toContainText('44444');
  });

  test.afterEach(async ({ page }) => {
    await deleteFavorites(page, ADDED);
  });

  test('clicking Node column header shows sort indicator', async ({ page }) => {
    const header = page.locator('#favs-table th', { hasText: 'Node' });
    await header.click();
    await expect(header).toHaveClass(/sort-active/);
  });

  test('second click reverses sort direction', async ({ page }) => {
    const header = page.locator('#favs-table th', { hasText: 'Node' });
    await header.click();
    const classAfterFirst = await header.locator('.sort-icon').getAttribute('class');
    await header.click();
    const classAfterSecond = await header.locator('.sort-icon').getAttribute('class');
    expect(classAfterFirst).not.toBe(classAfterSecond);
  });

  test('third click resets to insertion order', async ({ page }) => {
    const header = page.locator('#favs-table th', { hasText: 'Node' });
    await header.click();
    await header.click();
    await header.click();
    await expect(header).not.toHaveClass(/sort-active/);
  });
});

test.describe('Favorites — Collapsible card', () => {
  test('favorites card starts expanded', async ({ page }) => {
    await goToTestNodeDashboard(page);
    await expect(page.locator('#favorites-collapse')).toHaveClass(/show/);
  });

  test('clicking header collapses the card', async ({ page }) => {
    await goToTestNodeDashboard(page);
    // Click the collapse header (the card-header with data-bs-toggle).
    await page.locator('[data-bs-target="#favorites-collapse"]').click();
    await expect(page.locator('#favorites-collapse')).not.toHaveClass(/show/);
  });

  test('clicking again expands the card', async ({ page }) => {
    await goToTestNodeDashboard(page);
    const header = page.locator('[data-bs-target="#favorites-collapse"]');
    const collapse = page.locator('#favorites-collapse');
    await header.click(); // collapse
    // Wait for Bootstrap animation to fully complete (_isTransitioning=false) before clicking again.
    // 'collapse' class is only present once the hide animation finishes; during animation it's 'collapsing'.
    await expect(collapse).toHaveClass('collapse');
    await expect(collapse).not.toHaveClass(/show/);
    await header.click(); // expand
    await expect(collapse).toHaveClass(/show/);
  });
});

// INI import lives in a modal on the Favorites settings page.
test.describe('Favorites INI Import UI', () => {
  test.beforeEach(async ({ page }) => {
    await loginAsAdmin(page);
    await page.goto('/settings/favorites');
    await page.locator('button', { hasText: 'Import' }).first().click();
    await expect(page.locator('#importModal')).toBeVisible();
  });

  test('file input is present', async ({ page }) => {
    await expect(page.locator('#fav-import-file')).toBeVisible();
  });

  test('preview button exists', async ({ page }) => {
    await expect(page.locator('#importModal button', { hasText: /Preview/i })).toBeVisible();
  });

  test('import button starts disabled', async ({ page }) => {
    await expect(page.locator('#fav-import-btn')).toBeDisabled();
  });

  test('uploading a valid INI and previewing enables import', async ({ page }) => {
    // Preview only: nothing is imported, so the test can run repeatedly.
    const ini = '[node_54321]\ncmd[] = "rpt cmd 99999 ilink 3 54321"\n';
    await page.locator('#fav-import-file').setInputFiles({
      name: 'favorites.ini',
      mimeType: 'text/plain',
      buffer: Buffer.from(ini),
    });
    await page.locator('#importModal button', { hasText: /Preview/i }).click();
    await expect(page.locator('#fav-import-preview')).toContainText('Will add 1');
    await expect(page.locator('#fav-import-btn')).toBeEnabled();
  });
});

test.describe('Mobile — hidden columns', () => {
  test.use({ viewport: { width: 375, height: 812 } });

  test('Location column is hidden', async ({ page }) => {
    await goToTestNodeDashboard(page);
    const locCol = page.locator('th', { hasText: 'Location' });
    const count = await locCol.count();
    if (count > 0) {
      expect(await locCol.isVisible()).toBe(false);
    }
  });

  test('Description column is hidden', async ({ page }) => {
    await goToTestNodeDashboard(page);
    const descCol = page.locator('th', { hasText: 'Description' });
    const count = await descCol.count();
    if (count > 0) {
      expect(await descCol.isVisible()).toBe(false);
    }
  });
});
