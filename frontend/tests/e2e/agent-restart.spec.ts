import type { Page } from '@playwright/test'
import { rm } from 'node:fs/promises'
import { expect } from '@playwright/test'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { CODEX_AGENT } from './codex/scenarios'
import { test } from './fixtures'
import { deregisterWorkerViaAPI, openAgentViaAPI } from './helpers/api'
import { finishCleanupInOrder, withCleanup } from './helpers/cleanup'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { setupFixtureRequired } from './helpers/fixtureRequirements'
import { readNativeInputQueue, waitForNativeInputQueueIdle } from './helpers/nativeInputQueueIdle'
import { nativeMessagesHoldingText, readNativeMessageSnapshot } from './helpers/nativeMessages'
import { nativeAgentById, selectedAgentTabId } from './helpers/nativeScenario'
import { spawnRegisteredWorker, withNativeWorker } from './helpers/nativeWorker'
import { stopProcess } from './helpers/process'
import { spawnSubagentToolCall } from './helpers/providerToolCalls'
import { newProviderWorkingDir } from './helpers/providerWorkingDir'
import { composerRestart, expectRestartThemes, inspectRoot, observeRestartAttempts, restartDialog } from './helpers/restart'
import { createTestDirectory } from './helpers/runDirectory'
import { sayExactly, sendScriptedTurn } from './helpers/scriptedTurn'
import { createServerOutput } from './helpers/serverOutput'
import { expectRowBecomesFinal, openChildTabFromRow, requireRegistryRow } from './helpers/subagentRegistry'
import { tabIdSelector } from './helpers/tabSelectors'
import { expectToastRecorded } from './helpers/toast'
import { archiveWorkspaceViaUI, composerEditor, expandSidebarSection, expandWorkspaceRow, expectAgentTabCount, fillComposer, openRowMenu, openWorkspace, queuePauseButton, sendMessage, sidebarLeaves, sidebarSectionHeader, tabById, visibleOnly, waitForAgentIdle } from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { withTestWorkspace } from './helpers/workspace'

async function stripRestart(page: Page, id: string) {
  const button = tabById(page, id).getByRole('tab')
  await button.focus()
  await button.press('Shift+F10')
  const menu = page.locator('menu:popover-open')
  const action = menu.getByRole('menuitem', { name: 'Restart Agent…', exact: true })
  await expect(action).toHaveCount(1)
  await expect(menu).toBeFocused()
  const rows = menu.getByRole('menuitem')
  const count = await rows.count()
  for (let i = 0; i <= count && !await action.evaluate(el => el === document.activeElement); i++)
    await page.keyboard.press('ArrowDown')
  await expect(action).toBeFocused()
  await page.keyboard.press('Enter')
  const dialog = await restartDialog(page)
  // Enter activates Cancel if the review still disables Restart Tab.
  await expect(dialog.getByRole('button', { name: 'Restart Tab' })).toBeEnabled()
  return dialog
}

test('restarts the selected root from the strip by keyboard', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  const { agentId, workspaceId } = authenticatedWorkspace
  const marker = 'History remains in this tab.'
  await sendScriptedTurn(page, modelScript, sayExactly(marker))
  const sibling = await openAgentViaAPI(leapmuxServer, workspaceId, undefined, { title: 'Sibling' })
  await waitForAgentStartupViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, leapmuxServer.workerId, workspaceId, 2)
  const original = await inspectRoot(leapmuxServer, agentId)
  const untouched = await inspectRoot(leapmuxServer, sibling)
  await tabById(page, agentId).click()
  await fillComposer(page, 'Review the pending draft')
  const dialog = await stripRestart(page, agentId)
  await dialog.getByText('View affected tabs').press('Enter')
  await expectRestartThemes(dialog)
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
  await expect(tabById(page, agentId).getByRole('tab')).toBeFocused()
  expect(await inspectRoot(leapmuxServer, agentId)).toEqual(original)
  await stripRestart(page, agentId)
  await dialog.getByRole('button', { name: 'Restart Tab' }).press('Enter')
  await expectToastRecorded(page, /Restarted /)
  const replacement = await inspectRoot(leapmuxServer, agentId)
  expect(replacement.processInstanceId).not.toBe(original.processInstanceId)
  expect(await inspectRoot(leapmuxServer, sibling)).toEqual(untouched)
  expect(await selectedAgentTabId(page)).toBe(agentId)
  await expectAgentTabCount(page, 2)
  await expect(composerEditor(page)).toHaveText('Review the pending draft')
  await fillComposer(page, '')
  await sendScriptedTurn(page, modelScript, sayExactly('The next turn works.'))
  const snapshot = await readNativeMessageSnapshot({ leapmuxServer }, agentId)
  expect(snapshot.agentSessionId).toBe(original.agentSessionId)
  expect(nativeMessagesHoldingText(snapshot.messages, marker)).not.toHaveLength(0)
})

