/**
 * The commands of the shared memory and of the roles, against a live Hub and Worker:
 *
 *   memory list|get|create|edit|move|delete|undo|restore|notices|dismiss|revert|requests|approve|deny|snooze|set-file|link|unlink|status|
 *   export|import|incorporate|enable|disable, memory instructions get|edit, role list|get|create|edit|delete|restore,
 *   agent open --role, agent set --role, workspace list --by-repository.
 */

import type { CLIConfigDir } from './helpers/cli'
import { readFileSync, realpathSync, statSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'
import { expect } from '@playwright/test'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { test } from './fixtures'
import { createWorkspaceViaAPI, openAgentViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI, runCLIText } from './helpers/cli'
import { startMultiWorkerHarness } from './helpers/multiWorker'
import { bashToolCall } from './helpers/providerToolCalls'
import { retryUntilPass } from './helpers/retryUntilPass'
import { createTestDirectory } from './helpers/runDirectory'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { commitFile, createGitRepo, git } from './helpers/worktree'

interface Entry {
  id: string
  title: string
  text: string
  state: string
  confirmed?: boolean
  change_id: string
  revision?: number
  changed_by?: { kind: string, agent_id?: string }
  passage?: { path: string, branch: string }
}

interface Changed {
  id: string
  title: string
  state: string
  request_id?: string
  change_id?: string
  revision?: number
}

interface Request {
  id: string
  kind: string
  title: string
  state: string
  reason?: string
  snoozed_until?: string
  decision_note?: string
}

const PAYMENTS = 'repository:github.com/acme/payments-api'

async function entries(cli: CLIConfigDir, ...flags: string[]): Promise<Entry[]> {
  return (await runCLI(cli, ['memory', 'list', ...flags]) as { entries: Entry[] }).entries
}

async function titles(cli: CLIConfigDir, ...flags: string[]): Promise<string[]> {
  return (await entries(cli, ...flags)).map(({ title }) => title).toSorted()
}

function repoWithRemote(name: string): string {
  const repo = createGitRepo(createTestDirectory('memory-cli-'), name)
  git(repo, ['remote', 'add', 'origin', `git@github.com:acme/${name}.git`])
  return realpathSync(repo)
}

test('saves, changes, moves, deletes, and restores entries', async ({ leapmuxServer }) => {
  const cli = await mintCLITokenForAdmin(leapmuxServer, { scopes: ['memory:write'] })
  expect(await runCLI(cli, ['memory', 'enable'])).toMatchObject({ enabled: true })

  const port = await runCLI(cli, ['memory', 'create', 'The test database needs port 5432.', '--title', 'Port of the test database', '--level', PAYMENTS]) as Changed
  expect(port).toMatchObject({ title: 'Port of the test database', state: 'saved', revision: 1 })
  const note = join(createTestDirectory('memory-note-'), 'note.md')
  writeFileSync(note, 'I read each commit alone.\n')
  await runCLI(cli, ['memory', 'create', '--file', note, '--title', 'Small commits'])
  expect(await titles(cli)).toEqual(['Port of the test database', 'Small commits'])
  expect(await titles(cli, '--level', 'user')).toEqual(['Small commits'])
  expect(await titles(cli, '--search', 'port 5432')).toEqual(['Port of the test database'])

  await runCLI(cli, ['memory', 'edit', port.id, '--replace', 'port 5432', '--with', 'port 5433'])
  await runCLI(cli, ['memory', 'edit', port.id, '--append', 'The container has the name test-db.'])
  const present = await runCLI(cli, ['memory', 'get', port.id, '--history']) as Entry & { history: Entry[] }
  expect(present.text).toBe('The test database needs port 5433.\nThe container has the name test-db.')
  expect(present).toMatchObject({ confirmed: true, changed_by: { kind: 'user' }, revision: 3 })
  expect(present.history.map(({ text }) => text)).toEqual([present.text, 'The test database needs port 5433.', 'The test database needs port 5432.'])

  // A whole new text needs the version that the user read, so no change of somebody else gets lost.
  await expect(runCLI(cli, ['memory', 'edit', port.id, 'Everything new.'])).rejects.toThrow(/Give the revision that you read/)
  await expect(runCLI(cli, ['memory', 'edit', `${port.id}@1`, 'Everything new.'])).rejects.toThrow(/conflict/)
  await expect(runCLI(cli, ['memory', 'create', `The token is ghp_${'a1B'.repeat(12)}.`, '--title', 'The token'])).rejects.toThrow(/does not save secrets/)

  await runCLI(cli, ['memory', 'move', port.id, '--to', 'user'])
  expect(await titles(cli, '--level', PAYMENTS)).toEqual([])
  await runCLI(cli, ['memory', 'undo', port.id])
  expect(await titles(cli, '--level', PAYMENTS)).toEqual(['Port of the test database'])
  await runCLI(cli, ['memory', 'delete', port.id])
  expect(await titles(cli)).toEqual(['Small commits'])
  expect((await entries(cli, '--deleted')).find(({ id }) => id === port.id)).toMatchObject({ state: 'deleted' })
  await runCLI(cli, ['memory', 'restore', port.id, '--to', 'user'])
  expect(await titles(cli, '--level', 'user')).toEqual(['Port of the test database', 'Small commits'])
  await runCLI(cli, ['memory', 'restore', port.id, '--revision', '1'])
  expect(await runCLI(cli, ['memory', 'get', port.id])).toMatchObject({ text: 'The test database needs port 5432.' })

  await runCLI(cli, ['memory', 'instructions', 'edit', PAYMENTS, 'Never push to main.'])
  expect(await runCLI(cli, ['memory', 'instructions', 'get', PAYMENTS])).toMatchObject({ text: 'Never push to main.' })
  await runCLI(cli, ['memory', 'instructions', 'edit', PAYMENTS, '--clear'])
  expect(await runCLI(cli, ['memory', 'instructions', 'get', PAYMENTS])).toMatchObject({ text: '' })

  expect(await runCLI(cli, ['memory', 'link', 'github.com/acme/payments-api', 'gitlab.com/acme/payments'])).toEqual({
    repositories: ['github.com/acme/payments-api', 'gitlab.com/acme/payments'],
  })
  expect(await runCLI(cli, ['memory', 'unlink', 'gitlab.com/acme/payments'])).toEqual({ repository: 'gitlab.com/acme/payments', unlinked: true })
  expect(await runCLI(cli, ['memory', 'disable'])).toMatchObject({ enabled: false })
  expect(await titles(cli), 'the user still reads the entries').toEqual(['Port of the test database', 'Small commits'])
})

test('exports the memory and imports it again', async ({ leapmuxServer }) => {
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  await runCLI(cli, ['memory', 'enable'])
  const { id } = await runCLI(cli, ['memory', 'create', 'It has ``` inside, and <!-- a comment -->.', '--title', 'A text with a block', '--level', PAYMENTS]) as Changed
  await runCLI(cli, ['memory', 'instructions', 'edit', 'user', 'Answer in English.'])
  await runCLI(cli, ['role', 'create', 'Reviewer', '--instructions', 'Read the whole change.'])
  const file = join(createTestDirectory('memory-export-'), 'memory.md')
  await runCLI(cli, ['memory', 'export', '--output', file])
  if (process.platform !== 'win32')
    expect(statSync(file).mode & 0o777).toBe(0o600)
  expect(readFileSync(file, 'utf8')).toMatch(/^<!-- leapmux-memory-export 1 -->\n/)

  const items = async () => (await runCLI(cli, ['memory', 'import', file]) as { items: Array<{ id: string, title: string, state: string }> }).items
  expect(new Set((await items()).map(({ state }) => state))).toEqual(new Set(['saved']))
  await runCLI(cli, ['memory', 'delete', id])
  const deleted = (await items()).filter(({ state }) => state !== 'saved')
  expect(deleted).toMatchObject([{ title: 'A text with a block', state: 'deleted' }])
  await runCLI(cli, ['memory', 'import', file, '--select', deleted[0]!.id])
  expect(await runCLI(cli, ['memory', 'get', id])).toMatchObject({ title: 'A text with a block', text: 'It has ``` inside, and <!-- a comment -->.' })
  await expect(runCLI(cli, ['memory', 'import', join(file, '..', 'missing.md')])).rejects.toThrow(/missing\.md/)
})

test('reviews post-change notices and file-match questions of an agent, and gives it a role', async ({ leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  await runCLI(cli, ['memory', 'enable'])
  const repo = repoWithRemote('payments-api')
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Payments')

  const role = await runCLI(cli, ['role', 'create', 'On call', '--instructions', 'Find the cause first.', '--provider', 'claude']) as { id: string }
  await runCLI(cli, ['role', 'edit', role.id, '--name', 'First responder', '--effort', 'high'])
  expect(await runCLI(cli, ['role', 'get', 'First responder'])).toMatchObject({
    id: role.id,
    name: 'First responder',
    origin: 'user',
    agents: [{ number: 1, provider: 'claude-code', effort: 'high', can_start: true }],
  })
  expect((await runCLI(cli, ['role', 'list']) as { roles: Array<{ name: string }> }).roles.map(({ name }) => name)).toEqual(['First responder'])

  const { id: agentId } = await runCLI(cli, ['agent', 'open', '--workspace', workspaceId, '--worker', workerId, '--dir', repo, '--role', 'First responder', '--no-focus']) as { id: string }
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
  await runCLI(cli, ['agent', 'set', agentId, '--role', 'none'])
  expect(await runCLI(cli, ['agent', 'get', agentId])).not.toHaveProperty('role')

  const runAgentCmd = async (id: string, command: string) => {
    await modelScript.queue({ toolCalls: [bashToolCall(AgentProvider.CLAUDE_CODE, id, command)] })
    await modelScript.queue({ text: 'Done.' })
    await runCLI(cli, ['agent', 'send', agentId, modelScript.prompt('Run the memory command.')])
    await modelScript.waitForSteps()
  }
  const requests = async (...flags: string[]) => (await runCLI(cli, ['memory', 'requests', ...flags]) as { requests: Request[] }).requests

  // An agent has to say which agents the entry is for.
  await modelScript.queue({ toolCalls: [bashToolCall(AgentProvider.CLAUDE_CODE, 'no_level', 'leapmux memory create "Rotate the token each month." --title "Token rotation"')] })
  const refused = await modelScript.queue({ text: 'I need a level.' })
  await runCLI(cli, ['agent', 'send', agentId, modelScript.prompt('Save what you learned.')])
  await modelScript.waitForSteps()
  expect(JSON.stringify(await modelScript.requestAt(refused))).toContain('Use --level repository for later work in this repository')
  expect(await entries(cli)).toEqual([])

  // High-impact agent write applies immediately and creates a review notice.
  await runAgentCmd('save_user_level', 'leapmux memory create "Rotate the token each month." --title "Token rotation" --level user')
  expect(await entries(cli, '--level', 'user')).toMatchObject([{ title: 'Token rotation' }])
  const { notices } = await runCLI(cli, ['memory', 'notices']) as { notices: Array<{ id: string, kind: string }> }
  expect(notices).toHaveLength(1)
  await runCLI(cli, ['memory', 'snooze', notices[0]!.id, '--duration', '2h'])
  await runCLI(cli, ['memory', 'snooze', notices[0]!.id, '--off'])
  await runCLI(cli, ['memory', 'dismiss', notices[0]!.id])
  expect((await runCLI(cli, ['memory', 'notices']) as { notices: unknown[] }).notices).toEqual([])

  // Confirmed entries matching a passage merged to main still create a fileMatch MemoryRequest (approve / deny / snooze).
  const { id: eApprove } = await runCLI(cli, ['memory', 'create', 'The test database uses port 5433 and never the default one.', '--title', 'Test DB port', '--level', PAYMENTS]) as Changed
  const { id: eDeny } = await runCLI(cli, ['memory', 'create', 'Always run migrations in a single transaction on Postgres.', '--title', 'Migrations', '--level', PAYMENTS]) as Changed
  const p1 = '- The test database uses port 5433 and never the default one.'
  const p2 = '- Always run migrations in a single transaction on Postgres.'
  git(repo, ['checkout', '-b', 'doc-passages'])
  commitFile(repo, 'AGENTS.md', `# Rules\n\n${p1}\n${p2}\n`, 'Document rules')
  await runAgentCmd('set_p1', `leapmux memory set-file ${eApprove} --path "${join(repo, 'AGENTS.md')}" --passage "${p1}" --branch doc-passages`)
  await runAgentCmd('set_p2', `leapmux memory set-file ${eDeny} --path "${join(repo, 'AGENTS.md')}" --passage "${p2}" --branch doc-passages`)
  await runAgentCmd('merge_passages', 'git checkout main && git merge --ff-only doc-passages')
  await retryUntilPass(async () => {
    expect(await requests()).toHaveLength(2)
  })
  const waiting = await requests()
  const reqApprove = waiting.find(r => r.title === 'Test DB port')!
  const reqDeny = waiting.find(r => r.title === 'Migrations')!
  await runCLI(cli, ['memory', 'snooze', reqApprove.id, '--duration', '2h'])
  await runCLI(cli, ['memory', 'snooze', reqApprove.id, '--off'])
  await runCLI(cli, ['memory', 'approve', reqApprove.id])
  await runCLI(cli, ['memory', 'deny', reqDeny.id])
  expect(await requests()).toEqual([])
  expect((await entries(cli, '--level', PAYMENTS)).map(e => e.title)).toEqual(['Migrations'])

  await runCLI(cli, ['role', 'delete', 'First responder'])
  expect((await runCLI(cli, ['role', 'list']) as { roles: unknown[] }).roles).toEqual([])
})

test('writes an entry into AGENTS.md, and the entry leaves with the merge', async ({ leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  await runCLI(cli, ['memory', 'enable'])
  const repo = repoWithRemote('payments-api')
  const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Payments')
  const agentId = await openAgentViaAPI(leapmuxServer, workspaceId, repo)
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
  const { id } = await runCLI(cli, ['memory', 'create', 'The test database needs port 5433, and not the default one.', '--title', 'Port of the test database', '--level', PAYMENTS]) as Changed

  const task = await runCLI(cli, ['memory', 'incorporate', id, '--agent', agentId]) as { id: string, task_id?: string }
  expect(task).toMatchObject({ id: agentId, task_id: expect.any(String) })

  const passage = '- The test database needs port 5433, and not the default one.'
  git(repo, ['checkout', '-b', 'agent-docs'])
  commitFile(repo, 'AGENTS.md', `# Rules\n\n${passage}\n`, 'Write down the port')
  await runCLI(cli, ['memory', 'set-file', id, '--path', join(repo, 'AGENTS.md'), '--passage', passage, '--branch', 'agent-docs', '--task', task.task_id!])
  expect(await runCLI(cli, ['memory', 'get', id])).toMatchObject({ passage: { path: 'AGENTS.md', branch: 'agent-docs' } })
  // Another agent merges. A merge outside of LeapMux gives no sign, so LeapMux finds it only once an hour.
  const merger = await openAgentViaAPI(leapmuxServer, workspaceId, repo)
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
  await modelScript.queue({ toolCalls: [bashToolCall(AgentProvider.CLAUDE_CODE, 'merge', 'git checkout main && git merge --ff-only agent-docs')] })
  await modelScript.queue({ text: 'The branch is merged.' })
  await runCLI(cli, ['agent', 'send', merger, modelScript.prompt('Merge the branch.')])
  await modelScript.waitForSteps()
  await retryUntilPass(async () => {
    expect((await entries(cli, '--deleted')).find(entry => entry.id === id)?.state).toBe('deleted')
  })
})

test('groups the workspaces by repository', async ({ leapmuxServer }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const payments = await createWorkspaceViaAPI(hubUrl, adminToken, 'Payments work')
  const loose = await createWorkspaceViaAPI(hubUrl, adminToken, 'Loose work')
  await runCLI(cli, ['terminal', 'open', '--workspace', payments, '--worker', workerId, '--dir', repoWithRemote('payments-api')])
  await runCLI(cli, ['terminal', 'open', '--workspace', loose, '--worker', workerId, '--dir', createTestDirectory('no-repository-')])
  const { workspaces } = await runCLI(cli, ['workspace', 'list', '--by-repository']) as { workspaces: Array<{ id: string, group: string, repositories: string[] }> }
  expect(workspaces.find(({ id }) => id === payments)).toMatchObject({ group: 'payments-api', repositories: ['github.com/acme/payments-api'] })
  expect(workspaces.find(({ id }) => id === loose)).toMatchObject({ group: 'No repository', repositories: [] })
})

test('says which machines have the memory', async () => {
  const harness = await startMultiWorkerHarness(2)
  try {
    const cli = await mintCLITokenForAdmin(harness)
    await runCLI(cli, ['memory', 'enable'])
    await retryUntilPass(async () => {
      const status = await runCLI(cli, ['memory', 'status']) as { enabled: boolean, machines: Array<{ id: string, state: string }> }
      expect(status).toMatchObject({ enabled: true })
      expect(status.machines.map(({ id, state }) => ({ id, state })).toSorted((a, b) => a.id.localeCompare(b.id)))
        .toEqual(harness.workers.map(({ id }) => ({ id, state: 'up_to_date' })).toSorted((a, b) => a.id.localeCompare(b.id)))
    })
    expect((await runCLIText(cli, ['memory', 'status'])).stdout).toContain('Up to date')
  }
  finally {
    await harness.stop()
  }
})
