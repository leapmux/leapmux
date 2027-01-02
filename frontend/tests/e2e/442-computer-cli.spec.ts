/**
 * End-to-end tests of the `leapmux computer` and `leapmux daemon worker computer` commands. Each `computer` command
 * goes through the CLI, the Hub, the Worker, and the synthetic `leapmux-computer-use --fake` companion. Nothing here reads
 * or controls the host desktop.
 */

import type { Page } from '@playwright/test'
import type { CLIConfigDir } from './helpers/cli'
import type { FakeComputerAction, FakeComputerCompanion } from './helpers/computerTabs'
import type { SuiteServerState } from './helpers/suiteServer'
import { Buffer } from 'node:buffer'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { test } from './fixtures'
import { mintInteractiveOAuthCLI, runCLI, runCLIBinary, runCLILocal } from './helpers/cli'
import {
  computerBinaryPath,
  computerCLI,
  computerPane,
  setWorkerComputerPolicy,
  startFakeComputerCompanion,
  waitForComputerFrame,
} from './helpers/computerTabs'
import { approveNativeToolsUntil } from './helpers/nativeToolExecution'
import { bashToolCall } from './helpers/providerToolCalls'
import { retryUntilPass } from './helpers/retryUntilPass'
import { createTestDirectory } from './helpers/runDirectory'
import { sendMessage, tabById, waitForAgentIdle, waitForAgentStarted } from './helpers/ui'

interface ComputerSession {
  tab_id: string
  status: string
  controller: string
  bound_agent_id?: string
  handoff_message?: string
  recording?: boolean
}

interface AuditEntry {
  seq: number
  tab_id?: string
  detail?: string
}

/** The error of a `computer` command that the Worker or the companion refuses. */
const REFUSED = { code: 'computer_refused' }

/** Open a Computer tab after the agent tab through the CLI, with more `flags`, and wait for its first frame. */
async function openComputerTab(
  page: Page,
  cli: CLIConfigDir,
  agentId: string,
  flags: readonly string[] = [],
  mode: 'physical' | 'virtual' = 'physical',
): Promise<string> {
  const opened = await computerCLI(cli, ['open', '--after', agentId, '--mode', mode, '--focus', ...flags]) as { tab_id: string, mode: string }
  expect(opened.mode).toBe(mode)
  await expect(computerPane(page, opened.tab_id)).toBeVisible()
  await waitForComputerFrame(page, opened.tab_id)
  return opened.tab_id
}

/**
 * Take control in the UI, and hand it to the bound agent of the tab. A new session starts with local control, which
 * refuses actions.
 */
async function giveControlToAgent(page: Page, tabId: string): Promise<void> {
  const pane = computerPane(page, tabId)
  const banner = pane.getByTestId('computer-control-banner')
  await pane.getByTestId('computer-take-control').click()
  await expect(banner).toHaveAttribute('data-controller', 'viewer')
  await pane.getByTestId('computer-hand-back').click()
  await expect(banner).toHaveAttribute('data-controller', 'agent')
}