test('restarts the clicked sidebar agent without switching workspaces', setupFixtureRequired, async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  await withNativeWorker(leapmuxServer, {
    workerName: 'Private sidebar Worker',
    dataDirPrefix: 'restart-sidebar',
    env: { LEAPMUX_E2E_RESTART_PROMPT_AGENT: 'Nested review' },
  }, async ({ server, workerId, dataDir }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { hubUrl, adminToken } = leapmuxServer
    await withTestWorkspace(server, 'background', async ({ workspaceId }) => {
      const parent = await openAgentViaAPI(server, workspaceId, undefined, { title: 'Parent' })
      const child = await runCLI(cli, [
        'agent',
        'open',
        '--parent',
        parent,
        '--worker',
        workerId,
        '--dir',
        dataDir,
        '--provider',
        'claude',
        '--title',
        'Nested review',
      ]) as { id: string }
      await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId, 2)
      await openWorkspace(page, workspaceId)
      await tabById(page, child.id).click()
      await sendScriptedTurn(page, modelScript, sayExactly('Nested history.'))
      await openWorkspace(page, authenticatedWorkspace.workspaceId)
      const selected = await inspectRoot(leapmuxServer, authenticatedWorkspace.agentId)
      const before = await inspectRoot(server, child.id)
      const sibling = await inspectRoot(server, parent)
      await expandWorkspaceRow(page, workspaceId)
      const leaf = visibleOnly(sidebarLeaves(page, workspaceId).and(page.locator(tabIdSelector(child.id))))
      await expect(leaf).toHaveAttribute('data-parent-tab-id', parent)
      const restart = visibleOnly(page.locator('menu:popover-open').getByRole('menuitem', { name: 'Restart Agent…' }))
      await openRowMenu(leaf, leaf.getByTestId('workspace-tab-menu-trigger'), restart)
      await restart.click()
      const dialog = await restartDialog(page)
      await dialog.getByRole('radio', { name: /This Worker/ }).click()
      await expect(dialog.getByTestId('agent-restart-summary')).toContainText('2 Claude Code tabs')
      await dialog.getByRole('radio', { name: /This Tab/ }).click()
      const inventory = sidebarLeaves(page, workspaceId)
      await expect(inventory).toHaveCount(2)
      await dialog.getByRole('button', { name: 'Restart Tab' }).click()
      await expectToastRecorded(page, 'Restarting Nested review…')
      const instructions = visibleOnly(page.getByRole('button', { name: 'Review instructions' }))
      await expect(instructions).toBeVisible()
      expect(await selectedAgentTabId(page)).toBe(authenticatedWorkspace.agentId)
      await expect(inventory).toHaveCount(2)
      await runCLI(cli, [
        'agent',
        'startup',
        'approve',
        child.id,
      ])
      await expectToastRecorded(page, 'Restarted Nested review.')
      expect(await selectedAgentTabId(page)).toBe(authenticatedWorkspace.agentId)
      expect(await inspectRoot(leapmuxServer, authenticatedWorkspace.agentId)).toEqual(selected)
      expect(await inspectRoot(server, parent)).toEqual(sibling)
      expect((await inspectRoot(server, child.id)).processInstanceId).not.toBe(before.processInstanceId)
      await expect(leaf).toHaveAttribute('data-parent-tab-id', parent)
      await expect(inventory).toHaveCount(2)
      await archiveWorkspaceViaUI(page, workspaceId)
      await openWorkspace(page, authenticatedWorkspace.workspaceId)
      await expandWorkspaceRow(page, workspaceId)
      await expect(leaf).toBeVisible()
      await leaf.click({ button: 'right' })
      await expect(restart).toHaveCount(0)
    })
  })
})

