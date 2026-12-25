/**
 * The commands of the workspace titles, the branch review, and the attention list, against a live Hub, Worker, and
 * browser:
 *
 *   workspace pin|unpin|move-checkout, workspace scratch list|delete,
 *   workspace recovery-key export|import|start-over,
 *   git review status|mark|unmark|diff|send, git review comment create|list|delete,
 *   agent approve --permissions, tab snooze|dismiss, worker deregister (the key of the titles).
 */

import type { HubMethod } from './helpers/api'
import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { workspaceMetaEpoch } from '../../src/lib/metadataCrypto'
import { test } from './fixtures'
import { callHub, deleteWorkspaceViaAPI, openAgentViaAPI, signUpViaAPI, trackCreatedWorkspaces } from './helpers/api'
import { askInBackground, attentionEntry } from './helpers/backgroundPrompt'
import { finishCleanup } from './helpers/cleanup'
import { mintCLITokenForAdmin, mintInteractiveOAuthCLI, runCLI } from './helpers/cli'
import { spawnRegisteredWorker } from './helpers/nativeWorker'
import { stopProcess } from './helpers/process'
import { retryUntilPass } from './helpers/retryUntilPass'
import { createTestDirectory } from './helpers/runDirectory'
import { createServerOutput } from './helpers/serverOutput'
import { messageBubbles, openWorkspace, tabById, workspaceRow, workspaceRowTitle } from './helpers/ui'
import { closeTerminalViaAPI, waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { commitFile, createGitRepo, git } from './helpers/worktree'

interface ReviewStatus {
  branch: string
  base: string
  files: Array<{ path: string, status: string, viewed: string }>
  unreviewed_lines: number
}

interface ReviewComments {
  comments: Array<{ id: string, path: string, lines: string, text: string, quoted?: string }>
}

test('reviews a branch, and shows each mark and comment in the app', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
  const { workspaceId } = authenticatedEmptyWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const repo = createGitRepo(dataDir, 'cli-review')
  git(repo, ['checkout', '-b', 'feature'])
  commitFile(repo, 'src/login.ts', 'export const state = 1\nexport const verifier = 2\n', 'Add the login')
  commitFile(repo, 'src/session.ts', 'export const session = 3\n', 'Add the session')
  const agentId = await openAgentViaAPI(leapmuxServer, workspaceId, repo)
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
  await tabById(page, agentId).click()

  const status = async () => await runCLI(cli, ['git', 'review', 'status', '--dir', repo, '--worker', workerId]) as ReviewStatus
  const viewed = async () => Object.fromEntries((await status()).files.map(file => [file.path, file.viewed]))
  expect(await status()).toMatchObject({ branch: 'feature', base: 'main', unreviewed_lines: 3 })
  expect(await viewed()).toEqual({ 'src/login.ts': 'no', 'src/session.ts': 'no' })

  await page.getByTestId('files-filter-branch').click()
  const progress = page.getByTestId('files-branch-viewed')
  await expect(progress).toHaveText('0 of 2 viewed')
  await runCLI(cli, ['git', 'review', 'mark', 'src/login.ts', '--dir', repo, '--worker', workerId])
  expect(await viewed()).toEqual({ 'src/login.ts': 'viewed', 'src/session.ts': 'no' })
  await expect(progress).toHaveText('1 of 2 viewed')

  // A mark holds only for the content that the file had.
  writeFileSync(join(repo, 'src/login.ts'), 'export const state = 1\nexport const verifier = 42\n')
  expect(await viewed()).toEqual({ 'src/login.ts': 'changed', 'src/session.ts': 'no' })
  const { files } = await runCLI(cli, ['git', 'review', 'diff', '--dir', repo, '--worker', workerId]) as { files: Array<{ path: string, diff: string }> }
  expect(files.map(file => file.path)).toEqual(['src/login.ts'])
  expect(files[0]!.diff).toContain('-export const verifier = 2\n+export const verifier = 42\n')
  await runCLI(cli, ['git', 'review', 'unmark', 'src/login.ts', '--dir', repo, '--worker', workerId])
  expect(await viewed()).toEqual({ 'src/login.ts': 'no', 'src/session.ts': 'no' })

  const question = modelScript.prompt('Why does the verifier need this value?')
  await runCLI(cli, ['git', 'review', 'comment', 'create', 'src/login.ts:1-2', question, '--dir', repo, '--worker', workerId])
  await runCLI(cli, ['git', 'review', 'comment', 'create', 'src/session.ts:1', 'A mistake.', '--dir', repo, '--worker', workerId])
  const comments = async () => (await runCLI(cli, ['git', 'review', 'comment', 'list', '--dir', repo, '--worker', workerId]) as ReviewComments).comments
  const written = await comments()
  expect(written.map(({ path, lines, text }) => ({ path, lines, text }))).toEqual([
    { path: 'src/login.ts', lines: '1-2', text: question },
    { path: 'src/session.ts', lines: '1', text: 'A mistake.' },
  ])
  await runCLI(cli, ['git', 'review', 'comment', 'delete', written[1]!.id, '--dir', repo, '--worker', workerId])
  expect((await comments()).map(comment => comment.path)).toEqual(['src/login.ts'])

  await page.getByTestId('files-flat-list').getByText('src/login.ts').click()
  const draft = page.getByTestId('review-comment-draft').filter({ visible: true })
  await expect(draft).toHaveCount(1)
  await expect(draft).toContainText('Why does the verifier need this value?')

  await modelScript.queue({ text: 'It is the answer to everything.' })
  const sent = await runCLI(cli, ['git', 'review', 'send', agentId, '--dir', repo, '--worker', workerId]) as { id: string, comments: number }
  expect(sent).toMatchObject({ id: agentId, comments: 1 })
  await modelScript.waitForSteps()
  expect(await comments()).toEqual([])
  await expect(draft).toHaveCount(0)
  await tabById(page, agentId).click()
  await expect(messageBubbles(page).filter({ hasText: 'Review comments on the branch feature:' })).toContainText('Why does the verifier need this value?')
})

