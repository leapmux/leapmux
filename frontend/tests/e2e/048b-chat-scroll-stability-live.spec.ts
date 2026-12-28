import type { Page } from '@playwright/test'
import type { ModelScript } from './helpers/modelScriptFixture'
import { rm, writeFile } from 'node:fs/promises'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { test } from './fixtures'
import { nativeUserStrings } from './helpers/attachmentModelProbe'
import {
  expectAtBottom,
  expectRowHeld,
  markedParagraphs,
  readScrollHeight,
  readViewportHeight,
  requireTopRow,
  sendLongTurn,
  waitForScrollRest,
  waitForThinkingIndicator,
  watchRow,
  wheelChatUp,
} from './helpers/chatScrollStability'
import { finishCleanup, withCleanup } from './helpers/cleanup'
import { pickQuestionOption } from './helpers/nativeQuestion'
import { askUserQuestionToolCall, readToolCall, updateTodosToolCall } from './helpers/providerToolCalls'
import { createTestDirectory } from './helpers/runDirectory'
import { sendScriptedTurn } from './helpers/scriptedTurn'
import { expectSteerAccepted, queuedInputRow } from './helpers/steer'
import { assistantBubbles, chatScrollContainer, closeComposerMenus, controlButton, enterMessageText, expectNoControlBanner, focusComposer, openPlusMenu, PLATFORM_MOD, sendMessage, userBubbles, visibleOnly, waitForAgentIdle, waitForAgentStarted, waitForControlBanner } from './helpers/ui'

/**
 * The chat view keeps a reader who does not follow the tail in place while the agent's output arrives, and keeps a
 * follower at the bottom. Claude Code sends partial messages for progress counts. Each answer row appears
 * when the agent delivers the complete message.
 *
 * Each case holds the answer at a gate of the mock model, puts the reader where the case needs, then releases the
 * answer. A watch samples the reader's row in every frame between the release and the rest after the turn, so a jump
 * that a later frame corrects fails too.
 */

const VIEWPORT = { width: 1024, height: 600 }

/** About 155 characters: two lines of a paragraph at the width of the test. */
const FILLER = 'The reader keeps this paragraph in view while the agent writes more below it. '.repeat(2).trim()

/** The earlier answer that the reader reads: much taller than the view. */
const EARLIER_ANSWER = markedParagraphs('E', 24, FILLER)

/** The tall answer that arrives while the reader reads: about five views tall. */
const TALL_ANSWER = markedParagraphs('T', 40, FILLER)

/** The least growth of the content that shows that the tall answer arrived. */
const TALL_ANSWER_MIN_PX = 1000

/** The gate at which the mock model holds the answer of the current case. */
const ANSWER_GATE = 'chat-scroll-stability-live-answer'

/**
 * The sends of the case that sends messages of several lines. The defect that it guards needed the composer to shrink
 * and the thinking indicator to mount in one frame, which happened at about one send in three.
 */
const MULTI_LINE_SENDS = 6

/** The scroll-to-bottom button, which shows while the view is above the bottom. */
function scrollToBottomButton(page: Page) {
  return page.getByRole('button', { name: 'Scroll to Bottom' })
}

/** Open the view at the width of the test, and send the turn whose earlier answer the reader reads. */
async function seedEarlierAnswer(page: Page, script: ModelScript): Promise<void> {
  await page.setViewportSize(VIEWPORT)
  await waitForAgentStarted(page)
  await sendLongTurn(page, script, 'Reply with twenty-four paragraphs.', EARLIER_ANSWER, 'E23:')
}

/** Send `prompt`, whose answer the model holds at the gate, and wait until the model holds it. Returns its step. */
async function sendHeldTurn(page: Page, script: ModelScript, prompt: string, answer: string): Promise<number> {
  const step = await script.queue({ text: answer, gate: ANSWER_GATE })
  await sendMessage(page, script.prompt(prompt))
  await script.waitForGate(ANSWER_GATE)
  await waitForThinkingIndicator(page)
  return step
}

/** Release the held answer of `step`, and wait until the turn ends and the chat rests. */
async function releaseHeldTurn(page: Page, script: ModelScript, step: number): Promise<void> {
  await script.releaseGate(ANSWER_GATE)
  await script.waitForSteps(step + 1)
  await waitForAgentIdle(page)
  await waitForScrollRest(page)
}

