import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { expect } from '@playwright/test'
import { droidTest } from '../droid-fixtures'
import { DROID_CONFIGURED_REASONING_EFFORT } from '../helpers/droidEnvironment'
import { DROID_MOCK_MODEL_IDS, MOCK_MODELS } from '../helpers/mockAgentEnvironment'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { currentNativeAgent, nativeOptionGroup } from '../helpers/nativeScenario'
import { chooseNativeModel, exerciseEffortModelRoundTrip, exerciseModelSwitchKeepsOption, exerciseNativeOption, exerciseRestoredNativeOption, waitForNativeOptionApplied } from '../helpers/nativeSettings'
import { uniqueMarker } from '../helpers/shellArguments'
import { chooseSettingsOption, expectSettingsChip, expectSettingsOptionChosen, waitForNativeSettingsHydrated, waitForSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { nativeContext } from './scenarios'
import { expectDroidNativeSettings } from './settingsUpdates'

/** Open overrides that remove the pinned effort, so the agent opens as one that nobody chose an effort for. */
const UNSET_EFFORT = {
  optionValues: { effort: '' },
}

/** Open overrides that store Auto, so the launch must state Auto. */
const AUTO_EFFORT = {
  optionValues: { effort: 'auto' },
}

/** The default level that Droid gives the custom models of the isolated settings: their own `reasoningEffort`. */
const CUSTOM_MODEL_DEFAULT_EFFORT = 'high'

/** The built-in model whose effort ladder both effort specs use. */
const BUILT_IN_MODEL = 'claude-fable-5.1'

/** Droid sends a built-in model to the mock through its own Anthropic route. */
const BUILT_IN_ROUTE = '/v1/api/llm/a/v1/messages'

/**
 * Wait until the Worker stores no effort for the selected agent and observes `level`, the level that Droid runs while
 * nobody chose an effort.
 */
async function expectObservedEffort(context: ManagedNativeScenarioContext, level: string): Promise<void> {
  await expect.poll(async () => {
    const group = nativeOptionGroup(await currentNativeAgent(context), 'effort')
    return { current: group?.currentValue, observed: group?.observedValue }
  }, `the Worker stores no effort and observes ${level}`).toEqual({ current: '', observed: level })
}

/** Require a request of a built-in model, through Droid's Anthropic route, at `effort`. */
function expectBuiltInModelAtEffort(request: MockModelRequestRecord, model: string, effort: string): void {
  expect(request.path).toBe(BUILT_IN_ROUTE)
  expect(request.body).toMatchObject({
    model,
    output_config: { effort },
  })
}

droidTest.describe('Factory Droid settings', () => {
  droidTest('sends a built-in model effort to the isolated mock', async ({ native, page }) => {
    await exerciseNativeOption(native, {
      groupId: 'effort',
      value: 'high',
      prepare: async () => {
        await waitForSettingsHydrated(page)
        await chooseSettingsOption(page, `model-${BUILT_IN_MODEL}`)
        await waitForSettingsIdle(page)
      },
      nativeProof: async (request) => {
        expect(request.path).toBe(BUILT_IN_ROUTE)
        expect(request.body).toMatchObject({
          model: BUILT_IN_MODEL,
          output_config: { effort: 'high' },
        })
        await expectDroidNativeSettings(native, { modelId: BUILT_IN_MODEL, reasoningEffort: 'high' })
      },
    })

    await chooseSettingsOption(page, `model-${DROID_MOCK_MODEL_IDS.primary}`)
    await waitForSettingsIdle(page)
  })
})

droidTest.describe('Factory Droid effort of a new agent', () => {
  // An agent that nobody chose an effort for states no level, so Droid runs the level of its settings
  // (`DROID_CONFIGURED_REASONING_EFFORT`), not High, the default of the custom model. The Worker never stores that
  // level, so every launch keeps following the settings: the menu selects no level, and the chip states the level that
  // runs.
  droidTest('runs the configured level for a new agent with no effort', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
    const native = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    await openNativeAgent(native, { overrides: UNSET_EFFORT })
    await waitForNativeSettingsHydrated(page)
    await expectObservedEffort(native, DROID_CONFIGURED_REASONING_EFFORT)
    await expectSettingsChip(page, 'Low (configured)')
    await expectDroidNativeSettings(native, { modelId: DROID_MOCK_MODEL_IDS.primary, reasoningEffort: DROID_CONFIGURED_REASONING_EFFORT })
    const request = await sendNativeAnswer(native, 'Reply once at the configured level.', `The configured level reached this turn: ${uniqueMarker('CONFIGURED')}.`)
    expect(request.body).toMatchObject({ model: MOCK_MODELS.droid, reasoning_effort: DROID_CONFIGURED_REASONING_EFFORT })
  })

  // A launch with Auto stored states no level, so Droid starts at the configured level. Start then states the default of
  // the model (`droid/start.go`, `stateLaunchAutoEffort`): High for the custom model, not the configured Low.
  droidTest('runs the model default for an agent that opens with Auto', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
    const native = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    await openNativeAgent(native, { overrides: AUTO_EFFORT })
    await waitForNativeSettingsHydrated(page)
    await waitForNativeOptionApplied(native, 'effort', 'auto')
    await expectSettingsOptionChosen(page, 'effort-auto')
    await expectDroidNativeSettings(native, { modelId: DROID_MOCK_MODEL_IDS.primary, reasoningEffort: CUSTOM_MODEL_DEFAULT_EFFORT })
    const request = await sendNativeAnswer(native, 'Reply once at Auto.', `Auto reached this turn: ${uniqueMarker('AUTOSTART')}.`)
    expect(request.body).toMatchObject({ model: MOCK_MODELS.droid, reasoning_effort: CUSTOM_MODEL_DEFAULT_EFFORT })
  })
})

