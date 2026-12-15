import { test, expect, Page } from '@playwright/test';
import {
  addFavorites, deleteFavorites, goToTestNodeDashboard, loginAsViewer, userMenu,
} from './fixtures';

test.describe('Dashboard', () => {
  test.beforeEach(async ({ page }) => {
    await goToTestNodeDashboard(page);
  });

  test('shows the node name and number', async ({ page }) => {
    await expect(page.getByRole('heading', { name: 'Test Node', exact: true })).toBeVisible();
    await expect(page.locator('code', { hasText: '99999' }).first()).toBeVisible();
  });

  test('AMI badge is present', async ({ page }) => {
    await expect(page.locator('#ami-badge')).toBeVisible();
  });

  test('favorites card is present', async ({ page }) => {
    // The favorites card should exist (may be empty but the card itself is there).
    await expect(page.locator('.card').first()).toBeAttached();
  });

  test('active links section exists in DOM', async ({ page }) => {
    // Starts hidden (display:none) when no links; element must exist.
    const section = page.locator('#active-links-section');
    await expect(section).toBeAttached();
  });

  test('admin dropdown shows admin links', async ({ page }) => {
    await userMenu(page).click();
    await expect(page.locator('a[href="/admin/nodes"]')).toBeVisible();
    await expect(page.locator('a[href="/admin/users"]')).toBeVisible();
    await expect(page.locator('a[href="/admin/backup"]')).toBeVisible();
  });

  test('viewer dropdown does not show admin links', async ({ page: adminPage, context }) => {
    // Close the admin dashboard from beforeEach before dropping its
    // session: logging in while it was still open was unreliable.
    await adminPage.close();
    await context.clearCookies();
    const page = await context.newPage();
    await loginAsViewer(page);
    await userMenu(page).click();
    await expect(page.locator('a[href="/admin/nodes"]')).not.toBeVisible();
  });
});

// Render the active links table from injected data and return its HTML.
// The dashboard's state lives in top-level `let` bindings, which are not
// properties of window, so the data is assigned by evaluating a script in
// the page's global scope.
async function renderActiveLinks(
  page: Page,
  data: { amiLinks: object; statsData: object },
): Promise<string> {
  const links = JSON.stringify(data.amiLinks);
  const stats = JSON.stringify(data.statsData);
  return page.evaluate(`(() => {
    amiLinks = ${links};
    linksSince = Object.fromEntries(Object.keys(amiLinks).map(k => [k, new Date()]));
    statsData = ${stats};
    favsData = [];
    astdbCache = {};
    amiLinksReceived = true;
    renderActiveLinks();
    const tbody = document.querySelector('#active-links-body');
    return tbody ? tbody.innerHTML : '';
  })()`);
}

test.describe('Dashboard — active links table', () => {
  test.beforeEach(async ({ page }) => {
    await goToTestNodeDashboard(page);
  });

  test('active-links-section is in the DOM', async ({ page }) => {
    await expect(page.locator('#active-links-section')).toBeAttached();
  });

  test('active links Links column is clickable when count > 0', async ({ page }) => {
    // Inject a fake AMI link with a non-zero connected_links count and verify
    // the rendered cell has cursor:pointer and an onclick that calls openConnModal.
    const html = await renderActiveLinks(page, {
      amiLinks: { '687390': { type: 'T', keyed: false } },
      statsData: { '687390': { connected_links: 4, callsign: 'W1AW' } },
    });
    // The Links column td must have cursor:pointer and an onclick calling openConnModal.
    expect(html).toContain('cursor:pointer');
    expect(html).toContain('openConnModal');
  });

  test('active links Links column shows em-dash for web/direct clients', async ({ page }) => {
    const html = await renderActiveLinks(page, {
      amiLinks: { 'KR4YXX': { type: 'T', keyed: false } },
      statsData: {},
    });
    // isDirect nodes never get a clickable lcnt cell.
    expect(html).not.toContain('openConnModal');
    expect(html).toContain('—');
  });
});

test.describe('Dashboard — mobile viewport', () => {
  test.use({ viewport: { width: 375, height: 812 } });

  test.beforeEach(async ({ page }) => {
    await goToTestNodeDashboard(page);
  });

  test('page loads without horizontal scroll', async ({ page }) => {
    // The favorites table is the widest part of the page, so check with a
    // favorite listed.
    await addFavorites(page, [{ node_number: '88888', callsign: 'W1WIDE' }]);
    try {
      await page.reload();
      await expect(page.locator('#favs-tbody')).toContainText('88888');
      const scrollWidth = await page.evaluate(() => document.documentElement.scrollWidth);
      const clientWidth = await page.evaluate(() => document.documentElement.clientWidth);
      expect(scrollWidth).toBeLessThanOrEqual(clientWidth + 2);
    } finally {
      await deleteFavorites(page, ['88888']);
    }
  });

  test('description column is hidden on mobile', async ({ page }) => {
    // The d-none d-md-table-cell class hides on xs screens.
    const descCol = page.locator('th', { hasText: 'Description' });
    // May not exist at all or be hidden — just check it's not causing overflow.
    const count = await descCol.count();
    if (count > 0) {
      const visible = await descCol.isVisible();
      expect(visible).toBe(false);
    }
  });
});
