import { randomUUID } from 'node:crypto'
import { mkdirSync, realpathSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { TabInsertion } from '../../src/generated/proto/leapmux/v1/tab_creation_pb'
import { WorkerTerminalService } from '../../src/generated/proto/leapmux/v1/terminal_pb'
import { test } from './fixtures'
import { getTestChannel } from './helpers/api'
import { nativeMessagesHoldingText, readNativeMessageSnapshot } from './helpers/nativeMessages'
import { nativeAgentById, nativeOptionValue, selectedAgentTab, selectedAgentTabId } from './helpers/nativeScenario'
import { sayExactly, sendScriptedTurn } from './helpers/scriptedTurn'
import { tabIdSelector } from './helpers/tabSelectors'
import { getTerminalText, waitForTerminalReady, waitForTerminalText } from './helpers/terminal'
import { clickContextMenuItem, expandWorkspaceRow, expectAgentTabCount, sidebarLeaves, tabById, terminalTabs } from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'

test('opens a fresh agent with the same settings from the tab bar', async ({ authenticatedWorkspace, leapmuxServer, page, modelScript }) => {
  const { agentId, workspaceId } = authenticatedWorkspace
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const marker = 'Only the original session knows this phrase'
  await sendScriptedTurn(page, modelScript, sayExactly(marker))
  const source = await nativeAgentById({ leapmuxServer }, agentId)
  expect(source?.agentSessionId).toBeTruthy()
  expect(nativeOptionValue(source!, 'permissionMode')).toBe('default')
  await clickContextMenuItem(tabById(page, agentId), page.getByRole('menuitem', { name: 'New Tab with Same Settings' }))
  await expectAgentTabCount(page, 2)
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId, 2)
  await expect(selectedAgentTab(page)).not.toHaveAttribute('data-tab-id', agentId)
  const newId = await selectedAgentTabId(page)
  const fresh = await nativeAgentById({ leapmuxServer }, newId)
  expect(fresh).toMatchObject({
    agentProvider: source!.agentProvider,
    workingDir: source!.workingDir,
    forkedFromAgentId: '',
  })
  for (const axis of ['model', 'effort', 'permissionMode']) {
    const value = nativeOptionValue(source!, axis)
    expect(value, axis).toBeTruthy()
    expect(nativeOptionValue(fresh!, axis), axis).toBe(value)
  }
  // Some providers assign a session ID only after the first prompt.
  const newMarker = 'Only the fresh session received this message'
  await sendScriptedTurn(page, modelScript, sayExactly(newMarker))
  const [original, copy] = await Promise.all([
    readNativeMessageSnapshot({ leapmuxServer }, agentId),
    readNativeMessageSnapshot({ leapmuxServer }, newId),
  ])
  expect(original.agentSessionId).toBe(source!.agentSessionId)
  expect(copy.agentSessionId).toBeTruthy()
  expect(copy.agentSessionId).not.toBe(original.agentSessionId)
  expect(nativeMessagesHoldingText(original.messages, marker)).not.toHaveLength(0)
  expect(nativeMessagesHoldingText(copy.messages, marker)).toHaveLength(0)
  expect(nativeMessagesHoldingText(copy.messages, newMarker)).not.toHaveLength(0)
  expect(nativeMessagesHoldingText(original.messages, newMarker)).toHaveLength(0)
})

test('opens a sibling shell from the sidebar without replaying its initial command', async ({ authenticatedWorkspace, leapmuxServer, page }) => {
  const { workspaceId, agentId } = authenticatedWorkspace
  const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
  const workingDir = realpathSync(dataDir)
  const shellStartDir = join(workingDir, randomUUID())
  mkdirSync(shellStartDir)
  const channel = await getTestChannel(hubUrl, adminToken)
  const tabId = randomUUID()
  await channel.callWorker(workerId, WorkerTerminalService.method.openTerminal, {
    workingDir,
    shellStartDir,
    shell: process.platform === 'win32'
      ? 'powershell.exe'
      : '/bin/sh',
    initialCommand: 'echo ORIGINAL_SHELL_ONLY',
    target: {
      case: 'creation',
      value: {
        tabId,
        placement: {
          workspaceId,
          destination: { case: 'firstLeaf', value: {} },
          insertion: TabInsertion.LAST,
          parentTabId: agentId,
        },
      },
    },
  })
  await tabById(page, tabId).click()
  await waitForTerminalText(page, 'ORIGINAL_SHELL_ONLY')
  await tabById(page, agentId).click()
  await expandWorkspaceRow(page, workspaceId)
  const leaf = (id: string) => sidebarLeaves(page, workspaceId).and(page.locator(tabIdSelector(id))).first()
  await clickContextMenuItem(leaf(tabId), page.getByRole('menuitem', { name: 'New Tab with Same Settings' }))
  await expect(terminalTabs(page)).toHaveCount(2)
  const fresh = terminalTabs(page).and(page.locator('[aria-selected="true"]'))
  await expect(fresh).toBeVisible()
  const newId = (await fresh.getAttribute('data-tab-id'))!
  expect(newId).not.toBe(tabId)
  await expect(leaf(newId)).toHaveAttribute('data-parent-tab-id', agentId)
  await waitForTerminalReady(page)
  expect(await getTerminalText(page)).not.toContain('ORIGINAL_SHELL_ONLY')
  const { terminals } = await channel.callWorker(workerId, WorkerTerminalService.method.listTerminals, {
    tabIds: [tabId, newId],
  })
  const source = terminals.find(t => t.terminalId === tabId)!
  expect(source.shell).toBeTruthy()
  const copy = terminals.find(t => t.terminalId === newId)!
  expect(copy).toMatchObject({ workingDir, shellStartDir, shell: source.shell })
  expect(copy.shellInstanceId).toBeTruthy()
  expect(copy.shellInstanceId).not.toBe(source.shellInstanceId)
})
