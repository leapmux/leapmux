import { execFileSync } from 'node:child_process'
import { readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { deferred } from '../../src/test-support/async'
import { test } from './fixtures'
import { createWorkspaceViaAPI, sqliteTextLiteral } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { openLocalDraft } from './helpers/localDraft'
import { withNativeWorker } from './helpers/nativeWorker'
import { bashToolCall } from './helpers/providerToolCalls'
import { expectToastRecorded, getRecordedToasts } from './helpers/toast'
import { armTurnEndSound, expectDoorbellCount, observeSettledReceipts, sendToolUsingTurn, soundReceiptCursor, TOOL_USING_PROMPT, waitForIdleSoundReceipt } from './helpers/turnEndSound'
import { branchGroupRow, clickBranchMenuItem, loginViaToken, openWorkspace, tabById } from './helpers/ui'
import { waitForAgentStartupViaAPI, waitForWorkerAgentsClosed } from './helpers/workerTabs'
import { addWorktree, branchExists, createGitRepo, git, waitForPathDeleted, waitForPathExists } from './helpers/worktree'

test('keeps child completions quiet and removes only the selected worktree on cascade close', async ({ page, leapmuxServer, modelScript }) => {
  const { dataDir, hubUrl, adminToken, adminUserId, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const parentRepo = createGitRepo(dataDir, 'cascade-parent-repo')
  const childRepo = createGitRepo(dataDir, 'cascade-child-repo')
  const parentDir = addWorktree(parentRepo, dataDir, 'parent-checkout', 'parent-branch')
  const childDir = addWorktree(childRepo, dataDir, 'child-checkout', 'child-branch')
  const debugDir = addWorktree(parentRepo, dataDir, 'debug-checkout', 'debug-branch')
  const uncommittedFile = join(debugDir, 'local-notes.txt')
  writeFileSync(uncommittedFile, 'Keep these local notes.\n')
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Cascade close')
  const parent = await runCLI(cli, [
    'agent',
    'open',
    '--workspace',
    workspaceId,
    '--worker',
    workerId,
    '--dir',
    parentDir,
    '--provider',
    'claude',
    '--title',
    'Parent agent',
  ]) as { id: string }
  const child = await runCLI(cli, [
    'agent',
    'open',
    '--parent',
    parent.id,
    '--worker',
    workerId,
    '--dir',
    childDir,
    '--provider',
    'claude',
    '--title',
    'Child agent',
  ]) as { id: string }
  const debug = await runCLI(cli, [
    'terminal',
    'open',
    '--parent',
    child.id,
    '--worker',
    workerId,
    '--dir',
    debugDir,
    '--title',
    'Debug shell',
  ]) as { id: string }
  const unrelated = await runCLI(cli, [
    'terminal',
    'open',
    '--workspace',
    workspaceId,
    '--worker',
    workerId,
    '--dir',
    childRepo,
    '--title',
    'Unrelated shell',
  ]) as { id: string }
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)

  await loginViaToken(page, adminToken)
  await openWorkspace(page, workspaceId)
  await armTurnEndSound(page, adminUserId, 'ding-dong')
  await tabById(page, parent.id).click()
  const gate = 'finish-child'
  const childAfter = await soundReceiptCursor(page)
  const childStart = await modelScript.queue(
    {
      toolCalls: [bashToolCall(AgentProvider.CLAUDE_CODE, 'pwd-call', 'pwd')],
    },
    {
      text: 'The working directory is above.',
      gate,
    },
  )
  await runCLI(cli, ['agent', 'send', child.id, modelScript.prompt(TOOL_USING_PROMPT)])
  await modelScript.waitForSteps(childStart + 2)
  await modelScript.releaseGate(gate)
  await waitForIdleSoundReceipt(page, { agentId: child.id, after: childAfter })
  await expectDoorbellCount(page, 0)
  await expect(tabById(page, child.id).getByTestId('tab-notification')).toHaveCount(0)

  const rootBoundary = await sendToolUsingTurn(page, modelScript)
  await waitForIdleSoundReceipt(page, rootBoundary)
  await expectDoorbellCount(page, 1)

  const busyGate = 'keep-child-working-during-close'
  await tabById(page, child.id).click()
  await sendToolUsingTurn(page, modelScript, { answerGate: busyGate })
  const local = await openLocalDraft(page, 'Keep this draft during cascade close')
  await tabById(page, parent.id).click()

  await page.keyboard.press(process.platform === 'darwin'
    ? 'Meta+w'
    : 'Control+w')
  const dialog = page.getByRole('dialog', { name: 'Close Tabs' })
  await expect(dialog).toBeVisible()
  await expect(dialog.getByRole('region', { name: 'Activity for Child agent' })).toBeVisible()
  await expect(dialog.getByText('Debug shell', { exact: true })).toBeVisible()
  const debugGroup = dialog.getByRole('group', { name: 'debug-branch' })
  await expect(debugGroup.getByRole('radio', { name: 'Keep Worktree' })).toHaveAttribute('aria-checked', 'true')
  await expect(debugGroup.getByRole('radio', { name: 'Force Delete' })).toBeEnabled()
  const checkout = dialog.getByRole('group', { name: 'child-branch' })
  await checkout.getByRole('radio', { name: 'Delete Worktree' }).click()
  await expect(checkout.getByText('Deleting the worktree also deletes its branch.', { exact: true })).toBeVisible()
  const close = dialog.getByRole('button', { name: 'Close 3 Tabs and Delete 1 Worktree' })
  const variant = await close.getAttribute('data-variant')
  await close.click()
  const confirm = dialog.getByRole('button', { name: 'Confirm Close 3 Tabs and Delete 1 Worktree' })
  expect(await confirm.getAttribute('data-variant')).toBe(variant)
  await confirm.click()
  await expect(tabById(page, parent.id)).toHaveCount(0)
  await expect(tabById(page, child.id)).toHaveCount(0)
  await expect(tabById(page, debug.id)).toHaveCount(0)
  await expect(tabById(page, unrelated.id)).toBeVisible()
  await expect(local).toHaveCount(1)
  await modelScript.releaseGate(busyGate)
  await waitForWorkerAgentsClosed({ leapmuxServer }, [parent.id, child.id])
  await waitForPathDeleted(childDir)
  await waitForPathExists(parentDir)
  await waitForPathExists(uncommittedFile)
  await expect.poll(() => branchExists(childRepo, 'child-branch')).toBe(false)
})

test('removes one selected checkout and keeps the linked checkout used by a late File tab', async ({ page, leapmuxServer }) => {
  const { dataDir, hubUrl, adminToken, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const repository = createGitRepo(dataDir, 'mixed-removal-repo')
  const working = addWorktree(repository, dataDir, 'mixed-working-checkout', 'mixed-working')
  const linked = addWorktree(repository, dataDir, 'mixed-linked-checkout', 'mixed-linked')
  const filePath = join(linked, 'README.md')
  const fileContents = readFileSync(filePath, 'utf8')
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Mixed checkout close')
  const parent = await runCLI(cli, [
    'terminal',
    'open',
    '--workspace',
    workspaceId,
    '--worker',
    workerId,
    '--dir',
    working,
    '--title',
    'Mixed checkout shell',
  ]) as { id: string }
  const child = await runCLI(cli, [
    'file',
    'open',
    filePath,
    '--parent',
    parent.id,
    '--worker',
    workerId,
    '--dir',
    working,
  ]) as { id: string }

  await loginViaToken(page, adminToken)
  await openWorkspace(page, workspaceId)
  await tabById(page, parent.id).click()
  await page.keyboard.press(process.platform === 'darwin'
    ? 'Meta+w'
    : 'Control+w')
  const dialog = page.getByRole('dialog', { name: 'Close Tabs' })
  const workingRow = dialog.getByRole('group', { name: 'mixed-working' })
  const linkedRow = dialog.getByRole('group', { name: 'mixed-linked' })
  await expect(dialog.getByRole('list').getByText('README.md', { exact: true })).toHaveCount(1)
  await expect(workingRow.getByText('2 tabs use this checkout')).toBeVisible()
  await expect(linkedRow.getByText('1 tab uses this checkout')).toBeVisible()
  await workingRow.getByRole('radio', { name: 'Delete Worktree' }).click()
  await linkedRow.getByRole('radio', { name: 'Delete Worktree' }).click()
  await dialog.getByRole('button', { name: 'Close 2 Tabs and Delete 2 Worktrees' }).click()

  const releaseReceipt = deferred<void>()
  const routePattern = '**/leapmux.v1.LayoutService/ExecuteLayoutCommands'
  let hubAcceptedClose = false
  await page.route(routePattern, async (route) => {
    const response = await route.fetch()
    if (response.ok()) {
      // The Hub commits the real batch. The browser starts Worker teardown
      // only after it reads the acknowledgment.
      hubAcceptedClose = true
      await releaseReceipt.promise
    }
    await route.fulfill({ response })
  })
  try {
    await dialog.getByRole('button', { name: 'Confirm Close 2 Tabs and Delete 2 Worktrees' }).click()
    await expect.poll(() => hubAcceptedClose).toBe(true)
    const closed = await runCLI(cli, [
      'tab',
      'list',
      '--workspace',
      workspaceId,
    ]) as { tabs: { id: string }[] }
    expect(closed.tabs.map(tab => tab.id)).not.toContain(parent.id)
    expect(closed.tabs.map(tab => tab.id)).not.toContain(child.id)
    const late = await runCLI(cli, [
      'file',
      'open',
      filePath,
      '--workspace',
      workspaceId,
      '--worker',
      workerId,
      '--dir',
      repository,
    ]) as { id: string }
    await expect(tabById(page, late.id)).toBeVisible()
    releaseReceipt.resolve()
    await expect(dialog).toBeHidden()
    await expect(tabById(page, parent.id)).toHaveCount(0)
    await expect(tabById(page, child.id)).toHaveCount(0)
    await expect(tabById(page, late.id)).toBeVisible()
    await waitForPathDeleted(working)
    await expectToastRecorded(page, 'open tabs still use this checkout')
    expect(readFileSync(filePath, 'utf8')).toBe(fileContents)
    await expect.poll(() => branchExists(repository, 'mixed-working')).toBe(false)
    expect(branchExists(repository, 'mixed-linked')).toBe(true)
  }
  finally {
    releaseReceipt.resolve()
    await page.unroute(routePattern)
  }
})

test('keeps the checkout with unconfirmed File cleanup and removes an independent checkout', async ({ page, leapmuxServer }) => {
  const { dataDir, hubUrl, adminToken, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const repository = createGitRepo(dataDir, 'teardown-proof-file-repo')
  const independentRepo = createGitRepo(dataDir, 'teardown-proof-independent-repo')
  const working = addWorktree(repository, dataDir, 'teardown-proof-working', 'proof-working')
  const linked = addWorktree(repository, dataDir, 'teardown-proof-linked', 'proof-linked')
  const independent = addWorktree(independentRepo, dataDir, 'teardown-proof-independent', 'proof-independent')
  const filePath = join(linked, 'README.md')
  const fileContents = readFileSync(filePath, 'utf8')
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Checkout teardown proof')
  const parent = await runCLI(cli, [
    'terminal',
    'open',
    '--workspace',
    workspaceId,
    '--worker',
    workerId,
    '--dir',
    independent,
    '--title',
    'Independent checkout shell',
  ]) as { id: string }
  const child = await runCLI(cli, [
    'file',
    'open',
    filePath,
    '--parent',
    parent.id,
    '--worker',
    workerId,
    '--dir',
    working,
  ]) as { id: string }

  await loginViaToken(page, adminToken)
  await openWorkspace(page, workspaceId)
  const local = await openLocalDraft(page, 'Keep this draft during checked teardown')
  await tabById(page, parent.id).click()
  await page.keyboard.press(process.platform === 'darwin'
    ? 'Meta+w'
    : 'Control+w')
  const dialog = page.getByRole('dialog', { name: 'Close Tabs' })
  for (const name of ['proof-linked', 'proof-independent']) {
    await dialog.getByRole('group', { name }).getByRole('radio', { name: 'Delete Worktree' }).click()
  }
  await dialog.getByRole('button', { name: 'Close 2 Tabs and Delete 2 Worktrees' }).click()

  const database = join(dataDir, 'worker', 'worker.db')
  const tabId = sqliteTextLiteral(child.id)
  const executeSQL = (sql: string) => execFileSync('sqlite3', ['-cmd', '.timeout 5000', database, sql], { encoding: 'utf8' }).trim()
  // Fail the final Worker write for this tab after its real payload has been retired.
  executeSQL(`
    CREATE TRIGGER fail_file_teardown_confirmation BEFORE UPDATE OF teardown_pending ON tab_creations
    WHEN OLD.tab_id = ${tabId} AND OLD.teardown_pending = 1 AND NEW.teardown_pending = 0
    BEGIN SELECT RAISE(ABORT, 'unavailable teardown confirmation'); END;
  `)
  try {
    await dialog.getByRole('button', { name: 'Confirm Close 2 Tabs and Delete 2 Worktrees' }).click()
    await expect(dialog).toBeHidden()
    await expect(tabById(page, child.id)).toHaveCount(0)
    await expect(tabById(page, parent.id)).toHaveCount(0)
    await expect(local).toHaveCount(1)
    await expect.poll(async () => (await getRecordedToasts(page)).some(({ message }) =>
      message.includes(linked) && message.includes(parent.id) && message.includes(child.id)
      && message.includes('The Worker refused to remove') && message.includes('a tab that uses this checkout is still stopping'),
    )).toBe(true)
    await waitForPathDeleted(independent)
    expect(readFileSync(filePath, 'utf8')).toBe(fileContents)
    expect(branchExists(repository, 'proof-linked')).toBe(true)
    await expect.poll(() => branchExists(independentRepo, 'proof-independent')).toBe(false)
    expect(executeSQL(`
      SELECT (SELECT COUNT(*) FROM worker_tab_payloads WHERE tab_id = ${tabId}) || ':' || teardown_pending
      FROM tab_creations WHERE tab_id = ${tabId};
    `)).toBe('0:1')
  }
  finally {
    executeSQL('DROP TRIGGER fail_file_teardown_confirmation;')
  }
})

test('requires another worktree confirmation when a new independent tab uses the checkout', async ({ page, leapmuxServer }) => {
  const { dataDir, hubUrl, adminToken, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const repository = createGitRepo(dataDir, 'worktree-review-refresh-repo')
  const checkout = addWorktree(repository, dataDir, 'worktree-review-refresh', 'review-refresh')
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Worktree review refresh')
  const openTerminal = (title: string) => runCLI(cli, [
    'terminal',
    'open',
    '--workspace',
    workspaceId,
    '--worker',
    workerId,
    '--dir',
    checkout,
    '--title',
    title,
  ]) as Promise<{ id: string }>
  const original = await openTerminal('Original checkout shell')
  await loginViaToken(page, adminToken)
  await openWorkspace(page, workspaceId)
  const branch = branchGroupRow(page, workspaceId).filter({ hasText: 'review-refresh' })
  await clickBranchMenuItem(branch, 'Delete Worktree…')
  const dialog = page.getByRole('dialog', { name: 'Delete Worktree', exact: true })
  const deleteButton = dialog.getByRole('button', { name: 'Delete Worktree' })
  const confirm = dialog.getByRole('button', { name: 'Confirm?' })
  await expect(dialog.getByText('1 terminal will be stopped.')).toBeVisible()
  await deleteButton.click()
  const arrival = await openTerminal('New independent shell')
  await confirm.click()
  await expectToastRecorded(page, 'The tabs affected by this checkout changed.')
  await expect(dialog.getByText('2 terminals will be stopped.')).toBeVisible()
  await expect(tabById(page, original.id)).toBeVisible()
  await expect(tabById(page, arrival.id)).toBeVisible()
  await waitForPathExists(checkout)

  await deleteButton.click()
  await confirm.click()
  await expect(dialog).toBeHidden()
  await expect(tabById(page, original.id)).toHaveCount(0)
  await expect(tabById(page, arrival.id)).toHaveCount(0)
  await waitForPathDeleted(checkout)
  await expect.poll(() => branchExists(repository, 'review-refresh')).toBe(false)
})

test('states an unverified file checkout once and closes without removing a checkout', async ({ page, leapmuxServer }) => {
  const { dataDir, hubUrl, adminToken, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const repository = createGitRepo(dataDir, 'unverified-file-repo')
  const fileRepo = createGitRepo(dataDir, 'unverified-file-source')
  const working = addWorktree(repository, dataDir, 'unverified-file-working', 'unverified-working')
  const filePath = join(fileRepo, 'README.md')
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Unverified file checkout')
  const parent = await runCLI(cli, [
    'terminal',
    'open',
    '--workspace',
    workspaceId,
    '--worker',
    workerId,
    '--dir',
    working,
    '--title',
    'Unverified checkout shell',
  ]) as { id: string }
  const child = await runCLI(cli, [
    'file',
    'open',
    filePath,
    '--parent',
    parent.id,
    '--worker',
    workerId,
    '--dir',
    working,
  ]) as { id: string }
  // A hidden tracked file leaves checkout discovery intact. The reviewed status
  // check refuses the repository that holds the file, and only that repository.
  git(fileRepo, ['update-index', '--assume-unchanged', 'README.md'])

  await loginViaToken(page, adminToken)
  await openWorkspace(page, workspaceId)
  await tabById(page, parent.id).click()
  await page.keyboard.press(process.platform === 'darwin'
    ? 'Meta+w'
    : 'Control+w')
  const dialog = page.getByRole('dialog', { name: 'Close Tabs' })
  const workingRow = dialog.getByRole('group', { name: 'unverified-working' })
  const fileRow = dialog.getByRole('group', { name: 'main' })
  const reason = 'The Git index hides tracked files (skip-worktree or assume-unchanged)'
  await expect(dialog.getByText(reason)).toHaveCount(1)
  await expect(fileRow.getByText(reason)).toBeVisible()
  await expect(fileRow.getByText('1 tab uses this checkout')).toBeVisible()
  // The refusal of the repository that holds the file leaves the removal
  // choice of the other checkout intact.
  await workingRow.getByRole('radio', { name: 'Delete Worktree' }).click()
  await expect(dialog.getByRole('button', { name: 'Close 2 Tabs and Delete 1 Worktree' })).toBeVisible()
  await workingRow.getByRole('radio', { name: 'Keep Worktree' }).click()

  await dialog.getByRole('button', { name: 'Close 2 Tabs' }).click()
  await expect(dialog).toBeHidden()
  await expect(tabById(page, parent.id)).toHaveCount(0)
  await expect(tabById(page, child.id)).toHaveCount(0)
  await waitForPathExists(working)
  expect(readFileSync(filePath, 'utf8')).toBe('# Test\n')
})

const crossWorkerTest = test.extend<{ childWorkerId: string }>({
  childWorkerId: async ({ leapmuxServer }, use) => {
    await withNativeWorker(leapmuxServer, {
      dataDirPrefix: 'child-close-worker',
      workerName: 'Child close Worker',
    }, async ({ workerId }) => use(workerId))
  },
})

for (const kind of [
  'main grid',
  'floating inner grid',
  'floating root grid',
  'floating window',
] as const) {
  crossWorkerTest(`closes a busy descendant outside the ${kind} from its chrome`, async ({ page, leapmuxServer, modelScript, childWorkerId }) => {
    const { dataDir, hubUrl, adminToken, workerId } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const repo = createGitRepo(dataDir, `close-${kind.replaceAll(' ', '-')}`)
    const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, `Close ${kind}`)
    interface Node {
      node_id: string
      children?: Node[]
    }
    const readMain = () => runCLI(cli, ['layout', 'get', workspaceId]) as Promise<{ root_node_id: string, tree: Node }>
    const addWindow = () => runCLI(cli, [
      'window',
      'create',
      workspaceId,
      '--x',
      '0.55',
      '--y',
      '0.12',
      '--width',
      '0.4',
      '--height',
      '0.65',
    ]) as Promise<{ id: string, root_node_id: string }>
    const main = await readMain()
    const window = await addWindow()
    const inMain = kind === 'main grid'
    const chromeRoot = inMain ? main.root_node_id : window.root_node_id
    const outside = inMain ? window.root_node_id : main.root_node_id
    const list = async () => (await runCLI(cli, [
      'tab',
      'list',
      '--workspace',
      workspaceId,
    ]) as { tabs: { id: string, tile_id: string }[] }).tabs
    const parent = await runCLI(cli, [
      'agent',
      'open',
      '--tile',
      chromeRoot,
      '--worker',
      workerId,
      '--dir',
      repo,
      '--provider',
      'claude',
      '--title',
      'Inside the close target',
    ]) as { id: string }
    let gridTarget = chromeRoot
    if (kind === 'floating inner grid') {
      await runCLI(cli, [
        'tile',
        'split',
        chromeRoot,
        '--direction',
        'horizontal',
      ])
      gridTarget = (await list()).find(tab => tab.id === parent.id)!.tile_id
    }
    if (kind !== 'floating window') {
      await runCLI(cli, [
        'tile',
        'make-grid',
        gridTarget,
        '--rows',
        '1',
        '--cols',
        '2',
      ])
    }
    const child = await runCLI(cli, [
      'agent',
      'open',
      '--tile',
      outside,
      '--parent',
      parent.id,
      '--worker',
      childWorkerId,
      '--dir',
      repo,
      '--provider',
      'claude',
      '--title',
      'Outside busy child',
    ]) as { id: string }
    const survivor = await runCLI(cli, [
      'terminal',
      'open',
      '--tile',
      outside,
      '--worker',
      workerId,
      '--dir',
      repo,
      '--title',
      'Independent shell',
    ]) as { id: string }
    expect((await list()).find(tab => tab.id === child.id)?.tile_id).toBe(outside)
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
    await waitForAgentStartupViaAPI(hubUrl, adminToken, childWorkerId, workspaceId)
    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)
    await tabById(page, child.id).click()
    await observeSettledReceipts(page)
    const gate = 'keep-descendant-busy'
    await sendToolUsingTurn(page, modelScript, { answerGate: gate })
    const chrome = kind === 'floating window'
      ? page.getByTestId('floating-window-close')
      : page.getByTestId('close-grid')
    await chrome.click()
    const review = page.getByRole('dialog', { name: 'Close Tabs' })
    await expect(review.getByRole('region', { name: 'Activity for Outside busy child' })).toBeVisible()

    if (kind === 'floating window') {
      // Change the physical set after the browser captured its review. The new
      // terminal shares an already protected checkout, so the old Git rows
      // cannot stand in for the Hub's exact layout guard.
      const arrival = await runCLI(cli, [
        'terminal',
        'open',
        '--tile',
        chromeRoot,
        '--worker',
        workerId,
        '--dir',
        repo,
        '--title',
        'New arrival in window',
      ]) as { id: string }
      await review.getByRole('button', { name: 'Close 2 Tabs' }).click()
      await expect(review.getByText('New arrival in window', { exact: true })).toBeVisible()
      expect((await list()).map(tab => tab.id)).toEqual(expect.arrayContaining([parent.id, child.id, arrival.id]))
      await review.getByRole('button', { name: 'Close 3 Tabs' }).click()
      await expect(tabById(page, arrival.id)).toHaveCount(0)
    }
    else {
      await review.getByRole('button', { name: 'Close 2 Tabs' }).click()
    }
    await expect(tabById(page, parent.id)).toHaveCount(0)
    await expect(tabById(page, child.id)).toHaveCount(0)
    await expect(tabById(page, survivor.id)).toBeVisible()
    if (kind === 'floating root grid' || kind === 'floating window')
      await expect(page.getByTestId('floating-window')).toHaveCount(0)
    else
      await expect(page.getByTestId('floating-window')).toHaveCount(1)
    await modelScript.releaseGate(gate)
    await Promise.all([
      waitForWorkerAgentsClosed({ leapmuxServer }, [parent.id]),
      waitForWorkerAgentsClosed({
        leapmuxServer: { ...leapmuxServer, workerId: childWorkerId },
      }, [child.id]),
    ])
  })
}
