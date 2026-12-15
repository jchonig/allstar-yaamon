import { Locator, Page } from '@playwright/test';

export const ADMIN_USER = 'admin';
export const ADMIN_PASS = process.env.ADMIN_PASSWORD ?? 'testpassword';
export const VIEWER_USER = 'viewer';
export const VIEWER_PASS = process.env.VIEWER_PASSWORD ?? 'viewerpassword';

export async function loginAs(page: Page, username: string, password: string): Promise<void> {
  await page.goto('/login');
  await page.fill('#username', username);
  await page.fill('#password', password);
  await page.click('button[type="submit"]');
  await page.waitForURL('/dashboard**');
}

export async function loginAsAdmin(page: Page): Promise<void> {
  return loginAs(page, ADMIN_USER, ADMIN_PASS);
}

export async function loginAsViewer(page: Page): Promise<void> {
  return loginAs(page, VIEWER_USER, VIEWER_PASS);
}

// The user menu button in the navbar. Matched by the person icon or avatar
// inside it, since other navbar buttons (such as the theme toggle) are
// also dropdown toggles.
export function userMenu(page: Page): Locator {
  return page.locator('button.dropdown-toggle:has(.bi-person-circle, [data-nav-avatar])');
}

// Log in as admin and open the dashboard of the seeded Test Node (99999).
// /dashboard itself shows a summary page instead once other tests have
// added nodes, so tests that need the node dashboard go there directly.
export async function goToTestNodeDashboard(page: Page): Promise<void> {
  await loginAsAdmin(page);
  const nodes: Array<{ id: number; node_number: string }> = await page.evaluate(async () => {
    const r = await fetch('/api/nodes');
    return r.json();
  });
  const node = nodes.find((n) => n.node_number === '99999');
  if (!node) throw new Error('seeded Test Node (99999) not found');
  await page.goto(`/dashboard/${node.id}`);
}
