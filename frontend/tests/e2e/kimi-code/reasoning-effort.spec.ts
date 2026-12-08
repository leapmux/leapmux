import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { expect } from '@playwright/test'
import { KIMI_ALTERNATE_OFF_EFFORT, KIMI_CONFIGURED_THINKING_EFFORT } from '../helpers/kimiEnvironment'
import { KIMI_MOCK_MODELS, MOCK_MODELS } from '../helpers/mockAgentEnvironment'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { currentNativeAgent, nativeOptionGroup } from '../helpers/nativeScenario'
import { chooseNativeModel, exerciseModelSwitchKeepsOption, exerciseNativeOption, exerciseRestoredNativeOption, expectEffortHiddenForModel, expectSettingsOptionsOffered, waitForNativeOptionApplied } from '../helpers/nativeSettings'
import { retryUntilPass } from '../helpers/retryUntilPass'
import { uniqueMarker } from '../helpers/shellArguments'
import { chooseSettingsOption, expectSettingsChip, expectSettingsOptionChosen, waitForNativeSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { kimiTest } from '../kimi-fixtures'
import { nativeContext } from './scenarios'

/** Open overrides that remove the pinned effort, so the agent opens as one that nobody chose an effort for. */
const UNSET_EFFORT = {
  optionValues: { effort: '' },
}

/** Require a native request of `model` at `effort`. Kimi sends the `model` of an alias, not the alias. */
function expectModelAtEffort(request: MockModelRequestRecord, model: string, effort: string): void {
  expect(request.body).toMatchObject({ model, reasoning_effort: effort })
}

kimiTest('sends the chosen effort into native turns before and after reload', async ({ native }) => {
  await exerciseNativeOption(native, {
    groupId: 'effort',
    value: 'low',
    nativeProof: (request) => {
      expect(request.body).toHaveProperty('reasoning_effort', 'low')
    },
  })
})

// The alternate thinking model takes the ladder of the default model and starts at Medium, so Low differs from its default
// (`kimi/settings.go`, `kimiModelTakesEffort`).
kimiTest('keeps the chosen effort after a model switch and a reload', async ({ native }) => {
  await exerciseModelSwitchKeepsOption(native, {
    kept: { groupId: 'effort', value: 'low' },
    model: KIMI_MOCK_MODELS.alternateThinking,
    nativeProof: request => expectModelAtEffort(request, MOCK_MODELS.deepseek, 'low'),
  })
})

/** The chip of an effort that nobody chose, while Kimi runs the configured Low. */
const CONFIGURED_CHIP = 'Low (configured)'

/**
 * Wait until the Worker runs an effort that nobody chose: it reports no effort, so it stores none, and it observes
 * `level`, the level that runs.
 */
async function waitForObservedEffort(context: ManagedNativeScenarioContext, level: string): Promise<void> {
  await retryUntilPass(async () => {
    const group = nativeOptionGroup(await currentNativeAgent(context), 'effort')
    expect(group?.currentValue ?? '', 'the Worker reports no effort that nobody chose').toBe('')
    expect(group?.observedValue, `the Worker observes ${level}`).toBe(level)
  })
}

// The plain model cannot think, so it offers no level (`kimi/catalog.go`, `kimiModelEfforts`), and the Worker clears
// the chosen level on the switch to it (`clearEffortUnsupportedByModel`). Kimi Code keeps a session's level across a
// model switch and never reads its configuration again, so the switch back would keep the `off` of the plain model.
// The provider states the level of the `[thinking]` table instead (`restateThinkingOnModelSwitch`): Low, which is
// neither the chosen Medium nor the High default of the model. Nobody chose Low, so the Worker observes it and stores
// no effort.
kimiTest('hides the effort for a model without levels and observes the configured level after the round trip', async ({ native }) => {
  const { page } = native
  await waitForNativeSettingsHydrated(page)
  await chooseSettingsOption(page, 'effort-medium')
  await waitForSettingsIdle(page)
  await waitForNativeOptionApplied(native, 'effort', 'medium')
  await expectEffortHiddenForModel(native, { model: KIMI_MOCK_MODELS.plain, effortGroupId: 'effort' })

  await chooseNativeModel(native, KIMI_MOCK_MODELS.thinking)
  await waitForObservedEffort(native, KIMI_CONFIGURED_THINKING_EFFORT)
  await expectSettingsChip(page, CONFIGURED_CHIP)
  const request = await sendNativeAnswer(native, 'Reply once after the model round trip.', `The configured level reached the next turn: ${uniqueMarker('ROUNDTRIP')}.`)
  expectModelAtEffort(request, MOCK_MODELS.zai, KIMI_CONFIGURED_THINKING_EFFORT)
})

// An agent that nobody chose an effort for states no level, so Kimi Code binds the level of its `[thinking]` table.
// The Worker observes that level and stores none, so every launch lets the configuration decide again.
kimiTest('runs the configured level for a new agent with no effort', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  const native = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await openNativeAgent(native, { overrides: UNSET_EFFORT })
  await waitForNativeSettingsHydrated(page)
  await waitForObservedEffort(native, KIMI_CONFIGURED_THINKING_EFFORT)
  await expectSettingsChip(page, CONFIGURED_CHIP)
  const request = await sendNativeAnswer(native, 'Reply once at the configured level.', `The configured level reached this turn: ${uniqueMarker('CONFIGURED')}.`)
  expectModelAtEffort(request, MOCK_MODELS.zai, KIMI_CONFIGURED_THINKING_EFFORT)
})

