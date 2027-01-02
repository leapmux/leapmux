import type { Locator, Page, WebSocketRoute } from '@playwright/test'
import type { AgentServer } from './helpers/api'
import { execFileSync } from 'node:child_process'
import { existsSync, mkdirSync, readFileSync, realpathSync, symlinkSync, writeFileSync } from 'node:fs'
import { delimiter, join } from 'node:path'
import process from 'node:process'
import { expect } from '@playwright/test'
import { ALL_PROVIDERS, PROVIDER_DISPLAY_ORDER, PROVIDER_EXECUTABLES } from '../../src/generated/contracts/providers'
import { WS_CHANNEL_ROUTE } from '../../src/generated/contracts/wire'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { test } from './fixtures'
import { deregisterWorkerViaAPI, openAgentViaAPI } from './helpers/api'
import { requireBinary } from './helpers/binaryOnPath'
import { finishCleanup, withCleanup } from './helpers/cleanup'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { captureClipboardText } from './helpers/clipboardCapture'
import { withExtraClients } from './helpers/multiClient'
import { spawnRegisteredWorker } from './helpers/nativeWorker'
import { stopProcess } from './helpers/process'
import { createTestDirectory } from './helpers/runDirectory'
import { createServerOutput } from './helpers/serverOutput'
import { quotePosixShellArgument } from './helpers/shellArguments'
import { expectToastRecorded, getRecordedToasts } from './helpers/toast'
import { RELEASE_POLL_MS, waitForFileSignal } from './helpers/toolOutputControl'
import {
  agentTabs,
  archiveWorkspaceViaUI,
  assistantBubbles,
  branchGroupRow,
  branchMenuItem,
  chatScrollContainer,
  clickBranchMenuItem,
  clickWorkspaceMenuItem,
  closeDraftTab,
  expectAgentTabCount,
  expectPrimaryDirectory,
  loginViaToken,
  menuOptionTexts,
  openAgentLauncher,
  openBranchMenu,
  openTerminalLauncher,
  openWorkspace,
  openWorkspaceRowMenu,
  pickMenuOption,
  pickPosixShell,
  sendMessage,
  setWorkingDir,
  sidebarLeaves,
  sidebarSectionHeader,
  terminalTabs,
  waitForAgentIdle,
  waitForAgentStarted,
  workspaceChildren,
  workspaceRow,
} from './helpers/ui'
import { listAgentsViaAPI, waitForAgentStartupViaAPI, waitForWorkerAgentsClosed } from './helpers/workerTabs'
import { createWorkspaceWithAgentsViaAPI } from './helpers/workspace'
import { branchExists, commitFile, createGitRepo, createGitRepoWithRemote, createWorkspaceWithWorktreeViaAPI, expectRepoBranch, git, initGitRepo, waitForPathDeleted } from './helpers/worktree'

/**
 * ConfirmButton arms on the first click and fires on the second.
 *
 * The button is named after what it destroys -- "Delete Worktree" removes a
 * directory, "Delete Branch" does not -- so `kind` picks the spelling. Every
 * caller states it, because a helper that matched either one would let a
 * worktree dialog pass a test written for a branch.
 */
async function confirmDelete(page: Page, kind: 'branch' | 'worktree') {
  const label = kind === 'worktree'
    ? 'Delete Worktree'
    : 'Delete Branch'
  const dialog = page.getByRole('dialog', { name: label, exact: true })
  await dialog.getByRole('button', { name: label, exact: true }).click()
  await dialog.getByRole('button', { name: 'Confirm?', exact: true }).click()
}

/** The Worker's sentence for a deletion that loses the one commit which only `branch` holds. */
function lostCommitReason(branch: string): string {
  return `Branch "${branch}" has 1 commit that no other branch, tag, or remote holds`
}

async function openPrimaryBranchDialog(page: Page, server: AgentServer, workingDir: string, item: string) {
  const { workspaceId } = await createWorkspaceWithAgentsViaAPI(server, item, { workingDir })
  await waitForAgentStartupViaAPI(server.hubUrl, server.adminToken, server.workerId, workspaceId)
  await loginViaToken(page, server.adminToken)
  await openWorkspace(page, workspaceId)
  await clickBranchMenuItem(branchGroupRow(page), item)
  const dialog = page.getByRole('dialog')
  await expect(dialog).toBeVisible()
  return dialog
}

