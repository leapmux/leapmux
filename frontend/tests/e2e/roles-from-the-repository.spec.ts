/** Roles from `.leapmux/conf/roles.yaml`: launcher, CLI, the Memory tab, tab menu, file edits, and faults. */

import { mkdirSync, realpathSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { openAgentViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { addMemoryRoleViaAPI, setMemoryViaAPI } from './helpers/memory'
import { createTestDirectory } from './helpers/runDirectory'
import { speakersOf } from './helpers/sharedMemory'
import { clickContextMenuItem, clickRowMenuItem, launcherPrompt, openAgentLauncher, openWorkspace, tabById, waitForActiveTabContext } from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { createGitRepo, git } from './helpers/worktree'

function writeRepoRoles(repo: string, yaml: string): void {
  const dir = join(repo, '.leapmux', 'conf')
  mkdirSync(dir, { recursive: true })
  writeFileSync(join(dir, 'roles.yaml'), yaml)
}

test('loads repository roles in launcher, CLI, the Memory tab, and tab menu, keeps running instructions across edits, and isolates file faults', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const { workspaceId } = authenticatedEmptyWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  await setMemoryViaAPI(leapmuxServer, true)

  const repo = realpathSync(createGitRepo(createTestDirectory('repo-roles-'), 'payments-api'))
  git(repo, ['remote', 'add', 'origin', 'git@github.com:acme/payments-api.git'])
  writeRepoRoles(repo, `roles:
  - name: Release notes
    when: Prepare release notes for a tag.
    instructions: |
      Write release notes in plain bullets.
    agents:
      - provider: claude
        effort: high
`)
  await addMemoryRoleViaAPI(leapmuxServer, {
    name: 'Reviewer',
    instructions: 'Review the diff carefully.',
  })

  // CLI `role list --dir` returns both user and repository roles.
  const listed = await runCLI(cli, ['role', 'list', '--dir', repo]) as {
    roles: Array<{ id: string, name: string, origin: string }>
    file_fault?: string
  }
  expect(listed.file_fault ?? '').toBe('')
  expect(listed.roles).toEqual(expect.arrayContaining([
    expect.objectContaining({ name: 'Reviewer', origin: 'user' }),
    expect.objectContaining({ id: 'repository:Release notes', name: 'Release notes', origin: 'repository' }),
  ]))

  const running = await openAgentViaAPI(leapmuxServer, workspaceId, repo)
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
  await openWorkspace(page, workspaceId)

  // Launcher shows the repository role and starts a new agent with its instructions.
  await waitForActiveTabContext(page)
  const launcher = await openAgentLauncher(page)
  await launcher.getByTestId('launcher-role-trigger').click()
  await expect(page.getByText('Roles in payments-api')).toBeVisible()
  await page.getByTestId('loading-menu-option-repository:Release notes').click()
  const launchStep = await modelScript.queue({ text: 'Release notes drafted.' })
  await launcherPrompt(launcher).click()
  await page.keyboard.insertText(modelScript.prompt('Draft release notes.'))
  await launcher.getByTestId('launch-agent').click()
  await modelScript.waitForSteps()
  const launchReq = await modelScript.requestAt(launchStep)
  expect(speakersOf(launchReq, 'Write release notes in plain bullets.')).toEqual(['system'])
  expect(speakersOf(launchReq, '# Instructions for the role "Release notes" from .leapmux/conf/roles.yaml')).toEqual(['system'])

  // The Memory tab shows the repository role in its own group, read-only, with Open File.
  await clickRowMenuItem(null, page.getByTestId('sidebar-section-menu-workspaces_in_progress').filter({ visible: true }), page.getByTestId('sidebar-open-memory').filter({ visible: true }))
  const memory = page.getByTestId('memory-tab')
  await expect(memory.getByText('Roles in payments-api')).toBeVisible()
  await memory.getByTestId('memory-levels').getByRole('button', { name: /^Release notes/ }).click()
  await expect(memory).toContainText('Write release notes in plain bullets.')
  await expect(memory.getByRole('button', { name: 'Open File' })).toBeVisible()
  await expect(memory.getByRole('button', { name: 'Edit Role…' })).toHaveCount(0)
  await memory.getByRole('button', { name: 'Open File' }).click()
  await expect(page.getByRole('tab', { name: /roles.yaml/, selected: true })).toBeVisible()
  await page.getByRole('tab', { name: 'Memory', exact: true }).click()
  await expect(memory).toContainText('Write release notes in plain bullets.')
  await tabById(page, running).click()

  // Tab Role menu assigns the repository role to the running agent.
  await clickContextMenuItem(tabById(page, running), page.getByTestId('tab-menu-role').filter({ visible: true }))
  await page.getByTestId('tab-menu-roles').getByRole('menuitemradio', { name: 'Release notes' }).click()
  await expect.poll(async () => (await runCLI(cli, ['agent', 'get', running]) as { role?: string }).role).toBe('Release notes')
  const assignedStep = await modelScript.queue({ text: 'Assigned repository role.' })
  await runCLI(cli, ['agent', 'send', running, modelScript.prompt('Check assigned role.')])
  await modelScript.waitForSteps()
  expect(speakersOf(await modelScript.requestAt(assignedStep), 'Write release notes in plain bullets.')).toEqual(['user'])

  // Editing the file leaves the running agent with its earlier text, while a new agent gets the new text.
  writeRepoRoles(repo, `roles:
  - name: Release notes
    instructions: |
      Write release notes with breaking changes first.
    agents:
      - provider: claude
`)
  const unchangedStep = await modelScript.queue({ text: 'Still using old instructions.' })
  await runCLI(cli, ['agent', 'send', running, modelScript.prompt('Continue after file edit.')])
  await modelScript.waitForSteps()
  expect(speakersOf(await modelScript.requestAt(unchangedStep), 'Write release notes with breaking changes first.')).toEqual([])

  const updatedStep = await modelScript.queue({ text: 'Using updated instructions.' })
  await runCLI(cli, ['agent', 'open', '--workspace', workspaceId, '--worker', workerId, '--dir', repo, '--role', 'Release notes', '--no-focus', '--message', modelScript.prompt('Draft updated release notes.')])
  await modelScript.waitForSteps()
  expect(speakersOf(await modelScript.requestAt(updatedStep), 'Write release notes with breaking changes first.')).toEqual(['system'])

  // A fault in the file reports its line without hiding user roles, and user roles still start.
  writeRepoRoles(repo, `roles:
  - name: Release notes
    agents:
      - provider: claude
        modle: opus
`)
  const faulted = await runCLI(cli, ['role', 'list', '--dir', repo]) as {
    roles: Array<{ name: string, origin: string }>
    file_fault?: string
  }
  expect(faulted.file_fault).toMatch(/line 5/i)
  expect(faulted.roles.map(r => r.name)).toEqual(['Reviewer'])

  await tabById(page, running).click()
  const faultLauncher = await openAgentLauncher(page)
  await faultLauncher.getByTestId('launcher-role-trigger').click()
  await expect(page.getByTestId('launcher-role-file-fault')).toContainText(/line 5/i)
  await page.getByRole('menuitemradio', { name: /^Reviewer/ }).click()
  const userRoleStep = await modelScript.queue({ text: 'User role still works.' })
  await launcherPrompt(faultLauncher).click()
  await page.keyboard.insertText(modelScript.prompt('Review with user role despite file fault.'))
  await faultLauncher.getByTestId('launch-agent').click()
  await modelScript.waitForSteps()
  expect(speakersOf(await modelScript.requestAt(userRoleStep), 'Review the diff carefully.')).toEqual(['system'])
})
