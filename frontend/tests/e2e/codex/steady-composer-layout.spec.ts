import type { Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { codexTest } from '../codex-fixtures'
import { expectAtBottom, markedParagraphs, sendLongTurn } from '../helpers/chatScrollStability'
import { domSamplesDuring } from '../helpers/domSamples'
import { requireOwnProviderAgent } from '../helpers/nativeAgentOpen'
import { selectedAgentTabId } from '../helpers/nativeScenario'
import { sendScriptedTurn } from '../helpers/scriptedTurn'
import { tabById, waitForAgentIdle } from '../helpers/ui'
import { waitForAgentStartupViaAPI } from '../helpers/workerTabs'
import { openProviderAgent } from '../helpers/workspace'

/**
 * The composer panel keeps its height while the focus moves to another agent tab, and opens no queue row while a
 * message goes to an idle agent. The panel shares the height of the window with the tiles above it, so each change of
 * its height moves every tile of the workspace, for as long as the change lasts.
 *
 * Two changes did that for one or two frames:
 *
 * - A focus change loads the draft of the new tab, and the editor states `aria-busy` while it loads. The base
 *   stylesheet drew a spinner before every busy element, so the composer grew by a line until the draft arrived.
 * - A message to an idle agent opened the input queue with a row, "Queued" and then "Dispatching", until the provider
 *   accepted the turn. Codex takes long enough for that row to show.
 *
 * A browser can apply and undo either change inside one frame, so a sample of each frame can miss it. The sampler of
 * `domSamplesDuring` measures the panel after each change of the page instead: its MutationObserver runs after each
 * change and before the next frame, and its read of the height lays out the page as the change left it.
 *
 * The shrink and the growth of the tiles around the second change also left the chat of the agent above the bottom
 * while the message arrived. The last test sends a message that shrinks the composer as it arrives, a change of the
 * height that the app makes on purpose, and the chat stays at the bottom through it.
 */

/** What the sampler sees of the composer panel at one moment. */
interface ComposerSample {
  /** The height of the composer panel, rounded to 0.1 px, or `null` while the page holds no panel. */
  height: number | null
  /** Whether a row of the input queue is on the page. */
  queueShown: boolean
}

/**
 * Sample the composer panel. This runs in the page as source text (see `domSamplesDuring`), so it uses nothing from
 * the module scope.
 */
function sampleComposer(): ComposerSample {
  const panel = document.querySelector('[data-testid="agent-editor-panel"]')
  return {
    height: panel
      ? Math.round(panel.getBoundingClientRect().height * 10) / 10
      : null,
    queueShown: document.querySelector('[data-testid="agent-input-queue"]') !== null,
  }
}

/** The heights of the composer panel in `samples`, in order, without repeats and without the moments with no panel. */
function distinctHeights(samples: readonly ComposerSample[]): number[] {
  const heights: number[] = []
  for (const { height } of samples) {
    if (height !== null && heights.at(-1) !== height)
      heights.push(height)
  }
  return heights
}

/** Click the agent tab of `agentId`, and wait until it is selected and its composer finished loading its draft. */
async function focusAgentTab(page: Page, agentId: string): Promise<void> {
  await tabById(page, agentId).click()
  await expect.poll(() => selectedAgentTabId(page), { message: 'the clicked tab is selected' }).toBe(agentId)
  await expect(page.locator('[data-testid="agent-editor-panel"] [aria-busy="true"]'), 'the composer loaded the draft of the tab').toHaveCount(0)
}

codexTest.describe('the composer panel', () => {
  codexTest('keeps its height while the focus moves between two agent tabs', async ({ native }) => {
    const { page } = native
    const first = await selectedAgentTabId(page)
    // A second agent in the same workspace. Its tab joins the tile, and the first tab keeps the focus.
    const { agentId: second } = await openProviderAgent(native.leapmuxServer, native.workspaceId, requireOwnProviderAgent(native), {
      directoryPrefix: 'steady-composer-',
    })
    await waitForAgentStartupViaAPI(native.leapmuxServer.hubUrl, native.leapmuxServer.adminToken, native.leapmuxServer.workerId, native.workspaceId, 2)
    await expect(tabById(page, second), 'the tab of the second agent shows').toHaveCount(1)
    await focusAgentTab(page, first)

    const samples = await domSamplesDuring(page, sampleComposer, async () => {
      await focusAgentTab(page, second)
      await focusAgentTab(page, first)
    })

    expect(distinctHeights(samples), 'the composer panel keeps one height through both focus changes').toHaveLength(1)
  })

  codexTest('opens no queue row for a message that an idle agent takes at once', async ({ native }) => {
    const { page, modelScript } = native

    // The composer itself grows while the prompt is typed, because the scenario marker of the prompt wraps to more
    // lines, and it shrinks after the send. Only the queue row is a change that the send must not make.
    const samples = await domSamplesDuring(page, sampleComposer, async () => {
      await sendScriptedTurn(page, modelScript, { prompt: 'Reply with STEADYCOMPOSER.', answer: 'STEADYCOMPOSER', entry: 'type' })
      await waitForAgentIdle(page)
    })

    expect(samples.some(sample => sample.queueShown), 'the input queue shows no row for a message that the agent takes at once').toBe(false)
  })
})

codexTest.describe('a chat that follows its tail', () => {
  codexTest('stays at the bottom when the composer shrinks as the message is sent', async ({ native }) => {
    const { page, modelScript } = native
    // A history taller than the view, so the view can leave the bottom.
    const filler = 'This paragraph only makes the chat taller than its view. '.repeat(4).trim()
    await sendLongTurn(page, modelScript, 'Reply with twenty paragraphs.', markedParagraphs('F', 20, filler), 'F19:')
    await expectAtBottom(page, 'after the long answer')

    // Four lines make the composer taller. The send empties it, so the chat grows back as the message arrives.
    await sendScriptedTurn(page, modelScript, {
      prompt: 'First line of the follow-up.\nSecond line.\nThird line.\nFourth line.',
      answer: 'FOLLOWUPANSWER',
      entry: 'insert',
    })
    await waitForAgentIdle(page)

    await expectAtBottom(page, 'after the answer to the four-line message')
    await expect(page.getByRole('button', { name: 'Scroll to bottom' }), 'the chat offers no way back to a bottom it never left').toHaveCount(0)
  })
})
