import type { Page } from '@playwright/test'
import type { ServerInfo } from '../fixtures'
import type { GatewayWorker } from './hermesGatewayFixture'
import { mkdir } from 'node:fs/promises'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider, AgentStatus } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { openAgentViaAPI } from './api'
import { boxCenter } from './drag'
import { nativeAgentById } from './nativeScenario'
import { deliberateWorkingDir } from './providerWorkingDir'
import { restartDialog } from './restart'
import { retryUntilPass } from './retryUntilPass'
import { touchDown } from './touch'
import { expandSidebarSection, loginViaToken, openWorkspace, sidebarSectionHeader, visibleOnly } from './ui'

export function gatewayWorkerRow(page: Page, worker: GatewayWorker) {
  return sidebarSectionHeader(page, 'workers').getByTestId('worker-row').filter({
    has: page.getByTestId('worker-name').and(page.getByText(worker.name, { exact: true })),
  })
}

export async function gatewayShortcut(page: Page, worker: GatewayWorker) {
  const section = sidebarSectionHeader(page, 'workers')
  await expandSidebarSection(section)
  const row = gatewayWorkerRow(page, worker)
  const button = row.locator('button[aria-expanded]')
  await expect(row).toBeVisible()
  if (await page.evaluate(() => matchMedia('(pointer: coarse)').matches)) {
    const { x, y } = await boxCenter(row.getByTestId('worker-name'))
    const hold = await touchDown(page, x, y)
    try {
      await expect(row.locator('menu:popover-open')).toBeVisible()
    }
    finally {
      await hold.end()
    }
  }
  else {
    await row.hover()
    await button.focus()
    await button.press('Enter')
  }
  await visibleOnly(row.locator('menu:popover-open').getByRole('menuitem', { name: 'Restart Hermes Gateway…' })).press('Enter')
  return restartDialog(page, true)
}

// Each private route must answer an authenticated shortcut review before
// any tab opens. The suite Worker has only the marker and cannot be used.
export async function prepareGatewayFleet(page: Page, server: ServerInfo, workspaceId: string, workers: GatewayWorker[]) {
  await loginViaToken(page, server.adminToken)
  await openWorkspace(page, workspaceId)
  for (const worker of workers) {
    const dialog = await gatewayShortcut(page, worker)
    await expect(dialog.getByRole('button', { name: 'Restart Gateway' })).toBeEnabled()
    expect(worker.reviews).toBe(1)
    await dialog.getByText('View affected gateways').click()
    await expect(dialog.getByText('No verified Hermes tabs here.')).toBeVisible()
    await dialog.getByRole('button', { name: 'Cancel' }).click()
    expect(worker.restarts).toBe(0)
  }
  return async (worker: GatewayWorker, profile = 'default', target = workspaceId) => {
    if (!workers.includes(worker) || !worker.reviews)
      throw new Error('No authenticated fixture review for this Worker.')
    const directory = join(worker.dataDir, 'views', profile)
    await mkdir(directory, { recursive: true })
    const leapmuxServer = { ...server, workerId: worker.workerId }
    const id = await openAgentViaAPI(leapmuxServer, target, deliberateWorkingDir(directory, 'The isolated viewer reads a synthetic profile from the directory name.'), {
      agentProvider: AgentProvider.HERMES,
      title: `${worker.name} ${profile}`,
    })
    const expected = profile === 'failed'
      ? AgentStatus.STARTUP_FAILED
      : AgentStatus.ACTIVE
    await retryUntilPass(async () => {
      expect((await nativeAgentById({ leapmuxServer }, id))?.status).toBe(expected)
    })
    return id
  }
}