test('hides restart on a sidebar row for a stopped Worker', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
  const dataDir = createTestDirectory('restart-offline-')
  await withCleanup(async () => {
    const worker = await spawnRegisteredWorker(leapmuxServer, {
      dataDir,
      name: 'Offline restart fixture',
      env: leapmuxServer.agentEnv,
      output: createServerOutput(),
    })
    const server = { ...leapmuxServer, workerId: worker.workerId }
    await withCleanup(async () => {
      await withTestWorkspace(server, 'offline-restart', async ({ workspaceId }) => {
        const id = await openAgentViaAPI(server, workspaceId)
        await waitForAgentStartupViaAPI(server.hubUrl, server.adminToken, server.workerId, workspaceId)
        await expandWorkspaceRow(page, workspaceId)
        const leaf = sidebarLeaves(page, workspaceId).and(page.locator(tabIdSelector(id)))
        const menu = page.locator('menu:popover-open')
        const open = () => openRowMenu(leaf, leaf.getByTestId('workspace-tab-menu-trigger'), menu)
        await open()
        await expect(menu.getByRole('menuitem', { name: 'Restart Agent…' })).toHaveCount(1)
        await page.keyboard.press('Escape')
        await stopProcess(worker.proc)
        const workers = sidebarSectionHeader(page, 'workers')
        await expandSidebarSection(workers)
        const row = workers.getByTestId('worker-row').filter({ hasText: 'Offline restart fixture' })
        await expect(row.locator('[data-status="disconnected"]')).toBeVisible()
        await open()
        await expect(menu.getByRole('menuitem', { name: 'Restart Agent…' })).toHaveCount(0)
        expect(await selectedAgentTabId(page)).toBe(authenticatedWorkspace.agentId)
      })
    }, () => finishCleanupInOrder([
      () => stopProcess(worker.proc),
      () => deregisterWorkerViaAPI(server.hubUrl, server.adminToken, worker.workerId),
    ]))
  }, () => rm(dataDir, { recursive: true, force: true }))
})