test('hides a prompt for some time, approves it with the Smart permissions, and dismisses the finished agent', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  void authenticatedWorkspace
  const { hubUrl, adminToken } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const { agentId, workspaceId, marker } = await askInBackground(leapmuxServer, cli, modelScript, 'Asks in the background')
  try {
    const entry = attentionEntry(page, agentId)
    await expect(entry).toBeVisible()
    const waiting = async () => (await runCLI(cli, ['tab', 'list', '--attention']) as { tabs: Array<{ id: string }> }).tabs.map(tab => tab.id)
    expect(await waiting()).toContain(agentId)

    const snoozed = await runCLI(cli, ['tab', 'snooze', agentId, '--duration', '1h']) as { snoozed_until: string }
    const minutes = (Date.parse(snoozed.snoozed_until) - Date.now()) / 60_000
    expect(minutes).toBeGreaterThan(55)
    expect(minutes).toBeLessThanOrEqual(60)
    await expect(entry).toHaveCount(0)
    expect(await waiting()).not.toContain(agentId)
    // The snooze hides the prompt and answers nothing.
    expect(existsSync(marker)).toBe(false)

    await modelScript.queue({ text: 'The marker exists.' })
    const mode = async () => (await runCLI(cli, ['agent', 'get', agentId]) as { permission_mode: string }).permission_mode
    expect(await mode()).toBe('default')
    expect(await runCLI(cli, ['agent', 'approve', agentId, '--permissions', 'smart'])).toMatchObject({
      agent_id: agentId,
      permission_preset_status: 'applied',
    })
    expect(await mode()).toBe('auto')
    await modelScript.waitForSteps()
    expect(readFileSync(marker, 'utf8')).toBe('approved')

    // The end of the turn is something new, so the entry returns before the hour ends.
    await expect(entry).toHaveAttribute('data-tier', 'ready')
    expect(await runCLI(cli, ['tab', 'dismiss', agentId])).toEqual({ tabs: [{ id: agentId, dismissed: true }] })
    await expect(entry).toHaveCount(0)
    expect(await waiting()).not.toContain(agentId)
  }
  finally {
    await deleteWorkspaceViaAPI(hubUrl, adminToken, workspaceId)
  }
})

