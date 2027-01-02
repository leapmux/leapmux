/** Roles: a new agent starts with one, a running agent gets another one, and what each of them reads. */

import { readFileSync, realpathSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { agentOpenOptions } from './agentSettings'
import { test } from './fixtures'
import { openAgentViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { addMemoryEntryViaAPI, addMemoryRoleViaAPI, roleLevel, setMemoryViaAPI, workspaceLevel } from './helpers/memory'
import { selectedAgentTabId } from './helpers/nativeScenario'
import { bashToolCall } from './helpers/providerToolCalls'
import { deliberateWorkingDir } from './helpers/providerWorkingDir'
import { createTestDirectory } from './helpers/runDirectory'
import { speakersOf } from './helpers/sharedMemory'
import { clickContextMenuItem, clickRowMenuItem, launcherPrompt, openAgentLauncher, openWorkspace, tabById } from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'

test('creates a role, starts an agent with it, changes its instructions, and gives it to a running agent', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const { workspaceId } = authenticatedEmptyWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  await setMemoryViaAPI(leapmuxServer, true)
  await addMemoryEntryViaAPI(leapmuxServer, 'The staging port', 'The staging port is 4327.', workspaceLevel(workspaceId))
  const running = await openAgentViaAPI(leapmuxServer, workspaceId, realpathSync(createTestDirectory('roles-')))
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
  await openWorkspace(page, workspaceId)

  // Create the role in the Memory tab.
  const openMemory = () => clickRowMenuItem(null, page.getByTestId('sidebar-section-menu-workspaces_in_progress').filter({ visible: true }), page.getByTestId('sidebar-open-memory').filter({ visible: true }))
  await openMemory()
  const memory = page.getByTestId('memory-tab')
  await memory.getByRole('button', { name: 'New Role…' }).click()
  const form = memory.getByTestId('memory-role-editor')
  await form.getByLabel('Name', { exact: true }).fill('Reviewer')
  await form.getByLabel('Instructions', { exact: true }).fill('Report only a defect that you can prove.')
  await form.getByRole('button', { name: 'Create Role' }).click()
  await expect(form).toBeHidden()
  await expect(memory.getByTestId('memory-levels').getByRole('button', { name: /^Reviewer/ })).toHaveAttribute('aria-current', 'true')
  await tabById(page, running).click()
  await expect(memory).toBeHidden()

  const launcher = await openAgentLauncher(page)
  await launcher.getByTestId('launcher-role-trigger').click()
  await page.getByRole('menuitemradio', { name: /^Reviewer/ }).click()
  await modelScript.queue({ text: 'The change is correct.' })
  await launcherPrompt(launcher).click()
  await page.keyboard.insertText(modelScript.prompt('Review the change.'))
  await launcher.getByTestId('launch-agent').click()
  await modelScript.waitForSteps()
  const first = await modelScript.requestAt(0)
  expect(speakersOf(first, 'Report only a defect that you can prove.')).toEqual(['system'])
  expect(speakersOf(first, 'The staging port is 4327.')).toEqual(['system'])

  // Changed instructions reach the agent with its next input, and only once.
  const reviewer = await selectedAgentTabId(page)
  await openMemory()
  await memory.getByTestId('memory-levels').getByRole('button', { name: /^Reviewer/ }).click()
  await memory.getByRole('button', { name: 'Edit Role…' }).click()
  await form.getByLabel('Instructions', { exact: true }).fill('Report only a defect with a test that fails.')
  await form.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(form).toBeHidden()
  await tabById(page, reviewer).click()
  await expect(memory).toBeHidden()
  for (const [prompt, answer] of [['Review the next change.', 'I write a test first.'], ['Go on.', 'The test fails.']] as const) {
    const step = await modelScript.queue({ text: answer })
    await runCLI(cli, ['agent', 'send', reviewer, modelScript.prompt(prompt)])
    expect(speakersOf(await modelScript.requestAt(step), 'Report only a defect with a test that fails.')).toEqual(['user'])
  }

  // The running agent gets the role with its next input.
  await clickContextMenuItem(tabById(page, running), page.getByTestId('tab-menu-role').filter({ visible: true }))
  await page.getByTestId('tab-menu-roles').getByRole('menuitemradio', { name: 'Reviewer' }).click()
  await expect.poll(async () => (await runCLI(cli, ['agent', 'get', running]) as { role?: string }).role).toBe('Reviewer')
  const step = await modelScript.queue({ text: 'I review from now on.' })
  await runCLI(cli, ['agent', 'send', running, modelScript.prompt('Go on.')])
  expect(speakersOf(await modelScript.requestAt(step), 'Report only a defect with a test that fails.')).toEqual(['user'])
})

test('asks before it drops the instructions that the user typed', async ({ page, authenticatedEmptyWorkspace, leapmuxServer }) => {
  await setMemoryViaAPI(leapmuxServer, true)
  const agentId = await openAgentViaAPI(leapmuxServer, authenticatedEmptyWorkspace.workspaceId, realpathSync(createTestDirectory('role-draft-')))
  await addMemoryRoleViaAPI(leapmuxServer, { name: 'Reviewer', instructions: 'Read the whole change.' })
  await openWorkspace(page, authenticatedEmptyWorkspace.workspaceId)
  await clickRowMenuItem(null, page.getByTestId('sidebar-section-menu-workspaces_in_progress').filter({ visible: true }), page.getByTestId('sidebar-open-memory').filter({ visible: true }))
  const memory = page.getByTestId('memory-tab')
  await memory.getByTestId('memory-levels').getByRole('button', { name: /^Reviewer/ }).click()
  await memory.getByRole('button', { name: 'Edit Role…' }).click()
  const form = memory.getByTestId('memory-role-editor')
  const instructions = form.getByLabel('Instructions', { exact: true })
  await instructions.fill('Report only a defect that you can prove.')

  const question = page.getByRole('dialog', { name: 'Discard Your Changes' })
  await tabById(page, agentId).click()
  await expect(memory).toBeHidden()
  const tab = page.getByTestId('tab').filter({ has: page.getByRole('tab', { name: 'Memory', exact: true }) })
  await tab.hover()
  await tab.getByTestId('tab-close').click()
  await question.getByRole('button', { name: 'Keep Editing' }).click()
  await expect(question).toBeHidden()
  await tab.getByRole('tab').click()
  await expect(instructions).toHaveText('Report only a defect that you can prove.')
  await form.getByRole('button', { name: 'Cancel' }).click()
  await question.getByRole('button', { name: 'Discard' }).click()
  await expect(form).toBeHidden()
  await expect(memory).toBeVisible()
  await expect(memory).toContainText('Read the whole change.')
})

test('sets and clears each choice of a role with the keyboard', async ({ page, authenticatedEmptyWorkspace, leapmuxServer }) => {
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  await setMemoryViaAPI(leapmuxServer, true)
  await openWorkspace(page, authenticatedEmptyWorkspace.workspaceId)
  await clickRowMenuItem(null, page.getByTestId('sidebar-section-menu-workspaces_in_progress').filter({ visible: true }), page.getByTestId('sidebar-open-memory').filter({ visible: true }))
  const memory = page.getByTestId('memory-tab')
  const form = memory.getByTestId('memory-role-editor')
  const choices = form.getByRole('group', { name: 'Starts with' })
  const { keyboard } = page

  await memory.getByRole('button', { name: 'New Role…' }).click()
  await form.getByLabel('Name', { exact: true }).fill('Reviewer')
  await choices.getByRole('button', { name: 'Agent: Not set' }).press('Enter')
  await expect(form.getByRole('combobox', { name: 'Search agent or model' })).toBeFocused()
  await expect(form.getByRole('menuitemradio', { name: 'Claude Code' })).toBeVisible()
  await keyboard.type('claude code')
  // The row of the agent comes first, and then its models.
  const opus = form.getByRole('menuitemradio', { name: 'Opus', exact: true })
  await expect(async () => {
    await keyboard.press('ArrowDown')
    await expect(opus).toHaveAttribute('data-highlighted', 'true', { timeout: 200 })
  }).toPass({ timeout: 10_000 })
  await keyboard.press('Enter')
  const agent = choices.getByRole('button', { name: /^Claude Code · / })
  await expect(agent).toHaveAccessibleName('Claude Code · Opus')
  const effort = choices.getByRole('button', { name: /^Effort: / })
  await effort.press('Enter')
  await form.getByRole('menuitemradio', { name: 'Low', exact: true }).press('Enter')
  await expect(effort).toHaveAccessibleName('Effort: Low')
  const permissions = choices.getByRole('button', { name: /^Permissions: / })
  await permissions.press('Enter')
  await form.getByRole('menuitemradio', { name: 'Smart', exact: true }).press('Enter')
  await expect(permissions).toHaveAccessibleName('Permissions: Smart')
  await form.getByRole('button', { name: 'Create Role' }).click()
  await expect(form).toBeHidden()
  const saved = (await runCLI(cli, ['role', 'list']) as { roles: Array<{ name: string, agents?: Array<Record<string, unknown>> }> }).roles.find(role => role.name === 'Reviewer')!
  expect(saved.agents).toMatchObject([{ number: 1, provider: 'claude-code', effort: 'low', permissions: 'smart' }])
  expect(saved.agents?.[0]?.model).toBeTruthy()

  await memory.getByRole('button', { name: 'Edit Role…' }).click()
  await effort.press('Enter')
  await form.getByRole('menu', { name: 'Effort' }).getByRole('menuitemradio', { name: 'Not set' }).press('Enter')
  await expect(effort).toHaveAccessibleName('Effort: Not set')
  await permissions.press('Enter')
  await form.getByRole('menu', { name: 'Permissions' }).getByRole('menuitemradio', { name: 'Not set' }).press('Enter')
  await expect(permissions).toHaveAccessibleName('Permissions: Not set')
  await agent.press('Enter')
  await expect(form.getByRole('combobox', { name: 'Search agent or model' })).toBeFocused()
  await keyboard.press('ArrowDown')
  await keyboard.press('Enter')
  await expect(choices.getByRole('button', { name: 'Agent: Not set' })).toBeVisible()
  await form.getByRole('button', { name: 'Save' }).click()
  await expect(form).toBeHidden()
  const cleared = (await runCLI(cli, ['role', 'list']) as { roles: Array<{ name: string, agents?: unknown[] }> }).roles.find(role => role.name === 'Reviewer')!
  expect(cleared.agents ?? []).toEqual([])
})

test('gives only the instructions of the role while the shared memory is off', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
  const { workspaceId } = authenticatedEmptyWorkspace
  await setMemoryViaAPI(leapmuxServer, true)
  const roleId = await addMemoryRoleViaAPI(leapmuxServer, { name: 'On call', instructions: 'Find the cause first.' })
  await addMemoryEntryViaAPI(leapmuxServer, 'The pager', 'The pager uses UTC.', roleLevel(roleId))
  await setMemoryViaAPI(leapmuxServer, false)
  await openWorkspace(page, workspaceId)
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  await modelScript.queue({ text: 'I look for the cause.' })
  await runCLI(cli, ['agent', 'open', '--workspace', workspaceId, '--worker', leapmuxServer.workerId, '--dir', createTestDirectory('roles-off-'), '--provider', 'claude', '--role', 'On call', '--message', modelScript.prompt('The API is down.')])
  await modelScript.waitForSteps()
  const request = await modelScript.requestAt(0)
  expect(speakersOf(request, 'Find the cause first.')).toEqual(['system'])
  expect(speakersOf(request, 'The pager uses UTC.')).toEqual([])
  expect(speakersOf(request, 'leapmux memory create')).toEqual([])
})

