/**
 * End-to-end coverage of `leapmux control notify`.
 *
 * Go tests cover the request, the limits and the tab that the Worker stamps
 * from the control token, with fake Workers. This spec runs the CLI against the
 * real Hub and Worker, and observes the toast in the browser.
 *
 * A window hears a Worker only while one of its tabs runs there. The fixture's
 * agent tab runs on the suite's Worker, so the window hears it.
 */

import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { CLIError, mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { typeInTerminal, waitForTerminalReady } from './helpers/terminal'
import { expectToastRecorded } from './helpers/toast'
import { tabById, workspaceRow } from './helpers/ui'
import { withTestWorkspace } from './helpers/workspace'

/** The result of `terminal open`. */
interface OpenedTerminal {
  id: string
}

interface NotificationReceipt {
  id: string
  worker_id: string
}

/** The visible toast whose title is `title`. */
function notificationToast(page: Page, title: string) {
  return page.locator('output[data-variant]').filter({
    has: page.locator('.toast-title', { hasText: title }),
  })
}

test.describe('control CLI notify', () => {
  test('shows a notification from outside a tab as a toast with its text', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    await expect(tabById(page, authenticatedWorkspace.agentId)).toBeVisible()

    await runCLI(cli, [
      'notify',
      'Build finished',
      '--body',
      'All 42 tests passed',
      '--worker',
      leapmuxServer.workerId,
    ])

    await expectToastRecorded(page, 'Build finished')
    const toast = notificationToast(page, 'Build finished')
    await expect(toast.locator('.toast-body')).toHaveText('All 42 tests passed')
    // The CLI ran outside every tab, so the notification names none.
    await expect(toast.locator('.toast-source')).toHaveCount(0)
    await expect(toast.locator('[data-toast-action]')).toHaveCount(0)
  })

  test('opens the sending terminal from a notification without an explicit destination', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const opened = await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      authenticatedWorkspace.workspaceId,
      '--worker',
      leapmuxServer.workerId,
      '--title',
      'Notifier',
    ]) as OpenedTerminal
    // The toast names a tab that this window knows by its title, so the title
    // must be here before the notification is.
    const terminalTab = tabById(page, opened.id)
    await expect(terminalTab).toContainText('Notifier')
    await terminalTab.click()
    await waitForTerminalReady(page)

    // The CLI in the tab reaches its own Worker through the tab's socket, and
    // the Worker stamps the tab from the socket's token.
    await typeInTerminal(page, '"$LEAPMUX_CONTROL_CLI" notify "Tests passed in the terminal"')

    await expectToastRecorded(page, 'Tests passed in the terminal')
    const toast = notificationToast(page, 'Tests passed in the terminal')
    await expect(toast.locator('.toast-source')).toHaveText('From Notifier')
    await tabById(page, authenticatedWorkspace.agentId).click()
    await expect(terminalTab).toHaveAttribute('aria-selected', 'false')
    await toast.getByRole('button', { name: 'Open Notifier' }).click()
    await expect(terminalTab).toHaveAttribute('aria-selected', 'true')
    await expect(toast).toHaveCount(0)
  })

  test('opens an addressed tab and clears a notification by ID', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const opened = await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      authenticatedWorkspace.workspaceId,
      '--worker',
      leapmuxServer.workerId,
      '--title',
      'Deployment console',
    ]) as OpenedTerminal
    await expect(tabById(page, opened.id)).toBeVisible()
    await tabById(page, authenticatedWorkspace.agentId).click()

    const addressed = await runCLI(cli, [
      'notify',
      'Deployment ready',
      '--tab',
      opened.id,
    ]) as NotificationReceipt
    expect(addressed.id).toMatch(/^[a-z0-9]{48}$/i)
    expect(addressed.worker_id).toBe(leapmuxServer.workerId)
    const toast = notificationToast(page, 'Deployment ready')
    await expect(toast.locator('.toast-source')).toHaveCount(0)
    await toast.getByRole('button', { name: 'Open Deployment console' }).click()
    await expect(tabById(page, opened.id)).toHaveAttribute('aria-selected', 'true')

    const other = await runCLI(cli, [
      'notify',
      'Deployment cleared',
      '--tab',
      opened.id,
    ]) as NotificationReceipt
    expect(other.id).not.toBe(addressed.id)
    const otherToast = notificationToast(page, 'Deployment cleared')
    await expect(otherToast).toBeVisible()
    await runCLI(cli, [
      'notification',
      'clear',
      other.id,
      '--worker',
      other.worker_id,
    ])
    await expect(otherToast).toHaveCount(0)
    const recent = await runCLI(cli, [
      'notification',
      'list',
      '--worker',
      addressed.worker_id,
    ]) as { notifications: { id: string, tab_id?: string }[] }
    expect(recent.notifications).toContainEqual(expect.objectContaining({ id: addressed.id, tab_id: opened.id }))
    expect(recent.notifications).not.toContainEqual(expect.objectContaining({ id: other.id }))

    // Negative guards: blank title and unknown notification ID must fail with structured CLIError codes.
    await expect(runCLI(cli, [
      'notify',
      '   ',
      '--worker',
      leapmuxServer.workerId,
    ])).rejects.toMatchObject({ code: 'usage' })
    await expect(runCLI(cli, [
      'notification',
      'clear',
      'nonexistent-notification-id-e2e',
      '--worker',
      leapmuxServer.workerId,
    ])).rejects.toBeInstanceOf(CLIError)
  })

  test('opens a workspace destination that has no tabs', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    await withTestWorkspace(leapmuxServer, 'notification destination', async ({ workspaceId }) => {
      await expect(workspaceRow(page, authenticatedWorkspace.workspaceId)).toHaveAttribute('data-active', 'true')
      await expect(workspaceRow(page, workspaceId)).toBeVisible()
      expect(await runCLI(cli, [
        'notify',
        'Review workspace',
        '--workspace',
        workspaceId,
        '--worker',
        leapmuxServer.workerId,
      ])).toMatchObject({ workspace_id: workspaceId, worker_id: leapmuxServer.workerId })
      await notificationToast(page, 'Review workspace').getByRole('button', { name: 'Open Workspace' }).click()
      await expect(workspaceRow(page, workspaceId)).toHaveAttribute('data-active', 'true')
    })
  })

  test('truncates a long action button label inside the toast card without overflowing', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const longTitle = 'Refactoring the authentication middleware and session token persistence pipeline across workers'
    const opened = await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      authenticatedWorkspace.workspaceId,
      '--worker',
      leapmuxServer.workerId,
      '--title',
      longTitle,
    ]) as OpenedTerminal
    await expect(tabById(page, opened.id)).toBeVisible()
    await tabById(page, authenticatedWorkspace.agentId).click()

    await runCLI(cli, [
      'notify',
      'Long destination ready',
      '--tab',
      opened.id,
    ])

    const toast = notificationToast(page, 'Long destination ready')
    const button = toast.getByRole('button', { name: `Open ${longTitle}` })
    await expect(button).toBeVisible()

    const geometry = await toast.evaluate((toastEl) => {
      const btn = toastEl.querySelector<HTMLElement>('[data-toast-action]')!
      const label = btn.querySelector<HTMLElement>('.toast-action-label')
      const toastRect = toastEl.getBoundingClientRect()
      const btnRect = btn.getBoundingClientRect()
      return {
        toastLeft: toastRect.left,
        toastRight: toastRect.right,
        toastWidth: toastRect.width,
        btnLeft: btnRect.left,
        btnRight: btnRect.right,
        btnWidth: btnRect.width,
        hasLabelSpan: label !== null,
        labelTextOverflow: label
          ? getComputedStyle(label).textOverflow
          : '',
        labelClipped: label
          ? label.scrollWidth > label.clientWidth
          : false,
      }
    })

    expect(geometry.btnLeft).toBeGreaterThanOrEqual(geometry.toastLeft)
    expect(geometry.btnRight).toBeLessThanOrEqual(geometry.toastRight + 0.5)
    expect(geometry.btnWidth).toBeLessThan(geometry.toastWidth)
    expect(geometry.hasLabelSpan).toBe(true)
    expect(geometry.labelTextOverflow).toBe('ellipsis')
    expect(geometry.labelClipped).toBe(true)

    await button.hover()
    const tooltip = page.getByRole('tooltip')
    await expect(tooltip).toBeVisible()
    await expect(tooltip).toHaveText(`Open ${longTitle}`)

    await button.click()
    await expect(tooltip).toBeHidden()
    await expect(tabById(page, opened.id)).toHaveAttribute('aria-selected', 'true')
  })
})
