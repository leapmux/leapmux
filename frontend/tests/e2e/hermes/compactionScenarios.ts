import type { NativeCompactionHold } from '../helpers/manualCompaction'
import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { expect } from '@playwright/test'
import { escapeRegExp } from '../../../src/lib/regexp'
import { expectCompactionNotice } from '../helpers/compaction'
import { HERMES_CONTEXT_WINDOW } from '../helpers/hermesEnvironment'
import { requestNativeCompaction } from '../helpers/manualCompaction'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { nativeScenarioModelContextText } from '../helpers/nativeScenario'
import { bashToolCall } from '../helpers/providerToolCalls'
import { printfMarkerCommand, uniqueMarker } from '../helpers/shellArguments'
import { assistantBubbles, sendMessage, waitForAgentIdle } from '../helpers/ui'

/** The opening of the prompt with which Hermes asks the model for a summary. */
export const SUMMARIZER_PATTERN = escapeRegExp('You are a summarization agent creating a context checkpoint.')

/** The name of the rule that answers the summarizer. One compaction can ask for several summaries. */
export const SUMMARY_RULE = 'the model summarizes the older messages'

/** The turns that Hermes keeps word for word: their text exceeds the tail of 10,000 tokens that it protects. */
const RECENT_TURNS = 6
const RECENT_TEXT = Array.from({ length: 260 }, (_, index) => `Recent note ${index} is about the parser and its ${index * 3} cases.`).join(' ')

/** The texts that tell the older context from its summary. */
interface CompactionMarkers {
  old: string
  summary: string
}

/**
 * Fill the session until Hermes has something to summarize, and answer its summarizer.
 * Hermes keeps the first exchange word for word, so the second one holds the text that the summary replaces.
 */
async function seedCompaction(context: ManagedNativeScenarioContext, hold: NativeCompactionHold = {}): Promise<CompactionMarkers> {
  const marker = uniqueMarker()
  const [old, summary] = [`HERMESOLD${marker}`, `HERMESSUMMARY${marker}`]
  await sendNativeAnswer(context, 'Record the first note.', 'The first note opens the session.')
  await sendNativeAnswer(context, 'Record the older note.', `The older note holds ${old}.`)
  for (let index = 0; index < RECENT_TURNS; index++)
    await sendNativeAnswer(context, `Record the recent note ${index}.`, `The recent note ${index}. ${RECENT_TEXT}`)
  await context.modelScript.rule({
    name: SUMMARY_RULE,
    when: { body: SUMMARIZER_PATTERN },
    respond: {
      text: `## Summary\nThe older note is about the cedar, and its marker is ${summary}.`,
      ...(hold.summaryGate !== undefined
        ? { gate: hold.summaryGate }
        : {}),
    },
  })
  return { old, summary }
}

function expectSummarized(context: ManagedNativeScenarioContext, request: MockModelRequestRecord, markers: CompactionMarkers): void {
  const text = nativeScenarioModelContextText(context, request)
  expect(text).toContain(markers.summary)
  expect(text).not.toContain(markers.old)
}

/** Run `/compact`, and prove that the next turn gets the summary in the place of the older messages. */
export async function exerciseHermesCompaction(context: ManagedNativeScenarioContext, hold: NativeCompactionHold = {}): Promise<void> {
  const { page, modelScript } = context
  const markers = await seedCompaction(context, hold)
  await requestNativeCompaction(context, hold)
  await expect.poll(async () => (await modelScript.status()).ruleMatches[SUMMARY_RULE] ?? 0, 'a native summary request reached the model').toBeGreaterThan(0)
  await waitForAgentIdle(page)
  await expectCompactionNotice(page)
  expectSummarized(context, await sendNativeAnswer(context, 'Continue after the summary.', 'The compacted session continued.'), markers)
}

/**
 * Let Hermes compact the session by itself, and prove that the model gets the summary.
 * The model reports a context that is almost full: after the last answer, or between two steps of a turn.
 */
export async function exerciseAutomaticCompaction(context: ManagedNativeScenarioContext, moment: 'before a turn' | 'inside a turn'): Promise<void> {
  const { page, modelScript } = context
  const markers = await seedCompaction(context)
  const full = { inputTokens: HERMES_CONTEXT_WINDOW * 0.9, outputTokens: 100 }
  const answer = 'The session continued after the automatic summary.'
  const start = await modelScript.queue(
    moment === 'before a turn'
      ? { text: 'This answer fills the context.', usage: full }
      : {
          toolCalls: [
            bashToolCall(context.provider, 'fill-context', printfMarkerCommand('FILLED-', 42)),
          ],
          usage: full,
        },
    { text: answer },
  )
  await sendMessage(page, modelScript.prompt('Fill the context.'))
  await modelScript.waitForSteps(start + 1)
  if (moment === 'before a turn') {
    await waitForAgentIdle(page)
    await sendMessage(page, modelScript.prompt('Continue in the full context.'))
  }
  await modelScript.waitForSteps(start + 2)
  await waitForAgentIdle(page)
  await expect(assistantBubbles(page).filter({ hasText: answer })).toHaveCount(1)
  expectSummarized(context, await modelScript.requestAt(start + 1), markers)
}