test('starts an agent without the memory of the workspace', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
  const { workspaceId } = authenticatedEmptyWorkspace
  await setMemoryViaAPI(leapmuxServer, true)
  await addMemoryEntryViaAPI(leapmuxServer, 'An opinion', 'The cause is the cache.', workspaceLevel(workspaceId))
  await addMemoryEntryViaAPI(leapmuxServer, 'Dates', 'Write a date as 2026-12-26.')
  await openWorkspace(page, workspaceId)
  const launcher = await openAgentLauncher(page)
  await launcher.getByTestId('launcher-without-workspace-memory').check()
  await modelScript.queue({ text: 'I look at it alone.' })
  await launcherPrompt(launcher).click()
  await page.keyboard.insertText(modelScript.prompt('Find the cause.'))
  await launcher.getByTestId('launch-agent').click()
  await modelScript.waitForSteps()
  const request = await modelScript.requestAt(0)
  expect(speakersOf(request, 'The cause is the cache.')).toEqual([])
  expect(speakersOf(request, 'Write a date as 2026-12-26.')).toEqual(['system'])
})

test('creates a role with two agents, moves the second one up, lets the launcher switch to the other, and prints the role note in a tab', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const { workspaceId } = authenticatedEmptyWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const dir = realpathSync(createTestDirectory('roles-multi-'))
  const noteFile = join(dir, 'open-role-note.txt')
  await setMemoryViaAPI(leapmuxServer, true)
  const runnerId = await openAgentViaAPI(leapmuxServer, workspaceId, deliberateWorkingDir(dir, 'run agent open --role from tab'), {
    ...agentOpenOptions(AgentProvider.CLAUDE_CODE, { optionValues: { permissionMode: 'bypassPermissions' } }),
    title: 'Runner Tab',
  })
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
  await openWorkspace(page, workspaceId)

  await clickRowMenuItem(null, page.getByTestId('sidebar-section-menu-workspaces_in_progress').filter({ visible: true }), page.getByTestId('sidebar-open-memory').filter({ visible: true }))
  const memory = page.getByTestId('memory-tab')
  await memory.getByRole('button', { name: 'New Role…' }).click()
  const form = memory.getByTestId('memory-role-editor')
  await form.getByLabel('Name', { exact: true }).fill('Pair')
  await form.getByLabel('Instructions', { exact: true }).fill('Check both perspectives.')

  // Row 1: Claude Code · Sonnet; Row 2: Claude Code · Opus.
  const pickClaudeModel = async (rowIndex: number, modelLabel: string) => {
    const row = form.getByTestId(`role-agent-row-${rowIndex}`)
    await row.getByRole('button', { name: /^Agent:/ }).click()
    await expect(row.getByRole('combobox', { name: 'Search agent or model' })).toBeFocused()
    const expandClaude = row.getByTestId(`launcher-provider-toggle-${AgentProvider.CLAUDE_CODE}`)
    await expect(expandClaude).toBeVisible()
    if (await expandClaude.getAttribute('aria-expanded') !== 'true')
      await expandClaude.click()
    await row.getByRole('menuitemradio', { name: new RegExp(`^${modelLabel}(?:\\b|$)`) }).first().click()
  }
  await pickClaudeModel(0, 'Sonnet')
  await form.getByTestId('role-add-agent').click()
  await pickClaudeModel(1, 'Opus')

  // Move the second row (Opus) up to position 1.
  await form.getByTestId('role-agent-remove-1').press('Tab')
  const more = form.getByTestId('role-agent-more-1')
  await expect(more).toBeFocused()
  await more.press('Enter')
  await page.getByRole('menuitem', { name: 'Move Up', exact: true }).click()
  await expect(form.getByTestId('role-agent-row-0')).toContainText('Opus')
  await expect(form.getByTestId('role-agent-row-1')).toContainText('Sonnet')

  await form.getByRole('button', { name: 'Create Role' }).click()
  await expect(form).toBeHidden()
  await tabById(page, runnerId).click()
  await expect(memory).toBeHidden()

  // Launcher shows Opus first, then clicking the second agent switches to Sonnet.
  const launcher = await openAgentLauncher(page)
  await launcher.getByTestId('launcher-role-trigger').click()
  await page.getByRole('menuitemradio', { name: /^Pair/ }).click()
  await expect(launcher.getByTestId('launcher-model-picker-trigger')).toContainText('Opus')

  await launcher.getByTestId('launcher-role-trigger').click()
  await expect(page.getByText('Agents of Pair')).toBeVisible()
  await page.getByTestId('launcher-role-agent-2').click()
  await expect(launcher.getByTestId('launcher-model-picker-trigger')).toContainText('Sonnet')

  const launchedStep = await modelScript.queue({ text: 'Reviewed with Sonnet.' })
  await launcherPrompt(launcher).click()
  await page.keyboard.insertText(modelScript.prompt('Review with the second role agent.'))
  await launcher.getByTestId('launch-agent').click()
  await modelScript.waitForSteps()
  const launchedReq = await modelScript.requestAt(launchedStep)
  expect(speakersOf(launchedReq, 'Check both perspectives.')).toEqual(['system'])
  expect(String((launchedReq.body as { model?: string }).model ?? '')).toMatch(/sonnet/i)

  // `leapmux agent open --role` run inside a tab prints the selection note on stderr.
  const childPrompt = modelScript.prompt('Check via CLI role note.')
  await modelScript.rule(
    {
      name: 'multi-role-tab-done',
      priority: 'high',
      when: { body: 'call_open_pair_role' },
      respond: { text: 'Opened Pair agent from tab.' },
    },
    {
      name: 'multi-role-tab-child',
      priority: 'high',
      when: { body: 'Check via CLI role note.' },
      respond: { text: 'Child started.' },
    },
    {
      name: 'multi-role-tab-open',
      priority: 'high',
      once: true,
      when: { body: 'OPEN_PAIR_FROM_TAB' },
      respond: {
        toolCalls: [
          bashToolCall(
            AgentProvider.CLAUDE_CODE,
            'call_open_pair_role',
            `leapmux agent open --child --role Pair --title pair-note --no-focus --message ${JSON.stringify(childPrompt)} 2>${JSON.stringify(noteFile)}`,
          ),
        ],
      },
    },
  )
  await runCLI(cli, ['agent', 'send', runnerId, modelScript.prompt('Open Pair from tab (OPEN_PAIR_FROM_TAB).')])
  await expect.poll(() => {
    try {
      return readFileSync(noteFile, 'utf8')
    }
    catch {
      return ''
    }
  }).toMatch(/Started "Pair" as Claude Code on/)
})
