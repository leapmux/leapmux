import { expect } from '@playwright/test'
import { frontendRoot } from '~/test-support/sourceTree'
import { test } from './fixtures'
import { branchGroupRow, clickBranchMenuItem, loginViaToken, openAgentLauncher, openTerminalLauncher, openWorkspace, setWorkingDir, waitForWorker } from './helpers/ui'
import { listAgentsViaAPI, listTerminalsViaAPI, waitForWorkerTabTitle } from './helpers/workerTabs'
import { createGitRepo, createWorkspaceWithWorktreeViaAPI } from './helpers/worktree'

// Title persistence checks read the Worker's stored, cleaned title through its RPC.
// The sidebar can reflect private local metadata before the Worker stores that title.

test.describe('Tab title in the create dialogs', () => {
  // The dialogs open from a workspace whose agent works in the frontend directory.
  test.use({ agentWorkingDir: frontendRoot })

  test('new agent dialog pre-fills a pooled title, re-rolls it, and sends what the user typed', async ({
    page,
    authenticatedWorkspace,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId } = leapmuxServer
    const { workspaceId } = authenticatedWorkspace

    await openAgentLauncher(page)
    await waitForWorker(page)

    const dialog = page.locator('[data-testid="tab-launcher"]:visible')
    const titleInput = dialog.getByTestId('title-input')

    // The default carries the shape the worker's plan-mode auto-rename
    // accepts, so a title left alone stays overwritable by a plan title.
    await expect(titleInput).toHaveValue(/^Agent [A-Z][A-Za-z]+$/)

    // Re-roll until the value moves: the pool holds hundreds of names, so one
    // click can legitimately draw the same one.
    const first = await titleInput.inputValue()
    for (let i = 0; i < 50 && await titleInput.inputValue() === first; i++)
      await dialog.getByTestId('title-regenerate').click()
    await expect(titleInput).not.toHaveValue(first)
    await expect(titleInput).toHaveValue(/^Agent [A-Z][A-Za-z]+$/)

    // An emptied title blocks submit rather than letting the worker silently
    // re-name the tab from its own pool.
    await titleInput.fill('   ')
    await expect(dialog.getByText('Name must not be empty')).toBeVisible()
    await expect(dialog.locator('[data-testid="launch-agent"]:visible, [data-testid="launch-terminal"]:visible')).toBeDisabled()

    await titleInput.fill('  Auth   fix  ')
    await setWorkingDir(page, frontendRoot)
    await dialog.locator('[data-testid="launch-agent"]:visible, [data-testid="launch-terminal"]:visible').click()

    // The CLEANED title, folded and trimmed -- what the worker stored, read
    // back from the worker rather than from this client's own state.
    await waitForWorkerTabTitle(
      () => listAgentsViaAPI(hubUrl, adminToken, workerId, workspaceId),
      'Auth fix',
      'the Worker stores the cleaned agent title',
    )
  })

  test('new terminal dialog pre-fills a pooled title and sends what the user typed', async ({
    page,
    authenticatedWorkspace,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId } = leapmuxServer
    const { workspaceId } = authenticatedWorkspace

    await openTerminalLauncher(page)
    await waitForWorker(page)

    const dialog = page.locator('[data-testid="tab-launcher"]:visible')
    const titleInput = dialog.getByTestId('title-input')
    await expect(titleInput).toHaveValue(/^Terminal [A-Z][A-Za-z]+$/)

    // The Shell field's refresh button: the field used to be a bare label
    // with no room for one, and the hook's manual retry was unreachable.
    await dialog.getByTestId('shell-selector-refresh').click()
    await expect(dialog.getByTestId('shell-select-menu-trigger')).toBeEnabled()

    await titleInput.fill('')
    await expect(dialog.getByText('Name must not be empty')).toBeVisible()
    await expect(dialog.locator('[data-testid="launch-agent"]:visible, [data-testid="launch-terminal"]:visible')).toBeDisabled()

    await titleInput.fill('Build  logs')
    await setWorkingDir(page, frontendRoot)
    await dialog.locator('[data-testid="launch-agent"]:visible, [data-testid="launch-terminal"]:visible').click()

    await waitForWorkerTabTitle(
      () => listTerminalsViaAPI(hubUrl, adminToken, workerId, workspaceId),
      'Build logs',
      'the Worker stores the cleaned terminal title',
    )
  })

  test('change branch dialog titles the worktree tab and follows the Open as toggle', async ({
    page,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'title-change-branch-repo')

    const { workspaceId } = await createWorkspaceWithWorktreeViaAPI(
      hubUrl,
      adminToken,
      workerId,
      'Change Branch Title WS',
      repoDir,
      'title-change-branch',
    )

    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)
    await clickBranchMenuItem(page, branchGroupRow(page), 'Switch to branch...')
    await expect(page.getByRole('heading', { name: 'Change branch' })).toBeVisible()

    const dialog = page.getByRole('dialog')
    // The field belongs to create-worktree only, the one mode that opens a tab.
    await expect(dialog.getByTestId('title-input')).toHaveCount(0)

    await dialog.getByText('Create new worktree', { exact: true }).click()
    const titleInput = dialog.getByTestId('title-input')
    await expect(titleInput).toHaveValue(/^Agent [A-Z][A-Za-z]+$/)

    // The generated prefix follows the toggle, so the tab never carries the
    // other kind's name...
    await dialog.getByRole('radio', { name: 'Terminal' }).click()
    await expect(titleInput).toHaveValue(/^Terminal [A-Z][A-Za-z]+$/)

    // ...but a name the user typed survives the flip.
    await titleInput.fill('Auth fix')
    await dialog.getByRole('radio', { name: 'Agent' }).click()
    await expect(titleInput).toHaveValue('Auth fix')

    await dialog.getByRole('button', { name: 'Apply' }).click()

    await waitForWorkerTabTitle(
      () => listAgentsViaAPI(hubUrl, adminToken, workerId, workspaceId),
      'Auth fix',
      'the Worker stores the title of the worktree tab',
    )
  })
})