test('widens a single restart by Worker and fleet', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  const { workspaceId, agentId } = authenticatedWorkspace
  const { hubUrl, adminToken, workerId } = leapmuxServer
  await withNativeWorker(leapmuxServer, { workerName: 'Laptop', dataDirPrefix: 'restart-laptop' }, async (remote) => {
    await withTestWorkspace(leapmuxServer, 'other', async (other) => {
      const local = await openAgentViaAPI(leapmuxServer, other.workspaceId, undefined, { title: 'Second local' })
      const otherProvider = await openAgentViaAPI(leapmuxServer, other.workspaceId, newProviderWorkingDir(CODEX_AGENT), {
        title: 'Other provider',
        agentProvider: AgentProvider.CODEX,
      })
      const far = await openAgentViaAPI(remote.server, workspaceId, undefined, { title: 'Remote task' })
      await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, other.workspaceId, 2)
      await waitForAgentStartupViaAPI(hubUrl, adminToken, remote.workerId, workspaceId)
      const identities = async () => (await Promise.all([
        inspectRoot(leapmuxServer, agentId),
        inspectRoot(leapmuxServer, local),
        inspectRoot(remote.server, far),
      ])).map(root => root.processInstanceId)
      await openWorkspace(page, other.workspaceId)
      await tabById(page, local).click()
      await sendScriptedTurn(page, modelScript, sayExactly('Second local history.'))
      const childTitle = 'Write a short report for the restart review'
      await modelScript.fallback({ text: 'The subagent wrote its report.' })
      const spawn = await modelScript.queue({
        toolCalls: [
          spawnSubagentToolCall(AgentProvider.CLAUDE_CODE, 'restart-review-child', {
            description: childTitle,
            prompt: modelScript.prompt('Write a one-sentence report.'),
          }),
        ],
      })
      await sendMessage(page, modelScript.prompt('Have a subagent write a short report.'))
      await modelScript.waitForSteps(spawn + 1)
      await waitForAgentIdle(page)
      const childRow = await requireRegistryRow(page)
      const child = await openChildTabFromRow(page, childRow)
      await expectRowBecomesFinal(page, childRow)
      const childSnapshot = await nativeAgentById({ leapmuxServer }, child)
      expect(childSnapshot?.parentAgentId).toBe(local)
      const otherObservation = await inspectRoot(leapmuxServer, otherProvider)
      await openWorkspace(page, workspaceId)
      await tabById(page, agentId).click()
      await sendScriptedTurn(page, modelScript, sayExactly('Origin history.'))
      await queuePauseButton(page).click()
      await expect(queuePauseButton(page)).toHaveAttribute('aria-label', 'Resume Queue')
      await sendMessage(page, 'Keep this queued across a canceled review.')
      await expect(page.getByTestId('agent-input-queue')).toContainText('Keep this queued')
      const placements = [
        [leapmuxServer, agentId],
        [leapmuxServer, local],
        [remote.server, far],
        [leapmuxServer, child],
        [leapmuxServer, otherProvider],
      ] as const
      const readState = () => Promise.all(placements.map(async ([server, id]) => ({
        queue: await readNativeInputQueue(server, id),
        history: await readNativeMessageSnapshot({ leapmuxServer: server }, id),
      })))
      const stateBefore = await readState()
      const initial = await identities()
      await tabById(page, agentId).click()
      const dialog = await composerRestart(page)
      const dialogNode = await dialog.elementHandle()
      const all = dialog.getByRole('radio', { name: /All Workers/ })
      const worker = dialog.getByRole('radio', { name: /This Worker/ })
      await expect(worker).toContainText('2 tabs')
      await worker.click()
      await expect(dialog).toContainText('2 Claude Code tabs')
      expect(await dialogNode!.evaluate(node => node.matches(':modal'))).toBe(true)
      await all.click()
      expect(await dialogNode!.evaluate(node => node.matches(':modal'))).toBe(true)
      await dialogNode!.dispose()
      await expect(dialog).toContainText('3 Claude Code tabs on 2 Workers')
      await dialog.getByText('View affected tabs').click()
      await expect(dialog.getByRole('checkbox')).toHaveCount(3)
      await expect(dialog.getByRole('checkbox', { name: /Other provider|short report/ })).toHaveCount(0)
      await dialog.getByRole('checkbox', { name: /Remote task/ }).uncheck()
      await expect(dialog).toContainText('1 excluded')
      await dialog.getByRole('button', { name: 'Cancel' }).click()
      await expect(page.getByTestId('composer-plus-trigger')).toBeFocused()
      expect(await selectedAgentTabId(page)).toBe(agentId)
      expect(await identities()).toEqual(initial)
      expect(await readState()).toEqual(stateBefore)
      expect(await inspectRoot(leapmuxServer, otherProvider)).toEqual(otherObservation)
      const attempts = await observeRestartAttempts(page)
      await composerRestart(page)
      await worker.press('Space')
      await dialog.getByRole('button', { name: 'Restart 2 Tabs' }).press('Enter')
      const results = page.getByRole('button', { name: 'View Results' })
      await results.click()
      await expect(dialog).toContainText('Restarted 2 of 2')
      await dialog.getByRole('button', { name: 'Done' }).click()
      const after = await identities()
      expect(after[0]).not.toBe(initial[0])
      expect(after[1]).not.toBe(initial[1])
      expect(after[2]).toBe(initial[2])
      expect((await inspectRoot(leapmuxServer, otherProvider)).processInstanceId).toBe(otherObservation.processInstanceId)
      expect(await attempts()).toBe(2)
      await tabById(page, far).click()
      const gate = 'fleet-held'
      modelScript.allowUnconsumed('The owner stops the remaining held turn.')
      await modelScript.queue({ text: 'Held remote work.', gate })
      await withCleanup(async () => {
        await sendMessage(page, modelScript.prompt('Keep this turn active.'))
        await modelScript.waitForGate(gate)
        await tabById(page, agentId).click()
        await composerRestart(page)
        await all.click()
        await expect(dialog).toContainText('1 tab has active work')
        await expect(dialog).toContainText('Remote task')
        await dialog.getByText('View affected tabs').click()
        await dialog.getByRole('checkbox', { name: /Remote task/ }).uncheck()
        await dialog.getByRole('button', { name: 'Restart 2 Tabs' }).click()
        await results.click()
        await dialog.getByRole('button', { name: 'Done' }).click()
        const idle = await identities()
        expect(idle[0]).not.toBe(after[0])
        expect(idle[1]).not.toBe(after[1])
        expect(idle[2]).toBe(after[2])
        await composerRestart(page)
        await all.click()
        const stop = dialog.getByRole('button', { name: 'Stop Work and Restart' })
        await expect(stop).toBeEnabled()
        // The remote turn finishes after inspection. The reviewed observation
        // cannot authorize a stop even though the agent is now idle.
        await modelScript.releaseGate(gate)
        await waitForNativeInputQueueIdle(remote.server, far, modelScript.testDeadline)
        await stop.click()
        await results.click()
        await expect(dialog).toContainText('Restarted 2 of 3')
        await expect(dialog.getByRole('listitem').filter({ hasText: 'Remote task' })).toContainText('Skipped')
        expect((await identities())[2]).toBe(initial[2])
        await dialog.getByRole('button', { name: 'Done' }).click()
        await tabById(page, far).click()
        await modelScript.queue({ text: 'Interrupted remote work.', gate: 'explicit-interrupt' })
        await sendMessage(page, modelScript.prompt('A second active turn.'))
        await modelScript.waitForGate('explicit-interrupt')
        await tabById(page, agentId).click()
        await composerRestart(page)
        await all.click()
        await stop.click()
        await results.click()
        await expect(dialog).toContainText('Restarted 3 of 3')
        expect((await identities())[2]).not.toBe(initial[2])
      }, async () => {
        await modelScript.releaseGateIfHeld(gate)
        await modelScript.releaseGateIfHeld('explicit-interrupt')
      })
    })
  })
})

