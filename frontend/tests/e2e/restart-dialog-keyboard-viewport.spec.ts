import { expect } from '@playwright/test'
import { test } from './fixtures'
import { openAgentViaAPI } from './helpers/api'
import { composerRestart, inspectRoot } from './helpers/restart'
import { sayExactly, sendScriptedTurn } from './helpers/scriptedTurn'
import { expectToastRecorded } from './helpers/toast'
import { COARSE_POINTER_METRICS } from './helpers/touch'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'

test.use(COARSE_POINTER_METRICS)

test('keeps the restart review scrollable above a shifted phone keyboard', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  const { workspaceId, agentId } = authenticatedWorkspace
  // Claude writes the resumable conversation on the first turn.
  await sendScriptedTurn(page, modelScript, sayExactly('Remember the phone review.'))
  const title = 'A long tab title in the restart review '.repeat(3).trim()
  const extraAgents = []
  for (const prefix of ['Alpha', 'Beta', 'Gamma']) {
    extraAgents.push(await openAgentViaAPI(leapmuxServer, workspaceId, undefined, { title: `${prefix} · ${title}` }))
  }
  await waitForAgentStartupViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, leapmuxServer.workerId, workspaceId, 4)
  const original = await inspectRoot(leapmuxServer, agentId)
  const otherRoots = await Promise.all(extraAgents.map(id => inspectRoot(leapmuxServer, id)))

  await page.setViewportSize({ width: 320, height: 640 })
  const dialog = await composerRestart(page)
  await dialog.getByRole('radio', { name: /This Worker/ }).tap()
  await expect(dialog.getByRole('button', { name: 'Restart 4 Tabs' })).toBeEnabled()
  await dialog.getByText('View Affected Tabs', { exact: true }).tap()
  const section = dialog.locator('section')
  const lastTarget = section.getByTestId('agent-restart-targets').getByRole('listitem').last()
  await expect(lastTarget).toContainText('Gamma')

  // Simulate the size and offset that the viewport hook publishes with the keyboard open.
  const viewport = { width: 320, height: 240, top: 112 }
  await dialog.evaluate((el, { height, top }) => {
    el.style.setProperty('--vvh', `${height}px`)
    el.style.setProperty('--vv-shift', `${top}px`)
  }, viewport)
  await expect.poll(() => section.evaluate(el => el.scrollHeight - el.clientHeight)).toBeGreaterThan(0)
  // A wrapped title can make the row taller than the keyboard leaves visible.
  // Scroll to each end and check the visible area at both positions.
  for (const edge of ['top', 'bottom'] as const) {
    const geometry = await lastTarget.evaluate((el, edge) => {
      const body = el.closest('section')!
      const clip = body.getBoundingClientRect()
      body.scrollTop += el.getBoundingClientRect()[edge] - clip[edge]
      const row = el.getBoundingClientRect()
      return {
        offset: body.scrollTop,
        overflow: body.scrollWidth - body.clientWidth,
        visible: Math.min(row.bottom, clip.bottom) - Math.max(row.top, clip.top),
        required: Math.min(row.height, clip.height),
        distance: Math.abs(row[edge] - clip[edge]),
      }
    }, edge)
    expect(geometry.offset).toBeGreaterThan(0)
    expect(geometry.overflow).toBeLessThanOrEqual(1)
    expect(geometry.required).toBeGreaterThan(0)
    expect(geometry.visible).toBeGreaterThanOrEqual(geometry.required - 1)
    expect(geometry.distance).toBeLessThanOrEqual(1)
  }

  // Narrow the approval back to the origin before activating the last footer control.
  const scope = dialog.getByRole('radio', { name: /This tab/ })
  await scope.focus()
  await page.keyboard.press('Space')
  const approve = dialog.getByRole('button', { name: 'Restart Tab' })
  await expect(approve).toBeEnabled()
  expect(await approve.evaluate((el, visible) => {
    const rect = el.getBoundingClientRect()
    return rect.left >= 0 && rect.right <= visible.width
      && rect.top >= visible.top && rect.bottom <= visible.top + visible.height
  }, viewport)).toBe(true)
  await approve.tap()
  await expectToastRecorded(page, /Restarted /)
  expect((await inspectRoot(leapmuxServer, agentId)).processInstanceId).not.toBe(original.processInstanceId)
  expect(await Promise.all(extraAgents.map(id => inspectRoot(leapmuxServer, id)))).toEqual(otherRoots)
})
