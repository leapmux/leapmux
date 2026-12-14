import type { RpcMark } from './helpers/timingFixture'
import { execFileSync } from 'node:child_process'
import { writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { WorkerAgentService } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { WorkerGitService } from '../../src/generated/proto/leapmux/v1/git_pb'
import { procedureOf } from '../../src/lib/rpcProcedure'
import { test } from './fixtures'
import { openAgentViaAPI } from './helpers/api'
import { sentRpcMethods } from './helpers/notificationCopy'
import { installRpcListeners } from './helpers/timingFixture'
import {
  branchGroupRow,
  clickBranchMenuItem,
  createAndReopenEmptyWorkspace,
  openAppAs,
  pickMenuOption,
  renameTabViaUI,
  tabById,
  visibleOnly,
} from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { showWorkspaceWithAgents } from './helpers/workspace'
import { commitFile, createGitRepo } from './helpers/worktree'

test.describe('Repo git focused key alignment', () => {
  test('does not request Git status again when renaming the active tab', async ({ page, leapmuxServer }) => {
    const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
    const repoDir = createGitRepo(dataDir, 'rename-git-status')
    commitFile(repoDir, 'tracked.txt', 'original\n', 'add tracked file')
    writeFileSync(join(repoDir, 'tracked.txt'), 'changed\n')
    await openAppAs(page, adminToken)
    const workspaceId = await createAndReopenEmptyWorkspace(page, 'Rename Git status')
    const agentId = await openAgentViaAPI(leapmuxServer, workspaceId, repoDir)
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
    await expect(visibleOnly(page.getByTestId('files-filter-tab-bar')).first()).toBeVisible()
    const tab = visibleOnly(tabById(page, agentId))
    await expect(tab).toHaveAttribute('aria-selected', 'true')

    async function expectRpcSuccess(method: string) {
      await expect.poll(() => page.evaluate((procedure) => {
        const browser = window as Window & { __rpcMarks?: RpcMark[] }
        return browser.__rpcMarks?.some(mark => mark.type === 'rpc-recv' && mark.method === procedure && mark.ok === true)
      }, method)).toBe(true)
    }

    const getGitFileStatus = procedureOf(WorkerGitService.method.getGitFileStatus)
    await installRpcListeners(page)
    await visibleOnly(page.getByTestId('files-refresh')).first().click()
    await expectRpcSuccess(getGitFileStatus)

    await installRpcListeners(page)
    await renameTabViaUI(page, tab, 'Renamed Git tab')
    await expectRpcSuccess(procedureOf(WorkerAgentService.method.renameAgent))
    expect(await sentRpcMethods(page)).not.toContain(getGitFileStatus)
  })

  test('subdir agent shows git files UI and relabels after branch change', async ({
    page,
    leapmuxServer,
  }) => {
    const repoDir = createGitRepo(leapmuxServer.dataDir, 'focused-key-repo')
    const pkgDir = join(repoDir, 'pkg')
    commitFile(repoDir, 'pkg/tracked.txt', 'hello\n', 'add pkg')
    execFileSync('git', ['branch', 'feature'], { cwd: repoDir })
    writeFileSync(join(pkgDir, 'tracked.txt'), 'hello\nchanged\n')

    await showWorkspaceWithAgents(page, leapmuxServer, 'Focused Key WS', { workingDir: pkgDir })

    await expect(page.locator('[data-testid="tree-root-node"]')).toBeVisible()
    await expect(page.locator('[data-testid="files-filter-tab-bar"]')).toBeVisible()
    await expect(branchGroupRow(page)).toContainText('main')

    await page.locator('[data-testid="files-filter-changed"]').click()
    await expect(page.locator('[data-testid="git-diff-stats"]').first()).toBeVisible()

    await clickBranchMenuItem(page, branchGroupRow(page), 'Switch to branch...')
    const dialog = page.getByRole('dialog')
    await expect(dialog.getByRole('heading', { name: 'Change branch' })).toBeVisible()
    await dialog.getByRole('radio', { name: 'Switch to branch', exact: true }).click()
    await pickMenuOption(dialog, 'branch-select-menu', 'feature')
    await dialog.getByRole('button', { name: 'Apply' }).click()
    await expect(dialog.getByRole('heading', { name: 'Change branch' })).not.toBeVisible()

    await expect(branchGroupRow(page)).toContainText('feature')
    await expect(branchGroupRow(page)).not.toContainText('main')
    await expect(page.locator('[data-testid="files-filter-tab-bar"]')).toBeVisible()
  })
})