// Auto sends the thinking word `on`, which Kimi Code resolves to the model's own `default_effort` and which ignores the
// `[thinking]` table. Kimi Code reports the resolved level, so the menu must keep Auto by itself. A model switch keeps
// the resolved level of the old model, so Auto states `on` again for the new model.
kimiTest('applies Auto live as the model default and keeps it after a model switch and a reload', async ({ native }) => {
  const { page } = native
  await waitForNativeSettingsHydrated(page)
  // Medium first, so that the next request proves a change: Auto runs High, the default of the model.
  await chooseSettingsOption(page, 'effort-medium')
  await waitForSettingsIdle(page)
  const before = await waitForNativeOptionApplied(native, 'effort', 'medium')

  await chooseSettingsOption(page, 'effort-auto')
  await waitForSettingsIdle(page)
  const auto = await waitForNativeOptionApplied(native, 'effort', 'auto')
  expect(auto.agentSessionId, 'Auto applies without a new session').toBe(before.agentSessionId)
  await expectSettingsOptionChosen(page, 'effort-auto')
  const first = await sendNativeAnswer(native, 'Reply once at Auto.', `Auto reached this turn: ${uniqueMarker('AUTO')}.`)
  expectModelAtEffort(first, MOCK_MODELS.zai, 'high')

  await chooseNativeModel(native, KIMI_MOCK_MODELS.alternateThinking)
  await waitForNativeOptionApplied(native, 'effort', 'auto')
  await expectSettingsOptionChosen(page, 'effort-auto')
  const switched = await sendNativeAnswer(native, 'Reply once at Auto after the switch.', `Auto reached the new model: ${uniqueMarker('AUTOSWITCH')}.`)
  expectModelAtEffort(switched, MOCK_MODELS.deepseek, 'medium')

  await exerciseRestoredNativeOption(native, {
    groupId: 'effort',
    value: 'auto',
    nativeProof: request => expectModelAtEffort(request, MOCK_MODELS.deepseek, 'medium'),
  })
})

// On its OpenAI-compatible wire, Kimi Code refuses Off for a model with an effort ladder and no off effort
// ("off-needs-offeffort"). The default thinking model declares none, so it offers no Off. The alternate model declares
// one, so it offers Off, and Kimi sends that effort for it.
kimiTest('offers Off only for a model that declares an off effort, and sends that effort', async ({ native }) => {
  const { page } = native
  await waitForNativeSettingsHydrated(page)
  await retryUntilPass(() => expectSettingsOptionsOffered(page, 'effort', ['auto', 'high', 'medium', 'low']))

  await chooseNativeModel(native, KIMI_MOCK_MODELS.alternateThinking)
  await retryUntilPass(() => expectSettingsOptionsOffered(page, 'effort', ['auto', 'high', 'medium', 'low', 'off']))
  await chooseSettingsOption(page, 'effort-off')
  await waitForSettingsIdle(page)
  await waitForNativeOptionApplied(native, 'effort', 'off')
  await expectSettingsOptionChosen(page, 'effort-off')
  const request = await sendNativeAnswer(native, 'Reply once with thinking off.', `Thinking off reached this turn: ${uniqueMarker('OFF')}.`)
  expectModelAtEffort(request, MOCK_MODELS.deepseek, KIMI_ALTERNATE_OFF_EFFORT)
})
