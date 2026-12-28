import { mkdirSync } from 'node:fs'
import { delimiter, join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { codexTest } from '../codex-fixtures'
import { listOnlineWorkerIDsViaAPI } from '../helpers/api'
import { withCleanup } from '../helpers/cleanup'
import { withNativeStartupWorker } from '../helpers/nativeStartupWorker'
import { createNativeStartupWrapper } from '../helpers/nativeStartupWrapper'
import { withNativeWorker } from '../helpers/nativeWorker'
import { retryUntilPass } from '../helpers/retryUntilPass'
import { hubSpawnEnv } from '../helpers/server'
import { expandSidebarSection, openWorkspace, sidebarSectionHeader } from '../helpers/ui'
import { nativeContext, nativeLaunch } from './scenarios'

codexTest('diagnoses a failing agent from the Worker menu, recovers on Check Again, copies a redacted report, and shows offline Workers', async ({
  authenticatedEmptyWorkspace,
  page,
  modelScript,
  leapmuxServer,
}) => {
  const { workspaceId } = authenticatedEmptyWorkspace
  const initial = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId,
  })
  const launch = nativeLaunch(initial)
  const diagWorkerName = 'Diag Box'
  const offlineWorkerName = 'Offline Diag Box'

  await page.context().grantPermissions(['clipboard-read', 'clipboard-write'])

  await withNativeWorker(leapmuxServer, {
    dataDirPrefix: 'offline-diag-worker',
    workerName: offlineWorkerName,
  }, async (offlineWorker, stopOffline) => {
    await stopOffline()
    await retryUntilPass(async () => {
      const onlineIds = await listOnlineWorkerIDsViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken)
      expect(onlineIds.includes(offlineWorker.workerId)).toBe(false)
    })

    const baseHome = initial.leapmuxServer.agentEnv?.HOME
    expect(baseHome).toBeTruthy()
    const homeBin = join(baseHome!, '.local', 'bin')
    mkdirSync(homeBin, { recursive: true })
    const basePath = hubSpawnEnv(initial.leapmuxServer.agentEnv).PATH

    await withNativeStartupWorker(initial, launch, {
      failRuntime: true,
      workerName: diagWorkerName,
      workerEnvironment: wrapper => ({
        PATH: [wrapper.directory, homeBin, basePath].filter(Boolean).join(delimiter),
      }),
    }, async (workerId, failingWrapper, worker) => {
      await openWorkspace(page, workspaceId)

      const workersSection = sidebarSectionHeader(page, 'workers')
      await expandSidebarSection(workersSection)
      await expect(workersSection.getByTestId('worker-list')).toBeVisible()

      const workerRow = workersSection
        .locator('[data-testid="worker-row"]:visible')
        .filter({ hasText: diagWorkerName })
        .first()
      await expect(workerRow).toBeVisible()
      await workerRow.hover()
      await workerRow.locator('button[aria-expanded]').click()
      await page.getByRole('menuitem', { name: 'Check Agents…' }).click()

      const panel = page.getByTestId('agents-diagnostics')
      const activeWorkerRow = panel.getByTestId(`agents-worker-row-${workerId}`)
      await expect(activeWorkerRow.getByRole('button', { expanded: true })).toBeVisible()
      const detail = panel.getByTestId('agent-diagnostic-panel')
      await expect(detail).toBeVisible()
      await expect(detail).toContainText(diagWorkerName)

      // Release the failing Codex runtime wrapper so the diagnostic completes with Cannot start.
      await failingWrapper.entry
      await failingWrapper.release()

      const codexRow = detail.getByTestId(`agent-diagnostic-row-${AgentProvider.CODEX}`)
      await expect(codexRow.getByText('Cannot start', { exact: true })).toBeVisible()
      const alert = codexRow.getByRole('alert')
      await expect(alert).toBeVisible()
      await expect(alert).toContainText('Cannot start.')
      await expect(alert).toContainText('Native startup failed')
      await expect(alert.locator('code')).toBeVisible()

      // The stopped second Worker displays the offline notice.
      const offlineRow = panel.getByTestId(`agents-worker-row-${offlineWorker.workerId}`)
      await expect(offlineRow).toContainText('Bring this Worker online to check its agents.')

      // Replace the wrapper in the same directory with a succeeding one and re-check Codex.
      const workingWrapper = await createNativeStartupWrapper(failingWrapper.directory, launch, {
        failRuntime: false,
      })
      await withCleanup(async () => {
        await codexRow.getByRole('button', { name: 'Check Again' }).click()
        await workingWrapper.entry
        await workingWrapper.release()

        await expect(codexRow.getByText('Ready', { exact: true })).toBeVisible()
      }, () => workingWrapper.dispose())

      // Copy the sanitized report and confirm it omits the Worker name and the diagnosed Worker's home directory.
      await detail.getByRole('button', { name: 'Copy Report' }).click()
      await expect(detail.getByRole('button', { name: 'Copied' })).toBeVisible()
      const copied = await page.evaluate(() => navigator.clipboard.readText())
      expect(copied).toContain('LeapMux Agent Diagnostics')
      expect(copied).toContain('Codex: Ready')
      expect(copied).not.toContain(diagWorkerName)
      const workerHome = worker.server.agentEnv?.HOME
      expect(workerHome).toBeTruthy()
      expect(copied).not.toContain(workerHome!)
      expect(copied).toContain(join('~', '.local', 'bin'))
    })
  })
})
