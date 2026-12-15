import { test, expect, Page } from '@playwright/test';
import { loginAsAdmin } from './fixtures';

// Fill and save the Add Node form. The AMI username is required.
async function addNode(page: Page, name: string, number: string): Promise<void> {
  await page.locator('button', { hasText: /Add Node/i }).click();
  await page.locator('#node-name').fill(name);
  await page.locator('#node-number').fill(number);
  await page.locator('#node-ami-host').fill('localhost');
  await page.locator('#node-ami-port').fill('5038');
  await page.locator('#node-ami-user').fill('admin');
  await page.locator('#node-save-btn').click();
  await expect(page.locator('#nodeModal')).not.toBeVisible();
}

// The table row for the node with exactly this name.
function nodeRow(page: Page, name: string) {
  return page.locator('#nodes-tbody tr').filter({
    has: page.getByRole('cell', { name, exact: true }),
  });
}

// Delete a node through the UI, so tests leave only the seeded Test Node
// behind (other specs expect /dashboard to show that single node).
async function deleteNode(page: Page, name: string): Promise<void> {
  await nodeRow(page, name).getByRole('button', { name: 'Del', exact: true }).click();
  await page.locator('#deleteModal button', { hasText: 'Delete' }).click();
  await expect(nodeRow(page, name)).toHaveCount(0);
}

test.describe('Admin — Node modals', () => {
  test.beforeEach(async ({ page }) => {
    await loginAsAdmin(page);
    await page.goto('/admin/nodes');
  });

  test('Add Node modal opens with empty form', async ({ page }) => {
    await page.locator('button', { hasText: /Add Node/i }).click();
    await expect(page.locator('#nodeModal')).toBeVisible();
    await expect(page.locator('#node-name')).toHaveValue('');
    await expect(page.locator('#node-number')).toHaveValue('');
  });

  test('can create a node and see it in the table', async ({ page }) => {
    await addNode(page, 'E2E Test Node', '11111');
    await expect(page.locator('#nodes-tbody')).toContainText('E2E Test Node');
    await expect(page.locator('#nodes-tbody')).toContainText('11111');
    await deleteNode(page, 'E2E Test Node');
  });

  test('Edit button opens modal pre-populated with node data', async ({ page }) => {
    // Find the seeded Test Node row and click its Edit button.
    await nodeRow(page, 'Test Node').getByRole('button', { name: 'Edit', exact: true }).click();
    await expect(page.locator('#nodeModal')).toBeVisible();
    await expect(page.locator('#node-name')).toHaveValue('Test Node');
    await expect(page.locator('#node-number')).toHaveValue('99999');
  });

  test('Delete modal appears when Delete is clicked', async ({ page }) => {
    // Create a node to delete.
    await addNode(page, 'Delete Me', '88881');
    await expect(page.locator('#nodes-tbody')).toContainText('Delete Me');

    const row = page.locator('#nodes-tbody tr', { hasText: 'Delete Me' });
    await row.getByRole('button', { name: 'Del', exact: true }).click();
    await expect(page.locator('#deleteModal')).toBeVisible();
    await expect(page.locator('#delete-node-name')).toContainText('Delete Me');
    await page.locator('#deleteModal button', { hasText: 'Delete' }).click();
    await expect(nodeRow(page, 'Delete Me')).toHaveCount(0);
  });

  test('confirming delete removes the node', async ({ page }) => {
    // Create then delete.
    await addNode(page, 'Temporary Node', '88882');
    await expect(page.locator('#nodes-tbody')).toContainText('Temporary Node');

    const row = page.locator('#nodes-tbody tr', { hasText: 'Temporary Node' });
    await row.getByRole('button', { name: 'Del', exact: true }).click();
    await page.locator('#deleteModal button', { hasText: 'Delete' }).click();
    await expect(page.locator('#nodes-tbody')).not.toContainText('Temporary Node');
  });

  test('cancel Add Node does not create a node', async ({ page }) => {
    const countBefore = await page.locator('#nodes-tbody tr').count();
    await page.locator('button', { hasText: /Add Node/i }).click();
    await page.locator('#node-name').fill('Should Not Appear');
    await page.locator('#nodeModal .btn-secondary', { hasText: 'Cancel' }).click();
    await expect(page.locator('#nodeModal')).not.toBeVisible();
    const countAfter = await page.locator('#nodes-tbody tr').count();
    expect(countAfter).toBe(countBefore);
  });
});
