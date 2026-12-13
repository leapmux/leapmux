import { execFileSync } from 'node:child_process'
import { existsSync, realpathSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { TabType, WorktreeAction } from '../../src/generated/proto/leapmux/v1/common_pb'
import { test } from './fixtures'
import { createWorkspaceViaAPI, openAgentViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { chooseGitMode, createWorkspaceAndOpenLauncherAt, loginViaToken, menuOptionTexts, openAgentLauncher, openMenu, openTerminalLauncher, openWorkspace, pickMenuOption, visibleLauncher, waitForActiveTabContext } from './helpers/ui'
import { closeAgentViaAPI, inspectLastTabCloseViaAPI, waitForAgentStartupViaAPI, waitForSoleAgentViaAPI } from './helpers/workerTabs'
import { createWorkspaceWithAgentsViaAPI } from './helpers/workspace'
import { addWorktree, branchExists, commitFile, createGitRepo, createGitRepoWithRemote, createWorkspaceWithWorktreeViaAPI, expectRepoBranch, git, managedWorktreePath, waitForPathDeleted, waitForPathExists } from './helpers/worktree'

/** The commit that HEAD of `dir` points at. */
function headCommit(dir: string): string {
  return execFileSync('git', ['rev-parse', 'HEAD'], { cwd: dir, encoding: 'utf8' }).trim()
}

test.describe('Worktree Git Modes', () => {
  test('selects an existing worktree by branch through the CLI', async ({ leapmuxServer }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const repoDir = createGitRepo(dataDir, 'cli-worktree-repo')
    const branch = 'feature/cli-selection'
    const worktreeDir = realpathSync(addWorktree(repoDir, dataDir, 'cli-selected worktree', branch))
    const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'CLI selected worktree')
    const scope = [
      '--worker',
      workerId,
      '--dir',
      repoDir,
    ]
    const selector = `branch:${branch}`
    const selection = await runCLI(cli, [
      'worktree',
      'get',
      selector,
      ...scope,
    ])
    expect(selection).toMatchObject({
      worker_id: workerId,
      repo_root: realpathSync(repoDir),
      path: worktreeDir,
      branch,
      main: false,
      locked: false,
    })

    const openScope = [
      '--workspace',
      workspaceId,
      '--use-worktree',
      selector,
      ...scope,
    ]
    const agent = await runCLI(cli, [
      'agent',
      'open',
      '--provider',
      'claude',
      ...openScope,
    ]) as { id: string }
    const terminal = await runCLI(cli, ['terminal', 'open', ...openScope]) as { id: string }
    const agents = await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
    expect(agents).toContainEqual(expect.objectContaining({ id: agent.id, workingDir: worktreeDir }))
    await expect.poll(() => runCLI(cli, ['terminal', 'get', terminal.id]))
      .toMatchObject({ id: terminal.id, working_dir: worktreeDir, status: 'ready' })

    execFileSync('git', ['branch', 'unplaced'], { cwd: repoDir })
    await expect(runCLI(cli, [
      'worktree',
      'get',
      'branch:unplaced',
      ...scope,
    ])).rejects.toMatchObject({ code: 'not_found' })

    const duplicateDir = join(dataDir, 'cli-duplicate worktree')
    execFileSync('git', [
      'worktree',
      'add',
      '--force',
      duplicateDir,
      branch,
    ], { cwd: repoDir })
    await expect(runCLI(cli, [
      'worktree',
      'get',
      selector,
      ...scope,
    ])).rejects.toMatchObject({ code: 'ambiguous_target' })
  })

  // ─── Worktree-from-Worktree ──────────────────────────────────────

  test('create worktree from existing worktree starts from correct branch', async ({
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-wt-from-wt')

    // Create a worktree with an extra commit that diverges from main
    const firstWorktreeDir = addWorktree(repoDir, dataDir, 'test-repo-wt-from-wt-worktrees/source-branch', 'source-branch')
    expect(existsSync(firstWorktreeDir)).toBe(true)

    // Add an extra commit on the source-branch worktree. The worktree reads the
    // commit identity from its main repository's config.
    commitFile(firstWorktreeDir, 'extra.txt', 'diverged\n', 'diverge from main')

    // Get the HEAD of source-branch (should differ from main)
    const sourceBranchHead = headCommit(firstWorktreeDir)
    const mainHead = headCommit(repoDir)
    expect(sourceBranchHead).not.toBe(mainHead)

    // Create workspace from the worktree root (source-branch) with createWorktree enabled.
    // The Worker places the new worktree beside the MAIN repository, not beside
    // the source worktree, and the helper returns that directory once it exists.
    const { worktreeDir: derivedWorktreeDir } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'WT from WT WS',
      firstWorktreeDir,
      'derived-branch',
    )
    expect(derivedWorktreeDir).toBe(join(realpathSync(dataDir), 'test-repo-wt-from-wt-worktrees', 'derived-branch'))

    // The new worktree's HEAD should match the source-branch's HEAD (not main's HEAD)
    const derivedHead = headCommit(derivedWorktreeDir)
    expect(derivedHead).toBe(sourceBranchHead)
    expect(derivedHead).not.toBe(mainHead)
  })

  // ─── Dialog Default Working Directory Resolution ──────────────────

  test('new agent dialog defaults to repo root when opened from worktree tab', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-agent-resolve')
    const realRepoDir = realpathSync(repoDir)

    // Create workspace with worktree so the initial agent tab is in the worktree
    const { workspaceId } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Agent Resolve WS',
      repoDir,
      'agent-resolve-branch',
    )

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)
    // Both dialogs below read the tab context SYNCHRONOUSLY when they open, and
    // `createWorkerDialogContext` seeds its working-dir signal once from that
    // read. A tab whose directory has not hydrated yet gives an empty string,
    // and the input then stays empty for the life of the dialog -- the probe
    // that remaps a worktree root to its repo has no path to probe. The failure
    // reads as "the default resolved to the worktree" when nothing resolved at
    // all.
    await waitForActiveTabContext(page)

    // Open "New agent..." dialog via the tab menu
    await openAgentLauncher(page)

    const dialog = page.locator('[data-testid="tab-launcher"]:visible')
    const pathInput = dialog.getByTestId('primary-directory')

    // The path should resolve to the original repo root, not the worktree path.
    await expect(pathInput).toHaveText(realRepoDir)

    await page.getByRole('button', { name: 'Cancel' }).click()
  })

  test('new terminal dialog defaults to repo root when opened from worktree tab', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-terminal-resolve')
    const realRepoDir = realpathSync(repoDir)

    // Create workspace with worktree so the initial agent tab is in the worktree
    const { workspaceId } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Terminal Resolve WS',
      repoDir,
      'terminal-resolve-branch',
    )

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)
    // See the note in the agent-dialog test above: the dialog snapshots the tab
    // context when it opens.
    await waitForActiveTabContext(page)

    // Open "New terminal..." dialog via the tab menu
    await openTerminalLauncher(page)

    const dialog = page.locator('[data-testid="tab-launcher"]:visible')
    const pathInput = dialog.getByTestId('primary-directory')

    // The path should resolve to the original repo root, not the worktree path.
    await expect(pathInput).toHaveText(realRepoDir)

    await page.getByRole('button', { name: 'Cancel' }).click()
  })

  // ─── Git Mode: Switch to Branch ─────────────────────────────────────

  test('switch-to-branch mode via UI: branch dropdown loads and submit checks out branch', async ({
    page,
    leapmuxServer,
  }) => {
    const { adminToken, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-switch-ui')

    // Create a second branch to switch to.
    execFileSync('git', ['branch', 'feature-switch'], { cwd: repoDir })

    await createWorkspaceAndOpenLauncherAt(page, adminToken, repoDir, 'Switch Branch WS')

    // Wait for git options and select "Switch to branch"
    await chooseGitMode(page, 'Switch to branch')

    // Branch dropdown should load with local branches
    const dialog = page.locator('[data-testid="tab-launcher"]:visible')
    await expect(dialog.getByTestId('branch-select-menu-trigger')).toBeEnabled()
    await pickMenuOption(dialog, 'branch-select-menu', 'feature-switch')

    await dialog.getByTestId('launch-agent').click()
    await expect(dialog).toBeHidden()

    // Verify the repo is now on the feature-switch branch. Polled: the dialog
    // closing means the RPC returned, and the checkout runs after that.
    await expectRepoBranch(repoDir, 'feature-switch')
  })

  test('mounts the first rows of a long branch list in switch-to-branch mode, and the filter finds the rest', async ({
    page,
    leapmuxServer,
  }) => {
    const { adminToken, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-many-branches')
    // 250 branches beside the default one, written in one git call.
    const head = headCommit(repoDir)
    const refs = Array.from({ length: 250 }, (_, i) => `create refs/heads/many-${String(i).padStart(3, '0')} ${head}\n`).join('')
    execFileSync('git', ['update-ref', '--stdin'], { cwd: repoDir, input: refs })

    await createWorkspaceAndOpenLauncherAt(page, adminToken, repoDir, 'Many Branches WS')
    await chooseGitMode(page, 'Switch to branch')

    const dialog = page.locator('[data-testid="tab-launcher"]:visible')
    await expect(dialog.getByTestId('branch-select-menu-trigger')).toBeEnabled()
    await openMenu(dialog, 'branch-select-menu')
    const menu = dialog.getByTestId('branch-select-menu')

    // 251 local branches: the menu mounts 200 rows and states the other 51.
    await expect(menu.getByRole('menuitemradio')).toHaveCount(200)
    await expect(menu.getByTestId('loading-menu-more')).toHaveText('51 more options are not shown. Type to filter the list.')

    // A query that still matches 250 branches asks for a narrower one.
    await menu.getByTestId('loading-menu-filter').fill('many')
    await expect(menu.getByRole('menuitemradio')).toHaveCount(200)
    await expect(menu.getByTestId('loading-menu-more')).toHaveText('50 more options are not shown. Type more to narrow the list.')

    await menu.getByTestId('loading-menu-filter').fill('many-249')
    await expect(menu.getByRole('menuitemradio')).toHaveCount(1)
    await expect(menu.getByTestId('loading-menu-more')).toHaveCount(0)
    await menu.getByTestId('loading-menu-option-many-249').click()

    await dialog.getByTestId('launch-agent').click()
    await expect(dialog).toBeHidden()
    await expectRepoBranch(repoDir, 'many-249')
  })

  test('switch-to-branch mode via API: verifies checkout on disk', async ({
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-switch-api')

    // Create a second branch.
    execFileSync('git', ['branch', 'api-switch-target'], { cwd: repoDir })

    // Verify we start on main.
    await expectRepoBranch(repoDir, 'main')

    // Create workspace with checkout_branch.
    const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Switch API WS')
    await openAgentViaAPI({ hubUrl, adminToken, workerId }, workspaceId, repoDir, {
      gitSetup: {
        mode: { case: 'checkoutBranch', value: 'api-switch-target' },
      },
    })

    await expectRepoBranch(repoDir, 'api-switch-target')
  })

  test('switch-to-branch with dirty workdir shows warning in UI', async ({
    page,
    leapmuxServer,
  }) => {
    const { adminToken, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-switch-dirty')

    execFileSync('git', ['branch', 'dirty-switch-target'], { cwd: repoDir })
    writeFileSync(join(repoDir, 'dirty.txt'), 'uncommitted\n')

    await createWorkspaceAndOpenLauncherAt(page, adminToken, repoDir)

    await chooseGitMode(page, 'Switch to branch')

    // Warning about uncommitted changes should appear
    await expect(page.getByText('uncommitted changes')).toBeVisible()

    await page.getByRole('button', { name: 'Cancel' }).click()
  })

  // ─── Git Mode: Use Existing Worktree ────────────────────────────────

  test('use-existing-worktree mode via API: switches working dir to worktree', async ({
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-use-wt-api')

    // Create an existing worktree manually.
    const worktreeDir = addWorktree(repoDir, dataDir, 'test-repo-use-wt-api-existing', 'existing-wt-branch')
    expect(existsSync(worktreeDir)).toBe(true)

    // Create the workspace using the existing worktree's path.
    const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Use WT API WS')
    await openAgentViaAPI({ hubUrl, adminToken, workerId }, workspaceId, repoDir, {
      gitSetup: {
        mode: {
          case: 'useWorktree',
          value: {
            selector: { case: 'path', value: worktreeDir },
          },
        },
      },
    })

    // Verify the agent's working dir is the worktree path.
    const agent = await waitForSoleAgentViaAPI(leapmuxServer, workspaceId)
    expect(agent.workingDir).toBe(worktreeDir)
  })

  test('use-existing-worktree on managed worktree: tracks tab correctly', async ({
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-use-wt-managed')

    // Create workspace with a managed worktree (via create-worktree mode).
    const { workspaceId, worktreeDir } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Managed WT WS',
      repoDir,
      'managed-branch',
    )

    // Now open a second agent using "use existing worktree" pointing to the same managed worktree.
    const secondAgentId = await openAgentViaAPI({ hubUrl, adminToken, workerId }, workspaceId, repoDir, {
      gitSetup: {
        mode: {
          case: 'useWorktree',
          value: {
            selector: { case: 'path', value: worktreeDir },
          },
        },
      },
    })

    // Both agents must have FINISHED starting before the first is closed: the
    // second agent's worktree_tabs link is registered on its async startup
    // goroutine, and closing the first before that lands leaves the worktree
    // looking unreferenced -- so the last-tab inspect below reports no prompt.
    const agents = await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId, 2)
    const firstAgent = agents.find(a => a.id !== secondAgentId)!
    expect(firstAgent).toBeTruthy()
    await closeAgentViaAPI(hubUrl, adminToken, workerId, firstAgent.id)
    expect(existsSync(worktreeDir)).toBe(true)

    // Close the last tab with WORKTREE_ACTION_REMOVE — worktree should be deleted.
    const inspect2 = await inspectLastTabCloseViaAPI(hubUrl, adminToken, workerId, TabType.AGENT, secondAgentId)
    expect(inspect2.shouldPrompt).toBe(true)
    await closeAgentViaAPI(hubUrl, adminToken, workerId, secondAgentId, WorktreeAction.REMOVE)
    await waitForPathDeleted(worktreeDir)
  })

  test('use-existing-worktree on unmanaged worktree: does NOT auto-delete on close', async ({
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-use-wt-unmanaged')

    // Create a worktree manually (not via LeapMux).
    const worktreeDir = addWorktree(repoDir, dataDir, 'test-repo-use-wt-unmanaged-ext', 'ext-branch')
    expect(existsSync(worktreeDir)).toBe(true)

    // Create workspace using "use existing worktree" pointing to the unmanaged worktree.
    const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Unmanaged WT WS')
    await openAgentViaAPI({ hubUrl, adminToken, workerId }, workspaceId, repoDir, {
      gitSetup: {
        mode: {
          case: 'useWorktree',
          value: {
            selector: { case: 'path', value: worktreeDir },
          },
        },
      },
    })

    // Close the agent.
    const agent = await waitForSoleAgentViaAPI(leapmuxServer, workspaceId)
    await closeAgentViaAPI(hubUrl, adminToken, workerId, agent.id)

    // Unmanaged worktree should NOT be cleaned up.
    expect(existsSync(worktreeDir)).toBe(true)
    expect(branchExists(repoDir, 'ext-branch')).toBe(true)
  })

  test('use-existing-worktree via UI: dropdown loads and submit uses worktree dir', async ({
    page,
    leapmuxServer,
  }) => {
    const { adminToken, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-use-wt-ui')

    // Create a worktree manually.
    addWorktree(repoDir, dataDir, 'test-repo-use-wt-ui-wt', 'ui-wt-branch')

    await createWorkspaceAndOpenLauncherAt(page, adminToken, repoDir, 'Use WT UI WS')

    // Wait for git options and select "Use existing worktree"
    await chooseGitMode(page, 'Use existing worktree')

    // Worktree dropdown should load
    const dialog = page.locator('[data-testid="tab-launcher"]:visible')
    await expect(dialog.getByTestId('worktree-select-menu-trigger')).toBeEnabled()

    // Select the worktree entry (label format: "branch — path")
    await dialog.getByTestId('worktree-select-menu-trigger').click()
    const wtMenu = dialog.getByTestId('worktree-select-menu')
    await wtMenu.getByRole('menuitemradio', { name: /ui-wt-branch/ }).first().click()

    await dialog.getByTestId('launch-agent').click()
    await expect(dialog).toBeHidden()
  })

  // ─── Git Mode: Use Current State ────────────────────────────────────

  test('use-current-state on managed worktree: registers tab so worktree is not prematurely deleted', async ({
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-current-managed')

    // Create a workspace with a managed worktree.
    const { workspaceId, worktreeDir } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Current Managed WS',
      repoDir,
      'current-branch',
    )

    // Open a second agent using "use current state" (no git mode fields) pointing directly
    // at the managed worktree path. The backend should detect it's a managed worktree and
    // register this tab.
    const secondAgentId = await openAgentViaAPI({ hubUrl, adminToken, workerId }, workspaceId, worktreeDir)

    // Both agents must have FINISHED starting before the first is closed: the
    // second agent's worktree_tabs link is registered on its async startup
    // goroutine, so closing the first before that lands leaves the worktree
    // looking unreferenced and the last-tab inspect reports no prompt.
    const agents = await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId, 2)
    const firstAgent = agents.find(a => a.id !== secondAgentId)!
    expect(firstAgent).toBeTruthy()
    await closeAgentViaAPI(hubUrl, adminToken, workerId, firstAgent.id)
    expect(existsSync(worktreeDir)).toBe(true)

    // Close the last tab with WORKTREE_ACTION_REMOVE — worktree should be deleted.
    const inspect2 = await inspectLastTabCloseViaAPI(hubUrl, adminToken, workerId, TabType.AGENT, secondAgentId)
    expect(inspect2.shouldPrompt).toBe(true)
    await closeAgentViaAPI(hubUrl, adminToken, workerId, secondAgentId, WorktreeAction.REMOVE)
    await waitForPathDeleted(worktreeDir)
  })

  test('use-current-state on unmanaged worktree: does NOT register or track', async ({
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-current-unmanaged')

    // Create a worktree manually (not via LeapMux).
    const worktreeDir = addWorktree(repoDir, dataDir, 'test-repo-current-unmanaged-ext', 'ext-branch')
    expect(existsSync(worktreeDir)).toBe(true)

    // Create workspace using "use current state" (default) pointing at the manual worktree.
    const { workspaceId } = await createWorkspaceWithAgentsViaAPI(leapmuxServer, 'Current Unmanaged WS', { workingDir: worktreeDir })

    // Close the agent.
    const agent = await waitForSoleAgentViaAPI(leapmuxServer, workspaceId)
    await closeAgentViaAPI(hubUrl, adminToken, workerId, agent.id)

    // No cleanup — unmanaged worktree should still exist.
    expect(existsSync(worktreeDir)).toBe(true)
    expect(branchExists(repoDir, 'ext-branch')).toBe(true)
  })

  // ─── Git Mode: Create Worktree with Base Branch ─────────────────────

  test('create-worktree with base branch: new worktree starts from specified base', async ({
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-base-branch')

    // Create a feature branch with an extra commit.
    execFileSync('git', ['checkout', '-b', 'feature-base'], { cwd: repoDir })
    commitFile(repoDir, 'feature.txt', 'feature content\n', 'feature commit')
    const featureHead = headCommit(repoDir)

    // Go back to main.
    execFileSync('git', ['checkout', 'main'], { cwd: repoDir })
    const mainHead = headCommit(repoDir)
    expect(featureHead).not.toBe(mainHead)

    // Create workspace with worktree based on feature-base branch.
    const workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Base Branch WS')
    await openAgentViaAPI({ hubUrl, adminToken, workerId }, workspaceId, repoDir, {
      gitSetup: {
        mode: {
          case: 'createWorktree',
          value: { branch: 'derived-from-feature', baseBranch: 'feature-base' },
        },
      },
    })
    // The worktree is materialized during async startup, after OpenAgent answers.
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)

    // Verify worktree was created.
    const worktreeDir = managedWorktreePath(repoDir, 'derived-from-feature')
    expect(existsSync(worktreeDir)).toBe(true)

    // Verify the new worktree's HEAD matches the feature branch HEAD (not main).
    const derivedHead = headCommit(worktreeDir)
    expect(derivedHead).toBe(featureHead)
    expect(derivedHead).not.toBe(mainHead)
  })

  test('creates a worktree from origin/main through the launcher in a new workspace', async ({ page, leapmuxServer }) => {
    const { repoDir } = createGitRepoWithRemote(leapmuxServer.dataDir, 'worktree-remote-base')
    const remote = git(repoDir, ['rev-parse', 'refs/remotes/origin/main']).trim()
    commitFile(repoDir, 'local.txt', 'local only', 'advance main')
    const local = headCommit(repoDir)
    expect(local).not.toBe(remote)
    git(repoDir, ['config', 'branch.autoSetupMerge', 'true'])

    await createWorkspaceAndOpenLauncherAt(page, leapmuxServer.adminToken, repoDir, 'Remote base')
    await chooseGitMode(page, 'Create new worktree')
    const launcher = visibleLauncher(page)
    const trigger = launcher.getByTestId('branch-select-menu-trigger')
    await expect(trigger).toBeEnabled()
    expect(await menuOptionTexts(launcher, 'branch-select-menu')).toEqual(['main (current)', 'origin/main'])
    await pickMenuOption(launcher, 'branch-select-menu', 'refs/remotes/origin/main')
    await expect(trigger).toHaveAttribute('data-value', 'refs/remotes/origin/main')
    await launcher.getByPlaceholder('feature-branch').fill('remote-worktree')
    await launcher.getByTestId('launch-agent').click()
    await expect(launcher).toBeHidden()

    const worktree = managedWorktreePath(repoDir, 'remote-worktree')
    await waitForPathExists(join(worktree, 'README.md'))
    await expectRepoBranch(worktree, 'remote-worktree')
    expect(headCommit(worktree)).toBe(remote)
    expect(existsSync(join(worktree, 'local.txt'))).toBe(false)
    expect(git(worktree, ['for-each-ref', '--format=%(refname)%09%(upstream)', 'refs/heads/remote-worktree'])).toBe('refs/heads/remote-worktree\t\n')
    await expectRepoBranch(repoDir, 'main')
    expect(headCommit(repoDir)).toBe(local)
  })

  test('create-worktree with base branch via UI: base branch selector works', async ({
    page,
    leapmuxServer,
  }) => {
    const { adminToken, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'test-repo-base-branch-ui')

    // Create a feature branch.
    execFileSync('git', ['checkout', '-b', 'feature-ui-base'], { cwd: repoDir })
    commitFile(repoDir, 'feature.txt', 'feature content\n', 'feature commit')
    execFileSync('git', ['checkout', 'main'], { cwd: repoDir })

    await createWorkspaceAndOpenLauncherAt(page, adminToken, repoDir, 'Base Branch UI WS')

    // Wait for git options, select "Create new worktree"
    await chooseGitMode(page, 'Create new worktree')

    // Base Branch label and selector should be visible
    const dialog = page.locator('[data-testid="tab-launcher"]:visible')
    await expect(dialog.getByText('Base Branch')).toBeVisible()

    // The base branch selector should default to "main" (current)
    // and include "feature-ui-base"
    await expect(dialog.getByTestId('branch-select-menu-trigger')).toBeEnabled()
    await dialog.getByTestId('branch-select-menu-trigger').scrollIntoViewIfNeeded()
    const options = await menuOptionTexts(dialog, 'branch-select-menu')
    expect(options.some(o => o.includes('feature-ui-base'))).toBe(true)
    // The rows mount before the browser delivers the popover toggle event.
    await expect(dialog.getByTestId('branch-select-menu-trigger')).toHaveAttribute('aria-expanded', 'true')

    // Select feature-ui-base as base branch, and confirm it stuck before
    // submitting: a Create that races the selection silently branches from the
    // default base, which surfaces only as a missing file much later.
    await pickMenuOption(dialog, 'branch-select-menu', 'refs/heads/feature-ui-base')
    // The trigger reports the selection now; a menu has no `value`.
    await expect(dialog.getByTestId('branch-select-menu-trigger'))
      .toHaveAttribute('data-value', 'refs/heads/feature-ui-base')

    // Set a branch name and submit
    const branchInput = dialog.locator('input[type="text"][placeholder="feature-branch"]')
    await branchInput.clear()
    await branchInput.fill('from-feature-base')

    await dialog.getByTestId('launch-agent').click()
    await expect(dialog).toBeHidden()

    // Verify the worktree was created from the feature branch. Polled: the
    // dialog closing means the RPC returned, and the checkout populates the
    // tree just after that.
    const worktreeDir = managedWorktreePath(repoDir, 'from-feature-base')
    await waitForPathExists(worktreeDir)
    await waitForPathExists(join(worktreeDir, 'feature.txt'))
  })
})
