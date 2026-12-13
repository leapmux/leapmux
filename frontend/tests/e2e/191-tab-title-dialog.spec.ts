import type { Locator, Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { frontendRoot } from '~/test-support/sourceTree'
import { test } from './fixtures'
import { openLocalDraft } from './helpers/localDraft'
import { branchGroupRow, clickBranchMenuItem, loginViaToken, openAgentLauncher, openTerminalLauncher, openWorkspace, selectedTabRow, setWorkingDir, tabById, visibleLauncher, waitForWorker } from './helpers/ui'
import { listAgentsViaAPI, listTerminalsViaAPI, waitForWorkerTabTitle } from './helpers/workerTabs'
import { createGitRepo, createWorkspaceWithWorktreeViaAPI } from './helpers/worktree'

// Title persistence checks read the Worker's stored, cleaned title through its RPC.
// The sidebar can reflect private local metadata before the Worker stores that title.

async function createdTabId(page: Page, sourceAgentId: string): Promise<string> {
  const tabs = page.getByTestId('tab')
  await expect(tabs).toHaveCount(2)
  await expect(tabById(page, sourceAgentId)).toBeVisible()
  const ids = await tabs.evaluateAll(rows => rows.map(row => row.getAttribute('data-tab-id')))
  const id = ids.find(id => id !== sourceAgentId)
  if (!id)
    throw new Error('The created tab has no ID.')
  return id
}

async function expectDraftPreserved(page: Page, draft: Locator, text: string) {
  await expect(draft).toBeVisible()
  await expect(page.getByTestId('draft-tab')).toHaveCount(1)
  await draft.getByRole('tab').click()
  await expect(visibleLauncher(page).locator('[data-testid="launcher-editor"] .ProseMirror')).toHaveText(text)
}

test.describe('Tab title in the create dialogs', () => {
  // The dialogs open from a workspace whose agent works in the frontend directory.
  test.use({ agentWorkingDir: frontendRoot })

  test('new agent dialog pre-fills a pooled title, re-rolls it, and sends what the user typed', async ({
    page,
    authenticatedWorkspace,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId } = leapmuxServer
    const { workspaceId, agentId } = authenticatedWorkspace
    const draftText = 'Keep this independent Agent draft'
    const draft = await openLocalDraft(page, draftText)

    const dialog = await openAgentLauncher(page)
    await waitForWorker(page)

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
    await dialog.getByTestId('launch-agent').click()

    const created = await createdTabId(page, agentId)
    await waitForWorkerTabTitle(
      async () => (await listAgentsViaAPI(hubUrl, adminToken, workerId, workspaceId)).filter(tab => tab.id === created),
      'Auth fix',
      'the Worker stores the cleaned title for the created Agent',
    )
    await expectDraftPreserved(page, draft, draftText)
  })

  test('new terminal dialog pre-fills a pooled title and sends what the user typed', async ({
    page,
    authenticatedWorkspace,
    leapmuxServer,
  }) => {
    const { hubUrl, adminToken, workerId } = leapmuxServer
    const { workspaceId, agentId } = authenticatedWorkspace
    const draftText = 'Keep this draft beside the Terminal'
    const draft = await openLocalDraft(page, draftText)

    const dialog = await openTerminalLauncher(page)
    await waitForWorker(page)

    const titleInput = dialog.getByTestId('title-input')
    await expect(titleInput).toHaveValue(/^Terminal [A-Z][A-Za-z]+$/)

    // The Shell chip's refresh button inside its popover exercises the hook's manual retry.
    await dialog.getByTestId('shell-select-menu-trigger').click()
    await page.getByTestId('shell-selector-refresh').click()
    await page.keyboard.press('Escape')
    await expect(dialog.getByTestId('shell-select-menu-trigger')).toBeEnabled()

    await titleInput.fill('')
    await expect(dialog.getByText('Name must not be empty')).toBeVisible()
    await expect(dialog.locator('[data-testid="launch-agent"]:visible, [data-testid="launch-terminal"]:visible')).toBeDisabled()

    await titleInput.fill('Build  logs')
    await setWorkingDir(page, frontendRoot)
    await dialog.getByTestId('launch-terminal').click()

    const created = await createdTabId(page, agentId)
    await waitForWorkerTabTitle(
      async () => (await listTerminalsViaAPI(hubUrl, adminToken, workerId, workspaceId)).filter(tab => tab.id === created),
      'Build logs',
      'the Worker stores the cleaned title for the created Terminal',
    )
    await expectDraftPreserved(page, draft, draftText)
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
    const source = selectedTabRow(page)
    await expect(source).toHaveAttribute('data-tab-id', /.+/)
    const agentId = await source.getAttribute('data-tab-id')
    if (!agentId)
      throw new Error('The source Agent has no ID.')
    const draftText = 'Keep this draft while opening a worktree'
    const draft = await openLocalDraft(page, draftText)
    await clickBranchMenuItem(page, branchGroupRow(page), 'Switch to branch...')
    await expect(page.getByRole('heading', { name: 'Change branch' })).toBeVisible()

    const dialog = page.getByRole('dialog')
    // The field belongs to create-worktree only, the one mode that opens a tab.
    await expect(dialog.getByTestId('title-input')).toHaveCount(0)

    await dialog.getByRole('radio', { name: 'Create new worktree', exact: true }).click()
    const titleInput = dialog.getByTestId('title-input')
    await expect(titleInput).toHaveValue(/^Agent [A-Z][A-Za-z]+$/)

    // The generated prefix follows the toggle, so the tab never carries the
    // other kind's name...
    await dialog.getByRole('radio', { name: 'Terminal' }).click()
    await expect(titleInput).toHaveValue(/^Terminal [A-Z][A-Za-z]+$/)

    // ...but a name the user typed survives the flip.
    await titleInput.fill('  Auth   fix  ')
    await dialog.getByRole('radio', { name: 'Agent' }).click()
    await expect(titleInput).toHaveValue('  Auth   fix  ')

    await dialog.getByRole('button', { name: 'Apply' }).click()

    const created = await createdTabId(page, agentId)
    await waitForWorkerTabTitle(
      async () => (await listAgentsViaAPI(hubUrl, adminToken, workerId, workspaceId)).filter(tab => tab.id === created),
      'Auth fix',
      'the Worker stores the cleaned title for the created worktree Agent',
    )
    await expectDraftPreserved(page, draft, draftText)
  })
})
