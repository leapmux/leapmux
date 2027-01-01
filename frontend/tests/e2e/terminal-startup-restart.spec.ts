import { randomUUID } from 'node:crypto'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { TabInsertion } from '../../src/generated/proto/leapmux/v1/tab_creation_pb'
import { WorkerTerminalService } from '../../src/generated/proto/leapmux/v1/terminal_pb'
import { test } from './fixtures'
import { getTestChannel } from './helpers/api'
import { createTestDirectory } from './helpers/runDirectory'
import { getTerminalText, terminalXterm } from './helpers/terminal'
import { loginViaToken, openWorkspace } from './helpers/ui'
import { withTestWorkspace } from './helpers/workspace'
import { createGitRepo, managedWorktreePath, waitForPathExists } from './helpers/worktree'

test('restarts a terminal that failed to start in its new worktree with another shell', async ({ page, leapmuxServer }) => {
  const { hubUrl, adminToken, workerId } = leapmuxServer
  const root = createTestDirectory('terminal-restart-')
  const repoDir = createGitRepo(root, 'repo')
  const branch = 'restart-branch'
  const shell = join(root, 'missing-shell')
  await withTestWorkspace(leapmuxServer, 'terminal-restart', async ({ workspaceId }) => {
    const channel = await getTestChannel(hubUrl, adminToken)
    const tabId = randomUUID()
    await channel.callWorker(workerId, WorkerTerminalService.method.openTerminal, {
      target: {
        case: 'creation',
        value: {
          tabId,
          placement: {
            workspaceId,
            destination: { case: 'firstLeaf', value: {} },
            insertion: TabInsertion.LAST,
          },
        },
      },
      cols: 80,
      rows: 24,
      workingDir: repoDir,
      shell,
      gitSetup: { mode: { case: 'createWorktree', value: { branch } } },
    })
    await waitForPathExists(managedWorktreePath(repoDir, branch))
    await loginViaToken(page, adminToken)
    await openWorkspace(page, workspaceId)
    const panel = page.getByTestId('terminal-startup-error')
    await expect(panel).toContainText('missing-shell')

    // The same shell fails again, so the panel returns.
    const original = await panel.elementHandle()
    await panel.getByRole('button', { name: 'Restart Terminal' }).click()
    await expect.poll(() => original!.evaluate(node => node.isConnected)).toBe(false)
    await original!.dispose()
    await expect(panel).toContainText('missing-shell')

    await panel.getByRole('button', { name: 'Choose Another Shell' }).click()
    await page.getByTestId('terminal-restart-menu').getByRole('menuitem', { name: '(default)' }).click()
    await expect(terminalXterm(page, tabId)).toBeVisible()
    await expect(panel).toHaveCount(0)
    await terminalXterm(page, tabId).click()
    await page.keyboard.type('git branch --show-current')
    await page.keyboard.press('Enter')
    // The helper joins the rows, so the output follows the command directly.
    await expect.poll(() => getTerminalText(page)).toContain(`--show-current${branch}`)
  })
})
