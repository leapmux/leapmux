import { expect } from '@playwright/test'
import { test } from './fixtures'
import { visibleLauncher, waitForWorker } from './helpers/ui'

test('keeps empty titles and unresolved child placement across mode changes', async ({ page, authenticatedEmptyWorkspace }) => {
  void authenticatedEmptyWorkspace
  const launcher = visibleLauncher(page)
  await waitForWorker(page)

  for (const mode of ['Agent', 'Terminal'] as const) {
    await launcher.getByRole('radio', { name: mode, exact: true }).click()
    const options = launcher.getByText('Options', { exact: true })
    if (!(await options.evaluate(element => element.closest('details')?.open)))
      await options.click()
    const title = launcher.getByTestId('title-input')
    await title.fill('')
    await launcher.getByRole('radio', { name: 'Child tab', exact: true }).click()
    await expect(launcher.getByText('Choose a parent tab.', { exact: true })).toBeVisible()

    await launcher.getByRole('radio', { name: 'Browser' }).click()
    await launcher.getByRole('radio', { name: mode, exact: true }).click()
    await expect(launcher.getByRole('radio', { name: 'Child tab', exact: true })).toBeChecked()
    await expect(launcher.getByText('Choose a parent tab.', { exact: true })).toBeVisible()
    await expect(title).toHaveValue('')
    await expect(launcher.getByText('Name must not be empty', { exact: true })).toBeVisible()
    await expect(launcher.getByTestId(mode === 'Agent'
      ? 'launch-agent'
      : 'launch-terminal')).toBeDisabled()

    await launcher.getByRole('radio', { name: 'Top-level', exact: true }).click()
    await title.fill(`Corrected ${mode}`)
    await expect(launcher.getByText('Name must not be empty', { exact: true })).toHaveCount(0)
  }
})

test('keeps the typed Browser address after canceling a launch and changing modes', async ({ page, authenticatedEmptyWorkspace }) => {
  void authenticatedEmptyWorkspace
  const launcher = visibleLauncher(page)
  await waitForWorker(page)
  await launcher.locator('[data-testid="launcher-editor"] .ProseMirror').fill('Keep this prompt')
  await launcher.getByRole('radio', { name: 'Browser' }).click()
  const url = launcher.getByRole('textbox', { name: 'URL' })
  await url.fill(' 5173 ')
  await launcher.getByRole('button', { name: 'Open', exact: true }).click()
  await page.getByRole('dialog', { name: 'Confirm draft change' }).getByRole('button', { name: 'Cancel', exact: true }).click()
  await launcher.getByRole('radio', { name: 'Agent', exact: true }).click()
  await expect(launcher.locator('[data-testid="launcher-editor"] .ProseMirror')).toHaveText('Keep this prompt')
  await launcher.getByRole('radio', { name: 'Browser' }).click()
  await expect(url).toHaveValue(' 5173 ')
})