test.describe('the computer commands of the CLI', () => {
  test.afterEach(async ({ leapmuxServer }) => {
    // The Worker is shared, so restore its default policy.
    await setWorkerComputerPolicy(leapmuxServer, 'off')
  })

  /** Allow control on the shared Worker, and run `body` with a connected fake companion. */
  async function withCompanion(
    server: SuiteServerState,
    body: (cli: CLIConfigDir, companion: FakeComputerCompanion) => Promise<void>,
  ): Promise<void> {
    const cli = await mintInteractiveOAuthCLI(server)
    await setWorkerComputerPolicy(server, 'control')
    const companion = await startFakeComputerCompanion(server, cli)
    try {
      await body(cli, companion)
    }
    finally {
      await companion.stop()
    }
  }

  test('opens, binds, unbinds, and closes a Computer tab', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const { agentId } = authenticatedWorkspace
    await withCompanion(leapmuxServer, async (cli) => {
      const tabId = await openComputerTab(page, cli, agentId)
      const { sessions } = await computerCLI(cli, ['list']) as { sessions: ComputerSession[] }
      expect(sessions.map(session => session.tab_id)).toContain(tabId)
      const { displays } = await computerCLI(cli, ['displays', '--tab', tabId]) as { displays: { display_id: string, logical_width: number }[] }
      expect(displays.map(display => [display.display_id, display.logical_width])).toEqual([
        ['display-1', 1280],
        ['display-2', 1920],
      ])

      // A bind pauses nothing. On the physical desktop, a user must still give the control to the new agent.
      const bound = await computerCLI(cli, ['bind', agentId, '--tab', tabId]) as ComputerSession
      expect(bound).toMatchObject({ tab_id: tabId, bound_agent_id: agentId, status: 'active', controller: 'local' })
      await expect(computerCLI(cli, ['click', '200,200', '--tab', tabId])).rejects.toMatchObject(REFUSED)
      const pane = computerPane(page, tabId)
      await pane.getByTestId('computer-resume-agent').click()
      await expect(pane.getByTestId('computer-control-banner')).toHaveAttribute('data-controller', 'agent')
      const waited = await computerCLI(cli, ['wait', '--agent-control', '--tab', tabId])
      expect(waited).toMatchObject({ condition: 'agent_control', matched: true })

      const unbound = await computerCLI(cli, ['unbind', '--tab', tabId]) as ComputerSession
      expect(unbound.bound_agent_id).toBeUndefined()
      expect(unbound).toMatchObject({ status: 'active', controller: 'local' })
      await expect(pane.getByTestId('computer-control-banner')).toHaveAttribute('data-controller', 'local')
      await expect(pane.getByTestId('computer-resume-agent')).toBeDisabled()

      await computerCLI(cli, ['close', '--tab', tabId, '--force'])
      await expect(tabById(page, tabId)).toHaveCount(0)
      const remaining = await computerCLI(cli, ['list']) as { sessions: ComputerSession[] }
      expect(remaining.sessions.map(session => session.tab_id)).not.toContain(tabId)
    })
  })

  test('reads the desktop, and hides only the values of password fields', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    await withCompanion(leapmuxServer, async (cli) => {
      const tabId = await openComputerTab(page, cli, authenticatedWorkspace.agentId)
      const runTests = expect.objectContaining({ role: 'button', name: 'Run Tests' })

      const snapshot = await computerCLI(cli, ['snapshot', '--tab', tabId]) as { elements: { ref_id: string, name: string, value?: string, redacted?: boolean }[] }
      expect(snapshot.elements).toContainEqual(runTests)
      const { matches } = await computerCLI(cli, ['find', 'run tests', '--role', 'button', '--tab', tabId]) as { matches: { ref_id: string }[] }
      expect(matches).toEqual([runTests])
      const read = await computerCLI(cli, ['read', matches[0]!.ref_id, '--tab', tabId]) as { element: unknown }
      expect(read.element).toEqual(runTests)
      const ocr = await computerCLI(cli, ['ocr', '--tab', tabId]) as { blocks: { text: string }[] }
      expect(ocr.blocks.map(block => block.text)).toContain('Run Tests')
      const { pick } = await computerCLI(cli, ['pick', '150,100', '--tab', tabId]) as { pick: { pick_id: string } }
      expect(pick).toEqual(runTests)
      expect(pick.pick_id).not.toBe('')

      // The fake desktop shows a password manager beside the editor. It is an ordinary application.
      const { apps } = await computerCLI(cli, ['apps', '--tab', tabId]) as { apps: { app_id: string }[] }
      expect(apps.map(app => app.app_id)).toEqual(['com.example.editor', 'com.agilebits.onepassword7'])
      const { windows } = await computerCLI(cli, ['windows', '--tab', tabId]) as { windows: { window_id: string, title: string }[] }
      expect(windows.find(window => window.window_id === 'win-editor')?.title).toContain('notes.md')
      expect(windows.find(window => window.window_id === 'win-vault')?.title).toBe('SuperSecret Vault Entry')
      // An agent can find a password field by its name, but no command prints the value of one.
      for (const name of ['API Token', 'Master Password']) {
        const field = snapshot.elements.find(element => element.name === name)
        expect(field, name).toMatchObject({ redacted: true })
        expect(field?.value, name).toBeUndefined()
      }
      expect(JSON.stringify([snapshot, ocr])).not.toContain('fake-password-value')

      const directory = createTestDirectory('computer-screenshot-')
      const png = join(directory, 'screen.png')
      const shot = await computerCLI(cli, ['screenshot', '--out', png, '--tab', tabId]) as { path: string, shot_id: string, display_id: string }
      expect(shot).toMatchObject({ path: png, display_id: 'display-1' })
      expect(shot.shot_id).not.toBe('')
      expect(readFileSync(png).subarray(0, 8)).toEqual(Buffer.from([0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A]))
      const jpeg = join(directory, 'screen.jpg')
      await computerCLI(cli, ['screenshot', '--jpeg', '--out', jpeg, '--tab', tabId])
      expect(readFileSync(jpeg).subarray(0, 3)).toEqual(Buffer.from([0xFF, 0xD8, 0xFF]))
    })
  })

  test('waits for a condition of the desktop, and reports a timeout when it does not hold', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    await withCompanion(leapmuxServer, async (cli) => {
      const tabId = await openComputerTab(page, cli, authenticatedWorkspace.agentId)
      const conditions = [
        ['--text', 'Run Tests'],
        ['--text-gone', 'Build failed'],
        ['--ocr', 'run tests'],
        ['--app', 'Demo Editor'],
        ['--window', 'notes.md'],
        ['--delay-ms', '1'],
      ] as const
      for (const [flag, value] of conditions)
        await expect(computerCLI(cli, ['wait', flag, value, '--tab', tabId]), flag).resolves.toMatchObject({ matched: true })
      await expect(computerCLI(cli, ['wait', '--text', 'Build failed', '--timeout', '1s', '--tab', tabId]))
        .rejects
        .toMatchObject({ code: 'timeout' })
    })
  })

  test('performs each action on the desktop, and keeps typed text out of the logs', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const { agentId } = authenticatedWorkspace
    await withCompanion(leapmuxServer, async (cli, companion) => {
      const tabId = await openComputerTab(page, cli, agentId, ['--bind', agentId])
      await expect(computerCLI(cli, ['click', '200,200', '--tab', tabId]), 'an action under local control').rejects.toMatchObject(REFUSED)
      await giveControlToAgent(page, tabId)
      const { elements } = await computerCLI(cli, ['snapshot', '--tab', tabId]) as { elements: { ref_id: string, role: string }[] }
      const button = elements.find(element => element.role === 'button')!.ref_id
      const password = elements.find(element => element.role === 'secure_text_field')!.ref_id
      const secret = 'correct-horse-battery'
      let count = companion.receivedActions(tabId).length
      /** Wait for one command, and require that the desktop performed exactly this action. */
      const expectAction = async (command: Promise<unknown>, action: Partial<FakeComputerAction>) => {
        const result = await command as { effects: { status: string }[] }
        expect(result.effects.map(effect => effect.status)).toEqual([(action.kind === 'fill' || action.kind === 'drag') ? 'unverified' : 'confirmed'])
        const performed = companion.receivedActions(tabId)
        expect(performed.slice(count)).toEqual([expect.objectContaining(action)])
        count = performed.length
      }

      await expectAction(computerCLI(cli, ['click', button, '--modifiers', 'shift', '--tab', tabId]), { kind: 'click', ref_id: button, button: 'left', modifiers: ['shift'] })
      // The window of the password manager takes input like each other window.
      await expectAction(computerCLI(cli, ['click', '1000,300', '--tab', tabId]), { kind: 'click', x: 1000, y: 300, button: 'left' })
      await expectAction(computerCLI(cli, ['dblclick', '200,210', '--button', 'right', '--tab', tabId]), { kind: 'dblclick', x: 200, y: 210, button: 'right' })
      // To the desktop, a hover and a move are one action.
      await expectAction(computerCLI(cli, ['hover', button, '--tab', tabId]), { kind: 'move', ref_id: button })
      await expectAction(computerCLI(cli, ['move', '220,230', '--tab', tabId]), { kind: 'move', x: 220, y: 230 })
      await expectAction(computerCLI(cli, ['drag', '200,200', '300,260', '--tab', tabId]), { kind: 'drag', x: 200, y: 200, end_x: 300, end_y: 260 })
      await expectAction(computerCLI(cli, ['scroll', '0,-120', '--at', '200,200', '--tab', tabId]), { kind: 'scroll', x: 200, y: 200, delta_y: -120 })
      await expectAction(computerCLI(cli, ['press', 's', '--modifiers', 'meta', '--tab', tabId]), { kind: 'press', key: 's', modifiers: ['meta'] })
      await expectAction(computerCLI(cli, ['type', secret, '--tab', tabId]), { kind: 'type' })
      // A password field takes input like each other field. The logs below hold no text of it.
      await expectAction(computerCLI(cli, ['fill', password, secret, '--tab', tabId]), { kind: 'fill', ref_id: password })
      await expectAction(computerCLI(cli, ['menu', 'File>Save', '--tab', tabId]), { kind: 'menu', menu_path: ['File', 'Save'] })
      await expectAction(computerCLI(cli, ['app', 'open', 'Demo Editor', '--tab', tabId]), { kind: 'app_open', app: 'Demo Editor' })
      // A flag after the two dashes belongs to the program. The log of the companion holds no argument.
      await expectAction(computerCLI(cli, ['app', 'run', '--tab', tabId, '--', '/usr/bin/env', `TOKEN=${secret}`, 'xterm']), { kind: 'app_run', app: 'env' })
      await expectAction(computerCLI(cli, ['app', 'focus', 'Demo Editor', '--tab', tabId]), { kind: 'app_focus', app: 'Demo Editor' })
      await expectAction(computerCLI(cli, ['app', 'quit', 'Demo Editor', '--tab', tabId]), { kind: 'app_quit', app: 'Demo Editor' })
      await expectAction(computerCLI(cli, ['window', 'focus', 'win-editor', '--tab', tabId]), { kind: 'window_focus', window_id: 'win-editor' })
      await expectAction(computerCLI(cli, ['window', 'move', 'win-editor', '60,70', '--tab', tabId]), { kind: 'window_move', window_id: 'win-editor', x: 60, y: 70 })
      await expectAction(computerCLI(cli, ['window', 'resize', 'win-editor', '640x480', '--tab', tabId]), { kind: 'window_resize', window_id: 'win-editor', x: 640, y: 480 })
      await expectAction(computerCLI(cli, ['window', 'close', 'win-editor', '--tab', tabId]), { kind: 'window_close', window_id: 'win-editor' })
      await expectAction(computerCLI(cli, ['clipboard', 'write', secret, '--tab', tabId]), { kind: 'clipboard_write' })
      const clipboard = await computerCLI(cli, ['clipboard', 'read', '--tab', tabId]) as { text: string }
      expect(clipboard.text).toBe(secret)

      // `run` takes one command for each line of standard input, and stops at the first failure.
      const script = Buffer.from(`# comment\nclick ${button}\nclick 200,200 --expect-app Calculator\npress Enter\n`)
      const run = await runCLIBinary(cli, ['computer', 'run', '--tab', tabId], script)
      expect(run.code, run.stderr.toString()).not.toBe(0)
      expect(companion.receivedActions(tabId).slice(count)).toEqual([expect.objectContaining({ kind: 'click', ref_id: button })])

      const audit = await computerCLI(cli, ['audit', '--limit', '100']) as { entries: AuditEntry[] }
      const ofTab = await computerCLI(cli, ['audit', '--tab', tabId, '--limit', '100']) as { entries: AuditEntry[] }
      for (const { entries } of [audit, ofTab]) {
        const details = entries.map(entry => entry.detail)
        expect(details).toEqual(expect.arrayContaining(['type [redacted]', 'clipboard_write [redacted]']))
        expect(JSON.stringify(entries)).not.toContain(secret)
      }
      // An entry without a tab is a change of the policy, which concerns each tab.
      for (const entry of ofTab.entries)
        expect([tabId, ''], JSON.stringify(entry)).toContain(entry.tab_id ?? '')

      // The pointer of the agent stays where the agent acted, until the user takes control.
      const pane = computerPane(page, tabId)
      await expect(pane.getByTestId('computer-ghost-cursor')).toBeVisible()
      await pane.getByTestId('computer-take-control').click()
      await expect(pane.getByTestId('computer-control-banner')).toHaveAttribute('data-controller', 'viewer')
      await expect(pane.getByTestId('computer-ghost-cursor')).toHaveCount(0)
    })
  })

  test('records a session, and hands it to a human until the human returns control', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const { agentId } = authenticatedWorkspace
    await withCompanion(leapmuxServer, async (cli) => {
      const tabId = await openComputerTab(page, cli, agentId, ['--bind', agentId])
      await giveControlToAgent(page, tabId)
      const status = async () => await computerCLI(cli, ['status', '--tab', tabId]) as ComputerSession

      await computerCLI(cli, ['record', 'start', '--tab', tabId])
      await expect.poll(async () => (await status()).recording).toBe(true)
      await computerCLI(cli, ['record', 'stop', '--tab', tabId])
      await expect.poll(async () => (await status()).recording ?? false).toBe(false)

      const handoff = computerCLI(cli, ['handoff', 'Sign in, then hand back', '--wait', '--timeout', '25s', '--tab', tabId])
      // A failure of the checks below must not leave this rejection without a handler.
      handoff.catch(() => {})
      await expect(computerPane(page, tabId).getByTestId('computer-control-banner')).toHaveAttribute('data-controller', 'local')
      expect(await status()).toMatchObject({ controller: 'local', handoff_message: 'Sign in, then hand back' })
      await expect(computerCLI(cli, ['click', '200,200', '--tab', tabId])).rejects.toMatchObject(REFUSED)
      await giveControlToAgent(page, tabId)
      await expect(handoff).resolves.toMatchObject({ waited: true })
      await computerCLI(cli, ['click', '200,200', '--tab', tabId])
    })
  })

  test('notifies the user of a handoff of an agent, opens the Computer tab, and clears the notification after the handback', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
    const { agentId } = authenticatedWorkspace
    await withCompanion(leapmuxServer, async (cli) => {
      const tabId = await openComputerTab(page, cli, agentId, ['--bind', agentId])
      await giveControlToAgent(page, tabId)
      const notifications = async () => {
        const list = await runCLI(cli, ['notification', 'list', '--worker', leapmuxServer.workerId]) as { notifications: { body?: string, tab_id?: string }[] }
        return list.notifications.filter(notification => notification.tab_id === tabId)
      }

      // The user looks at the tab of the agent, and not at the desktop.
      await tabById(page, agentId).click()
      await waitForAgentStarted(page)
      const message = 'Approve the sign-in, then hand back'
      const start = await modelScript.queue(
        { toolCalls: [bashToolCall(AgentProvider.CLAUDE_CODE, 'handoff', `leapmux computer handoff "${message}" --wait --timeout 2m --tab ${tabId}`)] },
        { text: 'The user approved the sign-in.' },
      )
      await sendMessage(page, modelScript.prompt('Sign in on the desktop.'))
      const toast = page.locator('output[data-variant]').filter({ hasText: 'asks you to take over a computer' })
      await approveNativeToolsUntil(page, () => toast.isVisible())
      await expect(toast.locator('.toast-body')).toHaveText(message)
      await toast.getByRole('button', { name: /^Open / }).click()

      const pane = computerPane(page, tabId)
      await expect(tabById(page, tabId)).toHaveAttribute('aria-selected', 'true')
      await expect(pane.getByTestId('computer-handoff-banner')).toContainText(message)
      await expect(pane.getByTestId('computer-control-banner')).toHaveAttribute('data-controller', 'local')
      expect(await notifications(), 'the request is open, so its notification stays').toEqual([expect.objectContaining({ body: message })])

      await giveControlToAgent(page, tabId)
      await retryUntilPass(async () => expect(await notifications(), 'the handback clears the notification').toEqual([]))
      await expect(toast).toHaveCount(0)
      await expect(pane.getByTestId('computer-handoff-banner')).toHaveCount(0)
      // The command of the agent waited for the handback, and its turn then goes on.
      await modelScript.waitForSteps(start + 2)
      await tabById(page, agentId).click()
      await waitForAgentIdle(page)
    })
  })

  test('lets the agent of a virtual desktop start without a click, and gives the control back to it after the user', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
    const { agentId } = authenticatedWorkspace
    await withCompanion(leapmuxServer, async (cli, companion) => {
      const tabId = await openComputerTab(page, cli, agentId, ['--bind', agentId], 'virtual')
      const pane = computerPane(page, tabId)
      const banner = pane.getByTestId('computer-control-banner')
      const clicks = () => companion.receivedActions(tabId).filter(action => action.kind === 'click').length
      /** Let the agent click on the desktop through a command in its own tab. */
      const agentClicks = async (name: string) => {
        const before = clicks()
        await tabById(page, agentId).click()
        await waitForAgentStarted(page)
        const start = await modelScript.queue(
          { toolCalls: [bashToolCall(AgentProvider.CLAUDE_CODE, name, `leapmux computer click 200,200 --tab ${tabId}`)] },
          { text: `The click ${name} is done.` },
        )
        await sendMessage(page, modelScript.prompt(`Click on the desktop: ${name}.`))
        await approveNativeToolsUntil(page, async () => (await modelScript.status()).nextStep >= start + 2)
        await waitForAgentIdle(page)
        expect(clicks(), 'the click of the agent reached the desktop').toBe(before + 1)
        await tabById(page, tabId).click()
      }

      await expect(banner).toHaveAttribute('data-controller', 'nobody')
      await expect(banner).toContainText('Nobody controls this virtual desktop. The agent can start at any time.')
      await expect(pane.getByTestId('computer-resume-agent')).toHaveCount(0)
      await agentClicks('first')
      await expect(banner).toHaveAttribute('data-controller', 'agent')
      await expect(banner).toContainText('controls this computer.')

      await pane.getByTestId('computer-take-control').click()
      await expect(banner).toHaveAttribute('data-controller', 'viewer')
      await expect(banner).toContainText('You control this computer. Agents wait.')
      await pane.getByTestId('computer-hand-back').click()
      await expect(banner).toHaveAttribute('data-controller', 'agent')
      await agentClicks('second')
    })
  })

  test('shows each Computer tab only its own actions, and every change of the policy', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const { agentId } = authenticatedWorkspace
    await withCompanion(leapmuxServer, async (cli) => {
      // A Worker has one physical desktop, so the second tab gets a virtual one.
      const acting = await openComputerTab(page, cli, agentId, ['--bind', agentId])
      await giveControlToAgent(page, acting)
      const idle = await openComputerTab(page, cli, agentId, [], 'virtual')
      await computerCLI(cli, ['click', '200,200', '--tab', acting])
      await setWorkerComputerPolicy(leapmuxServer, 'observe')

      /** Open the activity of a tab, and return its entries with `text`, the newest first. */
      const entriesOf = async (tabId: string, text: string | RegExp) => {
        await tabById(page, tabId).click()
        const pane = computerPane(page, tabId)
        const panel = pane.getByTestId('computer-activity-panel')
        if (await panel.count() === 0)
          await pane.getByTestId('computer-activity-button').click()
        await expect(panel).toBeVisible()
        return panel.getByTestId('computer-audit-entry').filter({ hasText: text })
      }
      const policyChange = /Policy.*changed from .*control to .*observe/i
      const click = await entriesOf(acting, 'click')
      await expect(click).toHaveCount(1)
      const clickSeq = Number(await click.getAttribute('data-seq'))
      // The other tests of this Worker also change the policy, so the entry must be newer than the click.
      for (const tabId of [acting, idle]) {
        const changes = await entriesOf(tabId, policyChange)
        await expect.poll(async () => Number(await changes.first().getAttribute('data-seq')), { message: `the activity of ${tabId} shows the change of the policy` }).toBeGreaterThan(clickSeq)
      }
      // The list of the idle tab is complete now: it holds an entry that is newer than the click.
      await expect(await entriesOf(idle, 'click')).toHaveCount(0)
      const { entries } = await computerCLI(cli, ['audit', '--tab', idle, '--limit', '100']) as { entries: AuditEntry[] }
      expect(entries.map(entry => entry.tab_id)).not.toContain(acting)
    })
  })
})

