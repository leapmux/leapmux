import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import { expect } from '@playwright/test'
import { antigravityTest } from '../antigravity-fixtures'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { chooseNativeModel, exerciseNativeOption, exerciseNativeOptionSequence, exerciseRestoredNativeOption, waitForNativeOptionApplied, waitForUnsetEffort } from '../helpers/nativeSettings'
import { uniqueMarker } from '../helpers/shellArguments'
import { chooseSettingsOption, expectSettingsChip, expectSettingsOptionChosen, offeredSettingsOptions, waitForNativeSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { nativeContext } from './scenarios'

const NEON_MODEL = 'gemini-4-neon'
const FLASH_MODEL = 'gemini-3.8-flash'

/**
 * The level that Auto runs on Neon and on Flash 3.8, and the level that a new Flash 3.8 agent with no effort runs on
 * it. Auto runs the model's own default level, by agy's rule for a model that is given no level: the server's default
 * for the model, otherwise Medium, otherwise the lowest level. The catalog of this environment states no server default
 * for either model, and both models offer Medium.
 *
 * A new agent runs the level that the Antigravity settings select when they select a variant of its model. In this
 * environment (agy 1.6.4 with a Gemini API key), agy reports `gemini-4-neon-high` as `defaultOverrideModelConfig`, so
 * Neon has configured effort High while Flash 3.8 has no configured effort and falls back to Medium.
 *
 * The Worker never stores a level that nobody chose: such an agent stores no effort, and the chip shows the level that
 * runs as observed.
 */
const MODEL_DEFAULT_LEVEL = 'MEDIUM'
/** The effort option of {@link MODEL_DEFAULT_LEVEL}, which the Worker observes while nobody chose an effort. */
const MODEL_DEFAULT_OBSERVED = 'medium'
const MODEL_DEFAULT_CHIP = 'Medium (configured)'
/** Neon's configured unchosen effort from agy 1.6.4's `defaultOverrideModelConfig` (`gemini-4-neon-high`). */
const NEON_CONFIGURED_LEVEL = 'HIGH'
const NEON_CONFIGURED_OBSERVED = 'high'
const NEON_CONFIGURED_CHIP = 'High (configured)'

function expectGoogleThinkingLevel(request: MockModelRequestRecord, level: string, model?: string) {
  expect(request.protocol).toBe('google-generative-language')
  if (model !== undefined) {
    expect(request.path).toContain(`/models/${model}:`)
  }
  expect(request.body).toHaveProperty('generationConfig.thinkingConfig.thinkingLevel', level)
}

antigravityTest('sends the selected native effort before and after reload', async ({ native }) => {
  await exerciseNativeOption(native, {
    groupId: 'effort',
    value: 'low',
    nativeProof: (request) => {
      expectGoogleThinkingLevel(request, 'LOW')
    },
  })
})

antigravityTest('sends the chosen Neon reasoning variant and restores it after reload', async ({ native }) => {
  await chooseNativeModel(native, NEON_MODEL)
  expect((await offeredSettingsOptions(native.page, 'effort'))[0]).toBe('auto')
  await exerciseNativeOptionSequence(native, {
    groupId: 'effort',
    steps: [
      { value: 'low', via: 'choose' },
      { value: 'high', via: 'choose' },
      { value: 'xhigh', via: 'choose' },
      { value: 'xhigh', via: 'reload' },
    ],
    nativeProof: (request, step) => {
      expectGoogleThinkingLevel(request, step.value.toUpperCase(), NEON_MODEL)
    },
  })
})

// The user changes the model alone, so the switch carries no effort, and the Worker clears XHigh, which Flash lacks
// (`clearEffortUnsupportedByModel`). The agent stops stating XHigh, and Flash runs the level that nobody chose. The
// language server of this environment reports `gemini-4-neon-high` as its default, so no Flash level is configured,
// and Flash runs its own default. The agent stores no effort, and the chip shows that level.
antigravityTest('drops a level that the new model lacks and runs the default of the new model', async ({ native }) => {
  await waitForNativeSettingsHydrated(native.page)
  await chooseNativeModel(native, NEON_MODEL)
  await chooseSettingsOption(native.page, 'effort-xhigh')
  await waitForSettingsIdle(native.page)
  await expectSettingsOptionChosen(native.page, 'effort-xhigh')
  await waitForNativeOptionApplied(native, 'effort', 'xhigh')

  await chooseNativeModel(native, FLASH_MODEL)
  await waitForUnsetEffort(native, MODEL_DEFAULT_OBSERVED)
  await expectSettingsChip(native.page, MODEL_DEFAULT_CHIP)

  const request = await sendNativeAnswer(native, 'Reply after switching to a narrower model.', 'The narrower model ran at its default effort.')
  expectGoogleThinkingLevel(request, MODEL_DEFAULT_LEVEL, FLASH_MODEL)
})

// A new agent that nobody chose an effort for runs the level that nobody chose, here Neon's configured level (High).
// The agent stores no effort, and the chip shows that level as configured, never Auto. Auto is a choice of its own: it
// applies live, runs the model's default (Medium), and stays Auto after a model switch and a reload.
antigravityTest('shows the level that runs for a new agent, and keeps Auto after a model switch and a reload', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  const native = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await openNativeAgent(native, {
    overrides: {
      model: NEON_MODEL,
      optionValues: { effort: '' },
    },
  })
  await waitForNativeSettingsHydrated(page)
  const unchosen = await waitForUnsetEffort(native, NEON_CONFIGURED_OBSERVED)
  await expectSettingsChip(page, NEON_CONFIGURED_CHIP)
  const first = await sendNativeAnswer(native, 'Reply once at the level that nobody chose.', `The unchosen level reached this turn: ${uniqueMarker('UNCHOSEN')}.`)
  expectGoogleThinkingLevel(first, NEON_CONFIGURED_LEVEL, NEON_MODEL)

  // Low first, so that the request at Auto proves a change.
  await chooseSettingsOption(page, 'effort-low')
  await waitForSettingsIdle(page)
  await waitForNativeOptionApplied(native, 'effort', 'low')
  const low = await sendNativeAnswer(native, 'Reply once at Low.', `Low reached this turn: ${uniqueMarker('LOW')}.`)
  expectGoogleThinkingLevel(low, 'LOW', NEON_MODEL)

  await chooseSettingsOption(page, 'effort-auto')
  await waitForSettingsIdle(page)
  const auto = await waitForNativeOptionApplied(native, 'effort', 'auto')
  expect(auto.agentSessionId, 'Auto applies without a new session').toBe(unchosen.agentSessionId)
  await expectSettingsOptionChosen(page, 'effort-auto')
  const atAuto = await sendNativeAnswer(native, 'Reply once at Auto.', `Auto reached this turn: ${uniqueMarker('AUTO')}.`)
  expectGoogleThinkingLevel(atAuto, MODEL_DEFAULT_LEVEL, NEON_MODEL)

  await chooseNativeModel(native, FLASH_MODEL)
  await waitForNativeOptionApplied(native, 'effort', 'auto')
  await expectSettingsOptionChosen(page, 'effort-auto')
  const switched = await sendNativeAnswer(native, 'Reply once at Auto after the switch.', `Auto reached the new model: ${uniqueMarker('AUTOSWITCH')}.`)
  expectGoogleThinkingLevel(switched, MODEL_DEFAULT_LEVEL, FLASH_MODEL)

  await exerciseRestoredNativeOption(native, {
    groupId: 'effort',
    value: 'auto',
    nativeProof: request => expectGoogleThinkingLevel(request, MODEL_DEFAULT_LEVEL, FLASH_MODEL),
  })
})
