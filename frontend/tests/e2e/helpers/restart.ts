import type { Locator, Page } from '@playwright/test'
import type { AgentServer } from './api'
import type { RpcMark } from './timingFixture'
import { expect, test } from '@playwright/test'
import { WorkerAgentService } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { procedureOf } from '../../../src/lib/rpcProcedure'
import { getTestChannel } from './api'
import { installRpcListeners } from './timingFixture'
import { openPlusMenu, visibleOnly } from './ui'

export async function inspectRoot(server: AgentServer, agentId: string) {
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  const { snapshot } = await channel.callWorker(server.workerId, WorkerAgentService.method.inspectAgentRestart, { agentId })
  if (!snapshot || snapshot.agentId !== agentId)
    throw new Error('Expected a restart observation for the selected agent.')
  return snapshot
}

export async function restartDialog(page: Page, gateway = false) {
  const dialog = visibleOnly(page.getByTestId('agent-restart-dialog'))
  await expect(dialog).toHaveCount(1)
  const scopes = dialog.getByRole('radio')
  await expect(scopes).toHaveCount(gateway ? 2 : 3)
  await expect(scopes.first()).toBeChecked()
  await expect(scopes.first()).toContainText(gateway ? 'This Worker' : 'This tab')
  await expect(dialog.locator('details')).not.toHaveAttribute('open')
  await expect(dialog.getByRole('button', { name: 'Cancel' })).toBeFocused()
  return dialog
}

export async function composerRestart(page: Page, gateway = false) {
  const menu = await openPlusMenu(page)
  await menu.getByRole('menuitem', {
    name: gateway ? 'Restart Hermes Gateway…' : 'Restart Agent…',
    exact: true,
  }).click()
  return restartDialog(page, gateway)
}

export async function expectRestartFits(dialog: Locator) {
  await expect(dialog.locator('footer')).toBeInViewport({ ratio: 1 })
  expect(await dialog.evaluate((element) => {
    const rect = element.getBoundingClientRect()
    const viewport = window.visualViewport!
    const body = element.querySelector('section')!
    const section = body.getBoundingClientRect()
    return section.left >= rect.left - 1 && section.right <= rect.right + 1
      && rect.left >= 0 && rect.right <= viewport.width + 1 && rect.top >= viewport.offsetTop - 1
      && rect.bottom <= viewport.offsetTop + viewport.height + 1 && body.scrollWidth <= body.clientWidth + 1
  })).toBe(true)
}

export async function expectRestartThemes(dialog: Locator) {
  const page = dialog.page()
  for (const colorScheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme })
    await expect(page.locator('html')).toHaveAttribute('data-theme', colorScheme)
    await expectRestartFits(dialog)
    await test.info().attach(`restart-${colorScheme}`, {
      body: await dialog.screenshot({ scale: 'css', animations: 'disabled' }),
      contentType: 'image/png',
    })
  }
}

/** Count every browser restart send, including requests a Worker refuses. */
export async function observeRestartAttempts(page: Page): Promise<() => Promise<number>> {
  await installRpcListeners(page)
  return () => page.evaluate((method) => {
    const browser = window as Window & { __rpcMarks?: RpcMark[] }
    return browser.__rpcMarks!.filter(mark => mark.type === 'rpc-send' && mark.method === method).length
  }, procedureOf(WorkerAgentService.method.restartAgent))
}