test('sets the Computer Use policy of a stopped Worker, and installs the companion', async ({ leapmuxServer }) => {
  // The global state of the run holds the paths of the binaries.
  void leapmuxServer
  const dataDir = createTestDirectory('computer-policy-')
  const check = () => runCLILocal(['daemon', 'worker', 'computer', 'check', '--data-dir', dataDir])
  expect(await check()).toMatchObject({ effective_policy: 'off', worker_running: false })
  expect(await runCLILocal(['daemon', 'worker', 'computer', 'enable', '--mode', 'observe', '--data-dir', dataDir]))
    .toMatchObject({ effective_policy: 'observe', reloaded: false })
  expect(await check()).toMatchObject({ local_opt_in_ceiling: 'observe', effective_policy: 'observe' })
  expect(await runCLILocal(['daemon', 'worker', 'computer', 'disable', '--data-dir', dataDir]))
    .toMatchObject({ off: true, workers: [{ off: true, worker_running: false }] })
  expect(await check()).toMatchObject({ effective_policy: 'off' })

  const directory = createTestDirectory('computer-install-')
  const installed = await runCLILocal(['daemon', 'worker', 'computer', 'install', '--source', computerBinaryPath(), '--dir', directory, '--data-dir', dataDir]) as { executable: string }
  expect(installed.executable.startsWith(directory)).toBe(true)
  expect(readFileSync(installed.executable).equals(readFileSync(computerBinaryPath()))).toBe(true)
})