/** A place of the reader above the bottom, and the action that puts the reader there. */
interface ReaderPlace {
  name: string
  place: (page: Page) => Promise<void>
}

const READER_PLACES: ReaderPlace[] = [
  // Just past the 2px tolerance of follow mode. The answer replaces the thinking indicator below the reader.
  {
    name: 'just above the bottom',
    place: page => wheelChatUp(page, 8),
  },
  {
    name: 'half a view above the bottom',
    place: page => wheelChatUp(page, VIEWPORT.height / 2),
  },
  {
    name: 'in the middle of the earlier answer',
    place: page => wheelChatUp(page, VIEWPORT.height * 1.5),
  },
  {
    name: 'at the top of the history',
    place: async (page) => {
      await chatScrollContainer(page).evaluate((container) => {
        container.scrollTop = 0
      })
      await waitForScrollRest(page)
    },
  },
]

test.describe('chat scroll stability while the agent works', () => {
  for (const { name, place } of READER_PLACES) {
    test(`keeps a reader ${name} in place when a tall answer arrives`, async ({ page, authenticatedWorkspace, modelScript }) => {
      await seedEarlierAnswer(page, modelScript)
      const step = await sendHeldTurn(page, modelScript, 'Reply with forty paragraphs.', TALL_ANSWER)
      await place(page)
      await expect(scrollToBottomButton(page), 'the reader left the bottom').toBeVisible()

      const before = await requireTopRow(page)
      const heightBefore = await readScrollHeight(page)
      const watch = await watchRow(page, before.seq)
      await releaseHeldTurn(page, modelScript, step)

      expect(await readScrollHeight(page) - heightBefore, 'the tall answer arrived below the reader').toBeGreaterThan(TALL_ANSWER_MIN_PX)
      await watch.expectStill('while the tall answer arrives')
      await expectRowHeld(page, before, 'after the tall answer arrives')
      await expect(scrollToBottomButton(page)).toBeVisible()
    })
  }

  test('keeps a reader in place while a turn delivers its messages one after another', async ({ page, authenticatedWorkspace, modelScript }) => {
    await seedEarlierAnswer(page, modelScript)
    // The first message calls a tool that needs no approval, so the turn continues with a second message. Claude Code
    // shows no row for its to-do tool, so the reader sees two answers arrive with a pause between them.
    const firstGate = 'chat-scroll-stability-live-first'
    const secondGate = 'chat-scroll-stability-live-second'
    const first = await modelScript.queue({
      text: markedParagraphs('A', 12, FILLER),
      toolCalls: [
        updateTodosToolCall(AgentProvider.CLAUDE_CODE, 'chat-scroll-stability-todos', [
          { step: 'Write the first part', status: 'completed' },
          { step: 'Write the second part', status: 'in_progress' },
        ]),
      ],
      gate: firstGate,
    })
    const second = await modelScript.queue({
      text: markedParagraphs('B', 20, FILLER),
      gate: secondGate,
    })
    await sendMessage(page, modelScript.prompt('Reply in two parts.'))
    await modelScript.waitForGate(firstGate)
    await waitForThinkingIndicator(page)
    await wheelChatUp(page, VIEWPORT.height * 1.5)

    const before = await requireTopRow(page)
    const heightBefore = await readScrollHeight(page)
    const watch = await watchRow(page, before.seq)
    await modelScript.releaseGate(firstGate)
    await modelScript.waitForSteps(first + 1)
    await modelScript.waitForGate(secondGate)
    await expect.poll(() => readScrollHeight(page), { message: 'the first message arrived below the reader' }).toBeGreaterThan(heightBefore + 300)
    await waitForScrollRest(page)
    const heightBetween = await readScrollHeight(page)
    await modelScript.releaseGate(secondGate)
    await modelScript.waitForSteps(second + 1)
    await waitForAgentIdle(page)
    await waitForScrollRest(page)

    expect(await readScrollHeight(page) - heightBetween, 'the second message arrived below the reader').toBeGreaterThan(500)
    await watch.expectStill('while the messages of the turn arrive')
    await expectRowHeld(page, before, 'after the turn ends')
  })

  test('keeps a follower at the bottom when a tall answer arrives', async ({ page, authenticatedWorkspace, modelScript }) => {
    await seedEarlierAnswer(page, modelScript)
    const step = await sendHeldTurn(page, modelScript, 'Reply with forty paragraphs.', TALL_ANSWER)
    await expectAtBottom(page, 'while the answer is held')

    await releaseHeldTurn(page, modelScript, step)

    await expectAtBottom(page, 'after the tall answer arrives')
    await expect(scrollToBottomButton(page)).toBeHidden()
  })

  test('keeps a follower at the bottom when the reader sends messages of several lines', async ({ page, authenticatedWorkspace, modelScript }) => {
    await seedEarlierAnswer(page, modelScript)
    // A message of several lines grows the composer, so the chat is shorter while the reader writes. The send
    // shrinks the composer again: the chat grows taller, and the browser moves the position up to keep the bottom of
    // the content at the bottom of the view. The thinking indicator mounts right after. That move is no move of the
    // reader, so the view follows the message and its answer.
    for (let send = 1; send <= MULTI_LINE_SENDS; send++) {
      await sendScriptedTurn(page, modelScript, {
        prompt: `Message ${send} has four lines.\nThis is its second line.\nThis is its third line.\nReply with its number.`,
        answer: `Reply ${send}.`,
        entry: 'insert',
      })
      await expectAtBottom(page, `after the answer to message ${send}`)
      await expect(scrollToBottomButton(page), `the reader still follows the tail after message ${send}`).toBeHidden()
    }
  })

  test.describe('multiline Send and Steer', () => {
    test.use({
      deviceScaleFactor: 2,
      reducedMotion: 'no-preference',
      agentWorkingDir: async ({}, use) => {
        const dir = createTestDirectory('steer-report-')
        await withCleanup(async () => {
          await writeFile(join(dir, 'report.txt'), 'Report outline.')
          await use(dir)
        }, () => rm(dir, { recursive: true, force: true }))
      },
    })

    async function withHeldMultilineSteer(page: Page, script: ModelScript, directory: string, lines: string[], readHistory = false) {
      await seedEarlierAnswer(page, script)
      const first = 'before-steer'
      const second = 'after-steer'
      await withCleanup(async () => {
        // Claude Code can defer its steer echo until the response ends. A file
        // read keeps the turn running while the tall answer waits for inspection.
        const start = await script.queue(
          { text: 'First answer.', gate: first },
          {
            toolCalls: [
              readToolCall(AgentProvider.CLAUDE_CODE, 'steer-report', join(directory, 'report.txt')),
            ],
          },
          { text: TALL_ANSWER, gate: second },
        )
        await sendMessage(page, script.prompt('Start the report.'))
        await script.waitForGate(first)
        await waitForThinkingIndicator(page)
        const menu = await openPlusMenu(page)
        await menu.getByRole('menuitemcheckbox', { name: 'Send and Steer' }).click()
        await closeComposerMenus(page)
        const composer = visibleOnly(page.getByTestId('composer-box'))
        const settlePadding = () => composer.evaluate(async (box) => {
          await Promise.all(box.getAnimations({ subtree: true })
            .filter(animation => animation instanceof CSSTransition && animation.transitionProperty === 'padding-bottom')
            .map(animation => animation.finished))
        })
        const height = await readViewportHeight(page)
        const editor = await focusComposer(page)
        // Keep the scenario marker on the last line without adding blank paragraphs.
        const prompt = script.prompt(lines.join('\n')).replace('\n\n', ' ')
        await enterMessageText(page, prompt, 'insert')
        await expect(composer).toHaveAttribute('data-expanded')
        await settlePadding()
        expect(await readViewportHeight(page)).toBeLessThan(height)
        if (await scrollToBottomButton(page).isVisible())
          await scrollToBottomButton(page).click()
        await expectAtBottom(page, 'before steering')
        await editor.press(`${PLATFORM_MOD}+Enter`)
        await expect(editor).toHaveText('')
        await expect(composer).not.toHaveAttribute('data-expanded')
        const queued = queuedInputRow(page, lines[0]!)
        await expectSteerAccepted(page, queued)
        await script.releaseGate(first)
        await script.waitForGate(second)
        await settlePadding()
        const request = await script.requestAt(start + 1)
        const native = nativeUserStrings(request.body).join('\n')
        await expect(queued).toHaveCount(0)
        const bubble = userBubbles(page).filter({ hasText: lines[0]! })
        await expect(bubble).toHaveCount(1)
        for (const line of lines) {
          expect(native).toContain(line)
          await expect(bubble).toContainText(line)
        }
        await waitForThinkingIndicator(page)
        await expectAtBottom(page, 'while the steered answer waits')
        await expect(scrollToBottomButton(page)).toBeHidden()
        const list = chatScrollContainer(page)
        const indicator = visibleOnly(list.getByTestId('thinking-indicator'))
        await expect(indicator).toBeInViewport({ ratio: 1 })
        const box = (await list.boundingBox())!
        const row = (await bubble.boundingBox())!
        const before = await readScrollHeight(page)
        expect(row.y).toBeGreaterThanOrEqual(box.y - 2)
        expect(row.y + row.height).toBeLessThanOrEqual(box.y + box.height + 2)
        await test.info().attach('held-steer', { body: await page.screenshot(), contentType: 'image/png' })
        if (readHistory) {
          await wheelChatUp(page, box.height / 2)
          await expect(scrollToBottomButton(page)).toBeVisible()
        }
        const anchor = readHistory
          ? await requireTopRow(page)
          : undefined
        const watch = anchor && await watchRow(page, anchor.seq)
        await script.releaseGate(second)
        await script.waitForSteps(start + 3)
        await waitForAgentIdle(page)
        await waitForScrollRest(page)
        const growth = await readScrollHeight(page) - before
        expect(growth).toBeGreaterThan(TALL_ANSWER_MIN_PX)
        if (anchor && watch) {
          await watch.expectStill('during the steered answer')
          await expectRowHeld(page, anchor, 'after steering')
          await expect(scrollToBottomButton(page)).toBeVisible()
          await scrollToBottomButton(page).click()
        }
        await expectAtBottom(page, 'after the steered answer')
        const finalParagraph = assistantBubbles(page).locator('p').filter({ hasText: /^T39: /u })
        await expect(finalParagraph).toBeInViewport({ ratio: 1 })
        await expect(scrollToBottomButton(page)).toBeHidden()
        const gap = await list.evaluate(el => el.scrollHeight - el.clientHeight - el.scrollTop)
        await test.info().attach('steer-geometry', {
          body: JSON.stringify({ box, row, growth, readHistory, gap }),
          contentType: 'application/json',
        })
        await test.info().attach('final-tail', { body: await page.screenshot(), contentType: 'image/png' })
      }, () => finishCleanup([
        script.releaseGateIfHeld(first),
        script.releaseGateIfHeld(second),
      ]))
    }

    const short = ['First steer line.', 'Final steer line.']
    for (const lines of [
      short,
      [
        short[0]!,
        'Include costs.',
        'Include dates.',
        short[1]!,
      ],
    ]) {
      test(`keeps all ${lines.length} lines and follows the answer`, async ({ page, authenticatedWorkspace, modelScript }) => {
        await withHeldMultilineSteer(page, modelScript, authenticatedWorkspace.workingDir!, lines)
      })
    }

    test('holds the row when the reader scrolls up after steering', async ({ page, authenticatedWorkspace, modelScript }) => {
      await withHeldMultilineSteer(page, modelScript, authenticatedWorkspace.workingDir!, short, true)
    })
  })

  test.describe('native control questions', () => {
    test.use({
      deviceScaleFactor: 2,
      reducedMotion: 'no-preference',
    })

    test('keeps bottom stickiness when a question arrives and after submitting the answer', async ({ page, authenticatedWorkspace, modelScript }) => {
      await seedEarlierAnswer(page, modelScript)
      const beforeQuestionGate = 'chat-scroll-question-arrive'
      const afterAnswerGate = 'chat-scroll-question-answer'
      await withCleanup(async () => {
        const start = await modelScript.queue(
          {
            toolCalls: [
              askUserQuestionToolCall(AgentProvider.CLAUDE_CODE, 'scroll-question-1', [
                {
                  question: 'Which deployment lane should we use?',
                  header: 'Lane',
                  options: [
                    { label: 'Canary', description: 'Roll out to canary first.' },
                    { label: 'Staging', description: 'Verify in staging.' },
                    { label: 'Production', description: 'Ship directly to production.' },
                  ],
                },
              ]),
            ],
            gate: beforeQuestionGate,
          },
          {
            text: TALL_ANSWER,
            gate: afterAnswerGate,
          },
        )

        await sendMessage(page, modelScript.prompt('Ask which lane to use, then write a long report.'))
        await modelScript.waitForGate(beforeQuestionGate)
        await waitForThinkingIndicator(page)
        await expectAtBottom(page, 'while waiting for the question')

        // Type a multiline chat draft while the agent works so question arrival
        // swaps out a tall draft at the same time ThinkingIndicator collapses
        // and the control banner mounts, and answer submission restores it.
        const composer = visibleOnly(page.getByTestId('composer-box'))
        const editor = await focusComposer(page)
        await enterMessageText(page, 'Saved draft line 1\nSaved draft line 2\nSaved draft line 3', 'insert')
        await expect(composer).toHaveAttribute('data-expanded')
        await waitForScrollRest(page)
        await expectAtBottom(page, 'with a multiline draft before the question arrives')

        await modelScript.releaseGate(beforeQuestionGate)
        await modelScript.waitForSteps(start + 1)
        const banner = await waitForControlBanner(page)
        await expect(banner).toContainText('Which deployment lane should we use?')
        await waitForScrollRest(page)
        await expectAtBottom(page, 'when the question arrives')
        await expect(scrollToBottomButton(page)).toBeHidden()

        await pickQuestionOption(banner, 'Staging')
        const submit = controlButton(page, 'submit')
        await expect(submit).toBeEnabled()
        await submit.click()
        await expectNoControlBanner(page)
        await expect(editor).toContainText('Saved draft line 3')
        await modelScript.waitForGate(afterAnswerGate)
        await waitForThinkingIndicator(page)
        await waitForScrollRest(page)
        await expectAtBottom(page, 'right after submitting the answer')
        await expect(scrollToBottomButton(page)).toBeHidden()

        await modelScript.releaseGate(afterAnswerGate)
        await modelScript.waitForSteps(start + 2)
        await waitForAgentIdle(page)
        await waitForScrollRest(page)
        await expectAtBottom(page, 'after the post-answer tall response completes')
        await expect(scrollToBottomButton(page)).toBeHidden()
        const finalParagraph = assistantBubbles(page).locator('p').filter({ hasText: /^T39: /u })
        await expect(finalParagraph).toBeInViewport({ ratio: 1 })
      }, () => finishCleanup([
        modelScript.releaseGateIfHeld(beforeQuestionGate),
        modelScript.releaseGateIfHeld(afterAnswerGate),
      ]))
    })

    test('keeps bottom stickiness when submitting a custom multiline answer via keyboard and holds a scrolled-up reader', async ({ page, authenticatedWorkspace, modelScript }) => {
      await seedEarlierAnswer(page, modelScript)
      const firstQuestionGate = 'chat-scroll-question-typed-1'
      const afterTypedGate = 'chat-scroll-question-typed-after'
      await withCleanup(async () => {
        const start = await modelScript.queue(
          {
            toolCalls: [
              askUserQuestionToolCall(AgentProvider.CLAUDE_CODE, 'scroll-question-typed', [
                {
                  question: 'Which custom target should we build?',
                  header: 'Target',
                  options: [
                    { label: 'Debug', description: 'Build debug target.' },
                    { label: 'Release', description: 'Build release target.' },
                  ],
                },
              ]),
            ],
            gate: firstQuestionGate,
          },
          {
            text: TALL_ANSWER,
            gate: afterTypedGate,
          },
        )

        await sendMessage(page, modelScript.prompt('Ask which target to build, then report results.'))
        await modelScript.waitForGate(firstQuestionGate)
        await waitForThinkingIndicator(page)
        // Scroll up first to verify a question arriving does not yank a reader away from history.
        await wheelChatUp(page, VIEWPORT.height * 1.5)
        await expect(scrollToBottomButton(page)).toBeVisible()
        const before = await requireTopRow(page)

        await modelScript.releaseGate(firstQuestionGate)
        await modelScript.waitForSteps(start + 1)
        const banner = await waitForControlBanner(page)
        await expect(banner).toContainText('Which custom target should we build?')
        await waitForScrollRest(page)
        await expectRowHeld(page, before, 'when a question arrives while scrolled up')
        await expect(scrollToBottomButton(page)).toBeVisible()

        // Return to the bottom, type a multiline custom answer, and submit via Enter.
        await scrollToBottomButton(page).click()
        await expectAtBottom(page, 'after returning to bottom before typing answer')
        const editor = await focusComposer(page)
        await enterMessageText(page, 'Custom line 1\nCustom line 2\nCustom line 3', 'insert')
        await editor.press(`${PLATFORM_MOD}+Enter`)
        await expectNoControlBanner(page)
        await modelScript.waitForGate(afterTypedGate)
        await waitForThinkingIndicator(page)
        await waitForScrollRest(page)
        await expectAtBottom(page, 'right after submitting the typed answer')
        await expect(scrollToBottomButton(page)).toBeHidden()

        await modelScript.releaseGate(afterTypedGate)
        await modelScript.waitForSteps(start + 2)
        await waitForAgentIdle(page)
        await waitForScrollRest(page)
        await expectAtBottom(page, 'after the post-typed-answer tall response completes')
        await expect(scrollToBottomButton(page)).toBeHidden()
        const finalParagraph = assistantBubbles(page).locator('p').filter({ hasText: /^T39: /u })
        await expect(finalParagraph).toBeInViewport({ ratio: 1 })
      }, () => finishCleanup([
        modelScript.releaseGateIfHeld(firstQuestionGate),
        modelScript.releaseGateIfHeld(afterTypedGate),
      ]))
    })
  })

  test('finishes the bottom animation when a paired touch start arrives late', async ({ page, authenticatedWorkspace, modelScript }) => {
    await seedEarlierAnswer(page, modelScript)
    await wheelChatUp(page, VIEWPORT.height)
    const button = scrollToBottomButton(page)
    await expect(button).toBeVisible()
    const list = chatScrollContainer(page)
    const handle = await list.elementHandle()
    try {
      await button.evaluate((button, list) => {
        const pointer = {
          pointerType: 'touch',
          pointerId: 42,
          buttons: 1,
          isPrimary: true,
          bubbles: true,
        }
        list.dispatchEvent(new PointerEvent('pointerdown', pointer))
        if (!(button instanceof HTMLButtonElement))
          throw new TypeError('The scroll control must be a button.')
        button.click()
        const touch = new Touch({ identifier: 42, target: list })
        list.dispatchEvent(new TouchEvent('touchstart', {
          touches: [touch],
          bubbles: true,
        }))
        list.dispatchEvent(new TouchEvent('touchend', { bubbles: true }))
        list.dispatchEvent(new PointerEvent('pointerup', { ...pointer, buttons: 0 }))
      }, handle)
      await expectAtBottom(page, 'after the delayed touch start')
      await expect(button).toBeHidden()
    }
    finally {
      await handle.dispose()
    }
  })

  test('follows the tail again when the reader returns to the bottom before the answer arrives', async ({ page, authenticatedWorkspace, modelScript }) => {
    await seedEarlierAnswer(page, modelScript)
    const step = await sendHeldTurn(page, modelScript, 'Reply with forty paragraphs.', TALL_ANSWER)
    await wheelChatUp(page, VIEWPORT.height)
    await scrollToBottomButton(page).click()
    await expectAtBottom(page, 'after the scroll-to-bottom button')

    await releaseHeldTurn(page, modelScript, step)

    await expectAtBottom(page, 'after the tall answer arrives')
    await expect(scrollToBottomButton(page)).toBeHidden()
  })

  test('returns to the tail when the reader sends a message from above, and follows its answer', async ({ page, authenticatedWorkspace, modelScript }) => {
    await seedEarlierAnswer(page, modelScript)
    await wheelChatUp(page, VIEWPORT.height * 1.5)
    await expect(scrollToBottomButton(page)).toBeVisible()

    const step = await sendHeldTurn(page, modelScript, 'Reply with forty paragraphs.', TALL_ANSWER)
    await expectAtBottom(page, 'after the send')

    await releaseHeldTurn(page, modelScript, step)

    await expectAtBottom(page, 'after the tall answer arrives')
    await expect(scrollToBottomButton(page)).toBeHidden()
  })
})