test('waits for instructions from a background launch', setupFixtureRequired, async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  const title = 'Background restart instructions'
  await withNativeWorker(leapmuxServer, {
    workerName: 'Prompt fixture',
    dataDirPrefix: 'restart-prompt',
    env: { LEAPMUX_E2E_RESTART_PROMPT_AGENT: title },
  }, async ({ server }) => {
    await withTestWorkspace(server, 'prompt', async ({ workspaceId }) => {
      const first = await openAgentViaAPI(server, workspaceId, undefined, { title })
      const second = await openAgentViaAPI(server, workspaceId, undefined, { title: 'Second restart' })
      await waitForAgentStartupViaAPI(server.hubUrl, server.adminToken, server.workerId, workspaceId, 2)
      await openWorkspace(page, workspaceId)
      for (const id of [second, first]) {
        await tabById(page, id).click()
        await sendScriptedTurn(page, modelScript, sayExactly('Remember this launch.'))
      }
      await openWorkspace(page, authenticatedWorkspace.workspaceId)
      const old = await inspectRoot(server, second)
      await expandWorkspaceRow(page, workspaceId)
      const leaf = visibleOnly(sidebarLeaves(page, workspaceId).and(page.locator(tabIdSelector(first))))
      const restart = visibleOnly(page.locator('menu:popover-open').getByRole('menuitem', { name: 'Restart Agent…' }))
      await openRowMenu(leaf, leaf.getByTestId('workspace-tab-menu-trigger'), restart)
      await restart.click()
      const dialog = await restartDialog(page)
      await dialog.getByRole('radio', { name: /This Worker/ }).click()
      await dialog.getByRole('button', { name: 'Restart 2 Tabs' }).click()
      const review = visibleOnly(page.getByRole('button', { name: 'Review instructions' }))
      await expect(review).toBeVisible()
      expect(await selectedAgentTabId(page)).toBe(authenticatedWorkspace.agentId)
      expect(await inspectRoot(server, second)).toEqual(old)
      await review.click()
      await page.getByTestId('agent-startup-prompt-proceed').click()
      await page.getByRole('button', { name: 'View Results' }).click()
      await expect(dialog).toContainText('Restarted 2 of 2')
      expect((await inspectRoot(server, second)).processInstanceId).not.toBe(old.processInstanceId)
    })
  })
})
