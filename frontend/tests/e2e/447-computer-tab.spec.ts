/**
 * End-to-end tests for Computer Use (`TAB_TYPE_COMPUTER`) backed by the shared
 * `leapmuxServer` (`daemon dev`) fixture and the isolated synthetic
 * `leapmux-computer-use --fake` companion. Never touches the host desktop or host
 * permissions.
 */

import type { Locator } from '@playwright/test'
import type { FakeComputerCompanion } from './helpers/computerTabs'
import { Buffer } from 'node:buffer'
import { expect } from '@playwright/test'
import { test } from './fixtures'
import { openAgentViaAPI } from './helpers/api'
import { listArtifactIds, waitForNewArtifactBytes } from './helpers/artifacts'
import { mintInteractiveOAuthCLI, runCLI } from './helpers/cli'
import {
  bindComputerAgentViaUI,
  computerCLI,
  computerPane,
  expectComputerCanvasCleared,
  expectComputerCanvasPainted,
  openComputerTabViaUI,
  setWorkerComputerPolicy,
  startFakeComputerCompanion,
  waitForComputerFrame,
} from './helpers/computerTabs'
import { commentOnParagraph } from './helpers/draftComments'
import { historyKeys } from './helpers/historyKeys'
import { retryUntilPass } from './helpers/retryUntilPass'
import { sayExactly, sendScriptedTurn } from './helpers/scriptedTurn'
import { assistantBubbles, focusComposer, PLATFORM_MOD, tabById, visibleOnly } from './helpers/ui'

/** Check PNG magic header (`\x89PNG\r\n\x1a\n`). */
function isPngBytes(bytes: Uint8Array): boolean {
  return bytes.length >= 8
    && bytes[0] === 0x89
    && bytes[1] === 0x50
    && bytes[2] === 0x4E
    && bytes[3] === 0x47
    && bytes[4] === 0x0D
    && bytes[5] === 0x0A
    && bytes[6] === 0x1A
    && bytes[7] === 0x0A
}

/** Check whether `bytes` contains an ISO BMFF four-character box type (`ftyp`, `moov`, `moof`, `mdat`). */
function hasMp4Box(bytes: Uint8Array, fourcc: string): boolean {
  const needle = Buffer.from(fourcc, 'ascii')
  return Buffer.from(bytes).includes(needle)
}

/** The tab whose title is the name of the Worker and `place`, and nothing else. */
async function expectComputerTitle(tab: Locator, place: string): Promise<string> {
  const name = tab.getByRole('tab')
  await expect(name).toHaveAccessibleName(new RegExp(`^\\S.* · ${place}$`))
  return (await name.getAttribute('aria-label'))!
}

/** The lowercase `KeyboardEvent.key` of the last key of a Playwright chord. */
function chordKey(chord: string): string {
  const key = chord.split('+').at(-1)!
  const punctuation: Record<string, string> = { BracketLeft: '[', BracketRight: ']' }
  return (punctuation[key] ?? key).toLowerCase()
}

/**
 * Where `mark` lies on the picture of `video`, as shares of the picture from 0 to 1. The video keeps its shape inside
 * its element, so the picture can leave a margin there.
 */
async function shareOfPicture(video: Locator, mark: Locator): Promise<{ left: number, top: number, right: number, bottom: number }> {
  const element = (await video.boundingBox())!
  const size = await video.evaluate((el: HTMLVideoElement) => ({ width: el.videoWidth, height: el.videoHeight }))
  const scale = Math.min(element.width / size.width, element.height / size.height)
  const width = size.width * scale
  const height = size.height * scale
  const left = element.x + (element.width - width) / 2
  const top = element.y + (element.height - height) / 2
  const box = (await mark.boundingBox())!
  return {
    left: (box.x - left) / width,
    top: (box.y - top) / height,
    right: (box.x + box.width - left) / width,
    bottom: (box.y + box.height - top) / height,
  }
}

