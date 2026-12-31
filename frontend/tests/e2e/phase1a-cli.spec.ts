/**
 * The commands of the workspace titles, the branch review, and the attention list, against a live Hub, Worker, and
 * browser:
 *
 *   workspace pin|unpin|move-checkout, workspace scratch list|delete,
 *   git review status|mark|unmark|diff|send, git review comment create|list|delete,
 *   agent approve --permissions, tab snooze|dismiss.
 */

import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { createWorkspaceViaAPI, deleteWorkspaceViaAPI, openAgentViaAPI, signUpViaAPI, trackCreatedWorkspaces } from './helpers/api'
import { askInBackground, attentionEntry } from './helpers/backgroundPrompt'
import { mintCLITokenForAdmin, mintInteractiveOAuthCLI, runCLI } from './helpers/cli'
import { retryUntilPass } from './helpers/retryUntilPass'
import { createTestDirectory } from './helpers/runDirectory'
import { messageBubbles, openWorkspace, pinnedWorkspaceRow, tabById, workspaceRow, workspaceRowTitle } from './helpers/ui'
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

  await page.getByRole('radiogroup', { name: 'View Mode' }).getByRole('radio', { name: 'Flat List' }).click()
  await page.getByTestId('files-flat-list').getByText('src/login.ts').click()
  const draft = page.getByTestId('inline-comment-card').filter({ visible: true })
  await expect(draft).toHaveCount(1)
  await expect(draft).toContainText('Why does the verifier need this value?')
  await expect(page.getByTestId('titlebar-drafts-pill')).toContainText('1')

  await modelScript.queue({ text: 'It is the answer to everything.' })
  const sent = await runCLI(cli, ['git', 'review', 'send', agentId, '--dir', repo, '--worker', workerId]) as { id: string, comments: number }
  expect(sent).toMatchObject({ id: agentId, comments: 1 })
  await modelScript.waitForSteps()
  expect(await comments()).toEqual([])
  await expect(draft).toHaveCount(0)
  await expect(page.getByTestId('titlebar-drafts-pill')).toHaveCount(0)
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
    await runCLI(cli, ['workspace', 'pin', workspaceId])
    await expect(pinnedWorkspaceRow(page, workspaceId)).toBeVisible()
    await runCLI(cli, ['workspace', 'unpin', workspaceId])
    await expect(pinnedWorkspaceRow(page, workspaceId)).toHaveCount(0)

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

test('reads and renames the workspaces with only the permission for workspaces', async ({ leapmuxServer }) => {
  const { hubUrl, adminToken } = leapmuxServer
  const workspaces = await trackCreatedWorkspaces(hubUrl, adminToken)
  const cli = await mintInteractiveOAuthCLI(leapmuxServer, {
    deviceName: 'only-workspaces',
    scopes: ['workspace:write'],
    elevate: false,
  })
  const titleOf = async (id: string) => (await runCLI(cli, ['workspace', 'list']) as {
    workspaces: Array<{ id: string, title: string, title_available?: boolean }>
  }).workspaces.find(row => row.id === id)
  try {
    const { id } = await runCLI(cli, ['workspace', 'create', 'Quarterly plan']) as { id: string }
    expect(await titleOf(id)).toMatchObject({ title: 'Quarterly plan' })
    await runCLI(cli, ['workspace', 'rename', 'title:Quarterly plan', 'Yearly plan'])
    expect(await titleOf(id)).toMatchObject({ title: 'Yearly plan' })
    await expect(runCLI(cli, ['workspace', 'get', 'title:Quarterly plan'])).rejects.toMatchObject({ code: 'not_found' })
  }
  finally {
    await workspaces.deleteAll()
  }
})

test('says that a title is unavailable while no machine is online', async ({ leapmuxServer }) => {
  // This user has no Worker, so nobody can give a title.
  const { hubUrl } = leapmuxServer
  const username = `no-machine-${Date.now()}`
  const password = 'No-Machine-E2E-Pass-2026!'
  const cookie = await signUpViaAPI(hubUrl, username, password, '', `${username}@test.local`)
  const workspaceId = await createWorkspaceViaAPI(hubUrl, cookie, 'Nobody keeps this title')
  const cli = await mintInteractiveOAuthCLI({ hubUrl, adminToken: cookie }, { password, scopes: ['workspace:write'], elevate: false })
  expect(await runCLI(cli, ['workspace', 'list'])).toMatchObject({
    workspaces: [{ id: workspaceId, title: '(title unavailable)', title_available: false }],
  })
  await expect(runCLI(cli, ['workspace', 'get', 'title:Quarterly plan'])).rejects.toMatchObject({ code: 'unavailable' })
  await expect(runCLI(cli, ['workspace', 'create', 'Quarterly plan'])).rejects.toMatchObject({ code: 'worker_offline' })
  expect((await runCLI(cli, ['workspace', 'list']) as { workspaces: unknown[] }).workspaces).toHaveLength(1)
})