test.describe('Branch context menu', () => {
  test('keeps a right-click menu open while a reply scrolls the transcript', async ({ page, leapmuxServer, modelScript }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repo = createGitRepo(dataDir, 'branch-menu-stream-repo')
    const { workspaceId } = await createWorkspaceWithWorktreeViaAPI(hubUrl, adminToken, workerId, 'Branch Menu Stream', repo, 'stream-branch')
    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)
    await waitForAgentStarted(page)

    const gate = 'branch-menu-scroll'
    const line = 'The transcript grows below the viewport.'
    const answer = `${`${line}\n\n`.repeat(40)}End of the reply.`
    await modelScript.queue({ text: answer, gate })
    await sendMessage(page, modelScript.prompt('Send a long reply.'))
    await modelScript.waitForGate(gate)
    try {
      const row = branchGroupRow(page, workspaceId)
      const item = branchMenuItem(row, 'Create New Worktree…')
      // The checkout is the only place of the workspace, so its menu is a submenu of the workspace menu.
      await row.click({ button: 'right' })
      await row.getByTestId('workspace-checkout-menu').click()
      await expect(item).toBeVisible()
      const menu = row.getByTestId('branch-context-menu')
      await expect(menu.getByTestId('branch-mention-button')).toBeVisible()
      await expect(menu.getByTestId('repository-mention-button')).toBeVisible()

      const transcript = chatScrollContainer(page)
      const before = await transcript.evaluate(el => el.scrollTop)
      await modelScript.releaseGate(gate)
      await expect(assistantBubbles(page).filter({ hasText: 'End of the reply.' })).toHaveCount(1)
      await expect.poll(() => transcript.evaluate(el => el.scrollTop)).toBeGreaterThan(before)
      await waitForAgentIdle(page)

      await expect(item).toBeVisible()
      await item.click()
      await expect(page.getByRole('dialog').getByRole('radio', { name: 'Create New Worktree' })).toBeChecked()
    }
    finally {
      await modelScript.releaseGateIfHeld(gate)
    }
  })

  test('refreshes the selected worker from its shell and wraps its provider icons', async ({ page, leapmuxServer }, testInfo) => {
    test.skip(process.platform === 'win32', 'The controlled Worker profile uses a POSIX shell script.')
    const { hubUrl, adminToken, workerId, dataDir, agentEnv } = leapmuxServer
    const repo = createGitRepo(dataDir, 'provider-menu-main-repo')
    const { workspaceId } = await createWorkspaceWithWorktreeViaAPI(hubUrl, adminToken, workerId, 'Provider Menu', repo, 'provider-menu-main')

    const root = createTestDirectory('provider-menu-')
    const profile = join(root, 'profile')
    const shell = join(root, 'provider-shell')
    const lookups = join(root, 'lookups')
    const initialBin = join(root, 'initial-bin')
    const refreshedBin = join(root, 'refreshed-bin')
    for (const directory of [initialBin, refreshedBin])
      mkdirSync(directory)
    const starts = join(root, 'starts')
    writeFileSync(starts, '')
    const startedCommands = () => [
      ...new Set(readFileSync(starts, 'utf8').split('\n').filter(Boolean)),
    ].sort()
    const createExecutable = (directory: string, name: string) =>
      writeFileSync(join(directory, name), `#!/bin/sh\nprintf '%s\\n' ${name} >> ${quotePosixShellArgument(starts)}\nexit 0\n`, { mode: 0o755 })
    createExecutable(initialBin, 'codex')
    // The missing script override below keeps ZCode unavailable even if the host
    // has the desktop bundle. It also takes precedence over a launcher on PATH.
    const refreshedCommands = ALL_PROVIDERS
      .filter(provider => provider !== AgentProvider.UNSPECIFIED && provider !== AgentProvider.ZCODE)
      .map(provider => PROVIDER_EXECUTABLES[provider][0]!)
    for (const command of refreshedCommands)
      createExecutable(refreshedBin, command)
    const setProfilePath = (path: string) => writeFileSync(profile, `export PATH=${quotePosixShellArgument(path)}\n`)
    setProfilePath(initialBin)
    writeFileSync(lookups, '')
    const scanCount = () => readFileSync(lookups, 'utf8').split('\n').length - 1
    writeFileSync(shell, `#!/bin/sh\n. ${quotePosixShellArgument(profile)}\nprintf 'scan\\n' >> ${quotePosixShellArgument(lookups)}\nfor command do :; done\nexec /bin/sh -c "$command"\n`, { mode: 0o755 })
    const output = createServerOutput()
    const worker = await spawnRegisteredWorker(leapmuxServer, {
      name: 'Provider Menu Worker',
      dataDir: join(root, 'worker'),
      env: {
        ...agentEnv,
        LEAPMUX_DEFAULT_SHELL: shell,
        LEAPMUX_ZCODE_SCRIPT: join(root, 'no-zcode.cjs'),
      },
      output,
    })
    await withCleanup(async () => {
      await loginViaToken(page, adminToken)
      await openWorkspace(page, workspaceId)
      const dialog = await openAgentLauncher(page)
      // Until the folder of the Worker is there, the chip "Choose Folder" is a plain
      // label, and a click on it does nothing. Only the later button holds this element.
      await dialog.getByTestId('primary-directory').click()
      const candidate = dialog.getByPlaceholder('Enter path…')
      await candidate.fill(repo)
      await candidate.press('Enter')
      await expect(dialog.getByRole('button', { name: 'Use Folder' })).toBeEnabled()
      await pickMenuOption(dialog, 'worker-select-menu', worker.workerId)
      await expect(page.getByRole('dialog', { name: 'Confirm draft change' })).toHaveCount(0)
      const picker = dialog.getByTestId('launcher-model-picker-trigger')
      const options = page.locator('[data-testid="launcher-model-picker-menu"]:visible [role="menuitemradio"][data-testid^="agent-provider-option-"]')
      // Switching Workers closes the folder popover, discards the unconfirmed path
      // from the previous Worker, and defaults to the new Worker's home directory.
      const newWorkerHome = realpathSync(worker.setupEnv?.HOME ?? agentEnv.HOME!)
      await expect(candidate).toBeHidden()
      await expectPrimaryDirectory(dialog, newWorkerHome)
      await dialog.getByTestId('choose-primary').click()
      await expect(candidate).not.toHaveValue(repo)
      await page.keyboard.press('Escape')
      await expect(picker).toContainText('Codex')
      await picker.click()
      await expect(options).toHaveCount(1)

      setProfilePath(refreshedBin)
      const refresh = page.getByRole('button', { name: 'Refresh Agents and Models' })
      // The draft starts its own provider to list the skills. Only the refresh starts the other ones.
      expect(startedCommands().filter(command => command !== 'codex')).toEqual([])
      writeFileSync(starts, '')
      await refresh.click()
      await expect(refresh).toBeEnabled()
      await expect(options).toHaveCount(refreshedCommands.length)
      // Command Code checks its CLI version before reading its local models.
      await expect.poll(startedCommands).toEqual(refreshedCommands.toSorted())
      // Each start scans the shell, so the scan counts below need all of them to end.
      await expect(page.locator('[data-testid^="launcher-provider-refresh-"]:visible')).toHaveCount(refreshedCommands.length)
      await expect(page.locator('[data-testid^="launcher-provider-refresh-"][data-refreshing="true"]')).toHaveCount(0)
      await page.keyboard.press('Escape')
      await closeDraftTab(page)

      const otherRepo = createGitRepo(dataDir, 'provider-menu-other-repo')
      await openTerminalLauncher(page)
      await pickMenuOption(dialog, 'worker-select-menu', worker.workerId)
      await expect(page.getByRole('dialog', { name: 'Confirm draft change' })).toHaveCount(0)
      await setWorkingDir(page, otherRepo)
      await pickPosixShell(dialog)
      const beforeTerminal = scanCount()
      await dialog.getByTestId('launch-terminal').click()
      await expect(terminalTabs(page)).toHaveCount(1)
      await expect.poll(scanCount).toBeGreaterThan(beforeTerminal)
      // The active tab keeps observing this worker. A private branch cache
      // would scan again and see only the original provider.
      setProfilePath(initialBin)

      const branch = workspaceChildren(page, workspaceId)
        .locator('[data-testid="tab-tree-branch-group"]:visible')
        .filter({ hasText: 'provider-menu-other-repo' })
        .first()
      const icons = page.locator('menu[popover]:visible [data-testid^="menu-new-agent-"]')
      const rowSizes = () => icons.evaluateAll((buttons) => {
        const rows = new Map<number, number>()
        for (const button of buttons) {
          const top = button.getBoundingClientRect().top
          rows.set(top, (rows.get(top) ?? 0) + 1)
        }
        return [
          ...rows.values(),
        ]
      })
      await openBranchMenu(branch)
      await expect(icons).toHaveCount(refreshedCommands.length)
      const expectedIcons = PROVIDER_DISPLAY_ORDER.filter(provider => provider !== AgentProvider.ZCODE)
        .map(provider => `menu-new-agent-${provider}`)
      expect(await icons.evaluateAll(buttons => buttons.map(button => button.getAttribute('data-testid')))).toEqual(expectedIcons)
      // The two detail paths alone leave Hermes almost invisible at menu size.
      for (const provider of [AgentProvider.HERMES, AgentProvider.DEVIN]) {
        const icon = page.locator(`menu[popover]:visible [data-testid="menu-new-agent-${provider}"] svg`)
        const coverage = await icon.evaluate((svg: SVGSVGElement) => {
          const { width, height } = svg.getBBox()
          return Math.min(width, height) / svg.viewBox.baseVal.width
        })
        expect(coverage).toBeGreaterThan(0.5)
      }
      await expect.poll(rowSizes).toEqual([10, refreshedCommands.length - 10])

      await page.keyboard.press('Escape')
      await page.setViewportSize({ width: 260, height: 720 })
      await page.getByRole('button', { name: 'Toggle Workspaces' }).click()
      await openBranchMenu(branch)
      await expect(icons).toHaveCount(refreshedCommands.length)
      await expect.poll(async () => Math.max(...await rowSizes())).toBeLessThan(10)
    }, async () => {
      await withCleanup(
        () => testInfo.attach('provider-menu-worker.log', {
          body: output.since(0),
          contentType: 'text/plain',
        }),
        () => finishCleanup([
          stopProcess(worker.proc),
          deregisterWorkerViaAPI(hubUrl, adminToken, worker.workerId),
        ]),
      )
    })
  })

  test('starts a profile-defined provider on the selected worker', async ({ page, leapmuxServer, modelScript }, testInfo) => {
    test.skip(process.platform === 'win32', 'This fixture uses a private noninteractive Bash profile.')
    const { hubUrl, adminToken, workerId, dataDir, agentEnv } = leapmuxServer
    const repo = createGitRepo(dataDir, 'profile-provider-repo')
    const { workspaceId } = await createWorkspaceWithWorktreeViaAPI(hubUrl, adminToken, workerId, 'Profile provider', repo, 'profile-provider-main')
    const root = createTestDirectory('profile-provider-')
    const profile = join(root, 'profile')
    const bin = join(root, 'bin')
    const shell = existsSync('/bin/bash')
      ? '/bin/bash'
      : requireBinary('bash', 'Bash is required for the profile provider test', agentEnv)
    const claude = requireBinary('claude', 'Claude Code is required for the profile provider test', agentEnv)
    const node = requireBinary('node', 'Node is required for the profile provider test', agentEnv)
    mkdirSync(bin)
    symlinkSync(node, join(bin, 'node'))
    const searchPath = [bin, '/usr/bin', '/bin'].join(delimiter)
    const quote = quotePosixShellArgument
    writeFileSync(profile, `export PATH=${quote(searchPath)}\nclaude() { ${quote(claude)} "$@"; }\n`)
    const env = {
      ...agentEnv,
      PATH: searchPath,
      BASH_ENV: profile,
      LEAPMUX_DEFAULT_SHELL: shell,
    }
    const preflight = execFileSync(shell, [
      '-c',
      '. "$1"; type -t claude; type -P claude || :',
      'profile-check',
      profile,
    ], {
      env: { HOME: root, PATH: searchPath },
      encoding: 'utf8',
    })
    expect(preflight.trim()).toBe('function')
    const output = createServerOutput()
    const worker = await spawnRegisteredWorker(leapmuxServer, {
      name: 'Bash Profile Worker',
      dataDir: join(root, 'worker'),
      extraArgs: ['--use-login-shell=false'],
      env,
      output,
    })
    await withCleanup(async () => {
      await loginViaToken(page, adminToken)
      await openWorkspace(page, workspaceId)
      const dialog = await openAgentLauncher(page)
      await pickMenuOption(dialog, 'worker-select-menu', worker.workerId)
      await expect(page.getByRole('dialog', { name: 'Confirm draft change' })).toHaveCount(0)
      const picker = dialog.getByTestId('launcher-model-picker-trigger')
      await expect(picker).toContainText('Claude Code')
      await picker.click()
      await page.locator('[data-testid="launcher-model-picker-menu"]:visible').getByTestId(`agent-provider-option-${AgentProvider.CLAUDE_CODE}`).click()
      await setWorkingDir(page, repo)
      await dialog.getByTestId('launch-agent').click()
      await waitForAgentStartupViaAPI(hubUrl, adminToken, worker.workerId, workspaceId)
      await waitForAgentStarted(page)
      const reply = 'Claude replied through the Worker profile.'
      await modelScript.queue({ text: reply })
      await sendMessage(page, modelScript.prompt('Reply through the profile.'))
      await expect(assistantBubbles(page).filter({ hasText: reply })).toHaveCount(1)
    }, async () => {
      await withCleanup(
        () => testInfo.attach('profile-provider-worker.log', {
          body: output.since(0),
          contentType: 'text/plain',
        }),
        () => finishCleanup([
          stopProcess(worker.proc),
          deregisterWorkerViaAPI(hubUrl, adminToken, worker.workerId),
        ]),
      )
    })
  })

  test('three-dot menu opens with the git items, the delete item and the new-tab sections', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'branch-menu-repo')

    const { workspaceId } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Branch Menu WS',
      repoDir,
      'menu-branch',
    )

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)

    const branchRow = branchGroupRow(page)
    await expect(branchRow).toBeVisible()
    await openBranchMenu(branchRow)

    // One item per git mode, so the mode is visible before the dialog opens.
    for (const name of ['Switch to Branch…', 'Create New Branch…', 'Create New Worktree…'])
      await expect(branchMenuItem(branchRow, name)).toBeVisible()
    await expect(page.getByRole('menuitem', { name: 'Change Branch...' })).toHaveCount(0)

    // A worktree workspace, so the delete item states the worktree. The change
    // items keep their names: a worktree has a branch checked out either way.
    await expect(page.getByRole('menuitem', { name: 'Delete Worktree…' })).toBeVisible()
    await expect(page.getByRole('menuitem', { name: 'Delete Branch…' })).toHaveCount(0)

    // The Agents / Terminals block, listing the BRANCH worker's own shells.
    const menu = branchRow.getByTestId('branch-context-menu')
    await expect(menu.getByText('Agents', { exact: true })).toBeVisible()
    await expect(menu.getByText('Terminals', { exact: true })).toBeVisible()
    await expect(branchMenuItem(branchRow, 'New Agent…')).toBeVisible()
    await expect(branchMenuItem(branchRow, 'New Terminal…')).toBeVisible()
    await expect(menu.getByRole('menuitem', { name: /\/bin\// }).first()).toBeVisible()

    // The Repository section, LAST -- after Terminals, so nothing that existed
    // before it moved. A browser session has no local Worker, so `Reveal in
    // file manager` and the `Open in ...` rows are hidden by design and the
    // two clipboard items are what a browser really shows.
    await expect(menu.getByText('Repository', { exact: true })).toBeVisible()
    await expect(menu.getByRole('menuitem', { name: 'Copy Repository Path', exact: true })).toBeVisible()
    await expect(menu.getByRole('menuitem', { name: 'Reveal in File Manager', exact: true })).toHaveCount(0)

    // Terminals comes BEFORE Repository. Read off the rendered order rather
    // than asserted per item, because "one section at the end" is the whole
    // claim this change makes about the menu it extends.
    //
    // `allTextContents`, never `allInnerTexts`: a section header carries
    // `text-transform: uppercase`, and `innerText` reports the TRANSFORMED
    // text, so every name here would arrive as "AGENTS" and match nothing.
    const headers = await menu.locator('li').allTextContents()
    expect(headers.filter(h => ['Agents', 'Terminals', 'Repository'].includes(h.trim())))
      .toEqual(['Agents', 'Terminals', 'Repository'])
  })

  // Every item of this menu either changes branch state or opens a tab, and an
  // archived workspace refuses both — so there is nothing left to dim. A checkout
  // row of its own has no menu then, and the menu of a workspace with one
  // checkout has no submenu for it.
  test('an archived workspace offers no checkout menu', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'branch-archived-repo')

    const { workspaceId } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Branch Archived WS',
      repoDir,
      'archived-branch',
    )

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)

    // Scoped to THIS workspace's subtree, not to the page: a page-level lookup
    // takes the first visible row in the whole sidebar. Archiving moves this
    // workspace to another section, so an unscoped locator could drift onto
    // another workspace's row and read its menu as this row's. The row is
    // `:visible`, because a collapsed sidebar keeps its rows mounted under
    // `display: none`.
    const row = branchGroupRow(page, workspaceId)

    await expect(row).toContainText('archived-branch')
    // The menu is there while the workspace is live, so its absence below is
    // the archive doing it rather than the row never having had one.
    const checkoutMenu = row.getByTestId('workspace-checkout-menu')
    await openWorkspaceRowMenu(page, workspaceId)
    await expect(checkoutMenu).toBeVisible()
    await page.keyboard.press('Escape')

    // The helper picks the WORKSPACE row's Archive item by its exact name and
    // waits for the archived section.
    await archiveWorkspaceViaUI(page, workspaceId)

    // The row still shows the branch.
    await expect(row).toContainText('archived-branch')
    await openWorkspaceRowMenu(page, workspaceId, 'Unarchive')
    await expect(checkoutMenu).toHaveCount(0)
    await page.keyboard.press('Escape')

    // With a second place, the checkout has a row of its own, without a menu button.
    await clickWorkspaceMenuItem(page, workspaceId, 'Unarchive')
    await openAgentViaAPI(leapmuxServer, workspaceId, createTestDirectory('branch-archived-notes-'))
    const ownRow = workspaceChildren(page, workspaceId).getByTestId('tab-tree-branch-group')
    await expect(ownRow.locator('[data-dropdown-trigger]')).toHaveCount(1)
    await archiveWorkspaceViaUI(page, workspaceId)
    await expect(ownRow).toContainText('archived-branch')
    await expect(ownRow.locator('[data-dropdown-trigger]')).toHaveCount(0)
  })

  test('rejects a shadowed remote selection in the picker and CLI while accepting an explicit short name', async ({ page, leapmuxServer }) => {
    const { repoDir } = createGitRepoWithRemote(leapmuxServer.dataDir, 'checkout-changed')
    git(repoDir, ['update-ref', 'refs/remotes/origin/topic', 'HEAD'])
    const dialog = await openPrimaryBranchDialog(page, leapmuxServer, repoDir, 'Switch to Branch…')
    await expect(dialog.getByTestId('branch-select-menu-trigger')).toBeEnabled()
    await pickMenuOption(dialog, 'branch-select-menu', 'origin/topic')
    git(repoDir, ['branch', 'origin/topic'])
    await dialog.getByRole('button', { name: 'Apply' }).click()
    await expect(dialog.getByText(/checkout choices changed/)).toBeVisible()
    await expectRepoBranch(repoDir, 'main')
    await dialog.getByRole('button', { name: 'Cancel' }).click()

    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const checkout = (target: string) => runCLI(cli, [
      'git',
      'checkout',
      target,
      '--dir',
      repoDir,
      '--worker',
      leapmuxServer.workerId,
    ])
    await expect(checkout('refs/remotes/origin/topic:refs/heads/topic')).rejects.toThrow(/checkout choices changed/)
    await expectRepoBranch(repoDir, 'main')
    await checkout('origin/topic')
    expect(git(repoDir, ['symbolic-ref', 'HEAD']).trim()).toBe('refs/heads/origin/topic')
  })

  test('uses the configured checkout destination for a nested remote in the sidebar', async ({ page, leapmuxServer }) => {
    const repo = createGitRepo(leapmuxServer.dataDir, 'nested-remote')
    git(repo, ['remote', 'add', 'group/origin', '.'])
    git(repo, ['branch', 'origin/topic'])
    git(repo, ['update-ref', 'refs/remotes/group/origin/topic', 'HEAD'])
    git(repo, ['update-ref', 'refs/remotes/gone/topic', 'HEAD'])
    const dialog = await openPrimaryBranchDialog(page, leapmuxServer, repo, 'Switch to Branch…')
    await expect(dialog.getByTestId('branch-select-menu-trigger')).toBeEnabled()
    const options = await menuOptionTexts(dialog, 'branch-select-menu')
    expect(options).toContain('group/origin/topic')
    expect(options).not.toContain('gone/topic')
    await pickMenuOption(dialog, 'branch-select-menu', 'group/origin/topic')
    await dialog.getByRole('button', { name: 'Apply' }).click()
    await expect(dialog).toBeHidden()
    await expectRepoBranch(repo, 'topic')
    expect(git(repo, ['config', 'branch.topic.remote']).trim()).toBe('group/origin')
    await expect(branchGroupRow(page)).toContainText('topic')
    await expect(branchGroupRow(page)).not.toContainText('origin/topic')
  })

  test('creates from the selected remote even when a literal local and a tag share its name', async ({ page, leapmuxServer }) => {
    const { repoDir } = createGitRepoWithRemote(leapmuxServer.dataDir, 'ambiguous-base')
    const remote = git(repoDir, ['rev-parse', 'refs/remotes/origin/main'])
    commitFile(repoDir, 'later.txt', 'later', 'advance local main')
    git(repoDir, ['branch', 'origin/main'])
    git(repoDir, ['tag', 'origin/main'])
    const dialog = await openPrimaryBranchDialog(page, leapmuxServer, repoDir, 'Create New Branch…')
    await expect(dialog.getByTestId('branch-select-menu-trigger')).toBeEnabled()
    await pickMenuOption(dialog, 'branch-select-menu', 'refs/remotes/origin/main')
    await expect(dialog.getByTestId('branch-select-menu-trigger')).toHaveText('origin/main (remote)')
    await dialog.getByPlaceholder('feature-branch').fill('exact-remote')
    await dialog.getByRole('button', { name: 'Apply' }).click()
    await expect(dialog).toBeHidden()
    expect(git(repoDir, ['rev-parse', 'HEAD'])).toBe(remote)
    expect(git(repoDir, ['rev-parse', 'refs/heads/origin/main'])).not.toBe(remote)
  })

  test('creates a branch from origin/main through Change Branch', async ({ page, leapmuxServer }) => {
    const { repoDir } = createGitRepoWithRemote(leapmuxServer.dataDir, 'change-remote-base')
    const remote = git(repoDir, ['rev-parse', 'refs/remotes/origin/main'])
    commitFile(repoDir, 'local.txt', 'local only', 'advance main')
    const local = git(repoDir, ['rev-parse', 'refs/heads/main'])
    expect(local).not.toBe(remote)
    git(repoDir, ['config', 'branch.autoSetupMerge', 'true'])

    const dialog = await openPrimaryBranchDialog(page, leapmuxServer, repoDir, 'Create New Branch…')
    const trigger = dialog.getByTestId('branch-select-menu-trigger')
    await expect(trigger).toBeEnabled()
    expect(await menuOptionTexts(dialog, 'branch-select-menu')).toEqual(['main (current)', 'origin/main'])
    await pickMenuOption(dialog, 'branch-select-menu', 'refs/remotes/origin/main')
    await expect(trigger).toHaveAttribute('data-value', 'refs/remotes/origin/main')
    await dialog.getByPlaceholder('feature-branch').fill('feature-x')
    await dialog.getByRole('button', { name: 'Apply' }).click()
    await expect(dialog).toBeHidden()
    await expectRepoBranch(repoDir, 'feature-x')
    expect(git(repoDir, ['rev-parse', 'HEAD'])).toBe(remote)
    expect(git(repoDir, ['rev-parse', 'refs/heads/main'])).toBe(local)
    expect(git(repoDir, ['for-each-ref', '--format=%(refname)%09%(upstream)', 'refs/heads/feature-x'])).toBe('refs/heads/feature-x\t\n')
    await expect(branchGroupRow(page)).toContainText('feature-x')
  })

  test('keeps an unborn checkout in place and allows creation without a base', async ({ page, leapmuxServer }) => {
    const repoDir = createGitRepo(leapmuxServer.dataDir, 'unborn-review')
    git(repoDir, ['switch', '--orphan', 'unborn'])
    const dialog = await openPrimaryBranchDialog(page, leapmuxServer, repoDir, 'Delete Branch…')
    await expect(dialog.getByText(/no local branch to delete/i)).toBeVisible()
    await expect(dialog.getByRole('button', { name: 'Delete Branch' })).toBeDisabled()
    await dialog.getByRole('button', { name: 'Cancel' }).click()
    expect(git(repoDir, ['symbolic-ref', 'HEAD']).trim()).toBe('refs/heads/unborn')

    await clickBranchMenuItem(branchGroupRow(page), 'Create New Branch…')
    const trigger = dialog.getByTestId('branch-select-menu-trigger')
    await expect(trigger).toBeEnabled()
    await expect(trigger).toHaveAttribute('data-value', '')
    await dialog.getByPlaceholder('feature-branch').fill('new-start')
    await dialog.getByRole('button', { name: 'Apply' }).click()
    await expect(dialog).toBeHidden()
    expect(git(repoDir, ['symbolic-ref', 'HEAD']).trim()).toBe('refs/heads/new-start')
    expect(branchExists(repoDir, 'main')).toBe(true)
  })

  test('checks out the remote counterpart of an unborn branch', async ({ page, leapmuxServer }) => {
    const origin = createGitRepo(leapmuxServer.dataDir, 'unborn-origin')
    const repoDir = join(leapmuxServer.dataDir, 'unborn-local')
    initGitRepo(repoDir)
    git(repoDir, ['remote', 'add', 'origin', origin])
    git(repoDir, ['fetch', 'origin'])
    const remote = git(repoDir, ['rev-parse', 'refs/remotes/origin/main'])
    expect(branchExists(repoDir, 'main')).toBe(false)

    const dialog = await openPrimaryBranchDialog(page, leapmuxServer, repoDir, 'Switch to Branch…')
    await expect(dialog.getByTestId('branch-select-menu-trigger')).toBeEnabled()
    await pickMenuOption(dialog, 'branch-select-menu', 'origin/main')
    const apply = dialog.getByRole('button', { name: 'Apply' })
    await expect(apply).toBeEnabled()
    await apply.click()
    await expect(dialog).toBeHidden()
    await expectRepoBranch(repoDir, 'main')
    expect(git(repoDir, ['rev-parse', 'refs/heads/main'])).toBe(remote)
    expect(git(repoDir, ['for-each-ref', '--format=%(upstream)', 'refs/heads/main']).trim()).toBe('refs/remotes/origin/main')
  })

  test('centers both layers of the wrapped worktree label in a narrow dialog', async ({ page, leapmuxServer }) => {
    const repo = createGitRepo(leapmuxServer.dataDir, 'wrapped-worktree-label')
    const dialog = await openPrimaryBranchDialog(page, leapmuxServer, repo, 'Create New Worktree…')
    await page.setViewportSize({ width: 402, height: 874 })
    const group = dialog.getByRole('radiogroup', { name: 'Git options' })
    const selected = group.getByRole('radio', { name: 'Create New Worktree' })
    await expect(selected).toBeChecked()

    // Flex alignment centers the text block. Check each line inside it.
    await expect(group.locator('[data-pill-selection-labels]')).toBeVisible()
    const offsets = await group.evaluate((element) => {
      const radio = element.querySelector('[aria-checked="true"]')!
      const overlay = element.querySelector('[data-label="Create New Worktree"]')!
      const box = radio.getBoundingClientRect()
      const center = box.left + box.width / 2
      return [radio, overlay].map((label) => {
        const range = document.createRange()
        range.selectNodeContents(label)
        return Array.from(range.getClientRects(), line => line.left + line.width / 2 - center)
      })
    })
    // The divider on the left shifts the content center by half a pixel.
    for (const lines of offsets) {
      expect(lines.length).toBeGreaterThan(1)
      for (const offset of lines)
        expect(Math.abs(offset)).toBeLessThan(1)
    }
  })

  // The three items differ only in the radio the dialog opens on, and that is
  // the whole point of splitting them: the mode used to be invisible until the
  // dialog was already open on "Switch to branch".
  test('each change item opens the dialog on its own mode', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'branch-mode-repo')

    const { workspaceId } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Branch Mode WS',
      repoDir,
      'mode-branch',
    )

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)

    const dialog = page.getByRole('dialog')
    for (const [item, mode] of [
      ['Switch to Branch…', 'Switch to Branch'],
      ['Create New Branch…', 'Create New Branch'],
      ['Create New Worktree…', 'Create New Worktree'],
    ] as const) {
      await clickBranchMenuItem(branchGroupRow(page), item)
      await expect(dialog.getByRole('heading', { name: 'Change Branch' })).toBeVisible()
      await expect(dialog.getByRole('radio', { name: mode })).toBeChecked()
      await dialog.getByRole('button', { name: 'Cancel' }).click()
      await expect(dialog.getByRole('heading', { name: 'Change Branch' })).not.toBeVisible()
      // The menu STAYS OPEN behind the dialog -- the modal takes the click, so
      // the popover's light dismiss never fires -- and it closes only once the
      // dialog is gone. Wait for that: `openBranchMenu` skips its trigger when
      // the item still reads visible, so the next round would click an item
      // that vanishes under it and wait out the whole action timeout.
      await expect(page.locator('menu[popover]:visible')).toHaveCount(0)
    }
  })

  // The branch row states a (worker, working directory) pair that a new agent
  // or terminal almost always wants. Before this, the only way to start one
  // there was the tab bar's menu, which acts on the CURRENT tab instead.
  //
  // What this covers is the WIRING, end to end: a shell item reaches the
  // worker's OpenTerminal and the tab lands under the branch it was opened
  // from. Which directory each surface chooses is pinned by the unit tests --
  // both surfaces resolve to the same one in a single-repo workspace, so an
  // E2E here could not tell them apart.
  test('opens a terminal from the menu\'s shell item', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'branch-newtab-repo')

    const { workspaceId } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Branch New Tab WS',
      repoDir,
      'newtab-branch',
    )

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)

    const terminals = terminalTabs(page)
    const before = await terminals.count()
    await openBranchMenu(branchGroupRow(page))
    await page.locator('menu[popover]:visible').getByRole('menuitem', { name: /\/bin\// }).first().click()

    await expect(terminals).toHaveCount(before + 1)
    // Under the branch row it was opened from, not in the ungrouped bucket.
    await expect(branchGroupRow(page)).toContainText('newtab-branch')
  })

  // The glyph row's counterpart to the shell-item test above, and the same
  // scope: it pins the WIRING, not the directory. A provider glyph states the
  // branch worker's own provider list, which is the half a mount-time fetch
  // would have taken from the active tab's worker instead.
  test('opens an agent from the menu\'s provider glyph', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'branch-glyph-repo')

    const { workspaceId } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Branch Glyph WS',
      repoDir,
      'glyph-branch',
    )

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)

    const before = await agentTabs(page).count()
    await openBranchMenu(branchGroupRow(page))
    // The first provider the branch's Worker reports. Which one it is depends
    // on what the test machine has installed, so the test states none.
    await page.locator('menu[popover]:visible [data-testid^="menu-new-agent-"]').first().click()

    await expectAgentTabCount(page, before + 1)
    // Under the branch row it was opened from, not in the ungrouped bucket.
    await expect(branchGroupRow(page)).toContainText('glyph-branch')
  })

  // Decision 1 of the design, and the half no unit test can reach: the sidebar
  // lists EVERY workspace's tree, so a branch row often belongs to a workspace
  // the user is not looking at. The new tab is placed on the ACTIVE workspace's
  // focused tile, so the row's own workspace has to become active first -- and
  // in the same tick, because the placement follows the switch synchronously.
  // Without it the pty is created on the Worker and no tab ever points at it.
  //
  // Both workspaces sit on the one Worker the fixture starts, so this pins the
  // WORKSPACE axis only. The Worker axis is the branch row's own `workerId`,
  // which the unit tests pin per row.
  test('a new tab from another workspace\'s branch row switches to that workspace', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const homeRepo = createGitRepo(dataDir, 'branch-home-repo')
    const awayRepo = createGitRepo(dataDir, 'branch-away-repo')

    const { workspaceId: homeWs } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Branch Home WS',
      homeRepo,
      'home-branch',
    )
    const { workspaceId: awayWs } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Branch Away WS',
      awayRepo,
      'away-branch',
    )

    await loginViaToken(page, adminToken)
    // AWAY first, so its tree is hydrated and its branch row is on screen while
    // HOME is the active one. A workspace the session never activated may still
    // be waiting on the git status its branch grouping is derived from, and the
    // row this test clicks would not exist yet.
    await openWorkspace(page, awayWs)
    await openWorkspace(page, homeWs)
    await expect(workspaceRow(page, homeWs)).toHaveAttribute('data-active', 'true')
    await expect(workspaceRow(page, awayWs)).toHaveAttribute('data-active', 'false')

    // Scoped to the AWAY subtree: a page-level `branchGroupRow` takes the first
    // visible row in the whole sidebar, which is the active workspace's.
    const awayBranchRow = branchGroupRow(page, awayWs)
    await expect(awayBranchRow).toContainText('away-branch')

    const terminals = terminalTabs(page)
    const before = await terminals.count()
    await openBranchMenu(awayBranchRow)
    await page.locator('menu[popover]:visible').getByRole('menuitem', { name: /\/bin\// }).first().click()

    // The switch, then the tab -- in that order, which is the whole point.
    await expect(workspaceRow(page, awayWs)).toHaveAttribute('data-active', 'true')
    await expect(workspaceRow(page, homeWs)).toHaveAttribute('data-active', 'false')
    await expect(terminals).toHaveCount(before + 1)
    // Filed under the branch it was opened from, in the workspace that owns it.
    await expect(awayBranchRow).toContainText('away-branch')
  })

  test('opens the New Agent dialog from the menu', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'branch-prefill-repo')

    const { workspaceId, worktreeDir } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Branch Prefill WS',
      repoDir,
      'prefill-branch',
    )

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)

    await clickBranchMenuItem(branchGroupRow(page), 'New Agent…')

    const dialog = page.locator('[data-testid="tab-launcher"]:visible')
    await expect(dialog.locator('[data-testid="launcher-editor"] .ProseMirror')).toBeVisible()
    await expectPrimaryDirectory(dialog, realpathSync(worktreeDir))
    await closeDraftTab(page)
  })

  test('removes the worktree checkout and its branch', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'branch-delete-repo')

    const { workspaceId, worktreeDir } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Branch Delete WS',
      repoDir,
      'delete-branch',
    )
    // Wait for the Worker to finish registering the process and checkout.
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)

    await clickBranchMenuItem(branchGroupRow(page), 'Delete Worktree…')

    await expect(page.getByRole('heading', { name: 'Delete Worktree', exact: true })).toBeVisible()

    // Worktree variant: dialog shows the worktree path.
    await expect(page.getByRole('dialog').getByText(/branch-delete-repo-worktrees\/delete-branch/)).toBeVisible()
    await expect(page.getByRole('dialog').getByTestId('branch-delete-consequence'))
      .toHaveText('Deleting removes this worktree directory and its branch.')
    // The branch holds no commit of its own, so the deletion needs no force.
    await expect(page.getByRole('dialog').getByRole('checkbox')).toHaveCount(0)

    await confirmDelete(page, 'worktree')

    // The dialog closes once the Hub commits the close, and the Worker then
    // removes the checkout and its branch.
    await expect(page.getByRole('heading', { name: 'Delete Worktree', exact: true })).not.toBeVisible()

    await expect(async () => {
      expect(existsSync(worktreeDir)).toBe(false)
      expect(branchExists(repoDir, 'delete-branch')).toBe(false)
    }).toPass()
    await expectToastRecorded(page, 'and branch delete-branch.')
  })

  test('requires another confirmation when the worktree gains a commit before the confirmation', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'branch-delete-changed-repo')
    const branch = 'changed-worktree'

    const { workspaceId, worktreeDir } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Branch Delete Changed WS',
      repoDir,
      branch,
    )
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)
    await clickBranchMenuItem(branchGroupRow(page), 'Delete Worktree…')
    const dialog = page.getByRole('dialog', { name: 'Delete Worktree', exact: true })
    const deleteButton = dialog.getByRole('button', { name: 'Delete Worktree' })
    const confirm = dialog.getByRole('button', { name: 'Confirm?' })
    // The Worker prepared its review of the commit that the checkout holds now.
    await expect(deleteButton).toBeEnabled()

    // A clean commit lands in the checkout after that review.
    const reviewed = git(worktreeDir, ['rev-parse', 'HEAD']).trim()
    commitFile(worktreeDir, 'later.txt', 'later\n', 'later commit')
    const later = git(worktreeDir, ['rev-parse', 'HEAD']).trim()
    expect(later).not.toBe(reviewed)

    await deleteButton.click()
    await confirm.click()
    await expectToastRecorded(page, 'the selected checkout changed. Review it again')
    // The refusal keeps the tab, the checkout and the branch. The dialog shows
    // the review of the new commit. Only this branch holds that commit, so the
    // second confirmation also needs the checkbox.
    await expect(agentTabs(page)).toHaveCount(1)
    expect(await listAgentsViaAPI(hubUrl, adminToken, workerId, workspaceId)).toHaveLength(1)
    expect(existsSync(worktreeDir)).toBe(true)
    expect(branchExists(repoDir, branch)).toBe(true)
    await expect(dialog.getByRole('heading', { name: 'Delete Worktree', exact: true })).toBeVisible()
    await expect(dialog.getByText(lostCommitReason(branch), { exact: true })).toBeVisible()
    const forceButton = dialog.getByRole('button', { name: 'Force Delete Worktree' })
    await expect(forceButton).toBeDisabled()
    await dialog.getByRole('checkbox', { name: /^Force delete worktree/ }).check()
    await expect(forceButton).toBeEnabled()

    await forceButton.click()
    await dialog.getByRole('button', { name: 'Confirm Force Delete?' }).click()
    await expect(dialog).toBeHidden()
    await expect(agentTabs(page)).toHaveCount(0)
    await waitForPathDeleted(worktreeDir)
    await expect.poll(() => branchExists(repoDir, branch)).toBe(false)
    await expectToastRecorded(page, `The branch pointed at commit ${later}.`)
  })

  for (const { worktree, squash, expectedCommitStatus } of [
    {
      worktree: false,
      squash: false,
      expectedCommitStatus: 'All commits are reachable from fetched origin branches.',
    },
    {
      worktree: true,
      squash: true,
      // A squash merge copies the changes and not the commit, so the deletion
      // loses the commit. The warning replaces the count of the status block.
      expectedCommitStatus: lostCommitReason('merged-feature'),
    },
  ]) {
    test(`shows matching Git status in the delete and close dialogs after a ${squash ? 'squash' : 'fast-forward'} merge`, async ({
      page,
      leapmuxServer,
    }) => {
      const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
      const repoName = worktree ? 'merged-worktree' : 'merged-main-checkout'
      const { repoDir, bareDir } = createGitRepoWithRemote(dataDir, repoName)
      const branch = 'merged-feature'
      if (!worktree)
        git(repoDir, ['checkout', '-b', branch])
      const { workspaceId, worktreeDir } = worktree
        ? await createWorkspaceWithWorktreeViaAPI(hubUrl, adminToken, workerId, repoName, repoDir, branch)
        : {
            ...await createWorkspaceWithAgentsViaAPI(leapmuxServer, repoName, { workingDir: repoDir }),
            worktreeDir: repoDir,
          }
      await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
      commitFile(worktreeDir, 'feature.txt', 'feature\n', 'feature')
      git(worktreeDir, ['push', '-u', 'origin', branch])

      const upstreamRef = `refs/heads/${branch}`
      const mainRef = 'refs/heads/main'
      const featureTip = git(bareDir, ['rev-parse', upstreamRef]).trim()
      const mainTip = squash
        ? git(bareDir, [
            '-c',
            'user.name=Fixture',
            '-c',
            'user.email=fixture@example.test',
            'commit-tree',
            `${featureTip}^{tree}`,
            '-p',
            mainRef,
            '-m',
            'squashed feature',
          ]).trim()
        : featureTip
      git(bareDir, ['update-ref', mainRef, mainTip])
      git(bareDir, ['update-ref', '-d', upstreamRef])
      git(repoDir, ['fetch', '--prune', 'origin'])

      await loginViaToken(page, adminToken)
      await openWorkspace(page, workspaceId)
      const deleteLabel = worktree ? 'Delete Worktree' : 'Delete Branch'
      await clickBranchMenuItem(branchGroupRow(page, workspaceId), `${deleteLabel}…`)

      const deleteDialog = page.getByRole('dialog', {
        name: worktree ? 'Delete Worktree' : 'Delete Branch',
        exact: true,
      })
      const closeDialog = page.getByRole('dialog', { name: 'Close Last Tab' })
      const expectBranchStatus = async (dialog: Locator) => {
        await expect(dialog.getByTestId('working-tree-name')).toHaveText(branch)
        await expect(dialog.getByText('Upstream branch is missing locally.', { exact: true })).toBeVisible()
        await expect(dialog.getByText(expectedCommitStatus, { exact: true })).toBeVisible()
        await expect(dialog.getByRole('button', { name: 'Push', exact: true })).toBeVisible()
      }
      await expectBranchStatus(deleteDialog)
      await deleteDialog.getByRole('button', { name: 'Cancel' }).click()
      await expect(deleteDialog).toHaveCount(0)

      const tab = agentTabs(page)
      await expect(tab).toHaveCount(1)
      await tab.getByTestId('tab-close').dispatchEvent('click')
      await expectBranchStatus(closeDialog)
      await closeDialog.getByRole('button', { name: 'Cancel' }).click()
      await expect(closeDialog).toHaveCount(0)
      await expect(tab).toHaveCount(1)
      expect(branchExists(repoDir, branch)).toBe(true)
    })
  }

  test('checks worktree tab activity while Git status is blocked', async ({ page, leapmuxServer, modelScript }) => {
    test.skip(process.platform === 'win32', 'The Git fixture uses a POSIX executable.')
    const { hubUrl, adminToken, dataDir, agentEnv } = leapmuxServer
    const root = createTestDirectory('branch-delete-activity-')
    const binDir = join(root, 'bin')
    const heldCheckout = join(root, 'held-checkout')
    const released = join(root, 'git-status-released')
    const workerPath = agentEnv.PATH ?? process.env.PATH ?? ''
    const realGit = requireBinary('git', 'The activity check fixture runs Git.', {
      ...process.env,
      PATH: workerPath,
    })
    mkdirSync(binDir)
    // ListAgents asks for porcelain v2 with `--branch`. Reviewed worktree
    // inspection asks for porcelain v2 with `-z`, so matching `--branch` blocks
    // only the general agent list's Git status probe.
    writeFileSync(join(binDir, 'git'), [
      '#!/bin/sh',
      'hold_activity_probe() {',
      '  while [ "$1" = "-c" ]; do shift 2; done',
      `  if [ "$1" = "-C" ] && [ "$3" = "status" ] && [ "$4" = "--porcelain=v2" ] && [ "$5" = "--branch" ] && [ -f ${quotePosixShellArgument(heldCheckout)} ] && [ "$2" = "$(cat ${quotePosixShellArgument(heldCheckout)})" ]; then`,
      `    while [ ! -f ${quotePosixShellArgument(released)} ]; do sleep ${RELEASE_POLL_MS / 1000}; done`,
      '  fi',
      '}',
      'hold_activity_probe "$@"',
      `export PATH=${quotePosixShellArgument(workerPath)}`,
      `exec ${quotePosixShellArgument(realGit)} "$@"`,
      '',
    ].join('\n'), { mode: 0o755 })
    const worker = await spawnRegisteredWorker({ hubUrl, adminToken }, {
      name: 'Branch Delete Activity Worker',
      dataDir: join(root, 'worker'),
      env: {
        ...agentEnv,
        PATH: [binDir, workerPath].join(delimiter),
      },
      output: createServerOutput(),
    })

    const gate = 'finish-turn-after-delete-activity-check'
    await withCleanup(async () => {
      const repoDir = createGitRepo(dataDir, 'branch-delete-activity-repo')
      const { workspaceId, worktreeDir } = await createWorkspaceWithWorktreeViaAPI(
        hubUrl,
        adminToken,
        worker.workerId,
        'Branch Delete Activity WS',
        repoDir,
        'busy-worktree',
      )
      await waitForAgentStartupViaAPI(hubUrl, adminToken, worker.workerId, workspaceId)
      await loginViaToken(page, adminToken)
      await openWorkspace(page, workspaceId)
      await waitForAgentStarted(page)

      await modelScript.queue({ text: 'The turn finished.', gate })
      await sendMessage(page, modelScript.prompt('Keep this turn active during the activity check.'))
      await modelScript.waitForGate(gate)
      writeFileSync(heldCheckout, realpathSync(worktreeDir))

      const workspace = workspaceRow(page, workspaceId)
      await workspace.evaluate(el => el.setAttribute('data-observed-workspace', ''))
      await clickBranchMenuItem(branchGroupRow(page, workspaceId), 'Delete Worktree…')

      const modal = page.locator('dialog:modal').filter({
        has: page.getByRole('heading', { name: 'Delete Worktree', exact: true }),
      })
      const deleteButton = modal.getByRole('button', { name: 'Delete Worktree' })
      await expect(modal.getByTestId('working-tree-rows')).toBeVisible()
      await expect(page.getByTestId('boot-splash')).toHaveCount(0)
      await expect(workspace).toHaveAttribute('data-observed-workspace', '')
      await modal.evaluate(el => el.setAttribute('data-observed-modal', ''))

      await expect(modal.getByTestId('branch-delete-busy')).toContainText('This agent is still working.')
      await expect(deleteButton).toBeEnabled()
      writeFileSync(released, '')
      await expect(modal.getByRole('status')).toHaveCount(0)
      await expect(modal).toHaveAttribute('data-observed-modal', '')
      await expect(workspace).toHaveAttribute('data-observed-workspace', '')
      await modal.getByRole('button', { name: 'Cancel' }).click()
      await expect(modal).toHaveCount(0)
      expect(existsSync(worktreeDir)).toBe(true)

      await modelScript.releaseGate(gate)
      await waitForAgentIdle(page)
    }, async () => {
      writeFileSync(released, '')
      await withCleanup(
        () => modelScript.releaseGateIfHeld(gate),
        () => finishCleanup([
          stopProcess(worker.proc),
          deregisterWorkerViaAPI(hubUrl, adminToken, worker.workerId),
        ]),
      )
    })
  })

  test('keeps worktree deletion unavailable while Git is pushing', async ({ page, leapmuxServer }) => {
    test.skip(process.platform === 'win32', 'The Git hook uses a POSIX executable.')
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const { repoDir, bareDir } = createGitRepoWithRemote(dataDir, 'push-before-worktree-delete')
    const branch = 'publish-first'
    const { workspaceId, worktreeDir } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Push Before Delete',
      repoDir,
      branch,
    )
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
    commitFile(worktreeDir, 'feature.txt', 'feature\n', 'feature')
    git(worktreeDir, [
      'push',
      '-u',
      'origin',
      'HEAD:refs/heads/review-copy',
    ])
    git(repoDir, [
      'config',
      '--add',
      'remote.origin.push',
      `refs/heads/${branch}:refs/heads/published-copy`,
    ])
    const hookDir = createTestDirectory('hold-worktree-push-')
    const started = join(hookDir, 'started')
    const release = join(hookDir, 'release')
    writeFileSync(join(hookDir, 'pre-push'), [
      '#!/bin/sh',
      `touch ${quotePosixShellArgument(started)}`,
      `while [ ! -f ${quotePosixShellArgument(release)} ]; do sleep ${RELEASE_POLL_MS / 1000}; done`,
      '',
    ].join('\n'), { mode: 0o755 })
    git(repoDir, ['config', 'core.hooksPath', hookDir])
    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)
    await clickBranchMenuItem(branchGroupRow(page, workspaceId), 'Delete Worktree…')
    const dialog = page.getByRole('dialog', { name: 'Delete Worktree', exact: true })
    const remove = dialog.getByRole('button', { name: 'Delete Worktree' })
    await expect(remove).toBeEnabled()
    await expect(dialog.getByText('Push targets origin/published-copy. Its tip has not been fetched.')).toBeVisible()
    await dialog.getByRole('button', { name: 'Push', exact: true }).click()
    try {
      await waitForFileSignal(started)
      await expect(remove).toBeDisabled()
    }
    finally {
      writeFileSync(release, '')
    }
    await expect(remove).toBeEnabled()
    await expect(dialog.getByRole('button', { name: 'Push', exact: true })).toHaveCount(0)
    expect(git(bareDir, ['rev-parse', 'refs/heads/published-copy'])).toBe(git(worktreeDir, ['rev-parse', 'HEAD']))
    expect(git(worktreeDir, ['rev-parse', '--abbrev-ref', '@{upstream}']).trim()).toBe('origin/review-copy')
    await dialog.getByRole('button', { name: 'Cancel' }).click()
    await expect(dialog).toHaveCount(0)
  })

  test('delete branch (worktree variant) refuses a locked worktree before the user can arm Delete', async ({
    page,
    leapmuxServer,
  }) => {
    // The preflight is the cost of the dialog closing early. `git worktree
    // lock` is the refusal that the single `--force` behind the removal does
    // NOT override. Without the preflight this close destroys the tab,
    // dismisses the dialog, and only then finds that git refuses -- with no
    // surface left to say so.
    //
    // The verdict rides on the OPEN-time inspect, so the refusal is stated
    // before the user arms a destructive two-click confirm rather than after
    // firing it.
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'branch-delete-locked-repo')

    const { workspaceId, worktreeDir } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Branch Delete Locked WS',
      repoDir,
      'locked-branch',
    )
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
    execFileSync('git', [
      'worktree',
      'lock',
      '--reason',
      'held by the e2e test',
      worktreeDir,
    ], { cwd: repoDir })

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)

    await clickBranchMenuItem(branchGroupRow(page), 'Delete Worktree…')
    await expect(page.getByRole('heading', { name: 'Delete Worktree', exact: true })).toBeVisible()

    // Delete is unavailable, and git's own reason says why. Visible text, not
    // the button's tooltip alone: a greyed-out destructive option with no
    // stated reason looks like a defect.
    //
    // By TEST ID, not by text. The same reason reaches the button's <Tooltip>,
    // which renders it a second time as an offscreen aria-describedby node, so
    // a text match resolves to two elements and dies on strict mode.
    await expect(
      page.getByRole('dialog').getByTestId('branch-delete-blocked-reason'),
    ).toHaveText(/held by the e2e test/)
    // By role+name, which is what the button carries again now that no control
    // here takes a `title`. It used to be located by TEXT, because a `title`
    // long enough to state a reason BECAME the accessible name and stopped
    // `{ name: 'Delete Worktree' }` from matching in exactly this state.
    await expect(page.getByRole('button', { name: 'Delete Worktree' })).toBeDisabled()

    // The escape hatch is offered instead, so the dialog is not a dead end.
    await expect(page.getByRole('button', { name: 'Close Tabs, Keep Worktree' })).toBeEnabled()

    // "Destroys nothing" needs a settle, not a first observation. A
    // regression that fires the closes beside the refusal tombstones the tab
    // at once, and the removal behind it then takes seconds -- so an
    // immediate existsSync and a `toBeVisible` that passes on the first frame
    // both stay green while the group is torn down. Poll the WORKER's own
    // agent list, which no optimistic client state can answer for, and hold
    // it: the agent must still be running after the dialog refused.
    await expect(async () => {
      const agents = await listAgentsViaAPI(hubUrl, adminToken, workerId, workspaceId)
      expect(agents).toHaveLength(1)
    }).toPass()
    expect(existsSync(worktreeDir)).toBe(true)
    expect(branchExists(repoDir, 'locked-branch')).toBe(true)
    // The tab is still there to return to, which is why the refusal has to
    // come before the close rather than after it.
    await expect(branchGroupRow(page)).toBeVisible()
  })

  test('delete branch (worktree variant) closes the tabs and keeps a locked worktree', async ({
    page,
    leapmuxServer,
  }) => {
    // The escape hatch, end to end. A refused removal must not strand the user
    // with Cancel as the dialog's one action: the tabs are still closable, and
    // only the removal is refused. This is the counterpart of the last-tab
    // dialog's "Close anyway".
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'branch-keep-locked-repo')

    const { workspaceId, worktreeDir } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Branch Keep Locked WS',
      repoDir,
      'keep-locked-branch',
    )
    const agents = await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
    execFileSync('git', [
      'worktree',
      'lock',
      '--reason',
      'held by the e2e test',
      worktreeDir,
    ], { cwd: repoDir })

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)

    await clickBranchMenuItem(branchGroupRow(page), 'Delete Worktree…')
    await expect(page.getByRole('heading', { name: 'Delete Worktree', exact: true })).toBeVisible()
    // ConfirmButton arms on the first click and fires on the second.
    await page.getByRole('button', { name: 'Close Tabs, Keep Worktree' }).click()
    await page.getByRole('button', { name: 'Confirm?' }).click()

    await expect(page.getByRole('heading', { name: 'Delete Worktree', exact: true })).not.toBeVisible()

    // The tabs go, and the worktree stays — which is the whole point of the
    // hatch. Wait until the Worker no longer lists the agents. The directory
    // check follows that wait, because the removal (if a regression let one
    // run) takes seconds. The Hub's tab list cannot prove the close: its
    // tombstone empties the list before the Worker closes the agents.
    await waitForWorkerAgentsClosed({ leapmuxServer }, agents.map(agent => agent.id))
    expect(existsSync(worktreeDir)).toBe(true)
    expect(branchExists(repoDir, 'keep-locked-branch')).toBe(true)
  })

  test('blocks deletion when only remote aliases remain', async ({ page, leapmuxServer }) => {
    const { repoDir } = createGitRepoWithRemote(leapmuxServer.dataDir, 'delete-aliases')
    git(repoDir, ['update-ref', 'refs/remotes/upstream/main', 'HEAD'])
    const head = git(repoDir, ['rev-parse', 'HEAD'])
    const dialog = await openPrimaryBranchDialog(page, leapmuxServer, repoDir, 'Delete Branch…')
    await expect(dialog.getByTestId('working-tree-rows')).toBeVisible()
    await expect(dialog.getByTestId('branch-select-menu-trigger')).toHaveCount(0)
    await expect(dialog.getByText(/Cannot delete the only branch/)).toBeVisible()
    await expect(dialog.getByRole('button', { name: 'Delete Branch' })).toBeDisabled()
    await dialog.getByRole('button', { name: 'Cancel' }).click()
    await expectRepoBranch(repoDir, 'main')
    expect(git(repoDir, ['rev-parse', 'HEAD'])).toBe(head)
  })

  test('recovers a lost deletion reply without deleting a replacement branch', async ({ browser, leapmuxServer }) => {
    const repo = createGitRepo(leapmuxServer.dataDir, 'delete-lost-reply')
    git(repo, ['branch', 'release'])
    await withExtraClients(browser, leapmuxServer, 1, async ([client]) => {
      const routes = new Set<WebSocketRoute>()
      let drop = false
      await client.routeWebSocket(url => url.pathname === WS_CHANNEL_ROUTE, (route) => {
        routes.add(route)
        const server = route.connectToServer()
        server.onMessage((message) => {
          if (!drop)
            route.send(message)
        })
      })
      const dialog = await openPrimaryBranchDialog(client, leapmuxServer, repo, 'Delete Branch…')
      await expect(dialog.getByTestId('branch-select-menu-trigger')).toBeEnabled()
      await pickMenuOption(dialog, 'branch-select-menu', 'release')
      expect(routes.size).toBeGreaterThan(0)
      drop = true
      await confirmDelete(client, 'branch')
      await expect.poll(() => branchExists(repo, 'main')).toBe(false)
      git(repo, ['branch', 'main'])
      const oldRoutes = [...routes]
      drop = false
      await Promise.all(oldRoutes.map(route => route.close({ code: 1012, reason: 'Discard the deletion reply' })))
      await expectToastRecorded(client, 'Branch deleted in ')
      await expect(branchGroupRow(client)).toContainText('release')
      expect(branchExists(repo, 'main')).toBe(true)
      await expectRepoBranch(repo, 'release')
    })
  })

  test('refuses to delete a branch that advanced after review', async ({ page, leapmuxServer }) => {
    const repoDir = createGitRepo(leapmuxServer.dataDir, 'delete-advanced')
    git(repoDir, ['branch', 'release'])
    const dialog = await openPrimaryBranchDialog(page, leapmuxServer, repoDir, 'Delete Branch…')
    await expect(dialog.getByTestId('branch-select-menu-trigger')).toBeEnabled()
    await pickMenuOption(dialog, 'branch-select-menu', 'release')
    commitFile(repoDir, 'new-work.txt', 'after review', 'advance the reviewed branch')
    const tip = git(repoDir, ['rev-parse', 'HEAD'])
    await confirmDelete(page, 'branch')
    // The dialog reviews the branch again. Only this branch holds the new
    // commit, so the next deletion needs the checkbox.
    await expect(dialog.getByText(/^The review is out of date, so nothing was deleted\./)).toBeVisible()
    await expect(dialog.getByText(lostCommitReason('main'), { exact: true })).toBeVisible()
    await expect(dialog.getByTestId('branch-select-menu-trigger')).toHaveAttribute('data-value', 'release')
    await expect(dialog.getByRole('button', { name: 'Force Delete Branch' })).toBeDisabled()
    await expectRepoBranch(repoDir, 'main')
    expect(git(repoDir, ['rev-parse', 'refs/heads/main'])).toBe(tip)
    await dialog.getByRole('button', { name: 'Cancel' }).click()
  })

  test('requires the checkbox to delete a branch whose commit exists nowhere else, and gives the commit', async ({ page, leapmuxServer }) => {
    const repoDir = createGitRepo(leapmuxServer.dataDir, 'delete-own-commit')
    const branch = 'own-commit'
    git(repoDir, ['checkout', '-b', branch])
    commitFile(repoDir, 'work.txt', 'work\n', 'work that only this branch holds')
    const tip = git(repoDir, ['rev-parse', 'HEAD']).trim()
    const dialog = await openPrimaryBranchDialog(page, leapmuxServer, repoDir, 'Delete Branch…')
    await expect(dialog.getByText(lostCommitReason(branch), { exact: true })).toBeVisible()
    await pickMenuOption(dialog, 'branch-select-menu', 'main')
    const deleteButton = dialog.getByRole('button', { name: 'Force Delete Branch' })
    await expect(deleteButton).toBeDisabled()
    await dialog.getByRole('checkbox', { name: /^Force delete branch/ }).check()
    await deleteButton.click()
    await dialog.getByRole('button', { name: 'Confirm Force Delete?' }).click()
    await expect(dialog).toBeHidden()
    await expectRepoBranch(repoDir, 'main')
    expect(branchExists(repoDir, branch)).toBe(false)

    // The message gives the full commit, and the button copies it. Git restores
    // the branch from that ID.
    await expectToastRecorded(page, `Branch deleted. The branch pointed at commit ${tip}.`)
    const copied = await captureClipboardText(page, () => page.getByRole('button', { name: 'Copy Commit ID' }).click())
    expect(copied).toBe(tip)
    git(repoDir, ['branch', branch, copied])
    expect(git(repoDir, ['show', `${branch}:work.txt`])).toBe('work\n')
  })

  test('refreshes the sidebar after checkout succeeds but deletion fails', async ({ page, leapmuxServer }) => {
    const repoDir = createGitRepo(leapmuxServer.dataDir, 'delete-partial')
    git(repoDir, ['branch', 'release'])
    const dialog = await openPrimaryBranchDialog(page, leapmuxServer, repoDir, 'Delete Branch…')
    await expect(dialog.getByTestId('branch-select-menu-trigger')).toBeEnabled()
    await pickMenuOption(dialog, 'branch-select-menu', 'release')
    git(repoDir, [
      'worktree',
      'add',
      '--force',
      join(leapmuxServer.dataDir, 'hold-main'),
      'main',
    ])
    await confirmDelete(page, 'branch')
    await expectRepoBranch(repoDir, 'release')
    expect(branchExists(repoDir, 'main')).toBe(true)
    await expect(dialog.getByText(/git branch -D main/)).toBeVisible()
    await expect(dialog.getByRole('button', { name: 'Cancel' })).toBeEnabled()
    await expect(dialog.getByText(/git branch -D main/)).toContainText('checkout succeeded')
    await expect(dialog.getByRole('button', { name: 'Delete Branch' })).toBeDisabled()
    await expect(dialog.getByTestId('branch-select-menu-trigger')).toBeDisabled()
    await expect(dialog.getByTestId('branch-select-menu-trigger')).toHaveAttribute('data-value', 'release')
    await expect(dialog.getByTestId('working-tree-name')).toHaveText('main')
    await expect(branchGroupRow(page)).toContainText('release')
    await dialog.getByRole('button', { name: 'Cancel' }).click()
  })

  test('refuses deletion on a detached primary checkout', async ({ page, leapmuxServer }) => {
    const repoDir = createGitRepo(leapmuxServer.dataDir, 'delete-detached')
    const original = git(repoDir, ['rev-parse', 'HEAD']).trim()
    const label = original.slice(0, 7)
    git(repoDir, ['checkout', '-b', label])
    commitFile(repoDir, 'later.txt', 'later', 'advance hex branch')
    const later = git(repoDir, ['rev-parse', 'HEAD']).trim()
    git(repoDir, ['checkout', '--detach', original])
    const dialog = await openPrimaryBranchDialog(page, leapmuxServer, repoDir, 'Delete Branch…')
    await expect(dialog.getByText(/HEAD is detached/)).toBeVisible()
    await expect(dialog.getByTestId('branch-select-menu-trigger')).toHaveCount(0)
    await expect(dialog.getByRole('button', { name: 'Delete Branch' })).toBeDisabled()
    await dialog.getByRole('button', { name: 'Cancel' }).click()
    expect(git(repoDir, ['branch', '--show-current'])).toBe('')
    expect(git(repoDir, ['rev-parse', 'HEAD']).trim()).toBe(original)
    expect(git(repoDir, ['rev-parse', 'refs/heads/main']).trim()).toBe(original)
    expect(git(repoDir, ['rev-parse', `refs/heads/${label}`]).trim()).toBe(later)
  })

  test('delete branch (in-place variant) relabels the sidebar without a reload', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'branch-delete-inplace-repo')
    // A plain repo checked out on the doomed branch -- no worktree. That is
    // what puts the dialog on its non-worktree path. The user picks a
    // switch-to branch, and the worker then runs checkout and `git branch
    // -D` in place. Every tab stays on the new branch.
    // `createGitRepo` already persists `core.fsmonitor false` into this
    // repo's config, so this command needs no `-c` override.
    execFileSync('git', ['checkout', '-b', 'doomed-branch'], { cwd: repoDir })

    const { workspaceId } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Branch Delete In Place WS', { workingDir: repoDir })
    // Wait for the agent to leave STARTING before the browser subscribes.
    // `activeTabReady` keys AppShell's git-status effect, so a STARTING to
    // ACTIVE flip that lands AFTER the delete re-runs that effect and
    // relabels the sidebar on its own -- which would let this test pass
    // against the broken code. The ACTIVE broadcast also carries the git
    // snapshot taken at phase 1, so a late one reverts the label to
    // `doomed-branch` and would fail the test against the FIXED code. One
    // wait closes both directions.
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)

    await expect(branchGroupRow(page)).toContainText('doomed-branch')

    await clickBranchMenuItem(branchGroupRow(page), 'Delete Branch…')
    await expect(page.getByRole('heading', { name: 'Delete Branch', exact: true })).toBeVisible()

    const dialog = page.getByRole('dialog')
    await expect(dialog.getByText('Switch this working directory to:')).toBeVisible()
    await pickMenuOption(dialog, 'branch-select-menu', 'main')

    await confirmDelete(page, 'branch')
    await expect(page.getByRole('heading', { name: 'Delete Branch', exact: true })).not.toBeVisible()

    // The worker did the work.
    await expectRepoBranch(repoDir, 'main')
    expect(branchExists(repoDir, 'doomed-branch')).toBe(false)

    // The regression this pins: the sidebar kept the DELETED branch's label
    // (plus a warn toast) until the user reloaded the page. The dialog closed
    // before it notified the shell. The callback then read the <Show> state
    // that the close disposed, so the branch stamp and the git-status
    // refresh never ran.
    await expect(branchGroupRow(page)).toContainText('main')
    await expect(branchGroupRow(page)).not.toContainText('doomed-branch')

    // The broken path caught the throw and warned instead. The absence of
    // that warning is the race-free half of this assertion, because the
    // dialog raises it before `onClose`, which the wait above already
    // covers.
    const toasts = await getRecordedToasts(page)
    expect(toasts.map(t => t.message)).not.toContain(
      'Branch deleted, but failed to update the sidebar label',
    )
  })

  test('change branch dialog offers all three git options and cancels cleanly', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'branch-change-repo')

    const { workspaceId } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Branch Change WS',
      repoDir,
      'change-branch',
    )

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)

    await clickBranchMenuItem(branchGroupRow(page), 'Switch to Branch…')

    await expect(page.getByRole('heading', { name: 'Change Branch' })).toBeVisible()
    // Whichever item opened it, the dialog still offers all three modes: the
    // menu item preselects a radio, it does not narrow the dialog. Which radio
    // each item selects is pinned by the mode test above.
    await expect(page.getByRole('dialog').getByRole('radio', { name: 'Switch to Branch', exact: true })).toBeVisible()
    await expect(page.getByRole('dialog').getByRole('radio', { name: 'Create New Branch', exact: true })).toBeVisible()
    await expect(page.getByRole('dialog').getByRole('radio', { name: 'Create New Worktree', exact: true })).toBeVisible()

    // Cancel closes the dialog without changes.
    await page.getByRole('button', { name: 'Cancel' }).click()
    await expect(page.getByRole('heading', { name: 'Change Branch' })).not.toBeVisible()
  })

  test('reveals the new worktree tab row in the sidebar when created above or below the viewport', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'worktree-reveal-repo')
    // A cached enclosing checkout must not settle the nested tab's placement.
    const parent = createGitRepo(dataDir, 'worktree-reveal-repo-worktrees')
    git(parent, ['branch', '-m', 'parent'])
    const { workspaceId } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Worktree Reveal WS', { workingDir: repoDir })
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)

    const cli = await mintCLITokenForAdmin(leapmuxServer)
    for (let i = 0; i < 16; i++) {
      await runCLI(cli, [
        'terminal',
        'open',
        '--workspace',
        workspaceId,
        '--worker',
        workerId,
        '--dir',
        i === 0 ? parent : repoDir,
        '--title',
        `Filler shell ${i}`,
      ])
    }

    await page.setViewportSize({ width: 1280, height: 480 })
    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)

    const subtree = workspaceChildren(page, workspaceId)
    await expect(sidebarLeaves(page, workspaceId)).toHaveCount(17)

    const scroller = sidebarSectionHeader(page, 'workspaces_in_progress').getByTestId('sidebar-section-scroll')
    await scroller.evaluate(el => el.scrollTop = 0)

    const branchRow = (branch: string) =>
      subtree.locator('[data-testid="tab-tree-branch-group"]:visible').filter({ hasText: branch })

    // 1. Create an agent worktree whose alphabetical branch sorts below the tall `main` group.
    await expect(branchRow('parent')).toBeVisible()
    const mainRow = branchRow('main')
    await expect(mainRow).toBeInViewport({ ratio: 0.99 })
    await clickBranchMenuItem(mainRow, 'Create New Worktree…')
    const dialog = page.getByRole('dialog')
    await expect(dialog).toBeVisible()
    await dialog.getByPlaceholder('feature-branch').fill('zzz-reveal-bottom')
    await dialog.getByLabel('Title').fill('Bottom Worktree Agent')
    const apply = dialog.getByRole('button', { name: 'Apply', exact: true })
    await expect(apply).toBeEnabled()
    await apply.click()
    await expect(dialog).toBeHidden()

    const bottomGroup = branchRow('zzz-reveal-bottom')
    await expect(bottomGroup).toBeVisible()
    const bottomLeaf = sidebarLeaves(page, workspaceId).filter({ hasText: 'Bottom Worktree Agent' })
    await expect(bottomLeaf).toHaveAttribute('aria-current', 'true')
    await expect(bottomLeaf).toBeInViewport({ ratio: 0.99 })
    await expect(bottomLeaf).not.toBeFocused()
    await expect(page.locator('[data-located]')).toHaveCount(0)
    await expect.poll(() => scroller.evaluate(el => el.scrollTop)).toBeGreaterThan(0)

    // 2. From that bottom checkout, create a terminal worktree whose branch sorts at the very top.
    // The terminal initially lands in Pending at the bottom and then moves to `aaa-reveal-top` above the viewport.
    await expect(mainRow).not.toBeInViewport()
    await clickBranchMenuItem(bottomGroup, 'Create New Worktree…')
    await expect(dialog).toBeVisible()
    await dialog.getByRole('radio', { name: 'Terminal', exact: true }).click()
    await dialog.getByPlaceholder('feature-branch').fill('aaa-reveal-top')
    await dialog.getByLabel('Title').fill('Top Worktree Terminal')
    await expect(apply).toBeEnabled()
    await apply.click()
    await expect(dialog).toBeHidden()

    const topGroup = branchRow('aaa-reveal-top')
    await expect(topGroup).toBeVisible()
    const topLeaf = sidebarLeaves(page, workspaceId).filter({ hasText: 'Top Worktree Terminal' })
    await expect(topLeaf).toHaveAttribute('aria-current', 'true')
    await expect(topLeaf).toBeInViewport({ ratio: 0.99 })
    await expect(topLeaf).not.toBeFocused()
    await expect(page.locator('[data-located]')).toHaveCount(0)
  })
})