test('pins a workspace, moves a checkout to a new workspace, and deletes a scratch folder', async ({ page, authenticatedEmptyWorkspace, leapmuxServer }) => {
  const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
  const { workspaceId } = authenticatedEmptyWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const workspaces = await trackCreatedWorkspaces(hubUrl, adminToken)
  try {
    const row = workspaceRow(page, workspaceId)
    await runCLI(cli, ['workspace', 'pin', workspaceId])
    await expect(row.getByTestId('workspace-pinned')).toBeVisible()
    await runCLI(cli, ['workspace', 'unpin', workspaceId])
    await expect(row.getByTestId('workspace-pinned')).toHaveCount(0)

    const repo = createGitRepo(dataDir, 'cli-move')
    git(repo, ['checkout', '-b', 'move-this'])
    const inRepo = await openAgentViaAPI(leapmuxServer, workspaceId, repo)
    const repoOnDefault = createGitRepo(dataDir, 'cli-move-default')
    const onDefault = await openAgentViaAPI(leapmuxServer, workspaceId, repoOnDefault)
    const elsewhere = await openAgentViaAPI(leapmuxServer, workspaceId, createTestDirectory('cli-stays-'))
    await expect(tabById(page, elsewhere)).toBeVisible()
    // The Worker states the checkout of a tab a moment after the tab opens.
    const moveCheckout = async (path: string) => await retryUntilPass(async () =>
      await runCLI(cli, ['workspace', 'move-checkout', workspaceId, path]) as { id: string, title: string, moved: string[] })
    const moved = await moveCheckout(repo)
    expect(moved).toMatchObject({ title: 'move-this', moved: [inRepo] })
    await expect(workspaceRowTitle(page, moved.id)).toHaveText('move-this')
    await expect(workspaceRow(page, moved.id)).toHaveAttribute('data-place-kind', 'checkout')
    await expect(workspaceRow(page, moved.id).getByTestId('workspace-place'), 'the title says the branch').toHaveCount(0)
    await expect(tabById(page, inRepo)).toHaveCount(0)

    // No tab uses the worktree inside the repository, so the tabs of the repository must not move in its place.
    const idleWorktree = join(repoOnDefault, 'worktrees', 'idle')
    git(repoOnDefault, ['worktree', 'add', '-b', 'idle', idleWorktree])
    await expect(runCLI(cli, ['workspace', 'move-checkout', workspaceId, idleWorktree, '--archive'])).rejects.toMatchObject({
      message: expect.stringContaining('works in a Git checkout that holds'),
    })
    await expect(tabById(page, onDefault)).toBeVisible()

    // The name of the default branch says nothing about the work, so the folder of the repository gives the title.
    const movedDefault = await moveCheckout(repoOnDefault)
    expect(movedDefault).toMatchObject({ title: 'cli-move-default', moved: [onDefault] })
    await expect(workspaceRowTitle(page, movedDefault.id)).toHaveText('cli-move-default')
    await expect(workspaceRow(page, movedDefault.id).getByTestId('workspace-place')).toHaveText('· main')
    await expect(tabById(page, onDefault)).toHaveCount(0)
    await expect(tabById(page, elsewhere)).toBeVisible()
    await openWorkspace(page, moved.id)
    await expect(tabById(page, inRepo)).toBeVisible()

    const folders = async () => (await runCLI(cli, ['workspace', 'scratch', 'list', '--worker', workerId]) as { folders: Array<{ id: string, path: string }> }).folders
    const before = new Set((await folders()).map(folder => folder.id))
    const terminal = await runCLI(cli, ['terminal', 'open', '--scratch', '--workspace', workspaceId, '--worker', workerId]) as { id: string }
    const added = (await folders()).filter(folder => !before.has(folder.id))
    expect(added).toHaveLength(1)
    const [folder] = added
    const scratchId = folder!.id
    writeFileSync(join(folder!.path, 'notes.txt'), 'An idea.\n')
    await expect(runCLI(cli, ['workspace', 'scratch', 'delete', scratchId, '--worker', workerId])).rejects.toMatchObject({
      message: expect.stringContaining('a tab uses this folder'),
    })
    expect(existsSync(folder!.path)).toBe(true)
    await closeTerminalViaAPI(hubUrl, adminToken, workerId, terminal.id)
    await runCLI(cli, ['workspace', 'scratch', 'delete', scratchId, '--worker', workerId])
    expect(existsSync(folder!.path)).toBe(false)
    expect((await folders()).map(candidate => candidate.id)).not.toContain(scratchId)
  }
  finally {
    await workspaces.deleteAll()
  }
})

