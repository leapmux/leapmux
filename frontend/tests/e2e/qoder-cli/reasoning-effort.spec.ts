import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { create } from '@bufbuild/protobuf'
import { expect } from '@playwright/test'
import { UNSET_EFFORT_LABEL, unsetEffortLabel } from '../../../src/components/chat/settingsGroups'
import { AvailableOptionGroupSchema, AvailableOptionSchema } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { MOCK_MODELS, QODER_ALTERNATE_MODEL_ID, QODER_MODEL_ID, QODER_REASONING_MODEL_ID } from '../helpers/mockAgentEnvironment'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { chooseNativeModel, exerciseModelSwitchKeepsOption, exerciseNativeOption, exerciseNativeOptionSequence, exerciseRestoredNativeOption, waitForNativeOptionApplied, waitForUnsetEffort } from '../helpers/nativeSettings'
import { QODER_CONFIGURED_EFFORT, QODER_MODEL_DEFAULT_EFFORT } from '../helpers/qoderEnvironment'
import { uniqueMarker } from '../helpers/shellArguments'
import { chooseSettingsOption, expectSettingsChip, expectSettingsOptionChosen, waitForNativeSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { qoderTest } from '../qoder-fixtures'

/** Require a native request of `model` at `effort`. */
function expectModelAtEffort(request: MockModelRequestRecord, model: string, effort: string): void {
  expect(request.body).toMatchObject({ model, reasoning_effort: effort })
}

/** Choose an effort in the settings menu and wait until the Worker applies it. */
async function chooseEffort(native: ManagedNativeScenarioContext, effort: string): Promise<void> {
  await chooseSettingsOption(native.page, `effort-${effort}`)
  await waitForSettingsIdle(native.page)
  await waitForNativeOptionApplied(native, 'effort', effort)
  await expectSettingsOptionChosen(native.page, `effort-${effort}`)
}

qoderTest.describe('Qoder CLI effort and session goal', () => {
  qoderTest('uses the selected reasoning effort in the next native model request', async ({ native }) => {
    const effortChip = native.page.locator('[data-testid="composer-effort-trigger"]:visible')
    const prior = 'PRIOR_QODER_EFFORT_CONTEXT'
    await exerciseNativeOption(native, {
      groupId: 'effort',
      value: 'low',
      // A first turn opens the native session, and the proof finds its context after the change.
      prepare: async () => {
        await sendNativeAnswer(native, 'Remember the effort context marker.', prior)
      },
      nativeProof: (request) => {
        expect(request.body).toMatchObject({ reasoning_effort: 'low' })
        expect(JSON.stringify(request.body)).toContain(prior)
      },
    })
    await expect(effortChip).toContainText('Low')
  })

  // Each change applies live through `set_model` on the running model. Auto sends a null effort, which drops the level
  // of the model, so the next request runs the model's own default.
  qoderTest('returns to the automatic effort after a concrete level', async ({ native }) => {
    await sendNativeAnswer(native, 'Reply once before the effort changes.', 'The first turn answered.')
    await exerciseNativeOptionSequence(native, {
      groupId: 'effort',
      steps: [
        { value: 'low', via: 'choose' },
        { value: 'auto', via: 'choose' },
        { value: 'auto', via: 'reload' },
      ],
      nativeProof: (request, step) => {
        if (step.value === 'low')
          expect(request.body).toMatchObject({ reasoning_effort: 'low' })
        else
          expect(request.body).toMatchObject({ reasoning_effort: QODER_MODEL_DEFAULT_EFFORT })
      },
    })
  })
})

qoderTest.describe('Qoder CLI model switch', () => {
  // A model switch carries the chosen effort, because Qoder keeps an effort for each model. The alternate mock model
  // declares no reasoning, so Qoder sends no effort for it. The native proof is the model, and the kept setting comes
  // from the helper. A first turn opens the native session, as the effort test above does.
  qoderTest('keeps the chosen effort after a model switch and a reload', async ({ native }) => {
    await exerciseModelSwitchKeepsOption(native, {
      prepare: async () => {
        await sendNativeAnswer(native, 'Reply once before the effort changes.', 'The first turn answered.')
      },
      kept: { groupId: 'effort', value: 'low' },
      model: QODER_ALTERNATE_MODEL_ID,
      nativeProof: (request) => {
        expect(request.body).toMatchObject({ model: MOCK_MODELS.qoder })
      },
    })
  })

  // The second reasoning model prefers High in the Qoder settings, and Qoder keeps an effort for each model. A switch
  // that stated no effort would run that preference, or the level that the session gave the model before. Each switch
  // therefore states the chosen level, or Auto as a null effort, which runs the model's own default.
  qoderTest('keeps a level and Auto across switches between two reasoning models and a reload', async ({ native }) => {
    await waitForNativeSettingsHydrated(native.page)
    await sendNativeAnswer(native, 'Reply once before the effort changes.', 'The first turn answered.')
    await chooseEffort(native, 'low')
    const low = await sendNativeAnswer(native, 'Reply once at Low.', `Low reached this turn: ${uniqueMarker('LOW')}.`)
    expectModelAtEffort(low, MOCK_MODELS.deepseek, 'low')

    await chooseNativeModel(native, QODER_REASONING_MODEL_ID)
    await waitForNativeOptionApplied(native, 'effort', 'low')
    await expectSettingsOptionChosen(native.page, 'effort-low')
    const kept = await sendNativeAnswer(native, 'Reply once at Low after the switch.', `Low reached the second model: ${uniqueMarker('LOWSWITCH')}.`)
    expectModelAtEffort(kept, MOCK_MODELS.qoderReasoning, 'low')

    await chooseNativeModel(native, QODER_MODEL_ID)
    await chooseEffort(native, 'auto')
    const auto = await sendNativeAnswer(native, 'Reply once at Auto.', `Auto reached this turn: ${uniqueMarker('AUTO')}.`)
    expectModelAtEffort(auto, MOCK_MODELS.deepseek, QODER_MODEL_DEFAULT_EFFORT)

    // The second model still holds Low from the first switch, and prefers High.
    await chooseNativeModel(native, QODER_REASONING_MODEL_ID)
    await waitForNativeOptionApplied(native, 'effort', 'auto')
    await expectSettingsOptionChosen(native.page, 'effort-auto')
    const switched = await sendNativeAnswer(native, 'Reply once at Auto after the switch.', `Auto reached the second model: ${uniqueMarker('AUTOSWITCH')}.`)
    expectModelAtEffort(switched, MOCK_MODELS.qoderReasoning, QODER_MODEL_DEFAULT_EFFORT)

    await exerciseRestoredNativeOption(native, {
      groupId: 'effort',
      value: 'auto',
      nativeProof: request => expectModelAtEffort(request, MOCK_MODELS.qoderReasoning, QODER_MODEL_DEFAULT_EFFORT),
    })
  })
})

qoderTest.describe('Qoder CLI new agent effort', () => {
  // A new agent states no effort, so Qoder runs the preference of the model in its settings, and `get_settings`
  // reports that level. Nobody chose it, so the agent stores no effort and shows the level as the configured one. The
  // first model has no preference: Qoder reports no level, and the chip states that the configuration decides.
  qoderTest('runs the configured level, or the model default when none is configured', async ({ native }) => {
    await waitForNativeSettingsHydrated(native.page)
    await waitForUnsetEffort(native, '')
    await expectSettingsChip(native.page, UNSET_EFFORT_LABEL)
    const unset = await sendNativeAnswer(native, 'Reply once with no effort.', `The unset effort reached this turn: ${uniqueMarker('UNSET')}.`)
    expectModelAtEffort(unset, MOCK_MODELS.deepseek, QODER_MODEL_DEFAULT_EFFORT)

    await openNativeAgent(native, {
      overrides: { model: QODER_REASONING_MODEL_ID },
    })
    await waitForNativeSettingsHydrated(native.page)
    await waitForUnsetEffort(native, QODER_CONFIGURED_EFFORT)
    await expectSettingsChip(native.page, unsetEffortLabel(create(AvailableOptionGroupSchema, {
      observedValue: QODER_CONFIGURED_EFFORT,
      options: [
        create(AvailableOptionSchema, { id: QODER_CONFIGURED_EFFORT, name: 'High' }),
      ],
    })))
    const configured = await sendNativeAnswer(native, 'Reply once at the configured level.', `The configured level reached this turn: ${uniqueMarker('CONFIGURED')}.`)
    expectModelAtEffort(configured, MOCK_MODELS.qoderReasoning, QODER_CONFIGURED_EFFORT)
  })
})
