import { expect } from '@playwright/test'
import { PermissionPresetKind } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { test } from './fixtures'
import { visibleLauncher, waitForWorker } from './helpers/ui'

test('keeps empty titles and unresolved child placement across mode changes', async ({ page, authenticatedEmptyWorkspace }) => {
  void authenticatedEmptyWorkspace
  const launcher = visibleLauncher(page)
  await waitForWorker(page)

  for (const mode of ['Agent', 'Terminal'] as const) {
    await launcher.getByRole('radio', { name: mode, exact: true }).click()
    const options = launcher.getByTestId('launcher-options')
    if (await options.getAttribute('aria-expanded') !== 'true')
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

test('keeps typed mode values across mode changes and restores saved unused drafts via the inline Restore chip', async ({ page, authenticatedEmptyWorkspace }) => {
  void authenticatedEmptyWorkspace
  const launcher = visibleLauncher(page)
  await waitForWorker(page)
  await launcher.locator('[data-testid="launcher-editor"] .ProseMirror').fill('Keep this prompt')
  await launcher.getByRole('radio', { name: 'Browser' }).click()
  const url = launcher.getByRole('textbox', { name: 'URL' })
  await url.fill(' 5173 ')
  await launcher.getByRole('radio', { name: 'Agent', exact: true }).click()
  await expect(launcher.locator('[data-testid="launcher-editor"] .ProseMirror')).toHaveText('Keep this prompt')
  await launcher.getByRole('radio', { name: 'Browser' }).click()
  await expect(url).toHaveValue(' 5173 ')

  // Launching Terminal immediately discards neither the Agent prompt nor the Browser URL:
  // both persist in closedTabs and surface via the inline Restore chip on a fresh empty draft.
  await launcher.getByRole('radio', { name: 'Terminal', exact: true }).click()
  await expect(launcher.getByTestId('launch-terminal')).toBeEnabled()
  await launcher.getByTestId('launch-terminal').click()
  await expect(page.getByRole('dialog', { name: 'Confirm draft change' })).toHaveCount(0)
  await expect(page.getByTestId('tab')).toHaveCount(1)

  await page.locator('[data-testid="new-tab-button"]:visible').first().click()
  const freshLauncher = visibleLauncher(page)
  const restoreChip = freshLauncher.getByTestId('launcher-restore-draft-action')
  await expect(restoreChip).toContainText('Keep this prompt')
  await restoreChip.click()
  await expect(freshLauncher.locator('[data-testid="launcher-editor"] .ProseMirror')).toHaveText('Keep this prompt')
  await expect(freshLauncher.getByTestId('launcher-restore-draft')).toHaveCount(0)
})

test('stretches the draft prompt editor to fill editorWrapper and dismisses the permission menu on preset click', async ({ page, authenticatedEmptyWorkspace }) => {
  void authenticatedEmptyWorkspace
  const launcher = visibleLauncher(page)
  await waitForWorker(page)

  const editorWrapper = launcher.getByTestId('launcher-editor')
  const proseMirror = editorWrapper.locator('.ProseMirror')
  await expect(proseMirror).toBeVisible()

  // Move focus outside the editor first so clicking the lower area of editorWrapper
  // must actively focus ProseMirror.
  const optionsToggle = launcher.getByTestId('launcher-options')
  await optionsToggle.focus()
  await expect(proseMirror).not.toBeFocused()

  const [wrapperBox, proseBox] = await Promise.all([
    editorWrapper.boundingBox(),
    proseMirror.boundingBox(),
  ])
  expect(wrapperBox).not.toBeNull()
  expect(proseBox).not.toBeNull()
  expect(wrapperBox!.height).toBeGreaterThanOrEqual(100)
  expect(Math.abs(proseBox!.height - wrapperBox!.height)).toBeLessThanOrEqual(2)

  // Click near the bottom of editorWrapper (well below the first text line).
  // Use locator.click with relative position so Playwright waits for layout
  // stability and scrolls editorWrapper into view if the folder picker expands.
  await editorWrapper.click({
    position: {
      x: wrapperBox!.width / 2,
      y: wrapperBox!.height - 8,
    },
  })
  await expect(proseMirror).toBeFocused()

  // Permission presets in the [...] menu dismiss the menu automatically on click.
  const moreTrigger = launcher.getByTestId('launcher-more-options-trigger')
  const moreMenu = launcher.getByTestId('launcher-more-options-menu')
  await expect(moreTrigger).toBeVisible()

  let clicked = 0
  for (const kind of [PermissionPresetKind.SMART, PermissionPresetKind.BYPASS]) {
    const presetBtn = moreMenu.getByTestId(`launcher-preset-${kind}`)
    await moreTrigger.click()
    await expect(moreMenu).toBeVisible()
    if (await presetBtn.count() === 0) {
      await page.keyboard.press('Escape')
      continue
    }
    await presetBtn.click()
    await expect(moreMenu).toBeHidden()
    clicked += 1
  }
  expect(clicked).toBeGreaterThan(0)
})

test('matches Keep draft and primary launch button sizes between Agent and Terminal modes', async ({ page, authenticatedEmptyWorkspace }) => {
  void authenticatedEmptyWorkspace
  const launcher = visibleLauncher(page)
  await waitForWorker(page)

  // Agent tab: Keep draft is a checkbox toggle that does not launch on click.
  const agentKeepDraft = launcher.getByTestId('launcher-keep-draft')
  const agentCheckbox = launcher.getByRole('checkbox', { name: 'Keep draft' })
  const agentSubmit = launcher.getByTestId('launch-agent')
  await expect(agentKeepDraft).toBeVisible()
  await expect(agentSubmit).toBeVisible()
  await expect(agentCheckbox).not.toBeChecked()

  await agentKeepDraft.click()
  await expect(agentCheckbox).toBeChecked()
  await expect(page.getByTestId('tab')).toHaveCount(0)

  const [agentToggleBox, agentSubmitBox] = await Promise.all([
    agentKeepDraft.boundingBox(),
    agentSubmit.boundingBox(),
  ])
  expect(agentToggleBox).not.toBeNull()
  expect(agentSubmitBox).not.toBeNull()

  // Switch to Terminal tab: Keep draft and Open terminal match Agent's heights.
  await launcher.getByRole('radio', { name: 'Terminal', exact: true }).click()
  const terminalKeepDraft = launcher.getByTestId('launcher-keep-draft')
  const terminalCheckbox = launcher.getByRole('checkbox', { name: 'Keep draft' })
  const terminalSubmit = launcher.getByTestId('launch-terminal')
  await expect(terminalKeepDraft).toBeVisible()
  await expect(terminalSubmit).toBeVisible()

  await terminalKeepDraft.click()
  await expect(terminalCheckbox).toBeChecked()
  await expect(page.getByTestId('tab')).toHaveCount(0)

  const [terminalToggleBox, terminalSubmitBox] = await Promise.all([
    terminalKeepDraft.boundingBox(),
    terminalSubmit.boundingBox(),
  ])
  expect(terminalToggleBox).not.toBeNull()
  expect(terminalSubmitBox).not.toBeNull()
  expect(Math.abs(terminalToggleBox!.height - agentToggleBox!.height)).toBeLessThanOrEqual(1)
  expect(Math.abs(terminalSubmitBox!.height - agentSubmitBox!.height)).toBeLessThanOrEqual(1)
})
