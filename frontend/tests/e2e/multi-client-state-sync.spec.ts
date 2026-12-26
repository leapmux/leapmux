import type { Page } from '@playwright/test'
import { mkdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { test } from './fixtures'
import { createWorkspaceViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { withExtraClients } from './helpers/multiClient'
import { preferenceScopeChip, setPreferenceScope } from './helpers/preferences'
import { bashToolCall } from './helpers/providerToolCalls'
import { createTestDirectory } from './helpers/runDirectory'
import { sendScriptedTurn } from './helpers/scriptedTurn'
import { quotePosixShellArgument } from './helpers/shellArguments'
import {
  answerControl,
  attentionToggle,
  clickRowMenuItem,
  expandSidebarSection,
  expectNoControlBanner,
  gotoWorkspace,
  needsAttentionRows,
  openAppAs,
  openSettingsAt,
  openWorkspace,
  renameTabViaUI,
  sendMessage,
  sidebarSectionHeader,
  tabById,
  waitForControlBanner,
  workspaceRow,
} from './helpers/ui'

async function renameWorkerViaUI(page: Page, currentName: string, nextName: string): Promise<void> {
  const workersSection = sidebarSectionHeader(page, 'workers')
  await expandSidebarSection(workersSection)
  const row = workersSection.getByTestId('worker-row').filter({ hasText: currentName })
  await expect(row).toBeVisible()
  const trigger = row.locator('button[aria-expanded]')
  const renameMenuItem = page.getByRole('menuitem', { name: 'Rename', exact: true })
  await clickRowMenuItem(row, trigger, renameMenuItem)
  const input = workersSection.getByTestId('worker-rename-input')
  await expect(input).toBeVisible()
  await input.fill(nextName)
  await input.press('Enter')
  await expect(workersSection.getByTestId('worker-name').filter({ hasText: nextName })).toBeVisible()
}

test.describe('Multi-client live state sync', () => {
  test('syncs Agent and Terminal tab renames live from pageA to pageB', async ({
    browser,
    authenticatedWorkspace,
    leapmuxServer,
  }) => {
    const { workspaceId, agentId } = authenticatedWorkspace
    const { adminToken, workerId, dataDir } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const termDir = join(dataDir, 'sync-tab-rename-dir')
    mkdirSync(termDir, { recursive: true })

    const shell = await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      workspaceId,
      '--worker',
      workerId,
      '--dir',
      termDir,
      '--title',
      'Initial Shell',
    ]) as { id: string }

    await withExtraClients(browser, leapmuxServer, 2, async ([pageA, pageB]) => {
      await Promise.all([
        gotoWorkspace(pageA, adminToken, workspaceId),
        gotoWorkspace(pageB, adminToken, workspaceId),
      ])

      await expect(tabById(pageA, agentId)).toBeVisible()
      await expect(tabById(pageB, agentId)).toBeVisible()
      await expect(tabById(pageA, shell.id)).toBeVisible()
      await expect(tabById(pageB, shell.id)).toBeVisible()

      await renameTabViaUI(pageA, tabById(pageA, agentId), 'Synced Agent Title')
      await expect(tabById(pageB, agentId)).toContainText('Synced Agent Title')

      await renameTabViaUI(pageA, tabById(pageA, shell.id), 'Synced Shell Title')
      await expect(tabById(pageB, shell.id)).toContainText('Synced Shell Title')
    })
  })

  test('syncs Worker rename live from pageA to pageB', async ({
    browser,
    emptyWorkspace,
    leapmuxServer,
  }) => {
    const { workspaceId } = emptyWorkspace
    const { adminToken } = leapmuxServer

    await withExtraClients(browser, leapmuxServer, 2, async ([pageA, pageB]) => {
      await Promise.all([
        gotoWorkspace(pageA, adminToken, workspaceId),
        gotoWorkspace(pageB, adminToken, workspaceId),
      ])

      const workersB = sidebarSectionHeader(pageB, 'workers')
      await expandSidebarSection(workersB)
      await expect(workersB.getByTestId('worker-name').filter({ hasText: 'Local' })).toBeVisible()

      try {
        await renameWorkerViaUI(pageA, 'Local', 'Synced Dev Worker')
        await expect(workersB.getByTestId('worker-name').filter({ hasText: 'Synced Dev Worker' })).toBeVisible()
      }
      finally {
        // Restore the dev worker's canonical name so sibling specs observe 'Local'.
        const workersA = sidebarSectionHeader(pageA, 'workers')
        if (await workersA.getByTestId('worker-name').filter({ hasText: 'Synced Dev Worker' }).isVisible()) {
          await renameWorkerViaUI(pageA, 'Synced Dev Worker', 'Local')
          await expect(workersB.getByTestId('worker-name').filter({ hasText: 'Local' })).toBeVisible()
        }
      }
    })
  })

  test('clears Needs Attention across devices via focused view auto-ack and explicit dismiss', async ({
    browser,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const wsBg = await createWorkspaceViaAPI(hubUrl, adminToken, 'Sync Background WS')
    const wsFg = await createWorkspaceViaAPI(hubUrl, adminToken, 'Sync Foreground WS')
    const workDir = join(dataDir, 'sync-attention-dir')
    mkdirSync(workDir, { recursive: true })

    const bgFirst = await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      wsBg,
      '--worker',
      workerId,
      '--dir',
      workDir,
      '--title',
      'Focus Ack Shell',
    ]) as { id: string }

    const bgSecond = await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      wsBg,
      '--worker',
      workerId,
      '--dir',
      workDir,
      '--title',
      'Dismiss Ack Shell',
    ]) as { id: string }

    await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      wsFg,
      '--worker',
      workerId,
      '--dir',
      workDir,
      '--title',
      'Foreground Shell',
    ])

    await withExtraClients(browser, leapmuxServer, 2, async ([pageA, pageB]) => {
      await Promise.all([
        gotoWorkspace(pageA, adminToken, wsFg),
        gotoWorkspace(pageB, adminToken, wsFg),
      ])

      await expect(attentionToggle(pageA)).toHaveCount(0)
      await expect(attentionToggle(pageB)).toHaveCount(0)

      // 1. Trigger background terminal exit -> view on pageA with focus -> clears on pageB.
      await runCLI(cli, [
        'terminal',
        'send',
        bgFirst.id,
        'exit',
        '--key',
        'enter',
      ])

      const firstRowA = needsAttentionRows(pageA).filter({ hasText: 'Focus Ack Shell' })
      const firstRowB = needsAttentionRows(pageB).filter({ hasText: 'Focus Ack Shell' })
      await expect(firstRowA).toHaveCount(1)
      await expect(firstRowB).toHaveCount(1)

      await pageA.bringToFront()
      await firstRowA.click()
      await expect(workspaceRow(pageA, wsBg)).toHaveAttribute('data-active', 'true')
      await expect(attentionToggle(pageA)).toHaveCount(0)
      await expect(attentionToggle(pageB)).toHaveCount(0)

      // Return pageA to wsFg before triggering the second alert so it stays off-screen.
      await openWorkspace(pageA, wsFg)
      await expect(workspaceRow(pageA, wsFg)).toHaveAttribute('data-active', 'true')

      // 2. Trigger second background terminal exit -> explicit dismiss on pageA -> clears on pageB.
      await runCLI(cli, [
        'terminal',
        'send',
        bgSecond.id,
        'exit',
        '--key',
        'enter',
      ])

      const secondRowA = needsAttentionRows(pageA).filter({ hasText: 'Dismiss Ack Shell' })
      const secondRowB = needsAttentionRows(pageB).filter({ hasText: 'Dismiss Ack Shell' })
      await expect(secondRowA).toHaveCount(1)
      await expect(secondRowB).toHaveCount(1)

      await secondRowA.hover()
      // The buttons wait after the entries moved, and `press` does not wait for a button that is off.
      await expect(secondRowA.getByTestId('needs-attention-dismiss')).toBeEnabled()
      await secondRowA.getByTestId('needs-attention-dismiss').press('Enter')
      await expect(pageA.getByTestId('sidebar-section-menu-workspaces_in_progress')).toBeFocused()
      await expect(attentionToggle(pageA)).toHaveCount(0)
      await expect(attentionToggle(pageB)).toHaveCount(0)
    })
  })

  test('dismisses agent permission prompt automatically on pageB when answered on pageA', async ({
    browser,
    page,
    authenticatedWorkspace,
    leapmuxServer,
    modelScript,
  }) => {
    const { workspaceId } = authenticatedWorkspace
    const { adminToken } = leapmuxServer
    // Warm up the scripted agent session once before opening both clients.
    await sendScriptedTurn(page, modelScript)

    await withExtraClients(browser, leapmuxServer, 2, async ([pageA, pageB]) => {
      await Promise.all([
        gotoWorkspace(pageA, adminToken, workspaceId),
        gotoWorkspace(pageB, adminToken, workspaceId),
      ])

      const proofPath = join(createTestDirectory('multi-client-control-'), 'approved.txt')
      const step = await modelScript.queue({
        toolCalls: [
          bashToolCall(AgentProvider.CLAUDE_CODE, 'multi_client_perm', `printf synced > ${quotePosixShellArgument(proofPath)}`),
        ],
      }, { text: 'Permission synced across clients.' })

      await sendMessage(pageA, modelScript.prompt('Run synced permission check.'))

      await Promise.all([
        waitForControlBanner(pageA),
        waitForControlBanner(pageB),
      ])

      await answerControl(pageA, 'allow')
      await modelScript.waitForSteps(step + 2)

      await Promise.all([
        expectNoControlBanner(pageA),
        expectNoControlBanner(pageB),
      ])
      expect(readFileSync(proofPath, 'utf8')).toBe('synced')
    })
  })

  test('syncs Expand agent thoughts live and preserves local device override on pageB', async ({
    browser,
    leapmuxServer,
  }) => {
    const { adminToken } = leapmuxServer

    await withExtraClients(browser, leapmuxServer, 2, async ([pageA, pageB]) => {
      await Promise.all([
        openAppAs(pageA, adminToken),
        openAppAs(pageB, adminToken),
      ])

      const [dialogA, dialogB] = await Promise.all([
        openSettingsAt(pageA, 'chat'),
        openSettingsAt(pageB, 'chat'),
      ])

      const rowA = dialogA.locator('[data-setting-id="chat.expandAgentThoughts"]')
      const rowB = dialogB.locator('[data-setting-id="chat.expandAgentThoughts"]')
      const toggleA = rowA.locator('input[role="switch"]')
      const toggleB = rowB.locator('input[role="switch"]')

      await expect(preferenceScopeChip(pageA, 'chat.expandAgentThoughts')).toHaveText(/Account default/)
      await expect(preferenceScopeChip(pageB, 'chat.expandAgentThoughts')).toHaveText(/Account default/)
      const initialChecked = await toggleA.isChecked()
      if (initialChecked)
        await expect(toggleB).toBeChecked()
      else
        await expect(toggleB).not.toBeChecked()

      try {
        // 1. Toggle account default on pageA -> live sync on pageB without reload.
        await toggleA.click()
        if (initialChecked) {
          await expect(toggleA).not.toBeChecked()
          await expect(toggleB).not.toBeChecked()
        }
        else {
          await expect(toggleA).toBeChecked()
          await expect(toggleB).toBeChecked()
        }

        // 2. Override locally on pageB -> pageB shows "Overridden on this device" and flips locally.
        await setPreferenceScope(pageB, 'chat.expandAgentThoughts', 'device')
        await expect(rowB.getByText('Overridden on this device')).toBeVisible()
        await toggleB.click()
        if (initialChecked)
          await expect(toggleB).toBeChecked()
        else
          await expect(toggleB).not.toBeChecked()

        // 3. Toggle account default again on pageA -> pageB keeps its device override & label.
        await toggleA.click()
        if (initialChecked)
          await expect(toggleA).toBeChecked()
        else
          await expect(toggleA).not.toBeChecked()
        await expect(rowB.getByText('Overridden on this device')).toBeVisible()
        if (initialChecked)
          await expect(toggleB).toBeChecked()
        else
          await expect(toggleB).not.toBeChecked()

        // Toggle once more on pageA to opposite value so override resilience is proven against a differing account default.
        await toggleA.click()
        if (initialChecked)
          await expect(toggleA).not.toBeChecked()
        else
          await expect(toggleA).toBeChecked()
        await expect(rowB.getByText('Overridden on this device')).toBeVisible()
        if (initialChecked)
          await expect(toggleB).toBeChecked()
        else
          await expect(toggleB).not.toBeChecked()
      }
      finally {
        // Restore account default back to initialChecked so other tests start cleanly.
        if (await toggleA.isChecked() !== initialChecked) {
          await Promise.all([
            pageA.waitForResponse(resp => resp.url().includes('UpdateUserSetting')),
            toggleA.click(),
          ])
        }
      }
    })
  })
})
