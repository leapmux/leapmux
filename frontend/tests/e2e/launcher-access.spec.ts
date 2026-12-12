import { expect } from '@playwright/test'
import { test } from './fixtures'
import { deleteWorkspaceViaAPI } from './helpers/api'
import { activeWorkspaceId, openAgentLauncher, PLATFORM_MOD, visibleLauncher, waitForActiveTabContext, waitForWorker, workspaceRow } from './helpers/ui'

for (const colorScheme of ['dark', 'light'] as const) {
  test(`keeps IME text and controls reachable at a 320px viewport in ${colorScheme}`, async ({ page, authenticatedEmptyWorkspace }) => {
    void authenticatedEmptyWorkspace
    await page.emulateMedia({ colorScheme })
    await page.setViewportSize({ width: 320, height: 650 })
    const launcher = visibleLauncher(page)
    const prompt = launcher.getByTestId('launcher-prompt')
    await waitForWorker(page)
    await expect(page.getByTestId('draft-tab')).toHaveCount(0)
    const before = await prompt.elementHandle()
    await prompt.focus()
    await prompt.dispatchEvent('compositionstart', { data: 'ㅎ' })
    await prompt.fill('한국어')
    await prompt.press('Control+Enter')
    await prompt.dispatchEvent('compositionend', { data: '한국어' })
    await expect(prompt).toHaveValue('한국어')
    expect(await prompt.evaluate((current, previous) => current === previous, before)).toBe(true)
    await expect(page.getByTestId('tab')).toHaveCount(0)
    await expect(page.getByTestId('tab-chip-count')).toHaveText('1')
    await page.getByTestId('tab-chip').click()
    const draft = page.getByTestId('draft-tab')
    await expect(draft).toHaveCount(1)
    await draft.getByRole('tab', { selected: true }).press('Enter')
    await expect(prompt).toHaveValue('한국어')
    await launcher.getByRole('button', { name: 'Scratch', exact: true }).click()
    await prompt.focus()
    await prompt.press('End')
    await prompt.press('Enter')
    await expect(prompt).toHaveValue('한국어\n')
    await page.setViewportSize({ width: 650, height: 320 })
    await expect(prompt).toHaveValue('한국어\n')
    await page.setViewportSize({ width: 320, height: 375 })
    const send = launcher.getByRole('button', { name: 'Send', exact: true })
    await send.scrollIntoViewIfNeeded()
    await expect(send).toBeInViewport()
    expect(await launcher.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
    await launcher.getByRole('radio', { name: 'Terminal', exact: true }).click()
    await expect(launcher.getByTestId('launch-terminal')).toBeVisible()
    await launcher.getByRole('radio', { name: 'Browser', exact: true }).click()
    await launcher.getByLabel('URL', { exact: true }).fill('localhost:5173')
    await expect(page.getByTestId('tab')).toHaveCount(0)
    await launcher.getByRole('radio', { name: 'Agent', exact: true }).click()
    await expect(prompt).toHaveValue('한국어\n')
  })
}

test('keeps the launch local while the folder picker is open', async ({ page, authenticatedWorkspace }) => {
  void authenticatedWorkspace
  await waitForActiveTabContext(page)
  const launcher = await openAgentLauncher(page)
  const prompt = launcher.getByTestId('launcher-prompt')
  await prompt.fill('keep this local')
  const send = launcher.getByTestId('launch-agent')
  await expect(send).toBeEnabled()
  await launcher.getByTestId('choose-primary').click()
  const cancel = launcher.getByRole('button', { name: 'Cancel selection' })
  await expect(cancel).toBeVisible()
  await send.evaluate((el) => {
    el.addEventListener('click', (e) => {
      e.preventDefault()
      el.dataset.clicked = 'yes'
    })
  })
  await prompt.press(`${PLATFORM_MOD}+Enter`)
  await expect(send).not.toHaveAttribute('data-clicked')
  await prompt.press('Escape')
  await expect(cancel).toBeHidden()
  await expect(prompt).toHaveValue('keep this local')
  await expect(page.getByRole('dialog', { name: 'Confirm draft change' })).toHaveCount(0)
})

test('creates, navigates and discards with the keyboard and leaves the original tab untouched', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
  const { workspaceId, agentId } = authenticatedWorkspace
  await waitForActiveTabContext(page)
  const row = workspaceRow(page, workspaceId)
  const label = row.getByTestId('workspace-title').locator('..')
  await label.focus()
  await expect(label).toBeFocused()
  await page.keyboard.press('ArrowLeft')
  await expect(row).toHaveAttribute('data-expanded', 'false')
  await page.keyboard.press('Space')
  await expect(row).toHaveAttribute('data-expanded', 'true')
  await page.keyboard.press('ArrowRight')
  await expect(label).not.toBeFocused()
  await page.keyboard.press('ArrowLeft')
  await expect(label).toBeFocused()
  await page.keyboard.press('Shift+F10')
  await expect(page.getByTestId('workspace-context-menu').filter({ visible: true })).toBeVisible()
  await page.keyboard.press('Escape')
  await page.keyboard.press(`${PLATFORM_MOD}+Alt+n`)
  const title = page.getByRole('dialog', { name: 'New workspace' }).getByTestId('title-input')
  await expect(title).toBeFocused()
  await page.keyboard.type('Keyboard creation')
  await page.keyboard.press('Enter')
  await expect(title).toBeHidden()
  await expect(visibleLauncher(page)).toBeVisible()
  const created = await activeWorkspaceId(page)
  expect(created).not.toBe(workspaceId)
  try {
    const target = workspaceRow(page, created).getByTestId('workspace-title').locator('..')
    await target.press('Shift+F10')
    await page.getByRole('menuitem', { name: 'New agent...', exact: true }).press('Enter')
    const prompt = visibleLauncher(page).getByTestId('launcher-prompt')
    await expect(prompt).toBeFocused()
    await page.keyboard.type('discard this')
    await page.keyboard.press('Escape')
    const discard = page.getByRole('dialog', { name: 'Confirm draft change' })
    await expect(discard).toBeVisible()
    await discard.getByRole('button', { name: 'Continue' }).press('Enter')
    await expect(page.getByTestId('draft-tab')).toHaveCount(0)
    await expect(prompt).toHaveValue('')
    await label.press('Enter')
    await expect(page.getByTestId('tab')).toHaveAttribute('data-tab-id', agentId)
  }
  finally { await deleteWorkspaceViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, created) }
})

// A 1280 × 800 display at 400% browser zoom exposes 320 × 200 CSS pixels.
test.describe('launcher reflow at four physical pixels per CSS pixel', () => {
  test.use({
    viewport: { width: 320, height: 200 },
    deviceScaleFactor: 4,
  })
  test('keeps keyboard focus and the primary action visible without horizontal scrolling', async ({ page, authenticatedEmptyWorkspace }) => {
    void authenticatedEmptyWorkspace
    const launcher = visibleLauncher(page)
    await waitForWorker(page)
    const scratch = launcher.getByRole('button', { name: 'Scratch', exact: true })
    await scratch.press('Enter')
    const prompt = launcher.getByTestId('launcher-prompt')
    await prompt.press('a')
    await expect(prompt).toBeFocused()
    const send = launcher.getByTestId('launch-agent')
    await send.focus()
    await expect(send).toBeFocused()
    await expect(send).toBeInViewport({ ratio: 1 })
    expect(await launcher.evaluate(el => [window.devicePixelRatio, window.innerWidth, el.scrollWidth <= el.clientWidth])).toEqual([4, 320, true])
    await expect(page.getByTestId('tab')).toHaveCount(0)
  })
})