test.describe('Computer Use tab', () => {
  test.afterEach(async ({ leapmuxServer }) => {
    // Always restore the shared Worker's Computer Use policy to OFF after each test.
    await setWorkerComputerPolicy(leapmuxServer, 'off')
  })

  test('renders ComputerStatusView preflight when offline or policy-disabled, then streams once companion connects', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    void authenticatedWorkspace
    let companion: FakeComputerCompanion | undefined
    try {
      const cli = await mintInteractiveOAuthCLI(leapmuxServer)
      // Opt in locally with no companion connected yet (supervisor is disabled in E2E).
      await setWorkerComputerPolicy(leapmuxServer, 'control')
      const tabId = await openComputerTabViaUI(page)
      const pane = computerPane(page, tabId)

      // Offline companion renders the OS-aware preflight checklist.
      const preflight = pane.getByTestId('computer-status-preflight')
      await expect(preflight).toBeVisible()
      await expect(pane.getByTestId('computer-check-companion-connected')).toHaveAttribute('data-ok', 'false')

      // Start the synthetic fake companion (waits for observable companion_connected === true),
      // then click Check Again -> the canvas of the live media stream shows opaque pixels.
      companion = await startFakeComputerCompanion(leapmuxServer, cli)
      await pane.getByTestId('computer-check-again').click()
      await expect(preflight).toBeHidden()
      await waitForComputerFrame(page, tabId, 0)
      await expectComputerCanvasPainted(page, tabId)

      // Disabling local host policy transitions the live tab immediately to POLICY_DISABLED preflight.
      await setWorkerComputerPolicy(leapmuxServer, 'off')
      await expect(pane.getByTestId('computer-policy-disabled-message')).toBeVisible()
      // The Worker of the suite has a data directory of its own. Without it, the command would change another Worker.
      await expect(pane.getByTestId('computer-enable-command')).toHaveText(/^leapmux daemon worker computer enable --data-dir \S+\/worker --mode control$/)
    }
    finally {
      await companion?.stop()
    }
  })

  test('streams live media to the canvas, handles Take Control / Hand Back, Private Entry, and the capture of the LeapMux shortcuts', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    let companion: FakeComputerCompanion | undefined
    try {
      const cli = await mintInteractiveOAuthCLI(leapmuxServer)
      await setWorkerComputerPolicy(leapmuxServer, 'control')
      companion = await startFakeComputerCompanion(leapmuxServer, cli)

      const tabId = await openComputerTabViaUI(page)
      const pane = computerPane(page, tabId)
      await waitForComputerFrame(page, tabId, 0)
      await expectComputerCanvasPainted(page, tabId)

      const banner = pane.getByTestId('computer-control-banner')
      await bindComputerAgentViaUI(page, tabId, authenticatedWorkspace.agentId)

      // Take Control -> VIEWER owns control.
      await pane.getByTestId('computer-take-control').click()
      await expect(banner).toHaveAttribute('data-controller', 'viewer')
      await expect(banner).toContainText('You control this computer')

      // Send the shortcuts of LeapMux to the desktop, and confirm that a local chord does not open the launcher.
      await pane.getByTestId('computer-overflow-button').click()
      await page.getByTestId('computer-menu-capture-shortcuts').click()
      const viewport = pane.getByTestId('computer-viewport')
      await expect(viewport).toHaveAttribute('data-capturing-shortcuts', 'true')
      // The capture gives the keyboard to the desktop without a click.
      await expect(pane.getByLabel('Remote desktop keyboard input')).toBeFocused()
      await page.keyboard.press(`${PLATFORM_MOD}+Shift+U`)
      // Wait for the chord on the fake desktop. The launcher had its chance to open by then.
      const { receivedActions } = companion
      await expect.poll(() => receivedActions(tabId).map(action => action.key.toLowerCase())).toContain('u')
      await expect(page.locator('[data-testid="computer-launch-fields"]:visible')).toHaveCount(0)
      // The release chord ends the capture, and stays in LeapMux.
      await page.keyboard.press('Control+Alt+Shift+Escape')
      await expect(viewport).toHaveAttribute('data-capturing-shortcuts', 'false')

      // Enter Private Entry -> CLI inspection is refused specifically for Private Entry.
      const privateToggle = pane.getByTestId('computer-private-entry-toggle')
      await privateToggle.click()
      await expect(banner).toHaveAttribute('data-private-entry', 'true')
      await expect(privateToggle).toHaveAttribute('aria-pressed', 'true')
      await expect(computerCLI(cli, ['snapshot', '--tab', tabId])).rejects.toThrow(/Private Entry/i)

      // Exit Private Entry -> CLI inspection succeeds again, then Hand Back returns control to agent.
      await privateToggle.click()
      await expect(banner).toHaveAttribute('data-private-entry', 'false')
      // Private Entry ends the stream of each viewer, so the picture must return.
      await waitForComputerFrame(page, tabId)
      await expectComputerCanvasPainted(page, tabId)
      const snap = await computerCLI(cli, ['snapshot', '--tab', tabId]) as { text?: string }
      expect(snap.text).toContain('Run Tests')

      await pane.getByTestId('computer-hand-back').click()
      await expect(banner).toHaveAttribute('data-controller', 'agent')
    }
    finally {
      await companion?.stop()
    }
  })

  test('keeps workspace drafts and local navigation separate from captured Computer input', async ({ page, authenticatedWorkspace, leapmuxServer, modelScript }) => {
    const agent = tabById(page, authenticatedWorkspace.agentId)
    await sendScriptedTurn(page, modelScript, sayExactly('Review the retry delay.'))
    await commentOnParagraph(page, assistantBubbles(page).getByText('Review the retry delay.', { exact: true }), 'Explain the delay.')
    const drafts = page.getByTestId('titlebar-drafts-pill')
    await expect(drafts).toContainText('1')
    const cli = await mintInteractiveOAuthCLI(leapmuxServer)
    await setWorkerComputerPolicy(leapmuxServer, 'control')
    const companion = await startFakeComputerCompanion(leapmuxServer, cli)
    try {
      const tabId = await openComputerTabViaUI(page)
      const tab = tabById(page, tabId)
      const pane = computerPane(page, tabId)
      const banner = pane.getByTestId('computer-control-banner')
      const viewport = pane.getByTestId('computer-viewport')
      const keyboard = pane.getByLabel('Remote desktop keyboard input')
      const back = page.getByTestId('nav-back-button')
      const forward = page.getByTestId('nav-forward-button')
      const { backKey, forwardKey } = await historyKeys(page)
      await waitForComputerFrame(page, tabId)
      await pane.getByTestId('computer-take-control').click()
      await expect(banner).toHaveAttribute('data-controller', 'viewer')
      await drafts.click()
      const drawer = page.getByTestId('draft-comments-drawer')
      await expect(drawer.getByTestId('draft-drawer-card')).toContainText('Explain the delay.')
      await drawer.getByTestId('draft-drawer-close').click()
      await expect(drawer).toBeHidden()
      await expect(tab).toHaveAttribute('aria-selected', 'true')
      await expect(drafts).toContainText('1')
      await expect(banner).toHaveAttribute('data-controller', 'viewer')

      // The history list must contain the promoted tab exactly once.
      await agent.click()
      await back.click({ button: 'right' })
      const history = page.getByTestId('nav-history-popover')
      const entries = history.getByTestId('nav-history-item')
      await expect(entries.filter({ hasText: ' · Display 1' })).toHaveCount(1)
      await expect(entries.filter({ hasText: 'Pending Launch' })).toHaveCount(0)
      await page.keyboard.press('Escape')
      await back.click()
      await expect(tab).toHaveAttribute('aria-selected', 'true')
      await expect(visibleOnly(page.getByTestId('draft-tab'))).toHaveCount(0)
      await expect(banner).toHaveAttribute('data-controller', 'viewer')
      // The key of each action that reaches the fake desktop from here on, or the kind of an action without a key.
      // The pointer can cross the viewport on its way to another control, so a mouse move is no evidence of a leak.
      const before = companion.receivedActions(tabId).length
      const received = () => companion.receivedActions(tabId)
        .slice(before)
        .filter(action => action.kind !== 'move')
        .map(({ kind, key }) => key.toLowerCase() || kind)
      const localMouseStep = async (button: 3 | 4) => {
        await viewport.evaluate((element, side) => {
          const rect = element.getBoundingClientRect()
          const opts = { button: side, bubbles: true, cancelable: true, clientX: rect.x + rect.width / 2, clientY: rect.y + rect.height / 2 }
          element.dispatchEvent(new PointerEvent('pointerdown', opts))
          element.dispatchEvent(new MouseEvent('mousedown', opts))
          element.dispatchEvent(new PointerEvent('pointerup', opts))
          element.dispatchEvent(new MouseEvent('mouseup', opts))
          element.dispatchEvent(new MouseEvent('auxclick', opts))
        }, button)
        await expect(agent).toHaveAttribute('aria-selected', 'true')
      }
      await localMouseStep(3)
      await forward.click()
      await expect(tab).toHaveAttribute('aria-selected', 'true')
      await localMouseStep(4)
      await back.click()
      await expect(tab).toHaveAttribute('aria-selected', 'true')
      // With a drawn frame, the desktop would take the next key if it were not a key of LeapMux.
      await waitForComputerFrame(page, tabId)
      await keyboard.press(backKey)
      await expect(agent).toHaveAttribute('aria-selected', 'true')
      await page.keyboard.press(forwardKey)
      await expect(tab).toHaveAttribute('aria-selected', 'true')
      // The desktop takes no key before the pane draws a new frame.
      await waitForComputerFrame(page, tabId)

      await pane.getByTestId('computer-overflow-button').click()
      await page.getByTestId('computer-menu-capture-shortcuts').click()
      await expect(viewport).toHaveAttribute('data-capturing-shortcuts', 'true')
      // Start with a chord that no local step above used. A local step that reached the desktop then stands before it.
      const expected: string[] = []
      for (const chord of [`${PLATFORM_MOD}+Shift+M`, backKey, forwardKey]) {
        await keyboard.press(chord)
        expected.push(chordKey(chord))
        await expect.poll(received).toEqual(expected)
        await expect(tab).toHaveAttribute('aria-selected', 'true')
        await expect(page.getByTestId('overview-overlay')).toBeHidden()
      }
      await localMouseStep(3)
      await forward.click()
      await expect(tab).toHaveAttribute('aria-selected', 'true')
      await waitForComputerFrame(page, tabId)
      await keyboard.press('Control+Alt+Shift+Escape')
      await expect(viewport).toHaveAttribute('data-capturing-shortcuts', 'false')
      // The actions arrive in order, so a leaked mouse button or release chord would stand before this key.
      await keyboard.press('Enter')
      await expect.poll(received).toEqual([...expected, 'enter'])

      companion.stopWithQueuedInputAndMedia(tabId)
      await expectComputerCanvasCleared(page, tabId)
      await back.click()
      await expect(agent).toHaveAttribute('aria-selected', 'true')
      companion.recoverAuthority(tabId)
      await forward.click()
      await expect(tab).toHaveAttribute('aria-selected', 'true')
      await expect(banner).toHaveAttribute('data-controller', 'awaiting-handback')
      await expectComputerCanvasCleared(page, tabId)
      await pane.getByTestId('computer-explicit-handback').click()
      await expectComputerCanvasPainted(page, tabId)
      await setWorkerComputerPolicy(leapmuxServer, 'observe')
      await expect(banner).toHaveAttribute('data-controller', 'local')
      await tab.getByTestId('tab-close').click()
      await expect(tab).toHaveCount(0)
      await expect(agent).toHaveAttribute('aria-selected', 'true')
      await page.keyboard.press(backKey)
      await page.keyboard.press(forwardKey)
      await expect(agent).toHaveAttribute('aria-selected', 'true')
      await expect(pane).toHaveCount(0)
      await expect(visibleOnly(page.getByTestId('draft-tab'))).toHaveCount(0)
    }
    finally {
      await companion.stop()
    }
  })

  test('keeps the picture and the recording when the user chooses another agent, and waits for the user to start it', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const { agentId, workspaceId } = authenticatedWorkspace
    const cli = await mintInteractiveOAuthCLI(leapmuxServer)
    const otherId = await openAgentViaAPI(leapmuxServer, workspaceId, undefined, { title: 'Second Agent' })
    await setWorkerComputerPolicy(leapmuxServer, 'control')
    const companion = await startFakeComputerCompanion(leapmuxServer, cli)
    try {
      await expect(tabById(page, otherId)).toBeVisible()
      await tabById(page, agentId).click()
      const tabId = await openComputerTabViaUI(page)
      const pane = computerPane(page, tabId)
      const banner = pane.getByTestId('computer-control-banner')
      const viewport = pane.getByTestId('computer-viewport')
      await waitForComputerFrame(page, tabId)
      await bindComputerAgentViaUI(page, tabId, agentId)
      const record = pane.getByTestId('computer-record-button')
      await record.click()
      await expect(record).toHaveAttribute('aria-pressed', 'true')
      const seq = await waitForComputerFrame(page, tabId)
      const clears = await viewport.evaluateHandle((element) => {
        const seen = { count: 0 }
        new MutationObserver(() => {
          if (element.getAttribute('data-frame-cleared') === 'true')
            seen.count++
        }).observe(element, { attributes: true, attributeFilter: ['data-frame-cleared'] })
        return seen
      })

      const to = pane.getByTestId('computer-bind-menu-trigger')
      await to.click()
      await page.getByTestId(`computer-bind-menu-agent-${otherId}`).click()
      await expect(to).toHaveAttribute('data-agent-id', otherId)
      await expect(banner).toHaveAttribute('data-controller', 'local')
      await expect(banner).toContainText('Local user controls this computer. Remote actions are paused.')
      await expect(record).toHaveAttribute('aria-pressed', 'true')

      await pane.getByTestId('computer-resume-agent').click()
      await expect(banner).toHaveAttribute('data-controller', 'agent')
      await expect(banner).toContainText('Second Agent controls this computer.')
      companion.emitFrame(tabId)
      await waitForComputerFrame(page, tabId, seq)
      await expectComputerCanvasPainted(page, tabId)
      expect(await clears.evaluate(({ count }) => count), 'the picture never went away').toBe(0)
      await expect(record).toHaveAttribute('aria-pressed', 'true')
    }
    finally {
      await companion.stop()
    }
  })

  test('asks before it closes a Computer tab with recordings, and then ends the session', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintInteractiveOAuthCLI(leapmuxServer)
    await setWorkerComputerPolicy(leapmuxServer, 'control')
    const companion = await startFakeComputerCompanion(leapmuxServer, cli)
    try {
      const tabId = await openComputerTabViaUI(page)
      const pane = computerPane(page, tabId)
      await waitForComputerFrame(page, tabId)
      await bindComputerAgentViaUI(page, tabId, authenticatedWorkspace.agentId)
      const record = pane.getByTestId('computer-record-button')
      await record.click()
      await expect(record).toHaveAttribute('aria-pressed', 'true')

      const tab = tabById(page, tabId)
      const dialog = page.getByTestId('busy-tab-close-dialog')
      await tab.getByTestId('tab-close').click()
      await expect(dialog).toContainText(await expectComputerTitle(tab, 'Display 1'))
      await expect(dialog).toContainText('The recording stops, and LeapMux deletes the recordings of this tab.')
      // The applications of a physical desktop stay, and the control of an agent is no loss.
      await expect(dialog).not.toContainText('unsaved work')
      await expect(dialog).not.toContainText('control')
      await dialog.getByTestId('busy-tab-close-cancel').click()
      await expect(dialog).toHaveCount(0)
      await expect(pane.getByTestId('computer-control-banner')).toHaveAttribute('data-controller', 'agent')
      await expect(record).toHaveAttribute('aria-pressed', 'true')

      // The close also deletes a recording that ended.
      await record.click()
      await expect(record).toHaveAttribute('aria-pressed', 'false')
      await tab.getByTestId('tab-close').click()
      await expect(dialog).toContainText('LeapMux deletes the recordings of this tab.')
      await expect(dialog).not.toContainText('The recording stops')
      await dialog.getByTestId('busy-tab-close-confirm').click()
      await dialog.getByRole('button', { name: 'Confirm?' }).click()
      await expect(tab).toHaveCount(0)
      await retryUntilPass(async () => {
        const { sessions } = await computerCLI(cli, ['list']) as { sessions: { tab_id: string }[] }
        expect(sessions.map(session => session.tab_id), 'the Worker ends the session').not.toContain(tabId)
      })
    }
    finally {
      await companion.stop()
    }
  })

  for (const controller of ['viewer', 'agent'] as const) {
    test(`closes the tab of a physical desktop at once while only the ${controller} has the control`, async ({ page, authenticatedWorkspace, leapmuxServer }) => {
      const cli = await mintInteractiveOAuthCLI(leapmuxServer)
      await setWorkerComputerPolicy(leapmuxServer, 'control')
      const companion = await startFakeComputerCompanion(leapmuxServer, cli)
      try {
        const tabId = await openComputerTabViaUI(page)
        const pane = computerPane(page, tabId)
        await waitForComputerFrame(page, tabId)
        if (controller === 'agent')
          await bindComputerAgentViaUI(page, tabId, authenticatedWorkspace.agentId)
        else
          await pane.getByTestId('computer-take-control').click()
        await expect(pane.getByTestId('computer-control-banner')).toHaveAttribute('data-controller', controller)
        const tab = tabById(page, tabId)
        await tab.getByTestId('tab-close').click()
        await expect(tab).toHaveCount(0)
        await expect(page.getByTestId('busy-tab-close-dialog')).toHaveCount(0)
      }
      finally {
        await companion.stop()
      }
    })
  }

  test('shows the machine and the display in the title of a tab, the same title in each place', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const { agentId, workspaceId } = authenticatedWorkspace
    const cli = await mintInteractiveOAuthCLI(leapmuxServer)
    await setWorkerComputerPolicy(leapmuxServer, 'control')
    const companion = await startFakeComputerCompanion(leapmuxServer, cli)
    try {
      const open = async (mode: string) =>
        (await computerCLI(cli, ['open', '--after', agentId, '--mode', mode, '--focus']) as { tab_id: string }).tab_id
      const physical = await open('physical')
      await waitForComputerFrame(page, physical)
      await expectComputerTitle(tabById(page, physical), 'Display 1')
      await computerPane(page, physical).getByRole('radio', { name: 'Display 2' }).click()
      const title = await expectComputerTitle(tabById(page, physical), 'Display 2')
      await expect(page).toHaveTitle(new RegExp(title))
      await expect(page.getByTestId('sidebar-tab-label').getByText(title, { exact: true })).toBeVisible()

      const titles = [title]
      for (const place of ['Virtual', 'Virtual 2'])
        titles.push(await expectComputerTitle(tabById(page, await open('virtual')), place))
      const { tabs } = await runCLI(cli, ['tab', 'list', '--workspace', workspaceId]) as { tabs: { title: string }[] }
      expect(tabs.map(tab => tab.title)).toEqual(expect.arrayContaining(titles))

      // The word "computer" is not in the title any more, and it still finds the tabs.
      await tabById(page, agentId).click()
      await focusComposer(page)
      await page.keyboard.type('@computer')
      const options = page.getByTestId('completion-popover').getByRole('option')
      for (const title of titles)
        await expect(options.getByText(title, { exact: true })).toBeVisible()
      // Enter takes a tab, and not a skill whose name starts like the word, such as /compact.
      await page.keyboard.press(`${PLATFORM_MOD}+a`)
      await page.keyboard.type('@comp')
      await expect(options.getByText('/compact', { exact: true })).toBeVisible()
      await expect(options.first().locator('.badge')).toHaveText('Computer')
    }
    finally {
      await companion.stop()
    }
  })

  test('asks before it closes a virtual desktop, because its applications end, whoever has the control', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintInteractiveOAuthCLI(leapmuxServer)
    await setWorkerComputerPolicy(leapmuxServer, 'control')
    const companion = await startFakeComputerCompanion(leapmuxServer, cli)
    try {
      const opened = await computerCLI(cli, ['open', '--after', authenticatedWorkspace.agentId, '--mode', 'virtual', '--focus']) as { tab_id: string, mode: string }
      expect(opened.mode).toBe('virtual')
      const tabId = opened.tab_id
      const pane = computerPane(page, tabId)
      const banner = pane.getByTestId('computer-control-banner')
      const tab = tabById(page, tabId)
      const dialog = page.getByTestId('busy-tab-close-dialog')
      const text = 'The applications on this virtual desktop end, and unsaved work is lost.'
      await waitForComputerFrame(page, tabId)
      await pane.getByTestId('computer-take-control').click()
      await expect(banner).toHaveAttribute('data-controller', 'viewer')
      await tab.getByTestId('tab-close').click()
      await expect(dialog).toContainText(text)
      await dialog.getByTestId('busy-tab-close-cancel').click()
      await expect(dialog).toHaveCount(0)

      // The tab has no agent, and nobody sits in front of a virtual desktop.
      await pane.getByTestId('computer-hand-back').click()
      await expect(banner).toHaveAttribute('data-controller', 'nobody')
      await expect(banner).toContainText('Nobody controls this virtual desktop. Take control, or choose an agent.')
      await tab.getByTestId('tab-close').click()
      await expect(dialog).toContainText(text)
      await dialog.getByTestId('busy-tab-close-confirm').click()
      await dialog.getByRole('button', { name: 'Confirm?' }).click()
      await expect(tab).toHaveCount(0)
    }
    finally {
      await companion.stop()
    }
  })

  test('mentions a virtual desktop in the chat, and ends its session with the close of its parent tab', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const { agentId } = authenticatedWorkspace
    const cli = await mintInteractiveOAuthCLI(leapmuxServer)
    await setWorkerComputerPolicy(leapmuxServer, 'control')
    const companion = await startFakeComputerCompanion(leapmuxServer, cli)
    try {
      const { tab_id: tabId } = await computerCLI(cli, ['open', '--after', agentId, '--mode', 'virtual', '--focus']) as { tab_id: string }
      await waitForComputerFrame(page, tabId)
      await runCLI(cli, ['tab', 'set-parent', tabId, agentId])

      await tabById(page, agentId).click()
      const editor = await focusComposer(page)
      await page.keyboard.type('Look at @computer:')
      const option = page.getByTestId('completion-popover').getByRole('option')
      await expect(option).toHaveCount(1)
      await expect(option.locator('.badge')).toHaveText('Computer')
      await expect(option.locator('.lucide-monitor')).toBeVisible()
      await page.keyboard.press('Enter')
      const chip = editor.locator('[data-leapmux-mention="computer"]')
      await expect(chip).toHaveAttribute('data-mention-id', tabId)
      await chip.click()
      await page.getByRole('toolbar', { name: 'Mention actions' }).getByRole('button', { name: 'Open' }).click()
      await expect(tabById(page, tabId)).toHaveAttribute('aria-selected', 'true')

      await tabById(page, agentId).getByTestId('tab-close').click()
      const dialog = page.getByRole('dialog', { name: 'Close Tabs' })
      await expect(dialog.getByRole('region', { name: /^Activity for / })).toContainText('The applications on this virtual desktop end, and unsaved work is lost.')
      await dialog.getByRole('button', { name: 'Close 2 Tabs' }).click()
      await expect(tabById(page, agentId)).toHaveCount(0)
      await expect(tabById(page, tabId)).toHaveCount(0)
      await retryUntilPass(async () => {
        const { sessions } = await computerCLI(cli, ['list']) as { sessions: { tab_id: string }[] }
        expect(sessions.map(session => session.tab_id), 'the Worker ends the session').not.toContain(tabId)
      })
    }
    finally {
      await companion.stop()
    }
  })

  test('clears canvas pixels, rejects stale actions with intended reason, and stays paused until explicit handback after the stop shortcut', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    let companion: FakeComputerCompanion | undefined
    try {
      const cli = await mintInteractiveOAuthCLI(leapmuxServer)
      await setWorkerComputerPolicy(leapmuxServer, 'control')
      companion = await startFakeComputerCompanion(leapmuxServer, cli)

      const tabId = await openComputerTabViaUI(page)
      const pane = computerPane(page, tabId)
      const initialSeq = await waitForComputerFrame(page, tabId, 0)
      expect(initialSeq).toBeGreaterThan(0)
      const beforePixels = await expectComputerCanvasPainted(page, tabId)
      expect(beforePixels.a).toBe(255)

      const banner = pane.getByTestId('computer-control-banner')
      await bindComputerAgentViaUI(page, tabId, authenticatedWorkspace.agentId)
      await expectComputerCanvasPainted(page, tabId)

      await pane.getByTestId('computer-take-control').click()
      await expect(banner).toHaveAttribute('data-controller', 'viewer')
      const beforeGen = BigInt((await banner.getAttribute('data-session-generation')) ?? '0')
      expect(beforeGen).toBeGreaterThan(0n)

      // The fake queues an action and a frame before it reports the stop shortcut in the same poll.
      companion.stopWithQueuedInputAndMedia(tabId)

      // Canvas pixels must clear immediately, show the cleared curtain, and report the blocked reason.
      await expectComputerCanvasCleared(page, tabId)
      await expect(banner).toHaveAttribute('data-controller', 'awaiting-handback')
      await expect(pane.getByTestId('computer-blocked-banner')).toContainText('Paused by the local stop shortcut')
      const pausedGen = BigInt((await banner.getAttribute('data-session-generation')) ?? '0')
      expect(pausedGen).toBeGreaterThan(beforeGen)

      // Actions must be rejected with the explicit awaiting-handback reason.
      await expect(computerCLI(cli, ['click', '120,90', '--tab', tabId])).rejects.toThrow(/awaiting explicit handback/i)

      // Recover OS authority locally -> session MUST stay paused until explicit handback.
      companion.recoverAuthority(tabId)
      await expect.poll(async () => {
        const status = await computerCLI(cli, ['status', '--tab', tabId]) as { status?: string }
        return status.status
      }).toBe('awaiting_handback')
      await expect(banner).toHaveAttribute('data-controller', 'awaiting-handback')
      await expect(computerCLI(cli, ['click', '120,90', '--tab', tabId])).rejects.toThrow(/awaiting explicit handback/i)

      // Explicit handback resumes live streaming on the fresh generation with opaque canvas pixels again.
      await pane.getByTestId('computer-explicit-handback').click()
      await expect(banner).toHaveAttribute('data-controller', 'agent')
      await expect(pane.getByTestId('computer-viewport')).toHaveAttribute('data-frame-cleared', 'false')
      await waitForComputerFrame(page, tabId, 0)
      // A paused session refuses all actions. Check the old generation after resuming
      // so the paused state cannot mask a missing generation check.
      const stale = computerCLI(cli, ['click', '120,90', '--tab', tabId, '--generation', String(beforeGen)])
      await expect(stale).rejects.toThrow(/stale.*generation/i)
      await computerCLI(cli, ['click', '120,90', '--tab', tabId, '--generation', String(pausedGen)])
      const resumedPixels = await expectComputerCanvasPainted(page, tabId)
      expect(resumedPixels.a).toBe(255)
    }
    finally {
      await companion?.stop()
    }
  })

  test('publishes valid Point & Ask crop PNG, recording frame image, and fMP4 recording clip artifacts', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    let companion: FakeComputerCompanion | undefined
    try {
      const cli = await mintInteractiveOAuthCLI(leapmuxServer)
      await setWorkerComputerPolicy(leapmuxServer, 'control')
      companion = await startFakeComputerCompanion(leapmuxServer, cli)

      const tabId = await openComputerTabViaUI(page)
      const pane = computerPane(page, tabId)
      await waitForComputerFrame(page, tabId)
      await expectComputerCanvasPainted(page, tabId)

      // The agent gets the control back below, so bind it first.
      await bindComputerAgentViaUI(page, tabId, authenticatedWorkspace.agentId)

      // Take control first so Point & Ask and recording are enabled.
      await pane.getByTestId('computer-take-control').click()
      await expect(pane.getByTestId('computer-control-banner')).toHaveAttribute('data-controller', 'viewer')

      // 1. Point & Ask: click the button "Run Tests" of the fake desktop, whose middle is at (180, 108) of 1280x800.
      //    The pane cuts its picture out of the view. Save it, and verify the PNG bytes and the provenance.
      const beforeCrop = new Set(await listArtifactIds(cli))
      const pickBtn = pane.getByTestId('computer-pick-button')
      await pickBtn.click()
      await expect(pickBtn).toHaveAttribute('aria-pressed', 'true')
      const desktop = (await pane.getByTestId('computer-canvas').boundingBox())!
      await page.mouse.click(desktop.x + desktop.width * 180 / 1280, desktop.y + desktop.height * 108 / 800)

      const popover = pane.getByTestId('computer-pick-popover')
      await expect(popover.getByTestId('computer-pick-element')).toContainText('button "Run Tests"')
      await popover.getByTestId('computer-pick-save-artifact').click()
      const cropArtifact = await waitForNewArtifactBytes(cli, beforeCrop, 'pick-crop')
      expect(isPngBytes(cropArtifact.bytes), 'saved pick crop artifact has PNG magic bytes').toBe(true)
      // The button has 120x36 units, and the live picture of the fake shows 1280x800 units with 64x48 pixels. The saved
      // picture holds each pixel that the button touches, so each side can have up to 2 pixels more than the button.
      // The IHDR chunk of a PNG holds the width and the height.
      const button = { width: 120 * 64 / 1280, height: 36 * 48 / 800 }
      const crop = { width: cropArtifact.bytes.readUInt32BE(16), height: cropArtifact.bytes.readUInt32BE(20) }
      for (const side of ['width', 'height'] as const) {
        expect(crop[side], `the ${side} of the saved picture`).toBeGreaterThanOrEqual(button[side])
        expect(crop[side], `the ${side} of the saved picture`).toBeLessThan(button[side] + 2)
      }

      // Open the saved artifact from the toast and confirm computer provenance on the Artifact tab.
      const openToast = page.getByRole('button', { name: 'Open Artifact' }).last()
      await expect(openToast).toBeVisible()
      await openToast.click()
      await expect(visibleOnly(page.locator('section[data-artifact-origin-kind="computer"]'))).toBeVisible()

      // Return to the Computer tab, which kept the open pick, and close the pick popover.
      await tabById(page, tabId).click()
      await expect(pane).toBeVisible()
      await popover.getByTestId('computer-pick-close').click()
      await expect(popover).toHaveCount(0)
      let seq = await waitForComputerFrame(page, tabId)

      // 2. Start recording, emit frames synchronized on observable data-frame-seq progression (zero fixed delays),
      //    stop recording, play back, and verify exported Recording Frame image + fMP4 Recording Clip bytes.
      await pane.getByTestId('computer-hand-back').click()
      await expect(pane.getByTestId('computer-control-banner')).toHaveAttribute('data-controller', 'agent')
      const recordBtn = pane.getByTestId('computer-record-button')
      await recordBtn.click()
      await expect(recordBtn).toHaveAttribute('aria-pressed', 'true')
      await computerCLI(cli, ['click', '120,90', '--tab', tabId])
      companion.emitFrame(tabId)
      seq = await waitForComputerFrame(page, tabId, seq)
      companion.emitFrame(tabId)
      seq = await waitForComputerFrame(page, tabId, seq)
      await recordBtn.click()
      await expect(recordBtn).toHaveAttribute('aria-pressed', 'false')

      await pane.getByTestId('computer-activity-button').click()
      const recordingRow = pane.getByTestId('computer-recordings').getByTestId('computer-recording').first()
      await expect(recordingRow).toBeVisible()
      await recordingRow.getByTestId('computer-recording-play').click()

      const player = pane.getByTestId('computer-recording-player')
      await expect(player).toBeVisible()

      await expect(player.getByTestId('computer-recording-timeline-item').filter({ hasText: 'click' })).toBeVisible()
      const video = player.getByTestId('computer-recording-video')
      await expect(video).toBeVisible()
      const toggle = player.getByTestId('computer-recording-toggle')
      await expect(toggle).toHaveAccessibleName('Pause')
      await toggle.click()
      await player.getByTestId('computer-recording-scrubber').press('Home')
      await expect(toggle).toHaveAccessibleName('Play')
      await toggle.click()
      await expect.poll(() => video.evaluate((element: HTMLVideoElement) => element.currentTime)).toBeGreaterThan(0)
      await expect(toggle).toHaveAccessibleName('Pause')
      await toggle.click()
      await expect.poll(() => video.evaluate((element: HTMLVideoElement) => element.paused)).toBe(true)
      await expect.poll(() => video.evaluate((element: HTMLVideoElement) => !element.seeking)).toBe(true)
      const displayedPng = await video.evaluate((element: HTMLVideoElement) => {
        const canvas = document.createElement('canvas')
        canvas.width = element.videoWidth
        canvas.height = element.videoHeight
        canvas.getContext('2d')!.drawImage(element, 0, 0)
        return canvas.toDataURL('image/png')
      })

      const beforeFrame = new Set(await listArtifactIds(cli))
      await player.getByTestId('computer-recording-save-frame').click()
      const frameArtifact = await waitForNewArtifactBytes(cli, beforeFrame, 'recording-frame')
      expect(`data:image/png;base64,${Buffer.from(frameArtifact.bytes).toString('base64')}`).toBe(displayedPng)

      const saveClipBtn = player.getByTestId('computer-recording-save-clip')
      await expect(saveClipBtn).toBeEnabled()
      const beforeClip = new Set(await listArtifactIds(cli))
      await saveClipBtn.click()
      const clipArtifact = await waitForNewArtifactBytes(cli, beforeClip, 'recording-clip')
      expect(hasMp4Box(clipArtifact.bytes, 'ftyp'), 'saved recording clip has ISO BMFF ftyp box').toBe(true)
      expect(hasMp4Box(clipArtifact.bytes, 'moov'), 'saved recording clip has moov box').toBe(true)
      expect(hasMp4Box(clipArtifact.bytes, 'moof'), 'saved recording clip has moof fragment box').toBe(true)
      expect(hasMp4Box(clipArtifact.bytes, 'mdat'), 'saved recording clip has mdat media box').toBe(true)

      await player.getByTestId('computer-recording-close').click()
      await expect(player).toHaveCount(0)
    }
    finally {
      await companion?.stop()
    }
  })

  test('marks the point of a click of an agent, and the area that it changed, on the recorded picture', async ({ page, authenticatedWorkspace, leapmuxServer }) => {
    const cli = await mintInteractiveOAuthCLI(leapmuxServer)
    await setWorkerComputerPolicy(leapmuxServer, 'control')
    const companion = await startFakeComputerCompanion(leapmuxServer, cli)
    try {
      const tabId = await openComputerTabViaUI(page)
      const pane = computerPane(page, tabId)
      await waitForComputerFrame(page, tabId)
      await bindComputerAgentViaUI(page, tabId, authenticatedWorkspace.agentId)
      const record = pane.getByTestId('computer-record-button')
      await record.click()
      await expect(record).toHaveAttribute('aria-pressed', 'true')
      // The display has 1280x800 units. The point is not in the middle, and outside of the area that changes.
      const seq = await waitForComputerFrame(page, tabId)
      await computerCLI(cli, ['click', '320,600', '--tab', tabId])
      await waitForComputerFrame(page, tabId, seq)
      await record.click()
      await expect(record).toHaveAttribute('aria-pressed', 'false')

      await pane.getByTestId('computer-activity-button').click()
      await pane.getByTestId('computer-recordings').getByTestId('computer-recording-play').first().click()
      const player = pane.getByTestId('computer-recording-player')
      const video = player.getByTestId('computer-recording-video')
      await expect(video).toBeVisible()
      // A short recording can end before the click below, so the button can already say Play.
      if (await player.getByRole('button', { name: 'Pause', exact: true }).isVisible())
        await player.getByTestId('computer-recording-toggle').click()
      await expect(player.getByTestId('computer-recording-toggle')).toHaveAccessibleName('Play')
      // The marks stay, because the player shows the time of the click and does not go on.
      await player.getByTestId('computer-recording-timeline-item').filter({ hasText: 'click' }).click()

      const ring = player.getByTestId('computer-recording-click-mark')
      const box = player.getByTestId('computer-recording-change-box')
      await expect(ring).toBeVisible()
      await expect(box).toBeVisible()
      // The fake draws the desktop with 64x48 pixels, so a position can differ by one of them.
      const pixel = { x: 1 / 64, y: 1 / 48 }
      const near = (actual: number, expected: number, tolerance: number, what: string) =>
        expect(Math.abs(actual - expected), `${what}: ${actual}, expected about ${expected}`).toBeLessThanOrEqual(tolerance)
      const point = await shareOfPicture(video, ring)
      near((point.left + point.right) / 2, 320 / 1280, pixel.x, 'the middle of the ring, from the left')
      near((point.top + point.bottom) / 2, 600 / 800, pixel.y, 'the middle of the ring, from the top')
      // Each action of the fake changes the rectangle of 16x12 pixels at (8, 8).
      const changed = await shareOfPicture(video, box)
      near(changed.left, 8 / 64, pixel.x, 'the left side of the box')
      near(changed.top, 8 / 48, pixel.y, 'the top side of the box')
      near(changed.right, 24 / 64, pixel.x, 'the right side of the box')
      near(changed.bottom, 20 / 48, pixel.y, 'the bottom side of the box')
    }
    finally {
      await companion.stop()
    }
  })
})