droidTest.describe('Factory Droid Auto effort', () => {
  // Droid has no automatic level, so Auto states the model's own default through `update_session_settings`, live
  // (`droid/settings.go`). Droid reports that default as a concrete level, so the menu must keep Auto by itself, also
  // after a model switch, which states the default of the new model again, and after a reload.
  droidTest('applies Auto live as the model default and keeps it after a model switch and a reload', async ({ native, page }) => {
    await waitForNativeSettingsHydrated(page)
    await chooseNativeModel(native, BUILT_IN_MODEL)
    // Low first, so that the next request proves a change: Auto runs High, the default of Fable.
    await chooseSettingsOption(page, 'effort-low')
    await waitForSettingsIdle(page)
    const before = await waitForNativeOptionApplied(native, 'effort', 'low')

    await chooseSettingsOption(page, 'effort-auto')
    await waitForSettingsIdle(page)
    const auto = await waitForNativeOptionApplied(native, 'effort', 'auto')
    expect(auto.agentSessionId, 'Auto applies without a new session').toBe(before.agentSessionId)
    await expectSettingsOptionChosen(page, 'effort-auto')
    await expectDroidNativeSettings(native, { modelId: BUILT_IN_MODEL, reasoningEffort: 'high' })
    const first = await sendNativeAnswer(native, 'Reply once at Auto.', `Auto reached this turn: ${uniqueMarker('AUTO')}.`)
    expectBuiltInModelAtEffort(first, BUILT_IN_MODEL, 'high')

    await chooseNativeModel(native, 'claude-opus-5')
    await waitForNativeOptionApplied(native, 'effort', 'auto')
    await expectSettingsOptionChosen(page, 'effort-auto')
    await expectDroidNativeSettings(native, { modelId: 'claude-opus-5', reasoningEffort: 'high' })
    const switched = await sendNativeAnswer(native, 'Reply once at Auto after the switch.', `Auto reached the new model: ${uniqueMarker('AUTOSWITCH')}.`)
    expectBuiltInModelAtEffort(switched, 'claude-opus-5', 'high')

    await exerciseRestoredNativeOption(native, {
      groupId: 'effort',
      value: 'auto',
      nativeProof: request => expectBuiltInModelAtEffort(request, 'claude-opus-5', 'high'),
    })
  })
})

droidTest.describe('Factory Droid model switch', () => {
  // The native session keeps the effort when the new model supports it. The two built-in models share the ladder.
  droidTest('keeps the chosen effort after a model switch and a reload', async ({ native, page }) => {
    await exerciseModelSwitchKeepsOption(native, {
      prepare: async () => {
        await waitForSettingsHydrated(page)
        await chooseSettingsOption(page, `model-${BUILT_IN_MODEL}`)
        await waitForSettingsIdle(page)
      },
      kept: { groupId: 'effort', value: 'low' },
      model: 'claude-opus-5',
      nativeProof: (request) => {
        expect(request.path).toBe(BUILT_IN_ROUTE)
        expect(request.body).toMatchObject({
          model: 'claude-opus-5',
          output_config: { effort: 'low' },
        })
      },
    })
  })

  // The static effort group lists Auto and Droid's four levels until the running agent reports the live ladder of each
  // model (`droid/catalog.go`). A built-in model adds Xhigh and Max to the ladder of a custom model, and each model that
  // states a default offers Auto. The menu of the built-in model must be the same before and after a trip through a
  // custom model, which lacks Max, so Droid settles the custom model's default, High, and keeps it on the way back.
  droidTest('keeps one effort menu over a round trip through a model without the chosen level', async ({ native }) => {
    await exerciseEffortModelRoundTrip(native, {
      effortGroupId: 'effort',
      model: BUILT_IN_MODEL,
      chosen: 'max',
      via: DROID_MOCK_MODEL_IDS.alternate,
      viaEfforts: ['auto', 'off', 'low', 'medium', 'high'],
      settled: 'high',
      nativeProof: (request) => {
        expect(request.path).toBe(BUILT_IN_ROUTE)
        expect(request.body).toMatchObject({
          model: BUILT_IN_MODEL,
          output_config: { effort: 'high' },
        })
      },
    })
  })
})
