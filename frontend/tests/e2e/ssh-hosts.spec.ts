import type { Locator, Page } from '@playwright/test'
import type { ChildProcess } from 'node:child_process'
import type { SshFixtureHandle } from './helpers/sshFixture'
import { existsSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'
import { expect } from '@playwright/test'
import { TERMINAL_DISCONNECTED } from '~/stores/tab.types'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { devServerTest } from './dev-server-fixtures'
import {
  deregisterWorkerViaAPI,
  signUpViaAPI,
  TEST_ADMIN_DISPLAY_NAME,
  TEST_ADMIN_PASSWORD,
  TEST_ADMIN_USERNAME,
} from './helpers/api'
import { cleanupOnFailure, finishCleanup, withCleanup } from './helpers/cleanup'
import { mintCLITokenForAdmin, runCLI, spawnCLILive } from './helpers/cli'
import { spawnRegisteredWorker } from './helpers/nativeWorker'
import { stopProcess } from './helpers/process'
import { spawnTestProcess } from './helpers/processRegistry'
import { createTestDirectory } from './helpers/runDirectory'
import { getGlobalState, hubSpawnEnv, waitForHubStart } from './helpers/server'
import { createServerOutput } from './helpers/serverOutput'
import { startSshFixture, waitForWorkerSshEnabled } from './helpers/sshFixture'
import { activeXterm, typeInTerminal, waitForTerminalReady, waitForTerminalText } from './helpers/terminal'
import {
  expandSidebarSection,
  expectAssistantAnswer,
  fillWorkspaceTitle,
  openAppAs,
  openMenu,
  openNewAgentDialog,
  openNewTerminalDialog,
  openNewWorkspaceDialog,
  sendMessage,
  setWorkingDir,
  sidebarSectionHeader,
  submitNewWorkspaceDialog,
  terminalTabs,
  treeRow,
  waitForAgentIdle,
  waitForAgentStarted,
  waitForWorkspaceReady,
} from './helpers/ui'

/**
 * Each test in this spec runs against its own in-process OpenSSH server
 * (`sshtestd`) and its own isolated `leapmux daemon dev` Hub pointing at
 * disposable `ssh_config` and `known_hosts` files.
 */
const test = devServerTest<SshFixtureHandle>(async (use) => {
  const fixture = await startSshFixture()
  try {
    await use(fixture)
  }
  finally {
    await fixture.stop()
  }
})

/** Open the authenticated app shell and expand the Workers sidebar section. */
async function openWorkersSidebar(page: Page, adminToken: string): Promise<Locator> {
  await openAppAs(page, adminToken)
  const workersSection = sidebarSectionHeader(page, 'workers')
  await expandSidebarSection(workersSection)
  await expect(workersSection.getByTestId('worker-list')).toBeVisible()
  return workersSection
}

/** Open the row context menu for an SSH-backed Worker or unlinked SSH host row. */
async function openSshRowMenu(workersSection: Locator, rowLabel: string): Promise<Locator> {
  const row = workersSection
    .locator('[data-ssh-host-id]:visible')
    .filter({ hasText: rowLabel })
    .first()
  await expect(row).toBeVisible()
  await row.hover()
  await row.locator('button[aria-expanded]').click()
  return row
}

/**
 * Connect an SSH host through the UI dialog, handling first-contact TOFU
 * host-key verification when the key is not yet in the disposable known_hosts.
 */
async function connectSshHostViaDialog(
  page: Page,
  workersSection: Locator,
  alias: string,
  displayName: string,
  options: { expectHostKeyPrompt?: boolean, expectedFingerprint?: string } = {},
): Promise<Locator> {
  await page.locator('[data-testid="sidebar-connect-ssh"]:visible').first().click()
  const dialog = page.getByTestId('ssh-host-dialog')
  await expect(dialog).toBeVisible()

  // Pick the alias from ~/.ssh/config discovery.
  const configItem = dialog.getByTestId(`ssh-config-host-${alias}`)
  await expect(configItem).toBeVisible()
  await configItem.click()
  await expect(dialog.getByTestId('ssh-host-target-input')).toHaveValue(alias)
  await dialog.getByTestId('ssh-host-display-name-input').fill(displayName)

  await dialog.getByTestId('ssh-host-save-connect').click()

  if (options.expectHostKeyPrompt) {
    const keyDialog = page.getByTestId('ssh-host-key-dialog')
    await expect(keyDialog).toBeVisible()
    if (options.expectedFingerprint)
      await expect(keyDialog.getByTestId('ssh-host-key-fingerprint')).toHaveText(options.expectedFingerprint)
    await keyDialog.getByTestId('ssh-host-key-trust').click()
  }

  await expect(dialog).toHaveCount(0)

  const row = workersSection
    .locator('[data-testid="worker-row"][data-ssh-host-id]:visible')
    .filter({ hasText: displayName })
    .first()
  await expect(row).toBeVisible()
  await expect(row.getByTestId('worker-ssh-badge')).toHaveText('SSH')
  await expect(row.locator('[data-status="connected"]')).toBeVisible()
  return row
}

/** Select Claude Code inside a New Workspace or New Agent dialog. */
async function selectClaudeProvider(dialog: Locator): Promise<void> {
  const trigger = dialog.getByTestId('agent-provider-selector-trigger')
  await expect(trigger).toBeEnabled()
  const text = await trigger.textContent()
  if (text && text.includes('Claude Code'))
    return
  await trigger.click()
  await dialog.getByTestId(`agent-provider-option-${AgentProvider.CLAUDE_CODE}`).click()
  await expect(trigger).toContainText('Claude Code')
}

test.describe('SSH hosts (UI and CLI)', () => {
  test('connects a zero-install SSH host via config discovery, Test connection, and TOFU verification', async ({ page, server }) => {
    const workersSection = await openWorkersSidebar(page, server.adminToken)

    await page.locator('[data-testid="sidebar-connect-ssh"]:visible').first().click()
    const dialog = page.getByTestId('ssh-host-dialog')
    await expect(dialog).toBeVisible()

    // Verify both aliases from the disposable LEAPMUX_SSH_CONFIG appear in discovery.
    const aliasItem = dialog.getByTestId(`ssh-config-host-${server.alias}`)
    await expect(aliasItem).toBeVisible()
    await expect(dialog.getByTestId(`ssh-config-host-${server.secondaryAlias}`)).toBeVisible()
    await aliasItem.click()
    await expect(dialog.getByTestId('ssh-host-target-input')).toHaveValue(server.alias)
    await dialog.getByTestId('ssh-host-display-name-input').fill('GPU Box')

    // Test connection first: unknown host key opens SshHostKeyDialog in TOFU mode.
    await dialog.getByTestId('ssh-host-test-button').click()
    const keyDialog = page.getByTestId('ssh-host-key-dialog')
    await expect(keyDialog).toBeVisible()
    await expect(keyDialog.getByTestId('ssh-host-key-fingerprint')).toHaveText(server.hostKeyFingerprint)
    await keyDialog.getByTestId('ssh-host-key-trust').click()
    await expect(keyDialog).toHaveCount(0)

    // After trusting, Test connection re-runs and confirms reachability and platform detection.
    const testResult = dialog.getByTestId('ssh-host-test-result')
    await expect(testResult).toBeVisible()
    await expect(testResult).toContainText(process.platform === 'darwin'
      ? 'darwin'
      : 'linux')
    await expect(dialog.getByTestId('ssh-host-detected-agents')).toBeVisible()

    // Save & connect bootstraps the remote Worker and closes the dialog once connected.
    await dialog.getByTestId('ssh-host-save-connect').click()
    await expect(dialog).toHaveCount(0)

    // Confirm the remote Worker state was provisioned inside the isolated remote HOME.
    expect(existsSync(join(server.remoteHome, '.local', 'share', 'leapmux', 'ssh-worker'))).toBe(true)

    // Sidebar shows one unified row with the SSH badge and green connected dot (zero duplicates).
    const connectedRow = workersSection
      .locator('[data-testid="worker-row"][data-ssh-host-id]:visible')
      .filter({ hasText: 'GPU Box' })
      .first()
    await expect(connectedRow).toBeVisible()
    await expect(connectedRow.getByTestId('worker-ssh-badge')).toHaveText('SSH')
    await expect(connectedRow.locator('[data-status="connected"]')).toBeVisible()
    await expect(workersSection.locator('[data-testid="ssh-host-row"]:visible')).toHaveCount(0)

    // With zero tabs open, an out-of-band CLI disconnect still reaches the browser
    // live via WatchWorkerPrivateEvents (SshHostsChanged) without reloading.
    const cli = await mintCLITokenForAdmin(server)
    await withCleanup(async () => {
      await runCLI(cli, ['ssh', 'disconnect', server.alias], {
        env: {
          LEAPMUX_SSH_CONFIG: server.sshConfigPath,
          LEAPMUX_SSH_KNOWN_HOSTS: server.knownHostsPath,
          LEAPMUX_SSH_WORKER_BINARY: getGlobalState().binaryPath,
        },
      })
      await expect(connectedRow.locator('[data-status="disconnected"]')).toBeVisible()
    }, async () => {
      rmSync(cli.path, { recursive: true, force: true })
    })
  })

  test('opens Connect SSH host from Register worker dialog and edits display name via context menu', async ({ page, server }) => {
    const workersSection = await openWorkersSidebar(page, server.adminToken)

    // Open Register worker dialog and follow the SSH shortcut link.
    await page.locator('[data-testid="sidebar-register-worker"]:visible').first().click()
    const regDialog = page.getByRole('dialog', { name: 'Register worker' })
    await expect(regDialog).toBeVisible()
    await regDialog.getByTestId('register-worker-connect-ssh').click()
    await expect(regDialog).toHaveCount(0)

    const sshDialog = page.getByTestId('ssh-host-dialog')
    await expect(sshDialog).toBeVisible()
    await sshDialog.getByTestId(`ssh-config-host-${server.alias}`).click()
    await sshDialog.getByTestId('ssh-host-display-name-input').fill('GPU Devbox')
    await sshDialog.getByTestId('ssh-host-save-connect').click()

    const keyDialog = page.getByTestId('ssh-host-key-dialog')
    await expect(keyDialog).toBeVisible()
    await keyDialog.getByTestId('ssh-host-key-trust').click()
    await expect(sshDialog).toHaveCount(0)

    const row = workersSection
      .locator('[data-testid="worker-row"][data-ssh-host-id]:visible')
      .filter({ hasText: 'GPU Devbox' })
      .first()
    await expect(row).toBeVisible()
    await expect(row.locator('[data-status="connected"]')).toBeVisible()

    // Edit the saved SSH host display name through WorkerContextMenu.
    await openSshRowMenu(workersSection, 'GPU Devbox')
    await page.getByTestId('worker-menu-edit-ssh').click()

    const editDialog = page.getByTestId('ssh-host-dialog')
    await expect(editDialog).toBeVisible()
    await editDialog.getByTestId('ssh-host-display-name-input').fill('GPU Devbox Renamed')
    await editDialog.getByTestId('ssh-host-save').click()
    await expect(editDialog).toHaveCount(0)

    const renamedRow = workersSection
      .locator('[data-testid="worker-row"][data-ssh-host-id]:visible')
      .filter({ hasText: 'GPU Devbox Renamed' })
      .first()
    await expect(renamedRow).toBeVisible()
    await expect(renamedRow.getByTestId('worker-name')).toHaveText('GPU Devbox Renamed')
  })

  test('exercises WorkerSelector inline connect and runs remote agent, terminal, file browser, and git status', async ({ page, server, modelScript }) => {
    const workersSection = await openWorkersSidebar(page, server.adminToken)

    // Connect primary SSH host (trusting the host key for sshtestd).
    const primaryRow = await connectSshHostViaDialog(page, workersSection, server.alias, 'SSH Primary', {
      expectHostKeyPrompt: true,
      expectedFingerprint: server.hostKeyFingerprint,
    })
    const primaryHostId = await primaryRow.getAttribute('data-ssh-host-id')
    expect(primaryHostId).toBeTruthy()

    // Save a second SSH host without connecting so WorkerSelector renders SAVED SSH HOSTS.
    await page.locator('[data-testid="sidebar-connect-ssh"]:visible').first().click()
    const saveOnlyDialog = page.getByTestId('ssh-host-dialog')
    await expect(saveOnlyDialog).toBeVisible()
    await saveOnlyDialog.getByTestId(`ssh-config-host-${server.secondaryAlias}`).click()
    await saveOnlyDialog.getByTestId('ssh-host-display-name-input').fill('SSH Staging')
    await saveOnlyDialog.getByTestId('ssh-host-advanced-toggle').click()
    await saveOnlyDialog.getByTestId('ssh-host-remote-dir-input').fill('~/.local/share/leapmux/ssh-worker-staging')
    await saveOnlyDialog.getByTestId('ssh-host-save').click()
    await expect(saveOnlyDialog).toHaveCount(0)

    const stagingRow = workersSection
      .locator('[data-testid="ssh-host-row"][data-ssh-host-id]:visible')
      .filter({ hasText: 'SSH Staging' })
      .first()
    await expect(stagingRow).toBeVisible()
    const stagingHostId = await stagingRow.getAttribute('data-ssh-host-id')
    expect(stagingHostId).toBeTruthy()

    // Open New Workspace dialog and inspect WorkerSelector.
    await openNewWorkspaceDialog(page)
    const wsDialog = page.getByRole('dialog')
    await openMenu(wsDialog, 'worker-select-menu')
    const menu = wsDialog.getByTestId('worker-select-menu')
    await expect(menu).toContainText('SSH Primary')
    await expect(menu).toContainText('SAVED SSH HOSTS')
    await expect(menu).toContainText('SSH Staging')
    await expect(menu).toContainText('+ Connect SSH host...')

    // Click the offline SAVED SSH HOSTS entry to connect inline and auto-select it.
    await menu.getByTestId(
      `loading-menu-option-__ssh_connect__:${encodeURIComponent(server.workerId)}:${encodeURIComponent(stagingHostId!)}`,
    ).first().click()
    await expect(wsDialog.getByTestId('worker-select-menu-trigger')).toContainText('SSH Staging')

    // Create a workspace on the connected SSH Worker pointing at the remote Git repo.
    await fillWorkspaceTitle(page, 'SSH Remote Workspace')
    await setWorkingDir(page, server.remoteRepoDir)
    await selectClaudeProvider(wsDialog)
    await submitNewWorkspaceDialog(page, 'SSH Remote Workspace')
    await waitForWorkspaceReady(page)

    // 1. Mock-model Agent turn running on the remote SSH Worker.
    await waitForAgentStarted(page)
    await modelScript.queue({ text: 'SSH_REMOTE_AGENT_CONFIRMED' })
    await sendMessage(page, modelScript.prompt('Confirm remote SSH agent reply'))
    await expectAssistantAnswer(page, { answer: /SSH_REMOTE_AGENT_CONFIRMED/ })
    await waitForAgentIdle(page)

    // 2. File Browser & Git status showing files from the remote SSH Worker's repo.
    await expect(sidebarSectionHeader(page, 'files')).toBeVisible()
    await expect(treeRow(page, 'README.md', { exact: true })).toBeVisible()
    await expect(treeRow(page, 'notes.txt', { exact: true })).toBeVisible()
    await expect(page.getByTestId('files-filter-tab-bar')).toBeVisible()
    await page.getByTestId('files-filter-changed').click()
    await expect(treeRow(page, 'notes.txt', { exact: true })).toBeVisible()

    // 3. New Agent dialog also exposes WorkerSelector with the SSH Workers.
    await openNewAgentDialog(page)
    const agentDialog = page.getByRole('dialog')
    await expect(agentDialog.getByTestId('worker-select-menu-trigger')).toContainText('SSH Staging')
    await agentDialog.getByRole('button', { name: 'Cancel', exact: true }).click()
    await expect(agentDialog).toHaveCount(0)

    // 4. New Terminal dialog launches an interactive PTY directly on the SSH Worker.
    await openNewTerminalDialog(page)
    const termDialog = page.getByRole('dialog')
    await expect(termDialog.getByTestId('worker-select-menu-trigger')).toContainText('SSH Staging')
    await termDialog.getByRole('button', { name: 'Create', exact: true }).click()
    await expect(termDialog).toHaveCount(0)
    await expect(activeXterm(page)).toBeVisible()
    await waitForTerminalReady(page)
    await typeInTerminal(page, 'echo SSH_TERM_CAPABILITY_OK')
    await waitForTerminalText(page, 'SSH_TERM_CAPABILITY_OK')
  })

  test('preserves tabs across SSH disconnect/reconnect, refuses rotated host keys, and removes SSH hosts', async ({ page, server }) => {
    const workersSection = await openWorkersSidebar(page, server.adminToken)

    await connectSshHostViaDialog(page, workersSection, server.alias, 'GPU Resilient', {
      expectHostKeyPrompt: true,
      expectedFingerprint: server.hostKeyFingerprint,
    })

    // Create a workspace on the SSH Worker and open a terminal with stateful shell env.
    await openNewWorkspaceDialog(page)
    const wsDialog = page.getByRole('dialog')
    await openMenu(wsDialog, 'worker-select-menu')
    const sshOption = wsDialog.getByTestId('worker-select-menu').getByRole('menuitemradio').filter({ hasText: 'GPU Resilient' }).first()
    await sshOption.click()
    await fillWorkspaceTitle(page, 'SSH Survival Workspace')
    await setWorkingDir(page, server.remoteRepoDir)
    await selectClaudeProvider(wsDialog)
    await submitNewWorkspaceDialog(page, 'SSH Survival Workspace')
    await waitForWorkspaceReady(page)

    await openNewTerminalDialog(page)
    const termDialog = page.getByRole('dialog')
    await termDialog.getByRole('button', { name: 'Create', exact: true }).click()
    await expect(termDialog).toHaveCount(0)
    await expect(activeXterm(page)).toBeVisible()
    await waitForTerminalReady(page)
    await typeInTerminal(page, 'export SSH_SURVIVED_TOKEN=still_alive_42 && echo SET_DONE')
    await waitForTerminalText(page, 'SET_DONE')

    // Disconnect SSH bridge without stopping the remote Worker.
    await openSshRowMenu(workersSection, 'GPU Resilient')
    await page.getByTestId('worker-menu-disconnect-ssh').click()
    const disconnectedRow = workersSection
      .locator('[data-ssh-host-id]:visible')
      .filter({ hasText: 'GPU Resilient' })
      .first()
    await expect(disconnectedRow.locator('[data-status="disconnected"]')).toBeVisible()

    // Reconnect SSH bridge and confirm the remote terminal shell preserved its state.
    await openSshRowMenu(workersSection, 'GPU Resilient')
    await page.getByTestId('worker-menu-connect-ssh').click()
    const reconnectedRow = workersSection
      .locator('[data-testid="worker-row"][data-ssh-host-id]:visible')
      .filter({ hasText: 'GPU Resilient' })
      .first()
    await expect(reconnectedRow.locator('[data-status="connected"]')).toBeVisible()
    await expect(terminalTabs(page)).not.toHaveAttribute('data-terminal-status', TERMINAL_DISCONNECTED)
    await waitForTerminalReady(page)

    await typeInTerminal(page, 'echo "CHECK:$SSH_SURVIVED_TOKEN"')
    await waitForTerminalText(page, 'CHECK:still_alive_42')

    // Disconnect, rotate the SSH server host key, and attempt to reconnect.
    await openSshRowMenu(workersSection, 'GPU Resilient')
    await page.getByTestId('worker-menu-disconnect-ssh').click()
    await expect(reconnectedRow.locator('[data-status="disconnected"]')).toBeVisible()

    const rotatedFingerprint = await server.rotateHostKey()
    expect(rotatedFingerprint).not.toBe(server.hostKeyFingerprint)

    await openSshRowMenu(workersSection, 'GPU Resilient')
    await page.getByTestId('worker-menu-connect-ssh').click()

    // Verify SshHostKeyDialog opens in changed-key refusal mode with ssh-keygen -R and NO trust button.
    const changedDialog = page.getByTestId('ssh-host-key-dialog')
    await expect(changedDialog).toBeVisible()
    await expect(changedDialog.getByTestId('ssh-host-key-changed-warning')).toBeVisible()
    await expect(changedDialog.getByTestId('ssh-host-key-reset-command')).toContainText('ssh-keygen -R')
    await expect(changedDialog.getByTestId('ssh-host-key-trust')).toHaveCount(0)
    await changedDialog.getByTestId('ssh-host-key-close').click()
    await expect(changedDialog).toHaveCount(0)

    // Remove the SSH host via the confirmation dialog with stop-remote-worker checked.
    await openSshRowMenu(workersSection, 'GPU Resilient')
    await page.getByTestId('worker-menu-remove-ssh').click()
    const removeDialog = page.getByTestId('remove-ssh-host-dialog')
    await expect(removeDialog).toBeVisible()
    await expect(removeDialog.getByTestId('remove-ssh-deregister-worker')).toBeChecked()
    await removeDialog.getByTestId('remove-ssh-stop-remote-worker').check()
    const confirmRemove = removeDialog.getByTestId('confirm-remove-ssh-host')
    await confirmRemove.click() // arm danger ConfirmButton
    await confirmRemove.click() // confirm removal
    await expect(removeDialog).toHaveCount(0)

    await expect(workersSection.locator('[data-ssh-host-id]:visible').filter({ hasText: 'GPU Resilient' })).toHaveCount(0)
  })

  test('exercises all 10 leapmux ssh CLI leaf commands and global --ssh / --worker ssh: selectors', async ({ server }) => {
    const cli = await mintCLITokenForAdmin(server)
    const sshEnv = {
      LEAPMUX_SSH_CONFIG: server.sshConfigPath,
      LEAPMUX_SSH_KNOWN_HOSTS: server.knownHostsPath,
      LEAPMUX_SSH_WORKER_BINARY: getGlobalState().binaryPath,
    }

    await withCleanup(async () => {
      // 1. ssh config list
      const configList = await runCLI(cli, ['ssh', 'config', 'list'], { env: sshEnv }) as {
        ssh_available: boolean
        hosts: Array<{ alias: string }>
      }
      expect(configList.ssh_available).toBe(true)
      expect(configList.hosts.map(h => h.alias)).toContain(server.alias)

      // 2. ssh test (unknown host key before trust)
      const testBefore = await runCLI(cli, ['ssh', 'test', server.alias], { env: sshEnv }) as {
        reachable: boolean
        error_code?: string
        host_key_fingerprint?: string
      }
      expect(testBefore.reachable).toBe(false)
      expect(testBefore.error_code).toBe('host_key_unknown')
      expect(testBefore.host_key_fingerprint).toBe(server.hostKeyFingerprint)

      // 3. ssh trust
      const trustRes = await runCLI(cli, ['ssh', 'trust', server.alias, '--yes'], { env: sshEnv }) as {
        trusted: boolean
        fingerprint: string
      }
      expect(trustRes.trusted).toBe(true)
      expect(trustRes.fingerprint).toBe(server.hostKeyFingerprint)

      // Re-run ssh test now that host key is trusted.
      const testAfter = await runCLI(cli, ['ssh', 'test', server.alias], { env: sshEnv }) as {
        reachable: boolean
        remote_os: string
      }
      expect(testAfter.reachable).toBe(true)
      expect(testAfter.remote_os).toBeTruthy()

      // 4. ssh connect
      const connected = await runCLI(cli, [
        'ssh',
        'connect',
        server.alias,
        '--name',
        'CLI GPU',
      ], { env: sshEnv }) as {
        id: string
        state: string
        worker_id: string
      }
      expect(connected.state).toBe('connected')
      expect(connected.worker_id).toBeTruthy()

      // 5. ssh list
      const listed = await runCLI(cli, ['ssh', 'list'], { env: sshEnv }) as {
        hosts: Array<{ id: string, target: string, state: string, worker_id: string }>
      }
      expect(listed.hosts.some(h => h.id === connected.id && h.state === 'connected')).toBe(true)

      // 6. ssh get
      const got = await runCLI(cli, ['ssh', 'get', server.alias], { env: sshEnv }) as {
        id: string
        worker_id: string
        state: string
      }
      expect(got.id).toBe(connected.id)
      expect(got.worker_id).toBe(connected.worker_id)

      // Global --ssh and --worker ssh:<alias> selectors against worker, file, and git commands.
      const workerInfo = await runCLI(cli, ['worker', 'info', `ssh:${server.alias}`], { env: sshEnv }) as {
        id: string
        home_dir: string
      }
      expect(workerInfo.id).toBe(connected.worker_id)
      expect(workerInfo.home_dir).toBeTruthy()

      const files = await runCLI(cli, [
        'file',
        'list',
        server.remoteRepoDir,
        '--ssh',
        server.alias,
      ], { env: sshEnv }) as {
        listings: Array<{ entries: Array<{ name: string }> }>
      }
      expect(files.listings[0]?.entries.map(e => e.name)).toContain('README.md')

      const gitStatus = await runCLI(cli, [
        'git',
        'status',
        '--dir',
        server.remoteRepoDir,
        '--worker',
        `ssh:${server.alias}`,
      ], { env: sshEnv }) as {
        is_repo: boolean
        files: Array<{ path: string }>
      }
      expect(gitStatus.is_repo).toBe(true)
      expect(gitStatus.files.some(f => f.path === 'notes.txt')).toBe(true)

      // 7. ssh disconnect
      const disconnected = await runCLI(cli, ['ssh', 'disconnect', server.alias], { env: sshEnv }) as {
        id: string
        state: string
      }
      expect(disconnected.id).toBe(connected.id)
      expect(disconnected.state).toBe('disconnected')

      // 8. ssh reconnect
      const reconnected = await runCLI(cli, ['ssh', 'reconnect', server.alias], { env: sshEnv }) as {
        id: string
        state: string
        worker_id: string
      }
      expect(reconnected.id).toBe(connected.id)
      expect(reconnected.state).toBe('connected')
      expect(reconnected.worker_id).toBe(connected.worker_id)

      // 9. ssh bridge (short-lived foreground bridge smoke test against secondary alias)
      const bridgeProc = spawnCLILive(cli, [
        'ssh',
        'bridge',
        server.secondaryAlias,
        '--remote-dir',
        '~/.local/share/leapmux/ssh-bridge-smoke',
        '--worker-binary',
        getGlobalState().binaryPath,
      ], { json: true, env: sshEnv })
      try {
        await expect.poll(
          () => bridgeProc.stderr().includes('bridging SSH host'),
          { message: `wait for ssh bridge readiness:\n${bridgeProc.diagnostic()}` },
        ).toBe(true)
        const stopped = await bridgeProc.stop()
        expect(stopped.code, bridgeProc.diagnostic()).toBe(0)
        const lines = bridgeProc.jsonLines() as Array<{ stopped?: boolean, worker_id?: string }>
        expect(lines.some(line => line.stopped === true && Boolean(line.worker_id))).toBe(true)
      }
      finally {
        await bridgeProc.stop()
      }

      // 10. ssh remove
      const removed = await runCLI(cli, [
        'ssh',
        'remove',
        server.alias,
        '--stop-worker',
      ], { env: sshEnv }) as {
        id: string
        removed: boolean
      }
      expect(removed.id).toBe(connected.id)
      expect(removed.removed).toBe(true)

      const afterRemove = await runCLI(cli, ['ssh', 'list'], { env: sshEnv }) as {
        hosts: Array<{ id: string }>
      }
      expect(afterRemove.hosts.some(h => h.id === connected.id)).toBe(false)
    }, async () => {
      rmSync(cli.path, { recursive: true, force: true })
    })
  })

  test('switches SSH gateways via DropdownMenu, re-discovers config hosts, and labels rows via gateway', async ({ page, server }) => {
    const secondDir = createTestDirectory('leapmux-e2e-ssh-gw2-')
    const secondDataDir = join(secondDir, 'worker')
    const secondSshConfigPath = join(secondDir, 'ssh_config')
    const secondAlias = 'second-gw-box'
    server.writeConfigForAliases(secondSshConfigPath, [secondAlias])
    const output = createServerOutput()
    let secondProc: ChildProcess | undefined
    let secondWorkerId: string | undefined

    await withCleanup(async () => {
      const registered = await spawnRegisteredWorker(server, {
        name: 'Second Gateway',
        dataDir: secondDataDir,
        env: {
          ...getGlobalState().agentEnv,
          LEAPMUX_SSH_CONFIG: secondSshConfigPath,
          LEAPMUX_SSH_KNOWN_HOSTS: server.knownHostsPath,
          LEAPMUX_SSH_WORKER_BINARY: getGlobalState().binaryPath,
        },
        output,
      })
      secondProc = registered.proc
      secondWorkerId = registered.workerId
      await waitForWorkerSshEnabled(server.hubUrl, server.adminToken, secondWorkerId)

      const workersSection = await openWorkersSidebar(page, server.adminToken)
      await expect(workersSection.locator('[data-testid="worker-row"]:visible').filter({ hasText: 'Second Gateway' }).first()).toBeVisible()
      const primaryWorkerName = (await workersSection
        .locator('[data-testid="worker-row"]:visible')
        .filter({ hasNotText: 'Second Gateway' })
        .first()
        .getByTestId('worker-name')
        .textContent())?.trim() ?? ''
      expect(primaryWorkerName).toBeTruthy()

      await page.locator('[data-testid="sidebar-connect-ssh"]:visible').first().click()
      const dialog = page.getByTestId('ssh-host-dialog')
      await expect(dialog).toBeVisible()

      // Gateway picker uses DropdownMenu (never native <select>) when >1 gateway is online.
      await expect(dialog.locator('select')).toHaveCount(0)
      const gatewayTrigger = dialog.getByTestId('ssh-gateway-picker-trigger')
      await expect(gatewayTrigger).toBeVisible()

      // Select the primary gateway and confirm its config hosts appear.
      await gatewayTrigger.click()
      await page.getByTestId(`ssh-gateway-option-${server.workerId}`).click()
      await expect(dialog.getByTestId('ssh-config-heading')).toContainText(primaryWorkerName)
      await expect(dialog.getByTestId(`ssh-config-host-${server.alias}`)).toBeVisible()
      await expect(dialog.getByTestId(`ssh-config-host-${secondAlias}`)).toHaveCount(0)

      // Switch to Second Gateway and confirm config discovery re-runs against its ssh_config.
      await gatewayTrigger.click()
      await page.getByTestId(`ssh-gateway-option-${secondWorkerId}`).click()
      await expect(dialog.getByTestId('ssh-config-heading')).toContainText('Second Gateway')
      await expect(dialog.getByTestId(`ssh-config-host-${secondAlias}`)).toBeVisible()
      await expect(dialog.getByTestId(`ssh-config-host-${server.alias}`)).toHaveCount(0)

      // Save an SSH host on Second Gateway and verify multi-gateway labels across all 3 surfaces.
      await dialog.getByTestId(`ssh-config-host-${secondAlias}`).click()
      await dialog.getByTestId('ssh-host-display-name-input').fill('Second GW Host')
      await dialog.getByTestId('ssh-host-save').click()
      await expect(dialog).toHaveCount(0)

      // 1. WorkerSectionContent displays `via Second Gateway`.
      const savedRow = workersSection
        .locator('[data-testid="ssh-host-row"][data-ssh-host-id]:visible')
        .filter({ hasText: 'Second GW Host' })
        .first()
      await expect(savedRow).toBeVisible()
      await expect(workersSection.getByTestId('ssh-host-gateway').first()).toHaveText('via Second Gateway')

      // 2. WorkerContextMenu displays `Gateway: Second Gateway`.
      await openSshRowMenu(workersSection, 'Second GW Host')
      const gatewayInfoItem = page.getByRole('menuitem').filter({ hasText: 'Gateway:' }).first()
      await expect(gatewayInfoItem).toBeVisible()
      await expect(gatewayInfoItem).toContainText('Second Gateway')
      await page.keyboard.press('Escape')

      // 3. WorkerSelector displays `Second GW Host · via Second Gateway`.
      await openNewWorkspaceDialog(page)
      const wsDialog = page.getByRole('dialog')
      await openMenu(wsDialog, 'worker-select-menu')
      const selectorMenu = wsDialog.getByTestId('worker-select-menu')
      await expect(selectorMenu).toContainText('Second GW Host \u00B7 via Second Gateway')
    }, async () => {
      await finishCleanup([
        secondProc
          ? stopProcess(secondProc)
          : Promise.resolve(),
        secondWorkerId
          ? deregisterWorkerViaAPI(server.hubUrl, server.adminToken, secondWorkerId)
          : Promise.resolve(),
      ])
      rmSync(secondDir, { recursive: true, force: true })
    })
  })
})

interface ZeroGatewayHubHandle {
  hubUrl: string
  adminToken: string
  proc: ChildProcess
  dataDir: string
}

const zeroGatewayTest = devServerTest<ZeroGatewayHubHandle>(async (use) => {
  const dataDir = createTestDirectory('leapmux-e2e-ssh-zero-gw-')
  let proc: ChildProcess | undefined

  const cleanup = async () => {
    if (proc)
      await stopProcess(proc)
    rmSync(dataDir, { recursive: true, force: true })
  }

  const handle = await cleanupOnFailure(async () => {
    proc = spawnTestProcess(getGlobalState().binaryPath, [
      'daemon',
      'hub',
      'run',
      '--listen',
      '127.0.0.1:0',
      '--data-dir',
      dataDir,
    ], {
      stdio: ['ignore', 'pipe', 'pipe'],
      env: hubSpawnEnv(),
    })
    proc.stdout?.resume()
    proc.stderr?.resume()
    const { hubUrl } = await waitForHubStart(join(dataDir, 'state.json'), proc)
    const adminToken = await signUpViaAPI(hubUrl, TEST_ADMIN_USERNAME, TEST_ADMIN_PASSWORD, TEST_ADMIN_DISPLAY_NAME)
    return { hubUrl, adminToken, proc, dataDir }
  }, cleanup)

  try {
    await use(handle)
  }
  finally {
    await cleanup()
  }
})

zeroGatewayTest.describe('SSH hosts (zero gateways)', () => {
  zeroGatewayTest('shows the unavailable callout when no SSH-capable Worker is online', async ({ page, server }) => {
    await openWorkersSidebar(page, server.adminToken)

    await page.locator('[data-testid="sidebar-connect-ssh"]:visible').first().click()
    const dialog = page.getByTestId('ssh-host-dialog')
    await expect(dialog).toBeVisible()

    const unavailable = dialog.getByTestId('ssh-host-unavailable')
    await expect(unavailable).toBeVisible()
    await expect(unavailable).toContainText('Run local Worker on this device')
    await expect(dialog.getByTestId('ssh-host-save-connect')).toHaveCount(0)
  })
})
