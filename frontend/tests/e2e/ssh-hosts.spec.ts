import type { Locator, Page } from '@playwright/test'
import type { ChildProcess } from 'node:child_process'
import type { SshFixtureHandle } from './helpers/sshFixture'
import { appendFileSync, copyFileSync, existsSync, readdirSync, readFileSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'
import { fromBinary } from '@bufbuild/protobuf'
import { test as base, expect } from '@playwright/test'
import { TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED } from '~/generated/contracts/desktop'
import { TERMINAL_DISCONNECTED } from '~/stores/tab.types'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { SshHostService } from '../../src/generated/proto/leapmux/v1/ssh_pb'
import { SshHostState } from '../../src/generated/proto/leapmux/v1/ssh_types_pb'
import { TerminalStatus } from '../../src/generated/proto/leapmux/v1/terminal_pb'
import { GetWorkerRequestSchema } from '../../src/generated/proto/leapmux/v1/worker_pb'
import { WorkerSystemService } from '../../src/generated/proto/leapmux/v1/worker_system_pb'
import { devServerTest } from './dev-server-fixtures'
import {
  deregisterWorkerViaAPI,
  getTestChannel,
  listWorkersViaAPI,
  signUpViaAPI,
  TEST_ADMIN_DISPLAY_NAME,
  TEST_ADMIN_PASSWORD,
  TEST_ADMIN_USERNAME,
} from './helpers/api'
import { cleanupOnFailure, finishCleanup, withCleanup } from './helpers/cleanup'
import { mintCLITokenForAdmin, runCLI, spawnCLILive } from './helpers/cli'
import { cssAttributeValue } from './helpers/cssAttribute'
import { installDesktopBridgeMock } from './helpers/desktopProxyMock'
import {
  startDesktopSidecarFixture,
  systemOpenSshSupportsInteractiveAuth,
} from './helpers/desktopSidecarFixture'
import { holdWorkerReplies, requests } from './helpers/holdWorkerReplies'
import { withExtraClients } from './helpers/multiClient'
import { spawnRegisteredWorker, spawnWorkerProcess, withNativeWorker } from './helpers/nativeWorker'
import { stopProcess } from './helpers/process'
import { spawnTestProcess } from './helpers/processRegistry'
import { retryUntilPass } from './helpers/retryUntilPass'
import { createTestDirectory } from './helpers/runDirectory'
import { getGlobalState, hubEndpointsFilePath, hubSpawnEnv, waitForHubStart } from './helpers/server'
import { createServerOutput } from './helpers/serverOutput'
import { buildRefreshCandidate, startSshFixture, waitForWorkerSshEnabled } from './helpers/sshFixture'
import { activeXterm, getTerminalText, typeInTerminal, waitForTerminalReady, waitForTerminalText } from './helpers/terminal'
import { installRpcListeners } from './helpers/timingFixture'
import {
  closeDraftTab,
  createEmptyWorkspace,
  expandSidebarSection,
  expectAssistantAnswer,
  expectKeyMaterialPresentation,
  expectSidebarBadgeAtRight,
  openAgentLauncher,
  openAppAs,
  openMenu,
  openTerminalLauncher,
  sendMessage,
  setWorkingDir,
  sidebarSectionHeader,
  terminalTabs,
  treeRow,
  visibleLauncher,
  waitForAgentIdle,
  waitForAgentStarted,
  waitForWorkspaceReady,
} from './helpers/ui'
import { createUserEventsHold } from './helpers/userEventsHold'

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

async function expectAlignedSubtitle(name: Locator, subtitle: Locator) {
  const left = (el: Element) => el.getBoundingClientRect().left
  expect(await subtitle.evaluate(left)).toBe(await name.evaluate(left))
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
  options: { expectHostKeyPrompt?: boolean, expectedFingerprint?: string, gatewayId?: string, transport?: string } = {},
): Promise<Locator> {
  await page.locator('[data-testid="sidebar-connect-ssh"]:visible').first().click()
  const dialog = page.getByTestId('ssh-host-dialog')
  await expect(dialog).toBeVisible()

  if (options.gatewayId) {
    await dialog.getByTestId('ssh-gateway-picker-trigger').click()
    await page.getByTestId(`ssh-gateway-option-${options.gatewayId}`).click()
  }
  // Pick the alias from ~/.ssh/config discovery.
  const configItem = dialog.getByTestId(`ssh-config-host-${alias}`)
  await expect(configItem).toBeVisible()
  await configItem.click()
  await expect(dialog.getByTestId('ssh-host-target-input')).toHaveValue(alias)
  await dialog.getByTestId('ssh-host-display-name-input').fill(displayName)
  if (options.transport) {
    await dialog.getByText('Advanced Options').click()
    await dialog.getByRole('radio', { name: options.transport }).click()
    await dialog.getByTestId('ssh-host-auto-connect').check()
  }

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

/**
 * Create a workspace on the SSH-backed Worker shown as `hostLabel`, then open
 * a terminal tab in it and wait for the remote shell.
 */
async function openTerminalOnSshWorker(page: Page, hostLabel: string, workspaceTitle: string, workingDir: string): Promise<void> {
  await createEmptyWorkspace(page, workspaceTitle)
  const wsDialog = visibleLauncher(page)
  await openMenu(wsDialog, 'worker-select-menu')
  const sshOption = wsDialog.getByTestId('worker-select-menu').getByRole('menuitemradio').filter({ hasText: hostLabel }).first()
  await sshOption.click()

  await setWorkingDir(page, workingDir)
  await selectClaudeProvider(wsDialog)
  await wsDialog.getByTestId('launch-agent').click()
  await expect(wsDialog).toBeHidden()
  await waitForWorkspaceReady(page)

  await openTerminalLauncher(page)
  const termDialog = visibleLauncher(page)
  await termDialog.getByTestId('launch-terminal').click()
  await expect(termDialog).toHaveCount(0)
  await expect(activeXterm(page)).toBeVisible()
  await waitForTerminalReady(page)
}

/** Select Claude Code in the Agent launcher. */
async function selectClaudeProvider(dialog: Locator): Promise<void> {
  const trigger = dialog.getByTestId('launcher-model-picker-trigger')
  await expect(trigger).toBeEnabled()
  const text = await trigger.textContent()
  if (text && text.includes('Claude Code'))
    return
  await trigger.click()
  await dialog.getByTestId(`agent-provider-option-${AgentProvider.CLAUDE_CODE}`).click()
  await expect(trigger).toContainText('Claude Code')
}

async function verifyOriginalShell(page: Page, id: string, prefix: string, initialize = false) {
  const tab = terminalTabs(page).and(page.locator('[aria-selected="true"]'))
  await expect(tab).toHaveAttribute('data-tab-id', id)
  await expect(tab).not.toHaveAttribute('data-terminal-status', TERMINAL_DISCONNECTED)
  await expect(page.locator('[data-terminal-id][data-active="true"]')).toHaveAttribute('data-terminal-id', id)
  await waitForTerminalReady(page)
  const marker = `${prefix}:survived_785`
  const command = `${initialize ? 'export LMX_TEST_STATE=survived_785 && ' : ''}echo "${prefix}:$LMX_TEST_STATE"`
  expect(command).not.toContain(marker)
  expect(await getTerminalText(page)).not.toContain(marker)
  await typeInTerminal(page, command)
  await waitForTerminalText(page, marker)
}

async function openReconnectFixture(page: Page, server: SshFixtureHandle, name: string) {
  const section = await openWorkersSidebar(page, server.adminToken)
  const row = await connectSshHostViaDialog(page, section, server.alias, name, { expectHostKeyPrompt: true })
  const id = await row.getAttribute('data-ssh-host-id')
  if (!id)
    throw new Error('The connected Worker row has no SSH host ID.')
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  const snapshot = async () => {
    const list = await channel.callWorker(server.workerId, SshHostService.method.listSshHosts, {})
    const host = list.hosts.find(h => h.id === id)
    if (!host?.status || !host.workerId)
      throw new Error('The test SSH host has no linked Worker.')
    return { workerId: host.workerId, generation: host.status.generation, state: host.status.state }
  }
  const initial = await snapshot()
  await openTerminalOnSshWorker(page, name, 'Reconnect workspace', server.remoteRepoDir)
  const terminalId = await terminalTabs(page).getAttribute('data-tab-id')
  if (!terminalId)
    throw new Error('Expected one terminal tab.')
  await verifyOriginalShell(page, terminalId, 'BASE', true)
  const force = async () => {
    const current = await openSshRowMenu(section, name)
    await expect(current.getByRole('menuitem', { name: 'Disconnect SSH' })).toBeVisible()
    await current.getByRole('menuitem', { name: 'Reconnect SSH' }).click()
  }
  return {
    section,
    row,
    hostId: id,
    snapshot,
    initial,
    terminalId,
    force,
  }
}

test.describe('SSH hosts (UI and CLI)', () => {
  test('reviews a manual refresh when the Hub differs and the SSH gateway uses an override', async ({ page, server }, testInfo) => {
    const section = await openWorkersSidebar(page, server.adminToken)
    const row = await connectSshHostViaDialog(page, section, server.alias, 'Refresh host', { expectHostKeyPrompt: true })
    const workerId = await row.getAttribute('data-worker-id')
    if (!workerId)
      throw new Error('The connected SSH Worker has no ID.')

    // Keep the actual gateway, override and remote Worker. Only the Hub reports a newer release.
    await page.route('**/leapmux.v1.SystemService/GetSystemInfo', async (route) => {
      const response = await route.fetch()
      const info = await response.json()
      await route.fulfill({
        response,
        json: {
          ...info,
          build: { version: '999.0.0' },
        },
      })
    })
    await page.reload()
    await expandSidebarSection(section)
    const warning = section.locator(`[data-worker-id="${cssAttributeValue(workerId)}"]:visible + [data-testid="worker-version-mismatch"]`)
    await expect(warning).toContainText('Build mismatch')
    await expect(warning.getByTestId('worker-update-ssh')).toHaveCount(0)
    await warning.getByRole('button', { name: 'Details' }).click()
    const details = page.getByTestId('worker-version-mismatch-dialog')
    await expect(details).toContainText('999.0.0')
    await details.getByTestId('review-ssh-refresh').click()
    const dialog = page.getByTestId('worker-lifecycle-dialog')
    const confirm = dialog.getByTestId('worker-lifecycle-confirm')
    await expect(dialog.getByTestId('worker-lifecycle-refresh')).toBeChecked()
    await expect(confirm).toHaveText('Refresh & Restart')
    await testInfo.attach('staged-override', { body: await dialog.screenshot({ animations: 'disabled' }), contentType: 'image/png' })
    await dialog.getByTestId('worker-lifecycle-refresh').press('Space')
    await expect(confirm).toHaveText('Restart Worker')
    await expect(dialog.getByTestId('worker-lifecycle-cancel')).toBeFocused()
    await dialog.getByTestId('worker-lifecycle-cancel').click()
    await expect(dialog).toBeHidden()
    await expect(warning).toBeVisible()
  })

  for (const transport of ['SSH bridge', 'Direct'] as const) {
    test(`reviews restart and suspends automatic startup over ${transport}`, async ({ page, server }) => {
      const replies = await holdWorkerReplies(page)
      const dir = createTestDirectory('review-gateway-')
      const binary = join(dir, 'candidate')
      copyFileSync(getGlobalState().binaryPath, binary)
      const options = {
        dataDir: join(dir, 'worker'),
        name: 'Review gateway',
        extraArgs: ['--log-level', 'debug'],
        output: createServerOutput(),
        env: {
          ...getGlobalState().agentEnv,
          LEAPMUX_SSH_CONFIG: server.sshConfigPath,
          LEAPMUX_SSH_KNOWN_HOSTS: server.knownHostsPath,
          LEAPMUX_SSH_WORKER_BINARY: binary,
        },
      }
      const registered = await spawnRegisteredWorker(server, options)
      let gateway = registered.proc
      try {
        const gatewayId = registered.workerId
        await waitForWorkerSshEnabled(server.hubUrl, server.adminToken, gatewayId)
        await page.clock.install()
        const section = await openWorkersSidebar(page, server.adminToken)
        const name = 'Reviewed remote'
        const row = await connectSshHostViaDialog(page, section, server.alias, name, {
          expectHostKeyPrompt: true,
          gatewayId,
          transport,
        })
        const workerId = (await row.getAttribute('data-worker-id'))!
        const channel = await getTestChannel(server.hubUrl, server.adminToken)
        const info = () => channel.callWorker(workerId, WorkerSystemService.method.getWorkerSystemInfo, {})
        const first = await info()
        await openTerminalOnSshWorker(page, name, 'Worker review', server.remoteRepoDir)
        const shell = (await terminalTabs(page).getAttribute('data-tab-id'))!
        await verifyOriginalShell(page, shell, 'ORIGINAL', true)
        const dialog = page.getByTestId('worker-lifecycle-dialog')
        const confirm = dialog.getByTestId('worker-lifecycle-confirm')
        const refresh = dialog.getByTestId('worker-lifecycle-refresh')
        const open = async (action = 'restart') => {
          const current = await openSshRowMenu(section, name)
          await current.getByTestId(`worker-menu-${action}`).click()
          await expect(confirm).toBeEnabled()
        }
        const stages = () => readdirSync(server.remoteHome, { recursive: true, encoding: 'utf8' }).filter(path => /(?:^|\/)\.refresh-[^/]+$/.test(path))
        await open()
        await expect(refresh).not.toBeChecked()
        await refresh.check()
        await expect(confirm).toHaveText('Refresh & Restart')
        expect(stages()).toHaveLength(1)
        await dialog.getByTestId('worker-lifecycle-cancel').click()
        await expect.poll(stages).toHaveLength(0)
        await verifyOriginalShell(page, shell, 'CANCELLED')

        const expiryMark = options.output.mark()
        await open()
        await refresh.check()
        await expect(confirm).toBeEnabled()
        await expect.poll(stages).toHaveLength(1)
        await page.clock.fastForward(60001)
        await expect(dialog).toContainText('The 60-second review expired')
        await expect(confirm).toHaveCount(0)
        await expect.poll(stages).toHaveLength(0)
        expect(requests(options.output, expiryMark, 'ApplySshWorkerLifecycle')).toHaveLength(0)
        expect((await info()).attemptId).toBe(first.attemptId)
        await dialog.getByTestId('worker-lifecycle-cancel').click()

        await open()
        await confirm.click()
        await retryUntilPass(async () => {
          const current = await info().catch(() => undefined)
          const inventory = await channel.callWorker(gatewayId, SshHostService.method.listSshHosts, {})
          const status = inventory.hosts.find(h => h.workerId === workerId)?.status
          expect({
            connected: status?.state === SshHostState.CONNECTED,
            fresh: !!current?.attemptId && current.attemptId !== first.attemptId,
            correlated: !!current?.restartOperationId,
            error: status?.errorCode,
          }).toEqual({
            connected: true,
            fresh: true,
            correlated: true,
            error: 0,
          })
        })
        await expect(dialog).toContainText('Worker restarted.')
        const second = await info()
        expect(second.attemptId).not.toBe(first.attemptId)
        expect(second.restartOperationId).toBeTruthy()
        await dialog.getByRole('button', { name: 'Done' }).click()
        await expect(terminalTabs(page)).toHaveAttribute('data-terminal-status', String(TerminalStatus.EXITED))
        const hostId = (await row.getAttribute('data-ssh-host-id'))!
        await open()
        const previous = await channel.callWorker(gatewayId, SshHostService.method.listSshHosts, {})
        const generation = previous.hosts.find(host => host.id === hostId)!.status!.generation
        const reconnected = await channel.callWorker(gatewayId, SshHostService.method.connectSshHost, {
          id: hostId,
          forceReconnect: true,
          options: { waitBootstrapped: true },
        })
        expect(reconnected.host!.status!.generation).toBeGreaterThan(generation)
        await expect.poll(async () => (await info().catch(() => undefined))?.attemptId).toBe(second.attemptId)
        await expect(row.locator('[data-status="connected"]')).toBeVisible()
        if (await confirm.isVisible())
          await confirm.click()
        await expect(dialog.getByRole('button', { name: 'Check Again' })).toBeVisible()
        expect((await info()).attemptId).toBe(second.attemptId)
        await dialog.getByTestId('worker-lifecycle-cancel').click()

        copyFileSync('/usr/bin/false', binary)
        await open()
        await refresh.check()
        await expect(dialog.getByRole('button', { name: 'Check Again' })).toBeVisible()
        await expect(confirm).toHaveCount(0)
        await dialog.getByTestId('worker-lifecycle-cancel').click()
        await expect.poll(stages).toHaveLength(0)
        expect((await info()).attemptId).toBe(second.attemptId)

        rmSync(binary)
        buildRefreshCandidate(binary, 'dev')
        await open()
        await refresh.check()
        await expect(dialog).toContainText('build order is unknown')
        await dialog.getByTestId('worker-lifecycle-cancel').click()
        await expect.poll(stages).toHaveLength(0)
        buildRefreshCandidate(binary, '0.0.0')
        await open()
        await refresh.check()
        await expect(confirm).toHaveText('Downgrade & Restart')
        // No second transfer can succeed after the source disappears.
        rmSync(binary)
        await installRpcListeners(page)
        await replies.holdOnSubmit('ApplySshWorkerLifecycle')
        const mark = options.output.mark()
        await confirm.click()
        const submissions = () => requests(options.output, mark, 'ApplySshWorkerLifecycle')
        await expect.poll(submissions).toHaveLength(1)
        const selected = submissions()[0]!
        await expect.poll(() => replies.hasHeldReply(selected.channel)).toBe(true)
        await replies.disconnect(selected)
        await expect(dialog).toContainText('Worker restarted.')
        expect(submissions()).toHaveLength(1)
        const older = await info()
        expect(older.attemptId).not.toBe(second.attemptId)
        expect(older.build?.version).toBe('0.0.0')
        await dialog.getByRole('button', { name: 'Done' }).click()
        await open('stop')
        await expect(dialog).toContainText('Automatic starts pause')
        await confirm.click()
        await expect(dialog).toContainText('Worker stopped.')
        await dialog.getByRole('button', { name: 'Done' }).click()
        const stoppedInventory = await channel.callWorker(gatewayId, SshHostService.method.listSshHosts, {})
        const stoppedStatus = stoppedInventory.hosts.find(host => host.id === hostId)?.status
        expect(stoppedStatus?.runtimeId).toBeTruthy()
        const runtimeRecords = readdirSync(server.remoteHome, { recursive: true, encoding: 'utf8' })
          .filter(path => path.endsWith('/lifecycle/runtime.yaml'))
        expect(runtimeRecords).toHaveLength(1)
        const runtimeRecordPath = join(server.remoteHome, runtimeRecords[0]!)
        const stoppedRuntime = readFileSync(runtimeRecordPath, 'utf8')
        expect(stoppedRuntime).toContain(older.attemptId)
        await stopProcess(gateway)
        gateway = await spawnWorkerProcess({ ...options, hubUrl: server.hubUrl })
        await waitForWorkerSshEnabled(server.hubUrl, server.adminToken, gatewayId)
        await expect.poll(async () => {
          const inventory = await channel.callWorker(gatewayId, SshHostService.method.listSshHosts, {}).catch(() => undefined)
          const host = inventory?.hosts.find(host => host.id === hostId)
          const status = host?.status
          return {
            autoConnect: host?.config?.autoConnect,
            fresh: !!status?.runtimeId && status.runtimeId !== stoppedStatus?.runtimeId && status.generation > 0n,
            state: status?.state,
            reason: status?.errorMessage,
            reconnectAttempt: status?.reconnectAttempt,
            nextRetryAtMs: status?.nextRetryAtMs,
          }
        }).toEqual({
          autoConnect: true,
          fresh: true,
          state: SshHostState.DISCONNECTED,
          reason: expect.stringContaining('automatic starts are paused'),
          reconnectAttempt: 0,
          nextRetryAtMs: 0n,
        })
        await retryUntilPass(async () => {
          const workers = await listWorkersViaAPI(server.hubUrl, server.adminToken)
          expect(workers.find(worker => worker.id === workerId)?.online).toBe(false)
        })
        await page.reload()
        await expandSidebarSection(section)
        const paused = await openSshRowMenu(section, name)
        await expect(paused.locator('[data-status="disconnected"]')).toBeVisible()
        expect(readFileSync(runtimeRecordPath, 'utf8')).toBe(stoppedRuntime)
        await paused.getByTestId('worker-menu-connect-ssh').click()
        // The build mismatch replaces the green dot for the older release.
        await expect.poll(async () => {
          const recovered = await info().catch(() => undefined)
          return { fresh: !!recovered?.attemptId && recovered.attemptId !== older.attemptId, version: recovered?.build?.version }
        }).toEqual({ fresh: true, version: '0.0.0' })
        await expect(row).toHaveAttribute('data-worker-id', workerId)
        await expect(row.getByRole('img', { name: 'Build mismatch' })).toBeVisible()
        copyFileSync(getGlobalState().binaryPath, binary)
        await open()
        await server.rotateHostKey()
        const recoveryMark = options.output.mark()
        const beforeRecovery = await info()
        // The key refusal removes the checkbox before check() can verify its state.
        await refresh.click()
        const verify = dialog.getByRole('button', { name: 'Verify Key' })
        await expect(verify).toBeVisible()
        await expect(confirm).toHaveCount(0)
        await verify.click()
        const keyDialog = page.getByTestId('ssh-host-key-dialog')
        await expect(keyDialog.getByTestId('ssh-host-key-changed-warning')).toBeVisible()
        await expect(dialog).toHaveCount(0)
        await keyDialog.getByTestId('ssh-host-key-close').click()
        await expect(keyDialog).toHaveCount(0)
        await expect(dialog).toHaveCount(0)
        expect(requests(options.output, recoveryMark, 'ApplySshWorkerLifecycle')).toHaveLength(0)
        expect((await info()).attemptId).toBe(beforeRecovery.attemptId)
      }
      finally {
        replies.release()
        await stopProcess(gateway)
        await deregisterWorkerViaAPI(server.hubUrl, server.adminToken, registered.workerId)
        rmSync(dir, { recursive: true, force: true })
      }
    })
  }

  test('reconnects a live and disconnected SSH host without replacing the shell', async ({ page, server }, testInfo) => {
    const name = 'Build box with a long name on a remote network'
    const userEvents = await createUserEventsHold(page)
    const { section, row, hostId, snapshot, initial, terminalId, force } = await openReconnectFixture(page, server, name)
    await force()
    const waitForRecovery = async (previous: bigint) => {
      const generation = await retryUntilPass(async () => {
        const current = await snapshot()
        expect(current.workerId).toBe(initial.workerId)
        expect(current.generation).toBeGreaterThan(previous)
        expect(current.state).toBe(SshHostState.CONNECTED)
        return current.generation
      })
      await expect(row.locator('[data-status="connected"]')).toBeVisible()
      return generation
    }
    const healthyGeneration = await waitForRecovery(initial.generation)
    await verifyOriginalShell(page, terminalId, 'HEALTHY')
    await openSshRowMenu(section, name)
    await page.keyboard.press('Escape')
    await expect(row.getByRole('menuitem', { name: 'Disconnect SSH' })).toBeHidden()
    await openSshRowMenu(section, name)
    await row.getByRole('menuitem', { name: 'Disconnect SSH' }).click()
    const retry = section.getByRole('button', { name: `Reconnect for ${name}`, exact: true })
    const disconnected = section.getByText('SSH disconnected', { exact: true })
    await expect(disconnected).toBeVisible()
    await expectAlignedSubtitle(row.getByTestId('worker-name'), disconnected)
    await expect(row.locator('[data-status="disconnected"]')).toBeVisible()
    await expect(retry).toBeVisible()
    expect(await section.getByTestId('worker-list').evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
    await testInfo.attach('disconnected-ssh', { body: await section.screenshot(), contentType: 'image/png' })
    await row.locator('button[aria-expanded]').focus()
    await page.keyboard.press('Tab')
    await expect(retry).toBeFocused()
    await page.keyboard.press('Space')
    await waitForRecovery(healthyGeneration)
    await expect(row.locator('button[aria-expanded]')).toBeFocused()
    await verifyOriginalShell(page, terminalId, 'RESUMED')

    // The gateway can clear the SSH link before the Hub removes the Worker
    // from the list. Deliver those updates in that order.
    const worker = section.locator(`[data-worker-id="${cssAttributeValue(initial.workerId)}"]:visible`)
    const saved = section.locator(`[data-testid="ssh-host-row"][data-ssh-host-id="${cssAttributeValue(hostId)}"]:visible`)
    userEvents.hold()
    try {
      await expect(worker).toHaveAttribute('data-ssh-host-id', hostId)
      const trigger = worker.locator('button[aria-expanded]')
      await trigger.focus()
      await expect(trigger).toBeFocused()
      await deregisterWorkerViaAPI(server.hubUrl, server.adminToken, initial.workerId)
      await expect(saved).toBeVisible()
      await expect(worker).toBeVisible()
    }
    finally {
      userEvents.release()
    }
    await expect(worker).toHaveCount(0)
    await expect(saved.locator('button[aria-expanded]')).toBeFocused()
  })

  test('wraps a long SSH retry error without clipping the action in the narrow sidebar', async ({ page, server }, testInfo) => {
    const alias = 'unreachable-build-box'
    const name = 'Unreachable build box'
    const missingProxy = '/leapmux-e2e/missing-proxy-command-for-a-remote-build-worker-behind-an-ssh-gateway'
    expect(existsSync(missingProxy)).toBe(false)
    appendFileSync(server.sshConfigPath, [
      '',
      `Host ${alias}`,
      '  HostName 127.0.0.1',
      `  ProxyCommand exec ${missingProxy}`,
      '',
    ].join('\n'))

    const section = await openWorkersSidebar(page, server.adminToken)
    const channel = await getTestChannel(server.hubUrl, server.adminToken)
    const { host } = await channel.callWorker(server.workerId, SshHostService.method.createSshHost, {
      config: { target: alias, displayName: name },
    })
    if (!host?.id)
      throw new Error('The unreachable SSH host was not saved.')
    const row = await openSshRowMenu(section, name)
    await row.getByRole('menuitem', { name: 'Reconnect SSH', exact: true }).click()

    const retryByRole = page.getByRole('button', { name: `Retry Now for ${name}`, exact: true })
    const subtitle = section.getByTestId('ssh-host-subtitle').filter({ has: retryByRole })
    const retry = subtitle.locator('button:visible').and(retryByRole)
    const stage = subtitle.getByTestId('ssh-host-stage')
    await expect(stage).toContainText(missingProxy)
    await expect(retry).toHaveText('Retry Now')
    await retry.scrollIntoViewIfNeeded()
    await expect(retry).toBeInViewport({ ratio: 1 })
    const list = section.getByTestId('worker-list')
    const listSize = await list.evaluate(el => ({ available: el.clientWidth, content: el.scrollWidth }))
    expect(listSize.available).toBeLessThanOrEqual(250)
    expect(listSize.content).toBe(listSize.available)
    const layout = await stage.evaluate((text) => {
      const subtitle = text.parentElement!
      const button = subtitle.querySelector('button')!
      const range = document.createRange()
      range.selectNodeContents(text)
      const lines = new Set(Array.from(range.getClientRects(), rect => rect.top))
      const end = subtitle.getBoundingClientRect().right
      return {
        lines: lines.size,
        textFits: text.scrollWidth === text.clientWidth,
        buttonFits: button.scrollWidth === button.clientWidth && button.getBoundingClientRect().right <= end,
      }
    })
    expect(layout.lines).toBeGreaterThan(1)
    expect(layout.textFits).toBe(true)
    expect(layout.buttonFits).toBe(true)
    await expectAlignedSubtitle(row.getByTestId('ssh-host-name'), stage)
    await testInfo.attach('long-ssh-retry-error', { body: await subtitle.screenshot(), contentType: 'image/png' })

    const readHost = async () => {
      const { hosts } = await channel.callWorker(server.workerId, SshHostService.method.listSshHosts, {})
      return hosts.find(entry => entry.id === host.id)
    }
    const before = (await readHost())?.status
    expect(before?.state).toBe(SshHostState.ERROR)
    if (!before)
      throw new Error('The unreachable SSH host has no connection status.')
    await retry.focus()
    await page.keyboard.press('Enter')
    await retryUntilPass(async () => {
      const after = (await readHost())?.status
      expect(after?.state).toBe(SshHostState.ERROR)
      expect(after?.generation).toBeGreaterThan(before.generation)
    })
  })

  test('asks before resetting only a disposable SSH registration and rechecks before sending', async ({ page, server }, testInfo) => {
    const name = 'Disposable SSH host'
    const { snapshot, initial, terminalId, force } = await openReconnectFixture(page, server, name)
    let checks = 0
    await page.route('**/leapmux.v1.WorkerManagementService/GetWorker', async (route) => {
      const request = route.request()
      const id = request.headers()['content-type']?.includes('proto')
        ? fromBinary(GetWorkerRequestSchema, request.postDataBuffer()!).workerId
        : request.postDataJSON().workerId
      if (id !== initial.workerId)
        return route.continue()
      checks++
      await route.fulfill({
        status: 404,
        contentType: 'application/json',
        json: { code: 'not_found', message: 'Missing test registration' },
      })
    })
    const dialog = page.getByRole('dialog', { name: 'Reset SSH Worker registration?', exact: true })
    const review = async () => {
      await force()
      await expect(dialog).toBeVisible()
      await expect(dialog).toContainText(name)
      await expect(dialog).toContainText('ends its running agents and shells')
      await expect(dialog).toContainText('may stay stopped')
      const reset = dialog.getByRole('button', { name: 'Reset Registration', exact: true })
      await reset.focus()
      await page.keyboard.down('Enter')
      await page.keyboard.down('Enter')
      await page.keyboard.up('Enter')
      await expect(dialog.getByRole('button', { name: 'Confirm?', exact: true })).toBeVisible()
    }
    await review()
    await testInfo.attach('registration-warning', { body: await dialog.screenshot(), contentType: 'image/png' })
    await dialog.getByRole('button', { name: 'Cancel', exact: true }).click()
    await expect(dialog).toBeHidden()
    expect(checks).toBe(1)
    const canceled = await snapshot()
    expect(canceled.workerId).toBe(initial.workerId)
    expect(canceled.generation).toBe(initial.generation + 1n)
    await verifyOriginalShell(page, terminalId, 'CANCELED')
    await review()
    const confirmed = await snapshot()
    expect(confirmed.generation).toBe(canceled.generation + 1n)
    await dialog.getByRole('button', { name: 'Confirm?', exact: true }).click()
    await expect(dialog).toBeHidden()
    const next = await retryUntilPass(async () => {
      const current = await snapshot()
      expect(current.workerId).not.toBe(initial.workerId)
      expect(current.state).toBe(SshHostState.CONNECTED)
      return current
    })
    expect(next.generation).toBe(confirmed.generation + 1n)
    expect(checks).toBe(3)
    await retryUntilPass(async () => {
      const workers = await listWorkersViaAPI(server.hubUrl, server.adminToken)
      expect(workers.find(w => w.id === next.workerId)?.online).toBe(true)
    })
    await expect(page.locator(`[data-worker-id="${cssAttributeValue(next.workerId)}"]:visible [data-status="connected"]`)).toBeVisible()
  })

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

    // Display name starts empty with the neutral placeholder and generates a random name on demand.
    const displayNameInput = dialog.getByTestId('ssh-host-display-name-input')
    await expect(displayNameInput).toHaveValue('')
    await expect(displayNameInput).toHaveAttribute('placeholder', 'My remote host')
    await dialog.getByTestId('ssh-host-display-name-regenerate').click()
    await expect(displayNameInput).not.toHaveValue('')
    await displayNameInput.fill('GPU Box')

    // Expanding Advanced options scrolls inside form > section while keeping the footer pinned.
    await dialog.getByTestId('ssh-host-advanced-toggle').click()
    await expect(dialog.getByTestId('ssh-host-advanced-panel')).toBeVisible()
    const scrollMetrics = await dialog.locator('form > section').evaluate((el) => {
      el.scrollTop = el.scrollHeight
      return {
        scrollHeight: el.scrollHeight,
        clientHeight: el.clientHeight,
        scrollTop: el.scrollTop,
      }
    })
    expect(scrollMetrics.scrollHeight).toBeGreaterThan(scrollMetrics.clientHeight)
    expect(scrollMetrics.scrollTop).toBeGreaterThan(0)
    await expect(dialog.getByTestId('ssh-host-forward-agent')).toBeInViewport()
    await expect(dialog.getByTestId('ssh-host-save-connect')).toBeInViewport()
    await dialog.getByTestId('ssh-host-advanced-toggle').click()

    // Test connection first: unknown host key opens SshHostKeyDialog in TOFU mode.
    await dialog.getByTestId('ssh-host-test-button').click()
    const keyDialog = page.getByTestId('ssh-host-key-dialog')
    await expect(keyDialog).toBeVisible()
    await expect(keyDialog.getByTestId('ssh-host-key-fingerprint')).toHaveText(server.hostKeyFingerprint)
    await expectKeyMaterialPresentation(keyDialog.getByTestId('ssh-host-key-fingerprint'), server.hostKeyFingerprint)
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
    await expectSidebarBadgeAtRight(connectedRow, connectedRow.getByTestId('worker-ssh-badge'), connectedRow.locator('[data-dropdown-trigger]').first())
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

  test('opens Connect SSH Host from the Register Worker dialog and edits display name via context menu', async ({ page, server }) => {
    const workersSection = await openWorkersSidebar(page, server.adminToken)

    // Open Register Worker dialog and follow the SSH shortcut link.
    await page.locator('[data-testid="sidebar-register-worker"]:visible').first().click()
    const regDialog = page.getByRole('dialog', { name: 'Register Worker' })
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

    // Save a second SSH host without connecting so WorkerSelector renders Saved SSH Hosts.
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

    // Create an empty workspace and inspect the launcher’s Worker selector.
    await createEmptyWorkspace(page, 'SSH Remote Workspace')
    const wsDialog = visibleLauncher(page)
    await openMenu(wsDialog, 'worker-select-menu')
    const menu = wsDialog.getByTestId('worker-select-menu')
    await expect(menu).toContainText('SSH Primary')
    await expect(menu).toContainText('Saved SSH Hosts')
    await expect(menu).toContainText('SSH Staging')
    await expect(menu).toContainText('+ Connect SSH Host…')

    // Click the offline Saved SSH Hosts entry to connect inline and auto-select it.
    await menu.getByTestId(
      `loading-menu-option-__ssh_connect__:${encodeURIComponent(server.workerId)}:${encodeURIComponent(stagingHostId!)}`,
    ).first().click()
    await expect(wsDialog.getByTestId('worker-select-menu-trigger')).toContainText('SSH Staging')

    // Open an agent in the remote Git repository on the connected SSH Worker.
    await setWorkingDir(page, server.remoteRepoDir)
    await selectClaudeProvider(wsDialog)
    await wsDialog.getByTestId('launch-agent').click()
    await expect(wsDialog).toBeHidden()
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
    await page.getByTestId('files-filter-changes').click()
    await expect(treeRow(page, 'notes.txt', { exact: true })).toBeVisible()

    // 3. The Agent launcher also lists the SSH Workers.
    await openAgentLauncher(page)
    const agentDialog = visibleLauncher(page)
    await expect(agentDialog.getByTestId('worker-select-menu-trigger')).toContainText('SSH Staging')
    await closeDraftTab(page)
    await expect(agentDialog).toHaveCount(0)

    // 4. The Terminal launcher opens an interactive PTY on the SSH Worker.
    await openTerminalLauncher(page)
    const termDialog = visibleLauncher(page)
    await expect(termDialog.getByTestId('worker-select-menu-trigger')).toContainText('SSH Staging')
    await termDialog.getByTestId('launch-terminal').click()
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
    await openTerminalOnSshWorker(page, 'GPU Resilient', 'SSH Survival Workspace', server.remoteRepoDir)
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

    // Remove the SSH host via the confirmation dialog. With the server host key
    // rotated (and ControlMaster retired), stopping the remote daemon over SSH
    // must refuse rather than bypass host-key verification; unchecking
    // stop-remote-worker then removes the host and deregisters its Worker cleanly.
    await openSshRowMenu(workersSection, 'GPU Resilient')
    await page.getByTestId('worker-menu-remove-ssh').click()
    const removeDialog = page.getByTestId('remove-ssh-host-dialog')
    await expect(removeDialog).toBeVisible()
    await expect(removeDialog.getByTestId('remove-ssh-deregister-worker')).toBeChecked()
    await removeDialog.getByTestId('remove-ssh-stop-remote-worker').check()
    const confirmRemove = removeDialog.getByTestId('confirm-remove-ssh-host')
    await confirmRemove.click() // arm danger ConfirmButton
    await confirmRemove.click() // attempt removal with rotated host key
    await expect(removeDialog.getByRole('alert')).toContainText(/Host key verification failed|REMOTE HOST IDENTIFICATION HAS CHANGED/i)

    await removeDialog.getByTestId('remove-ssh-stop-remote-worker').uncheck()
    await confirmRemove.click() // arm danger ConfirmButton
    await confirmRemove.click() // confirm removal
    await expect(removeDialog).toHaveCount(0)

    await expect(workersSection.locator('[data-ssh-host-id]:visible').filter({ hasText: 'GPU Resilient' })).toHaveCount(0)
  })

  test('reconnects a host with StrictHostKeyChecking no after its host key rotates, with no host key warning', async ({ page, server }) => {
    // OpenSSH uses the first value that it reads for each option, and the
    // fixture's block for this alias sets none of these, so a second block for
    // the same alias supplies them. With password and keyboard-interactive
    // authentication off, OpenSSH prints its changed-key warning and no notice
    // after it.
    appendFileSync(server.sshConfigPath, [
      '',
      `Host ${server.alias}`,
      '  StrictHostKeyChecking no',
      '  PasswordAuthentication no',
      '  KbdInteractiveAuthentication no',
      '',
    ].join('\n'))
    const workersSection = await openWorkersSidebar(page, server.adminToken)

    // StrictHostKeyChecking no records the first key without a prompt.
    const row = await connectSshHostViaDialog(page, workersSection, server.alias, 'GPU Lenient')
    expect(readFileSync(server.knownHostsPath, 'utf8')).toContain('ssh-ed25519')

    // A remote shell proves that the reconnected Worker works, not only that
    // OpenSSH connected.
    await openTerminalOnSshWorker(page, 'GPU Lenient', 'SSH Lenient Workspace', server.remoteRepoDir)

    await openSshRowMenu(workersSection, 'GPU Lenient')
    await page.getByTestId('worker-menu-disconnect-ssh').click()
    await expect(row.locator('[data-status="disconnected"]')).toBeVisible()

    // The recorded known_hosts entry no longer matches the server's key.
    const rotatedFingerprint = await server.rotateHostKey()
    expect(rotatedFingerprint).not.toBe(server.hostKeyFingerprint)

    await openSshRowMenu(workersSection, 'GPU Lenient')
    await page.getByTestId('worker-menu-connect-ssh').click()
    await expect(row.locator('[data-status="connected"]')).toBeVisible()
    await expect(terminalTabs(page)).not.toHaveAttribute('data-terminal-status', TERMINAL_DISCONNECTED)
    await waitForTerminalReady(page)
    await typeInTerminal(page, 'echo "LENIENT_$((6 * 7))"')
    await waitForTerminalText(page, 'LENIENT_42')

    await expect(row.locator('[data-status="warning"]')).toHaveCount(0)
    await expect(workersSection.getByText('Host key changed')).toHaveCount(0)
    await expect(page.getByTestId('ssh-host-key-dialog')).toHaveCount(0)
  })

  test('shows a reconnected SSH Worker as connected with no tab open on it', async ({ page, server }) => {
    const workersSection = await openWorkersSidebar(page, server.adminToken)
    const row = await connectSshHostViaDialog(page, workersSection, server.alias, 'GPU Idle', {
      expectHostKeyPrompt: true,
      expectedFingerprint: server.hostKeyFingerprint,
    })

    await openSshRowMenu(workersSection, 'GPU Idle')
    await page.getByTestId('worker-menu-disconnect-ssh').click()
    await expect(row.locator('[data-status="disconnected"]')).toBeVisible()

    // No tab uses the Worker, so the browser opens no channel to it. The dot
    // still follows the Worker's presence on the Hub.
    await openSshRowMenu(workersSection, 'GPU Idle')
    await page.getByTestId('worker-menu-connect-ssh').click()
    await expect(row.locator('[data-status="connected"]')).toBeVisible()
  })

  test('exercises all 11 leapmux ssh CLI leaf commands and global --ssh / --worker ssh: selectors', async ({ server }) => {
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

      // 9. ssh update (restart + binary refresh, keeping the linked Worker ID)
      const updated = await runCLI(cli, ['ssh', 'update', server.alias], { env: sshEnv }) as {
        id: string
        state: string
        worker_id: string
      }
      expect(updated.id).toBe(connected.id)
      expect(updated.state).toBe('connected')
      expect(updated.worker_id).toBe(connected.worker_id)

      // 10. ssh bridge (short-lived foreground bridge smoke test against secondary alias)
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

      // 11. ssh remove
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

  for (const state of ['connected', 'disconnected'] as const) {
    test(`keeps the SSH Worker name across gateway loss and reload when initially ${state}`, async ({ browser, page, server }) => {
      const { agentEnv, binaryPath } = getGlobalState()
      await withNativeWorker({ ...server, agentEnv }, {
        workerName: 'Build gateway',
        dataDirPrefix: 'ssh-name-gateway',
        env: {
          LEAPMUX_SSH_CONFIG: server.sshConfigPath,
          LEAPMUX_SSH_KNOWN_HOSTS: server.knownHostsPath,
          LEAPMUX_SSH_WORKER_BINARY: binaryPath,
        },
      }, async ({ workerId: gatewayId }, stopGateway) => {
        await waitForWorkerSshEnabled(server.hubUrl, server.adminToken, gatewayId)
        const section = await openWorkersSidebar(page, server.adminToken)
        const name = 'Remote build box'
        const connected = await connectSshHostViaDialog(page, section, server.alias, name, {
          gatewayId,
          expectHostKeyPrompt: true,
          transport: 'SSH bridge',
        })
        const id = (await connected.getAttribute('data-worker-id'))!
        const row = (workers: Locator) => workers.locator(`[data-testid="worker-row"][data-worker-id="${cssAttributeValue(id)}"]:visible`)
        if (state === 'disconnected') {
          // The second client can learn the name only from the gateway's saved host.
          await openSshRowMenu(section, name)
          await connected.getByTestId('worker-menu-disconnect-ssh').click()
          await expect(row(section).locator('[data-status="disconnected"]')).toBeVisible()
          await retryUntilPass(async () => {
            const workers = await listWorkersViaAPI(server.hubUrl, server.adminToken)
            expect(workers.find(worker => worker.id === id)?.online).toBe(false)
          })
        }

        await withExtraClients(browser, server, 1, async ([other]) => {
          const second = await openWorkersSidebar(other, server.adminToken)
          await expect(row(second).getByTestId('worker-ssh-badge')).toBeVisible()
          await expect(row(second).getByTestId('worker-name')).toHaveText(name)
          await stopGateway()
          for (const workers of [section, second]) {
            await expect(row(workers).locator('[data-status="disconnected"]')).toBeVisible()
            await expect(row(workers).getByTestId('worker-ssh-badge')).toHaveCount(0)
            await expect(row(workers).getByTestId('worker-name')).toHaveText(name)
          }
          await other.reload()
          await expandSidebarSection(second)
          await expect(row(second).getByTestId('worker-name')).toHaveText(name)
        })
      })
    })
  }

  test('switches SSH gateways via DropdownMenu, re-discovers config hosts, and labels rows via gateway', async ({ page, server }, testInfo) => {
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
      const primaryName = workersSection
        .locator(`[data-testid="worker-row"][data-worker-id="${cssAttributeValue(server.workerId)}"]:visible`)
        .getByTestId('worker-name')
      // The row shows an em dash until the primary gateway reports its name.
      await expect(primaryName).toHaveText(/[^\s—]/)
      const primaryWorkerName = (await primaryName.textContent())?.trim() ?? ''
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
      const gateway = workersSection.getByTestId('ssh-host-gateway').first()
      await expect(gateway).toHaveText('via Second Gateway')
      await expectAlignedSubtitle(savedRow.getByTestId('ssh-host-name'), gateway.getByText('via Second Gateway'))
      await gateway.scrollIntoViewIfNeeded()
      await testInfo.attach('worker-subtitles', {
        body: await workersSection.screenshot({ animations: 'disabled' }),
        contentType: 'image/png',
      })

      // 2. WorkerContextMenu displays `Gateway: Second Gateway`.
      await openSshRowMenu(workersSection, 'Second GW Host')
      const gatewayInfoItem = page.getByRole('menuitem').filter({ hasText: 'Gateway:' }).first()
      await expect(gatewayInfoItem).toBeVisible()
      await expect(gatewayInfoItem).toContainText('Second Gateway')
      await page.keyboard.press('Escape')

      // 3. WorkerSelector displays `Second GW Host · via Second Gateway`.
      await createEmptyWorkspace(page)
      const wsDialog = visibleLauncher(page)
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
    const { hubUrl } = await waitForHubStart(hubEndpointsFilePath(dataDir), proc)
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
  zeroGatewayTest('shows tailored browser setup, swaps to Register Worker, and shrinks New Workspace when zero workers are online', async ({ page, server }) => {
    await openWorkersSidebar(page, server.adminToken)

    // Empty Workers sidebar offers labeled dialog-opening actions.
    await expect(page.locator('[data-testid="worker-empty-register"]:visible').first()).toBeVisible()
    await expect(page.locator('[data-testid="worker-empty-connect-ssh"]:visible').first()).toBeVisible()

    await page.locator('[data-testid="sidebar-connect-ssh"]:visible').first().click()
    const dialog = page.getByTestId('ssh-host-dialog')
    await expect(dialog).toBeVisible()

    const unavailable = dialog.getByTestId('ssh-host-unavailable')
    await expect(unavailable).toBeVisible()
    await expect(unavailable).toContainText('Browsers cannot run ssh directly')
    await expect(unavailable).toContainText('Register an SSH-capable Worker')
    await expect(dialog.getByTestId('ssh-host-save-connect')).toHaveCount(0)
    await expect(dialog.getByTestId('ssh-cli-instructions')).toHaveCount(0)

    // Expand CLI bridge disclosure and verify copyable auth + bridge commands.
    await dialog.getByTestId('ssh-cli-disclosure').click()
    await expect(dialog.getByTestId('ssh-cli-auth-command')).toContainText('leapmux auth login --hub')
    await expect(dialog.getByTestId('ssh-cli-bridge-command')).toContainText('leapmux ssh bridge <host>')

    // Clicking "Register a Worker…" swaps cleanly to Register Worker (single modal).
    await dialog.getByTestId('worker-setup-register-worker').click()
    await expect(dialog).toHaveCount(0)
    const registerDialog = page.locator('dialog[aria-label="Register Worker"]')
    await expect(registerDialog).toBeVisible()
    await expect(registerDialog.getByTestId('registration-command')).toBeVisible()
    await expect(registerDialog.getByTestId('register-worker-connect-ssh')).toHaveCount(0)
    await registerDialog.getByRole('button', { name: 'Cancel' }).click()
    await expect(registerDialog).toHaveCount(0)

    // The inline launcher keeps Worker setup compact when no Workers are online.
    await createEmptyWorkspace(page)
    const workspaceDialog = visibleLauncher(page).getByTestId('worker-launch-panel')
    await expect(workspaceDialog.getByTestId('worker-setup-panel')).toBeVisible()
    await expect(workspaceDialog.getByRole('button', { name: 'Create' })).toHaveCount(0)
    const wsBox = await workspaceDialog.boundingBox()
    expect(wsBox).not.toBeNull()
    expect(wsBox!.height).toBeLessThan(550)
    expect(wsBox!.width).toBeLessThanOrEqual(700)
  })

  zeroGatewayTest('offers inline local Worker activation in Desktop Distributed mode across SSH, Register, and New Workspace dialogs', async ({ page, server }) => {
    await installDesktopBridgeMock(page)
    await page.addInitScript(({ localWorkerEvent }) => {
      const win = window as unknown as {
        __TAURI_INVOKE__: (cmd: string, args?: Record<string, unknown>) => Promise<unknown>
        __TAURI_INTERNALS__: { emitEvent: (event: string, payload: unknown) => void }
        __desktopZeroWorkerHarness: { setEnabledCalls: boolean[] }
      }
      let status = {
        enabled: false,
        state: 'disabled',
        workerId: '',
        errorMessage: '',
        instanceId: '',
        resetEpoch: 1,
        refuseWorkerCalls: false,
      }
      const harness = { setEnabledCalls: [] as boolean[] }
      win.__desktopZeroWorkerHarness = harness

      win.__TAURI_INVOKE__ = (cmd, args) => {
        switch (cmd) {
          case 'get_runtime_state':
            return Promise.resolve({
              shellMode: 'distributed',
              connected: true,
              hubUrl: window.location.origin,
              localWorkerRunning: status.state === 'starting' || status.state === 'connected',
              localWorkerId: status.workerId,
              capabilities: {
                mode: 'tauri-desktop-distributed',
                tunnels: true,
                localWorker: true,
                appControl: true,
                windowControl: true,
                systemPermissions: true,
                localSolo: false,
                sshInteractiveAuth: true,
                seeThroughWindow: false,
              },
            })
          case 'get_startup_info':
            return Promise.resolve({
              config: {
                mode: 'distributed',
                hub_url: window.location.origin,
                window_width: 1280,
                window_height: 800,
                window_mode: 'normal',
              },
              build_info: {
                version: '0.0.0-e2e',
                commit_hash: 'e2e',
                commit_time: '2026-01-01T00:00:00Z',
                build_time: '2026-01-01T00:00:00Z',
                branch: 'main',
              },
              launch_visibility: 'normal',
            })
          case 'get_local_worker_status':
          case 'reconcile_local_worker':
            return Promise.resolve({ ...status })
          case 'set_local_worker_enabled': {
            const enabled = args?.enabled === true
            harness.setEnabledCalls.push(enabled)
            status = enabled
              ? {
                  enabled: true,
                  state: 'starting',
                  workerId: '',
                  errorMessage: '',
                  instanceId: '',
                  resetEpoch: 1,
                  refuseWorkerCalls: false,
                }
              : {
                  enabled: false,
                  state: 'disabled',
                  workerId: '',
                  errorMessage: '',
                  instanceId: '',
                  resetEpoch: 1,
                  refuseWorkerCalls: false,
                }
            win.__TAURI_INTERNALS__.emitEvent(localWorkerEvent, { ...status })
            return Promise.resolve({ ...status })
          }
          case 'check_full_disk_access':
            return Promise.resolve(true)
          case 'list_tunnels':
            return Promise.resolve({ tunnels: [], channelEpoch: 'epoch-1' })
          case 'list_external_apps':
            return Promise.resolve([])
          case 'reset_tunnels':
          case 'set_desktop_behavior':
          case 'save_window_geometry':
            return Promise.resolve()
          default:
            return Promise.reject(new Error(`unhandled Tauri invoke: ${cmd}`))
        }
      }
    }, { localWorkerEvent: TAURI_EVENT_LOCAL_WORKER_STATUS_CHANGED })

    await openWorkersSidebar(page, server.adminToken)

    // Register worker shows the Option 2A inline "Use this computer instead?" offer and keeps the SSH shortcut.
    await page.locator('[data-testid="sidebar-register-worker"]:visible').first().click()
    const registerDialog = page.locator('dialog[aria-label="Register Worker"]')
    await expect(registerDialog.getByTestId('register-worker-local-offer')).toContainText('Use this computer instead?')
    await expect(registerDialog.getByTestId('register-worker-connect-ssh')).toBeVisible()

    // Jump into Connect SSH Host, inspect explicit consent card, and enable local Worker inline.
    await registerDialog.getByTestId('register-worker-connect-ssh').click()
    const sshDialog = page.getByTestId('ssh-host-dialog')
    await expect(sshDialog).toBeVisible()
    await expect(sshDialog.getByTestId('local-worker-consent-copy')).toContainText('~/.ssh/config')
    await expect(sshDialog.getByTestId('ssh-host-open-desktop-settings')).toBeVisible()

    await sshDialog.getByTestId('worker-setup-enable-local').click()
    await expect(sshDialog.getByTestId('local-worker-setup-starting')).toContainText('Starting local Worker…')
    const calls = await page.evaluate(() => (
      window as unknown as { __desktopZeroWorkerHarness: { setEnabledCalls: boolean[] } }
    ).__desktopZeroWorkerHarness.setEnabledCalls)
    expect(calls).toEqual([true])
    await sshDialog.getByRole('button', { name: 'Close', exact: true }).last().click()
    await expect(sshDialog).toHaveCount(0)

    // Empty Workers sidebar reflects the starting local Worker state.
    await expect(page.locator('[data-testid="worker-list-local-starting"]:visible').first()).toContainText('Starting local Worker…')

    // The compact setup panel shows the same local Worker progress without excessive padding.
    await createEmptyWorkspace(page)
    const wsDialog = visibleLauncher(page).getByTestId('worker-launch-panel')
    await expect(wsDialog.getByTestId('local-worker-setup-starting')).toContainText('Starting local Worker…')
    const wsBox = await wsDialog.boundingBox()
    expect(wsBox).not.toBeNull()
    expect(wsBox!.height).toBeLessThan(550)
  })
})

/** Open the Desktop Solo SPA backed by a real `desktop/go` sidecar and expand Workers. */
async function openDesktopSoloWorkersSidebar(
  page: Page,
  fixture: Awaited<ReturnType<typeof startDesktopSidecarFixture>>,
): Promise<Locator> {
  await fixture.attachPage(page)
  await page.goto(fixture.frontendUrl)
  const workersSection = sidebarSectionHeader(page, 'workers')
  await expandSidebarSection(workersSection)
  await expect(workersSection.getByTestId('worker-list')).toBeVisible()
  await expect(workersSection.locator('[data-testid="worker-row"]:visible').first()).toBeVisible()
  return workersSection
}

/** Open Connect SSH Host, pick a discovered alias, and fill its display name. */
async function openCreateSshHostDialog(page: Page, alias: string, displayName: string): Promise<Locator> {
  await page.locator('[data-testid="sidebar-connect-ssh"]:visible').first().click()
  const dialog = page.getByTestId('ssh-host-dialog')
  await expect(dialog).toBeVisible()
  await dialog.getByTestId(`ssh-config-host-${alias}`).click()
  await dialog.getByTestId('ssh-host-display-name-input').fill(displayName)
  return dialog
}

/** Wait for the TOFU host-key dialog, optionally verify its fingerprint, and trust it. */
async function acceptSshHostKeyDialog(page: Page, expectedFingerprint?: string): Promise<void> {
  const keyDialog = page.getByTestId('ssh-host-key-dialog')
  await expect(keyDialog).toBeVisible()
  if (expectedFingerprint)
    await expect(keyDialog.getByTestId('ssh-host-key-fingerprint')).toHaveText(expectedFingerprint)
  await keyDialog.getByTestId('ssh-host-key-trust').click()
  await expect(keyDialog).toHaveCount(0)
}

/** Submit a passphrase/password in `SshAuthDialog` and optionally wait for it to close. */
async function submitSshAuthSecret(
  page: Page,
  secret: string,
  opts: { waitForClose?: boolean } = {},
): Promise<void> {
  const authDialog = page.getByTestId('ssh-auth-dialog')
  await expect(authDialog).toBeVisible()
  await authDialog.getByTestId('ssh-auth-secret-input').fill(secret)
  await authDialog.getByTestId('ssh-auth-submit').click()
  if (opts.waitForClose ?? true)
    await expect(authDialog).toHaveCount(0)
}

function sshWorkerRow(workersSection: Locator, displayName: string): Locator {
  return workersSection
    .locator('[data-testid="worker-row"][data-ssh-host-id]:visible')
    .filter({ hasText: displayName })
    .first()
}

base.describe('SSH interactive authentication (Desktop Solo sidecar)', () => {
  base.skip(!systemOpenSshSupportsInteractiveAuth(), 'Requires OpenSSH 8.5 or newer on the test host')

  base('unlocks a passphrase-protected key on Test, adopts the parked session on Save & connect with 1 auth attempt, and reconnects silently', async ({ page }) => {
    const passphrase = 'correct-horse-battery-staple'
    const fixture = await startDesktopSidecarFixture({
      ssh: {
        passphrase,
        identityAgentNone: true,
      },
    })
    try {
      const workersSection = await openDesktopSoloWorkersSidebar(page, fixture)
      const dialog = await openCreateSshHostDialog(page, fixture.alias, 'Encrypted Key Box')

      // First Test triggers TOFU host-key verification before auth.
      await dialog.getByTestId('ssh-host-test-button').click()
      await acceptSshHostKeyDialog(page, fixture.sshtestd.hostKeyFingerprint)

      // OpenSSH asks for the private key passphrase via SSH_ASKPASS -> SshAuthDialog opens.
      // Standalone Test defaults key unlock persistence to Use once; switch to Until LeapMux quits
      // so the subsequent disconnect/reconnect flow exercises silent session-vault reuse.
      const authDialog = page.getByTestId('ssh-auth-dialog')
      await expect(authDialog).toBeVisible()
      await expect(authDialog.getByRole('heading', { name: 'Unlock SSH Key' })).toBeVisible()
      await expect(authDialog.getByRole('radio', { name: 'Use once' })).toHaveAttribute('aria-checked', 'true')
      await authDialog.getByRole('radio', { name: 'Until LeapMux quits' }).click()
      await expect(authDialog.getByRole('radio', { name: 'Until LeapMux quits' })).toHaveAttribute('aria-checked', 'true')
      await submitSshAuthSecret(page, passphrase)

      // Test succeeds and holds a parked session ready for Save & connect adoption.
      await expect(dialog.getByTestId('ssh-host-parked-ready')).toContainText('Test passed · Ready to connect')

      // Save & connect adopts the parked session without prompting again (AuthAttempts === 1).
      await dialog.getByTestId('ssh-host-save-connect').click()
      await expect(dialog).toHaveCount(0)
      await expect(page.getByTestId('ssh-auth-dialog')).toHaveCount(0)

      const row = sshWorkerRow(workersSection, 'Encrypted Key Box')
      const subtitle = row.locator('+ [data-testid="ssh-host-subtitle"]')
      await expect(row).toBeVisible()
      await expect(row.locator('[data-status="connected"]')).toBeVisible()
      await expect(subtitle.getByTestId('ssh-host-stage')).toHaveText(fixture.alias)
      expect(await fixture.sshtestd.getAuthAttempts()).toBe(1)

      // Disconnect and reconnect via the context menu: unlocked session signer authenticates silently.
      await openSshRowMenu(workersSection, 'Encrypted Key Box')
      await page.getByTestId('worker-menu-disconnect-ssh').click()
      await expect(row.locator('[data-status="disconnected"]')).toBeVisible()
      await expect(subtitle.getByTestId('ssh-host-stage')).toHaveText('SSH disconnected')

      await openSshRowMenu(workersSection, 'Encrypted Key Box')
      await page.getByTestId('worker-menu-connect-ssh').click()
      await expect(subtitle.getByTestId('ssh-host-stage')).toHaveText(fixture.alias)
      await expect(page.getByTestId('ssh-auth-dialog')).toHaveCount(0)
      expect(await fixture.sshtestd.getAuthAttempts()).toBe(2)
    }
    finally {
      await fixture.stop()
    }
  })

  base('adopts a parked Test session in edit mode via atomic updateSshHost with 1 auth attempt', async ({ page }) => {
    const passphrase = 'edit-adopt-passphrase'
    const fixture = await startDesktopSidecarFixture({
      ssh: {
        passphrase,
        identityAgentNone: true,
      },
    })
    try {
      const workersSection = await openDesktopSoloWorkersSidebar(page, fixture)

      // Connect initial host (trust host key + unlock passphrase).
      const createDialog = await openCreateSshHostDialog(page, fixture.alias, 'Edit Adopt Box')
      await createDialog.getByTestId('ssh-host-save-connect').click()
      await acceptSshHostKeyDialog(page)
      await submitSshAuthSecret(page, passphrase)
      await expect(createDialog).toHaveCount(0)

      const row = sshWorkerRow(workersSection, 'Edit Adopt Box')
      await expect(row.locator('[data-status="connected"]')).toBeVisible()

      // Lock credentials and reset sshtestd auth counter before edit-mode Test -> Save & connect.
      await fixture.lockSshCredentials()
      await fixture.sshtestd.resetAuthAttempts()

      await openSshRowMenu(workersSection, 'Edit Adopt Box')
      await page.getByTestId('worker-menu-edit-ssh').click()
      const editDialog = page.getByTestId('ssh-host-dialog')
      await expect(editDialog).toBeVisible()

      // Change a connection-affecting option and test it.
      await editDialog.getByTestId('ssh-host-advanced-toggle').click()
      await editDialog.getByTestId('ssh-host-remote-dir-input').fill('~/.local/share/leapmux/ssh-worker-edit')
      await editDialog.getByTestId('ssh-host-test-button').click()
      await submitSshAuthSecret(page, passphrase)

      await expect(editDialog.getByTestId('ssh-host-parked-ready')).toContainText('Test passed · Ready to connect')

      // Save & connect adopts the parked Test session via atomic updateSshHost with exactly 1 SSH auth attempt.
      await editDialog.getByTestId('ssh-host-save-connect').click()
      await expect(editDialog).toHaveCount(0)
      await expect(row.locator('[data-status="connected"]')).toBeVisible()
      expect(await fixture.sshtestd.getAuthAttempts()).toBe(1)
    }
    finally {
      await fixture.stop()
    }
  })

  base('handles 2-step PAM keyboard-interactive with framed server notice, Save on Password, and no Save on OTP', async ({ page }) => {
    const fixture = await startDesktopSidecarFixture({
      ssh: {
        disablePublicKey: true,
        omitIdentityFile: true,
        banner: 'Duo two-factor login for testuser',
        kbdIntSteps: [
          {
            questions: ['Password: '],
            echos: [false],
            answers: ['pam-secret-123'],
          },
          {
            questions: ['Verification code: '],
            echos: [false],
            answers: ['654321'],
          },
        ],
      },
    })
    try {
      const workersSection = await openDesktopSoloWorkersSidebar(page, fixture)
      const dialog = await openCreateSshHostDialog(page, fixture.alias, 'PAM 2FA Box')
      await dialog.getByTestId('ssh-host-save-connect').click()
      await acceptSshHostKeyDialog(page)

      // Step 1: Password prompt shows framed server notice and Save options defaulting to Use once.
      const authDialog = page.getByTestId('ssh-auth-dialog')
      await expect(authDialog).toBeVisible()
      await expect(authDialog.getByTestId('ssh-auth-remote-notice')).toContainText('Message from remote server')
      await expect(authDialog.getByTestId('ssh-auth-remote-notice')).toContainText('Duo two-factor login for testuser')
      await expect(authDialog.getByTestId('ssh-auth-persistence')).toBeVisible()
      await expect(authDialog.getByRole('radio', { name: 'Use once' })).toHaveAttribute('aria-checked', 'true')
      await submitSshAuthSecret(page, 'pam-secret-123', { waitForClose: false })

      // Step 2: Verification code (OTP) prompt MUST hide the Remember / Save control.
      await expect(authDialog).toContainText('Verification code:')
      await expect(authDialog.getByTestId('ssh-auth-persistence')).toHaveCount(0)
      await submitSshAuthSecret(page, '654321')
      await expect(dialog).toHaveCount(0)

      const row = sshWorkerRow(workersSection, 'PAM 2FA Box')
      await expect(row).toBeVisible()
      await expect(row.locator('[data-status="connected"]')).toBeVisible()
    }
    finally {
      await fixture.stop()
    }
  })

  base('surfaces Sign-in required without stealing focus on unattended reconnect and reconnects on Sign In click', async ({ page }) => {
    const passphrase = 'unattended-reconnect-pass'
    const fixture = await startDesktopSidecarFixture({
      ssh: {
        passphrase,
        identityAgentNone: true,
      },
    })
    try {
      const workersSection = await openDesktopSoloWorkersSidebar(page, fixture)

      // Initial interactive connect.
      const dialog = await openCreateSshHostDialog(page, fixture.alias, 'Auto Auth Box')
      await dialog.getByTestId('ssh-host-save-connect').click()
      await acceptSshHostKeyDialog(page)
      await submitSshAuthSecret(page, passphrase)
      await expect(dialog).toHaveCount(0)

      const row = sshWorkerRow(workersSection, 'Auto Auth Box')
      const subtitle = row.locator('+ [data-testid="ssh-host-subtitle"]')
      await expect(row.locator('[data-status="connected"]')).toBeVisible()
      await expect(subtitle.getByTestId('ssh-host-stage')).toHaveText(fixture.alias)

      // Wipe in-memory unlocked key and force the SSH bridge to drop so
      // watchBridgeAndReconnect runs unattended without a Desktop grant.
      await fixture.lockSshCredentials()
      await fixture.sshtestd.disconnectAll()

      await expect(subtitle.getByTestId('ssh-host-stage')).toHaveText('Sign-in required')
      await expect(subtitle.getByTestId('ssh-sign-in')).toBeVisible()
      await expect(page.getByTestId('ssh-auth-dialog')).toHaveCount(0)

      // Explicit Sign in click mints a local grant, prompts once, and reconnects.
      await subtitle.getByTestId('ssh-sign-in').click()
      await submitSshAuthSecret(page, passphrase)

      await expect(subtitle.getByTestId('ssh-host-stage')).toHaveText(fixture.alias)
      await expect(subtitle.getByTestId('ssh-sign-in')).toHaveCount(0)
      expect(await fixture.sshtestd.getAuthAttempts()).toBe(2)
    }
    finally {
      await fixture.stop()
    }
  })

  base('enforces per-host nonInteractiveOnly (BatchMode=yes) opt-out without opening SshAuthDialog', async ({ page }) => {
    const fixture = await startDesktopSidecarFixture({
      ssh: {
        disablePublicKey: true,
        omitIdentityFile: true,
        password: 'batch-rejected-password',
      },
    })
    try {
      await openDesktopSoloWorkersSidebar(page, fixture)
      const dialog = await openCreateSshHostDialog(page, fixture.alias, 'Batch Opt-Out Box')

      await dialog.getByTestId('ssh-host-advanced-toggle').click()
      await dialog.getByTestId('ssh-host-non-interactive').check()

      // First Test triggers TOFU trust, then re-runs Test under strict BatchMode=yes.
      await dialog.getByTestId('ssh-host-test-button').click()
      await acceptSshHostKeyDialog(page)

      await expect(dialog.getByTestId('ssh-host-test-error')).toBeVisible()
      await expect(page.getByTestId('ssh-auth-dialog')).toHaveCount(0)
    }
    finally {
      await fixture.stop()
    }
  })
})