test('moves the key of the titles to another computer, and starts over without it', async ({ leapmuxServer }) => {
  // This user has no Worker, so a computer gets the key only from a Recovery Key.
  const { hubUrl } = leapmuxServer
  const username = `recovery-key-${Date.now()}`
  const password = 'Recovery-Key-E2E-Pass-2026!'
  const cookie = await signUpViaAPI(hubUrl, username, password, '', `${username}@test.local`)
  const signIn = (deviceName: string) => mintInteractiveOAuthCLI({ hubUrl, adminToken: cookie }, {
    password,
    deviceName,
    // The key of the titles belongs to the account, so its first use needs account:write.
    scopes: ['account:read', 'account:write', 'workspace:read', 'workspace:write', 'worker:read'],
    elevate: false,
  })
  const first = await signIn('first-computer')
  const titles = async (computer: typeof first) => (await runCLI(computer, ['workspace', 'list']) as {
    workspaces: Array<{ title: string, locked?: boolean }>
  }).workspaces.map(({ title, locked = false }) => ({ title, locked }))

  await runCLI(first, ['workspace', 'create', 'Quarterly plan'])
  expect(await titles(first)).toEqual([{ title: 'Quarterly plan', locked: false }])
  const file = join(createTestDirectory('recovery-key-'), 'key.txt')
  await runCLI(first, ['workspace', 'recovery-key', 'export', '--output', file])
  expect(readFileSync(file, 'utf8')).toMatch(/^LMXR1-/m)

  const second = await signIn('second-computer')
  expect(await titles(second)).toEqual([{ title: '(locked)', locked: true }])
  expect(await runCLI(second, ['workspace', 'recovery-key', 'import', file])).toMatchObject({ imported: true })
  expect(await titles(second)).toEqual([{ title: 'Quarterly plan', locked: false }])
  // A computer that has the key has no reason to give up the titles.
  await expect(runCLI(second, ['workspace', 'recovery-key', 'start-over', '--yes'])).rejects.toMatchObject({ code: 'conflict' })

  const third = await signIn('third-computer')
  await expect(runCLI(third, ['workspace', 'create', 'Fresh start'])).rejects.toMatchObject({ code: 'conflict' })
  await expect(runCLI(third, ['workspace', 'recovery-key', 'start-over'])).rejects.toMatchObject({ code: 'usage' })
  expect(await runCLI(third, ['workspace', 'recovery-key', 'start-over', '--yes'])).toMatchObject({ started_over: true })
  await runCLI(third, ['workspace', 'create', 'Fresh start'])
  const after = await titles(third)
  expect(after).toHaveLength(2)
  expect(after).toContainEqual({ title: 'Fresh start', locked: false })
  expect(after).toContainEqual({ title: '(locked)', locked: true })
})

test('replaces the key of the titles when it removes a Worker', async ({ leapmuxServer }) => {
  const { hubUrl, adminToken } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const workspaces = await trackCreatedWorkspaces(hubUrl, adminToken)
  const read = async <T>(method: HubMethod) => await callHub<T>(hubUrl, method, {}, { cookie: adminToken, operation: 'read the key of the titles' })
  const titleEpoch = async (workspaceId: string) => {
    const rows = await read<{ workspaces: Array<{ id: string, sealedMeta: string }> }>('WorkspaceService/ListWorkspaces')
    return workspaceMetaEpoch(Buffer.from(rows.workspaces.find(row => row.id === workspaceId)!.sealedMeta, 'base64'))
  }
  const create = async (title: string) => (await runCLI(cli, ['workspace', 'create', title]) as { id: string }).id
  const second = await spawnRegisteredWorker({ hubUrl, adminToken }, {
    name: 'cli-knows-the-title-key',
    dataDir: createTestDirectory('cli-removed-worker-'),
    env: leapmuxServer.agentEnv,
    output: createServerOutput(),
  })
  try {
    const before = await create('Before the removal')
    const epoch = await titleEpoch(before)

    expect(await runCLI(cli, ['worker', 'deregister', second.workerId])).toEqual({ id: second.workerId, deregistered: true })
    // The next title would also replace a key that the removed Worker knows, so the key must be new before it.
    const { head } = await read<{ head: { currentEpoch: number, rotationRequired?: boolean } }>('AccountKeyService/GetAccountKeyHead')
    expect(head.currentEpoch).toBe(epoch + 1)
    expect(head.rotationRequired ?? false).toBe(false)

    const after = await create('After the removal')
    expect(await titleEpoch(after)).toBe(epoch + 1)
    expect(await titleEpoch(before), 'the old title keeps its key').toBe(epoch)
    const listed = (await runCLI(cli, ['workspace', 'list']) as { workspaces: Array<{ id: string, title: string, locked?: boolean }> }).workspaces
    const titleOf = (workspaceId: string) => listed.find(row => row.id === workspaceId)
    expect(titleOf(before)).toMatchObject({ title: 'Before the removal' })
    expect(titleOf(after)).toMatchObject({ title: 'After the removal' })
  }
  finally {
    await finishCleanup([stopProcess(second.proc), workspaces.deleteAll()])
  }
})
