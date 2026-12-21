import type { Page } from '@playwright/test'
import type { ServerInfo } from './fixtures'
import { execFileSync } from 'node:child_process'
import { rmSync } from 'node:fs'
import { join } from 'node:path'
import { fromBinary } from '@bufbuild/protobuf'
import { chromium, expect } from '@playwright/test'
import { WS_CHANNEL_ROUTE } from '../../src/generated/contracts/wire'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { ChannelMessageFlags, ChannelMessageSchema } from '../../src/generated/proto/leapmux/v1/channel_pb'
import { WorkerLaunchKind, WorkerSystemService } from '../../src/generated/proto/leapmux/v1/worker_system_pb'
import { unframeBytes } from '../../src/lib/channelFraming'
import { motion } from '../../src/styles/tokens'
import { test } from './fixtures'
import { deregisterWorkerViaAPI, getTestChannel, listOnlineWorkerIDsViaAPI, openAgentViaAPI, signUpViaAPI } from './helpers/api'
import { browserEval } from './helpers/browserTabs'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { setupFixtureRequired } from './helpers/fixtureRequirements'
import { holdWorkerReplies, requests } from './helpers/holdWorkerReplies'
import { askQuestions } from './helpers/nativeQuestion'
import { spawnRegisteredWorker, spawnWorkerProcess } from './helpers/nativeWorker'
import { stopProcess } from './helpers/process'
import { isAlive } from './helpers/processTree'
import { expectRestartFits, expectRestartThemes } from './helpers/restart'
import { createTestDirectory } from './helpers/runDirectory'
import { sayExactly, sendScriptedTurn } from './helpers/scriptedTurn'
import { getGlobalState, hubSpawnEnv } from './helpers/server'
import { createServerOutput } from './helpers/serverOutput'
import { quotePosixShellArgument } from './helpers/shellArguments'
import { waitForWorkerPin } from './helpers/storage'
import { installRpcListeners } from './helpers/timingFixture'
import { touchHold } from './helpers/touch'
import { composerEditor, expandSidebarSection, openAppAs, openWorkspace, sendMessage, sidebarSectionHeader, tabById, waitForControlBanner } from './helpers/ui'
import { listTerminalsViaAPI, waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { withTestWorkspace } from './helpers/workspace'
import { createGitRepo } from './helpers/worktree'

async function privateWorker(hub: ServerInfo, name: string, markers: Record<string, string> = {}) {
  const dataDir = createTestDirectory('worker-review-')
  const output = createServerOutput()
  const env = {
    ...hub.agentEnv,
    ...markers,
    LEAPMUX_WORKER_BROWSER_EXECUTABLE: chromium.executablePath(),
    LEAPMUX_WORKER_BROWSER_DOWNLOAD: 'false',
  }
  const options = {
    dataDir,
    name,
    output,
    env,
    extraArgs: ['--log-level', 'debug'],
  }
  const registered = await spawnRegisteredWorker(hub, options)
  const { workerId } = registered
  let proc = registered.proc
  let registeredWithHub = true
  const status = () => {
    const { data } = JSON.parse(execFileSync(getGlobalState().binaryPath, [
      'daemon',
      'worker',
      'status',
      '--data-dir',
      dataDir,
      '--json',
    ], {
      env: hubSpawnEnv({
        ...env,
        ...registered.setupEnv,
      }),
      encoding: 'utf8',
    }))
    expect(data.registration.worker_id).toBe(workerId)
    expect(data.process.pid).toBeGreaterThan(0)
    expect(data.attempt.id).toBeTruthy()
    return {
      pid: Number(data.process.pid),
      attempt: String(data.attempt.id),
      parent: proc.pid,
    }
  }
  return {
    output,
    workerId,
    status,
    dataDir,
    info: async () => (await getTestChannel(hub.hubUrl, hub.adminToken)).callWorker(workerId, WorkerSystemService.method.getWorkerSystemInfo, {}),
    async stop() {
      await stopProcess(proc)
      await expect.poll(() => listOnlineWorkerIDsViaAPI(hub.hubUrl, hub.adminToken)).not.toContain(workerId)
    },
    async relaunch(previousChildPid: number) {
      await expect.poll(() => proc.exitCode).toBe(0)
      expect(isAlive(previousChildPid)).toBe(false)
      expect(isAlive(proc.pid!)).toBe(false)
      proc = await spawnWorkerProcess({ ...options, hubUrl: hub.hubUrl })
      await expect.poll(() => listOnlineWorkerIDsViaAPI(hub.hubUrl, hub.adminToken)).toContain(workerId)
    },
    async deregister() {
      await deregisterWorkerViaAPI(hub.hubUrl, hub.adminToken, workerId)
      registeredWithHub = false
    },
    async dispose() {
      await stopProcess(proc)
      if (registeredWithHub)
        await deregisterWorkerViaAPI(hub.hubUrl, hub.adminToken, workerId)
      rmSync(dataDir, { recursive: true, force: true })
    },
  }
}

async function menu(page: Page, workerId: string) {
  const section = sidebarSectionHeader(page, 'workers')
  await expandSidebarSection(section)
  const row = section.locator(`[data-worker-id="${workerId}"]:visible`)
  await row.hover()
  const trigger = row.locator('button[aria-expanded]')
  if (await page.evaluate(() => navigator.maxTouchPoints > 0)) {
    const box = await row.getByTestId('worker-name').boundingBox()
    if (!box)
      throw new Error('The selected Worker is hidden.')
    await touchHold(page, { x: box.x + box.width / 2, y: box.y + box.height / 2 }, motion.longPress + 100)
  }
  else {
    await trigger.focus()
    await trigger.press('Enter')
  }
  await expect(trigger).toHaveAttribute('aria-expanded', 'true')
  await expect(row.getByText('Check availability…')).toBeHidden()
  return { row, trigger }
}

for (const hasTouch of [false, true]) {
  test.describe(hasTouch ? 'touch menu' : 'keyboard menu', () => {
    test.use({ hasTouch })
    test('aligns the disabled reason with the Worker action and keeps it readable', async ({ page, leapmuxServer: hub }) => {
      await openAppAs(page, hub.adminToken)
      await waitForWorkerPin(page, hub, hub.workerId)
      if (hasTouch) {
        await page.setViewportSize({ width: 360, height: 640 })
        await page.getByRole('button', { name: 'Toggle workspaces' }).tap()
      }
      const { row } = await menu(page, hub.workerId)
      const action = row.getByTestId('worker-menu-restart')
      const reason = row.getByRole('status').filter({ hasText: 'shares a process' })
      await expect(action).toBeDisabled()
      await expect(reason).toBeInViewport({ ratio: 1 })
      const label = await action.evaluate((el) => {
        const style = getComputedStyle(el)
        return { inset: style.paddingInlineStart, size: style.fontSize, color: style.color }
      })
      await expect(reason).toHaveCSS('padding-inline-start', label.inset)
      await expect(reason).toHaveCSS('font-size', label.size)
      await expect(reason).not.toHaveCSS('color', label.color)
      expect(await reason.evaluate(el => el.scrollWidth <= el.clientWidth && el.scrollHeight <= el.clientHeight)).toBe(true)
    })
  })
}

async function review(page: Page, workerId: string, action = 'restart') {
  const { row, trigger } = await menu(page, workerId)
  const item = row.getByTestId(`worker-menu-${action}`)
  await expect(item).toBeEnabled()
  if (action === 'stop')
    await item.tap()
  else
    await item.press('Enter')
  const dialog = page.getByTestId('worker-lifecycle-dialog')
  const confirm = dialog.getByTestId('worker-lifecycle-confirm')
  await expect(confirm).toBeEnabled()
  const title = action === 'stop'
    ? 'Stop worker'
    : 'Restart worker'
  await expect(dialog.getByRole('heading', { name: title, exact: true })).toBeVisible()
  return { dialog, confirm, trigger }
}

test('reviews every workspace and replaces only the selected process after a fresh confirmation', async ({ page, leapmuxServer: hub, modelScript }, testInfo) => {
  const selected = await privateWorker(hub, `Selected Worker ${'with a long display name '.repeat(3)}`)
  try {
    const other = await privateWorker(hub, 'Untouched Worker')
    try {
      const original = selected.status()
      const untouched = other.status()
      const { workerId } = selected
      const server = { ...hub, workerId }
      const info = await selected.info()
      expect(info.attemptId).toBe(original.attempt)
      const cli = await mintCLITokenForAdmin(hub)
      const repo = createGitRepo(selected.dataDir, 'project')
      await openAppAs(page, hub.adminToken)
      await waitForWorkerPin(page, hub, workerId)
      await waitForWorkerPin(page, hub, hub.workerId)
      const dev = await menu(page, hub.workerId)
      await expect(dev.row).toContainText('shares a process')
      await expect(dev.row.getByTestId('worker-menu-stop')).toBeDisabled()
      await expect(dev.row.getByTestId('worker-menu-restart')).toBeDisabled()
      await page.keyboard.press('Escape')
      await withTestWorkspace(server, 'Research', async ({ workspaceId: first }) => {
        await withTestWorkspace(server, 'Production', async ({ workspaceId: second }) => {
          const history = 'This history survives process replacement.'
          const waiting = await openAgentViaAPI(server, first, repo, { title: 'Waiting for approval' })
          await waitForAgentStartupViaAPI(hub.hubUrl, hub.adminToken, workerId, first)
          await openWorkspace(page, first)
          await sendScriptedTurn(page, modelScript, sayExactly(history))
          await askQuestions({ page, modelScript, provider: AgentProvider.CLAUDE_CODE }, [
            {
              header: 'Choice',
              question: 'Which color?',
              options: [
                { label: 'Red', description: 'Red' },
                { label: 'Blue', description: 'Blue' },
              ],
            },
          ])
          await waitForControlBanner(page)
          await openAgentViaAPI(server, second, repo, { title: 'Working agent' })
          await waitForAgentStartupViaAPI(hub.hubUrl, hub.adminToken, workerId, second)
          await openWorkspace(page, second)
          const gate = 'worker-replacement'
          modelScript.allowUnconsumed('The Worker stops during the held turn.')
          await modelScript.queue({ text: 'Pending output.', gate })
          await sendMessage(page, modelScript.prompt('Keep working.'))
          await modelScript.waitForGate(gate)
          const scope = [
            '--workspace',
            second,
            '--worker',
            workerId,
            '--dir',
            repo,
          ]
          const terminal = await runCLI(cli, [
            'terminal',
            'open',
            ...scope,
            '--command',
            'echo READY_$((8 * 7)) && cat',
          ]) as { id: string }
          await runCLI(cli, [
            'terminal',
            'wait',
            terminal.id,
            '--regex',
            '^READY_56$',
            '--timeout',
            '20s',
          ])
          const browser = await runCLI(cli, [
            'browser',
            'open',
            '--after',
            terminal.id,
            '--worker',
            workerId,
            'about:blank',
          ]) as { target: { tab_id: string } }
          expect(await browserEval(cli, browser.target.tab_id, 'location.href')).toBe('about:blank')
          await runCLI(cli, [
            'file',
            'open',
            join(repo, 'README.md'),
            ...scope,
          ])
          const { dialog, trigger, confirm } = await review(page, workerId)
          await expect(dialog.getByTestId('worker-lifecycle-cancel')).toBeFocused()
          await expect(dialog).toContainText('5 tabs across 2 workspaces')
          await testInfo.attach('worker-summary', { body: await dialog.screenshot({ animations: 'disabled' }), contentType: 'image/png' })
          await expect(dialog).toContainText(/1 working · 1 waiting for input · [1-9]\d* shell process/)
          await dialog.locator('summary').click()
          await expect(dialog.getByTestId('worker-lifecycle-tab')).toHaveCount(5)
          for (const label of [
            'Research',
            'Production',
            'Browser · Open',
            'File · Saved',
          ])
            await expect(dialog).toContainText(label)
          await expect(dialog.getByRole('checkbox')).toHaveCount(0)
          await expectRestartThemes(dialog)
          const size = page.viewportSize()!
          await page.setViewportSize({ width: 360, height: 640 })
          await expectRestartFits(dialog)
          const id = dialog.getByText(workerId, { exact: true })
          await expect(id).toBeVisible()
          const route = dialog.getByText('Foreground', { exact: true })
          const routeBox = await route.boundingBox()
          expect((await id.boundingBox())!.y).toBeGreaterThanOrEqual(routeBox!.y + routeBox!.height)
          await testInfo.attach('worker-narrow', { body: await dialog.screenshot(), contentType: 'image/png' })
          await page.setViewportSize(size)
          await expect(trigger).toBeVisible()
          await page.keyboard.press('Escape')
          await expect(dialog).toBeHidden()
          await expect(composerEditor(page)).toBeEditable()
          await expect(trigger).toBeFocused()
          await review(page, workerId)
          const added = await runCLI(cli, [
            'terminal',
            'open',
            ...scope,
            '--command',
            'echo NEW_$((2 * 4))',
          ]) as { id: string }
          await runCLI(cli, [
            'terminal',
            'wait',
            added.id,
            '--regex',
            '^NEW_8$',
            '--timeout',
            '20s',
          ])
          await expect(tabById(page, added.id)).toBeVisible()
          await confirm.press('Enter')
          await expect(dialog.getByRole('button', { name: 'Check Again' })).toBeVisible()
          await expect(dialog.getByTestId('worker-lifecycle-cancel')).toBeFocused()
          expect(selected.status()).toEqual(original)
          await dialog.getByRole('button', { name: 'Check Again' }).click()
          await expect(dialog).toContainText('6 tabs across 2 workspaces')
          const from = selected.output.mark()
          await confirm.click()
          await expect(dialog).toContainText('Worker restarted.')
          await expect(dialog.getByRole('heading', { name: 'Restart result', exact: true })).toBeVisible()
          await modelScript.releaseGateIfHeld(gate)
          expect(requests(selected.output, from, 'ApplyWorkerLifecycle')).toHaveLength(1)
          const fresh = selected.status()
          expect(fresh.parent).toBe(original.parent)
          expect(fresh.pid).not.toBe(original.pid)
          expect(isAlive(original.pid)).toBe(false)
          expect(fresh.attempt).not.toBe(original.attempt)
          const restored = await selected.info()
          expect(restored.attemptId).toBe(fresh.attempt)
          expect(restored.restartOperationId).toMatch(/^[0-9a-f]{32}$/)
          expect(other.status()).toEqual(untouched)
          await dialog.getByRole('button', { name: 'Done' }).click()
          await expect.poll(() => listTerminalsViaAPI(hub.hubUrl, hub.adminToken, workerId, second)).toContainEqual(expect.objectContaining({ id: terminal.id, exited: true }))
          await openWorkspace(page, first)
          await tabById(page, waiting).click()
          await expect(page.getByText(history, { exact: true }).first()).toBeVisible()
        })
      })
    }
    finally {
      await other.dispose()
    }
  }
  finally {
    await modelScript.releaseGateIfHeld('worker-replacement')
    await selected.dispose()
  }
})

test.describe('empty Worker', () => {
  test.use({ hasTouch: true })
  test('stops and relaunches the registration and denies another account', async ({ page, leapmuxServer: hub }) => {
    const worker = await privateWorker(hub, 'No tabs')
    try {
      const { workerId } = worker
      const old = worker.status()
      const foreign = await signUpViaAPI(hub.hubUrl, `visitor${crypto.randomUUID().slice(0, 8)}`, 'Private-visitor-42!')
      const channel = await getTestChannel(hub.hubUrl, foreign)
      await expect(channel.callWorker(workerId, WorkerSystemService.method.applyWorkerLifecycle, {
        reviewId: '1'.repeat(32),
      })).rejects.toThrow()
      await openAppAs(page, hub.adminToken)
      await waitForWorkerPin(page, hub, workerId)
      const { dialog, confirm } = await review(page, workerId, 'stop')
      await expect(dialog).toContainText('0 tabs across 0 workspaces')
      await expect(dialog).toContainText('To Start Again')
      await test.info().attach('worker-stop', { body: await dialog.screenshot({ animations: 'disabled' }), contentType: 'image/png' })
      await confirm.tap()
      await expect(dialog).toContainText(/Stop accepted|unconfirmed/)
      await expect(dialog.getByRole('heading', { name: /^Stop (?:result|unconfirmed)$/ })).toBeVisible()
      await expect.poll(() => listOnlineWorkerIDsViaAPI(hub.hubUrl, hub.adminToken)).not.toContain(workerId)
      await worker.relaunch(old.pid)
      expect(worker.status().attempt).not.toBe(old.attempt)
    }
    finally {
      await worker.dispose()
    }
  })
})

test('restores keyboard focus to the Workers header after the reviewed row disappears', async ({ page, leapmuxServer: hub }) => {
  const worker = await privateWorker(hub, 'Removed during review')
  try {
    await openAppAs(page, hub.adminToken)
    await waitForWorkerPin(page, hub, worker.workerId)
    const { dialog, trigger } = await review(page, worker.workerId)
    await worker.deregister()
    await expect(trigger).toHaveCount(0)
    await page.keyboard.press('Escape')
    await expect(dialog).toHaveCount(0)
    await expect(sidebarSectionHeader(page, 'workers').getByTestId('section-header-workers-summary')).toBeFocused()
  }
  finally {
    await worker.dispose()
  }
})

for (const scenario of ['accepted', 'refused'] as const) {
  test(`loses one Worker reply after ${scenario} without replay`, async ({ browser, leapmuxServer: hub }) => {
    const page = await browser.newPage({ baseURL: hub.hubUrl })
    await page.clock.install()
    const replies = await holdWorkerReplies(page)
    const worker = await privateWorker(hub, 'One request')
    try {
      const { workerId, output } = worker
      const before = worker.status()
      await openAppAs(page, hub.adminToken)
      await waitForWorkerPin(page, hub, workerId)
      await withTestWorkspace(hub, 'Race', async ({ workspaceId }) => {
        const { dialog, confirm } = await review(page, workerId)
        if (scenario === 'refused') {
          const cli = await mintCLITokenForAdmin(hub)
          const dir = createGitRepo(worker.dataDir, 'late-file')
          await runCLI(cli, [
            'file',
            'open',
            join(dir, 'README.md'),
            '--workspace',
            workspaceId,
            '--dir',
            dir,
            '--worker',
            workerId,
          ])
        }
        await installRpcListeners(page)
        await replies.holdOnSubmit('ApplyWorkerLifecycle')
        const mark = output.mark()
        await confirm.click()
        const applies = () => requests(output, mark, 'ApplyWorkerLifecycle')
        await expect.poll(applies).toHaveLength(1)
        const { channel, correlation } = applies()[0]!
        await expect.poll(() => replies.hasHeldReply(channel, correlation)).toBe(true)
        expect(replies.hasHeldReply(`${channel}-other`, correlation)).toBe(false)
        expect(replies.hasHeldReply(channel, correlation + 1n)).toBe(false)
        await replies.disconnect({ channel, correlation })
        expect(replies.hasHeldReply(channel, correlation)).toBe(false)
        await expect.poll(() => requests(output, mark, 'GetWorkerSystemInfo').some(r => r.channel !== channel)).toBe(true)
        if (scenario === 'refused') {
          expect(worker.status()).toEqual(before)
          await page.clock.fastForward(240001)
          await expect(dialog).toContainText('unconfirmed')
          await expect(dialog.getByRole('heading', { name: 'Restart unconfirmed', exact: true })).toBeVisible()
          await expect(dialog).not.toContainText('Worker restarted')
        }
        else {
          await expect(dialog).toContainText('Worker restarted')
          expect(worker.status().attempt).not.toBe(before.attempt)
          expect((await worker.info()).restartOperationId).toBeTruthy()
        }
        const delivered = await page.evaluate(() => (window as Window & {
          __rpcMarks?: Array<{ type: string, method: string, ok: boolean }>
        }).__rpcMarks?.some(r => r.type === 'rpc-recv' && r.method.endsWith('/ApplyWorkerLifecycle') && r.ok))
        expect(delivered).toBe(false)
        expect(applies()).toHaveLength(1)
      })
    }
    finally {
      replies.release()
      await page.close()
      await worker.dispose()
    }
  })
}

test('verifies a natural Worker exit before acceptance arrives', setupFixtureRequired, async ({ browser, leapmuxServer: hub }) => {
  const page = await browser.newPage({ baseURL: hub.hubUrl })
  const retired = new Set<string>()
  page.on('websocket', (socket) => {
    if (new URL(socket.url()).pathname !== WS_CHANNEL_ROUTE)
      return
    socket.on('framereceived', ({ payload }) => {
      if (typeof payload === 'string')
        return
      const frame = unframeBytes(payload)
      if (!frame.ok)
        return
      const envelope = fromBinary(ChannelMessageSchema, frame.payload)
      if (envelope.flags & ChannelMessageFlags.CLOSE)
        retired.add(envelope.channelId)
    })
  })
  const worker = await privateWorker(hub, 'Worker exit before acceptance', {
    LEAPMUX_E2E_SUPPRESS_WORKER_LIFECYCLE_ACCEPTANCE: '1',
  })
  try {
    const before = worker.status()
    await openAppAs(page, hub.adminToken)
    await waitForWorkerPin(page, hub, worker.workerId)
    const { dialog, confirm } = await review(page, worker.workerId)
    await installRpcListeners(page)
    const mark = worker.output.mark()
    await confirm.click()
    const applies = () => requests(worker.output, mark, 'ApplyWorkerLifecycle')
    await expect.poll(applies).toHaveLength(1)
    const { channel } = applies()[0]!
    await expect.poll(() => isAlive(before.pid)).toBe(false)
    await expect.poll(() => retired.has(channel)).toBe(true)
    await expect.poll(() => requests(worker.output, mark, 'GetWorkerSystemInfo').some(r => r.channel !== channel)).toBe(true)
    await expect(dialog).toContainText('Worker restarted')
    expect(worker.status().attempt).not.toBe(before.attempt)
    expect((await worker.info()).restartOperationId).toBeTruthy()
    const delivered = await page.evaluate(() => (window as Window & {
      __rpcMarks?: Array<{ type: string, method: string, ok: boolean }>
    }).__rpcMarks?.some(r => r.type === 'rpc-recv' && r.method.endsWith('/ApplyWorkerLifecycle') && r.ok))
    expect(delivered).toBe(false)
    expect(applies()).toHaveLength(1)
  }
  finally {
    await page.close()
    await worker.dispose()
  }
})

for (const kind of [WorkerLaunchKind.SSH, WorkerLaunchKind.EPHEMERAL, WorkerLaunchKind.CONTAINER]) {
  test(`keeps nested Workers independent of ${WorkerLaunchKind[kind]}`, async ({ leapmuxServer: hub }) => {
    const markers = {
      LEAPMUX_SSH_MANAGED_WORKER: kind === WorkerLaunchKind.CONTAINER
        ? '0'
        : '1',
      LEAPMUX_CONTAINER_WORKER: kind === WorkerLaunchKind.CONTAINER
        ? '1'
        : '0',
      LEAPMUX_SSH_EPHEMERAL_WORKER: kind === WorkerLaunchKind.EPHEMERAL
        ? '1'
        : '0',
      LEAPMUX_SSH_RESTART_OPERATION_ID: 'a'.repeat(32),
    }
    const parent = await privateWorker(hub, 'Outer Worker', markers)
    try {
      const launch = await parent.info()
      expect(launch.launchKind).toBe(kind)
      expect(launch.restartOperationId).toBe(kind === WorkerLaunchKind.SSH
        ? markers.LEAPMUX_SSH_RESTART_OPERATION_ID
        : '')
      const inner = await privateWorker(hub, 'Nested Worker')
      try {
        await inner.stop()
        const cli = await mintCLITokenForAdmin(hub)
        await withTestWorkspace(hub, 'Nested', async ({ workspaceId }) => {
          const { binaryPath } = getGlobalState()
          const start = [
            binaryPath,
            'daemon',
            'worker',
            'run',
            '--data-dir',
            inner.dataDir,
          ].map(quotePosixShellArgument).join(' ')
          const clean = Object.keys(markers).map(key => `[ -z "\$${key}" ]`).join(' && ')
          await runCLI(cli, [
            'terminal',
            'open',
            '--workspace',
            workspaceId,
            '--worker',
            parent.workerId,
            '--command',
            `${clean} && exec ${start}`,
          ])
          try {
            await expect.poll(() => listOnlineWorkerIDsViaAPI(hub.hubUrl, hub.adminToken)).toContain(inner.workerId)
            const nested = await inner.info()
            expect(nested.launchKind).toBe(WorkerLaunchKind.FOREGROUND)
            expect(nested.sshManaged).toBe(false)
            expect(nested.restartOperationId).toBe('')
            expect(nested.attemptId).toBe(inner.status().attempt)
          }
          finally {
            execFileSync(binaryPath, [
              'daemon',
              'worker',
              'stop',
              '--data-dir',
              inner.dataDir,
            ], {
              env: hubSpawnEnv(hub.agentEnv),
              stdio: 'pipe',
            })
          }
          expect((await parent.info()).attemptId).toBe(launch.attemptId)
        })
      }
      finally {
        await inner.dispose()
      }
    }
    finally {
      await parent.dispose()
    }
  })
}
