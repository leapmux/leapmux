import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import { expect } from '@playwright/test'
import { MOCK_MODELS, MOCK_PROVIDER_IDS, OPENCODE_FAMILY_PLAIN_MODEL_ID } from '../helpers/mockAgentEnvironment'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { chooseNativeModel, exerciseModelSwitchKeepsOption, exerciseNativeOption, exerciseRestoredNativeOption, expectEffortHiddenForModel, waitForNativeOptionApplied, waitForUnsetEffort } from '../helpers/nativeSettings'
import { withNativeWorker } from '../helpers/nativeWorker'
import { chooseSettingsOption, expectSettingsChip, expectSettingsOptionChosen, expectUnsetEffortChip, waitForNativeSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { mimoTest } from '../mimo-fixtures'
import { nativeContext } from './scenarios'

/** The default model of the MiMo fixture, which offers every reasoning variant. */
const MIMO_MODEL = `${MOCK_PROVIDER_IDS.openCode}/${MOCK_MODELS.zai}`

/** The variant that the MiMo configuration of the private Worker below gives the build agent. */
const CONFIGURED_VARIANT = 'low'

/** The effort chip of an agent that nobody chose an effort for, while MiMo runs {@link CONFIGURED_VARIANT}. */
const CONFIGURED_CHIP = 'Low (configured)'

/** Require a request on the fixture model that runs no variant: the mock model receives no `reasoning_effort`. */
function expectModelOptions(request: MockModelRequestRecord): void {
  expect(request.body).toMatchObject({ model: MOCK_MODELS.zai })
  expect(request.body).not.toHaveProperty('reasoning_effort')
}

/**
 * Return the inline MiMo configuration `content` with the build agent configured on the fixture model at
 * {@link CONFIGURED_VARIANT}. MiMo applies an agent's variant to a prompt that states none, when the prompt's model is
 * the agent's configured model.
 */
function withBuildAgentVariant(content: string | undefined): string {
  if (!content)
    throw new Error('The MiMo agent variant test requires the inline MiMo configuration of the suite.')
  const config = JSON.parse(content) as { agent?: Record<string, unknown> }
  return JSON.stringify({
    ...config,
    agent: {
      ...config.agent,
      build: { model: MIMO_MODEL, variant: CONFIGURED_VARIANT },
    },
  })
}

mimoTest('sends the chosen effort into native turns before and after reload', async ({ native, page }) => {
  await exerciseNativeOption(native, {
    groupId: 'effort',
    value: 'low',
    prepare: async () => {
      await chooseSettingsOption(page, `model-${MOCK_PROVIDER_IDS.openCode}/${MOCK_MODELS.pi}`)
      await waitForSettingsIdle(page)
    },
    nativeProof: (request) => {
      expect(request.body).toHaveProperty('reasoning_effort', 'low')
    },
  })
})

// MiMo keeps the model, the effort, and the mode as LeapMux state, so the next prompt must state both after a switch.
mimoTest('keeps the chosen effort after a model switch and a reload', async ({ native }) => {
  await exerciseModelSwitchKeepsOption(native, {
    kept: { groupId: 'effort', value: 'low' },
    model: `${MOCK_PROVIDER_IDS.openCode}/${MOCK_MODELS.pi}`,
    nativeProof: (request) => {
      expect(request.body).toMatchObject({ model: MOCK_MODELS.pi, reasoning_effort: 'low' })
    },
  })
})

// The plain model declares no variant, so MiMo offers it no effort (`mimo/catalog.go`, `mimoEfforts`). The Worker
// clears the chosen level on the switch to it (`clearEffortUnsupportedByModel`, MiMo manages its effort), and the
// switch back keeps the effort absent. The prompt then states no variant, so MiMo's configuration decides: the suite
// configuration gives the build agent no variant, so the request states no effort, and the chip says so.
mimoTest('hides the effort for a model without levels and leaves no effort after the round trip', async ({ native }) => {
  const { page } = native
  await waitForNativeSettingsHydrated(page)
  await chooseNativeModel(native, MIMO_MODEL)
  await chooseSettingsOption(page, 'effort-low')
  await waitForSettingsIdle(page)
  await waitForNativeOptionApplied(native, 'effort', 'low')

  await expectEffortHiddenForModel(native, { model: OPENCODE_FAMILY_PLAIN_MODEL_ID, effortGroupId: 'effort' })

  await chooseNativeModel(native, MIMO_MODEL)
  await waitForUnsetEffort(native, '')
  await expectUnsetEffortChip(page)
  const request = await sendNativeAnswer(native, 'Reply once after the model round trip.', 'MiMo answered after the round trip.')
  expectModelOptions(request)
})

// Auto states the variant `default` in each prompt (`mimo/catalog.go`, `resolveEffort`). MiMo takes a prompt's variant
// first, and the fixture model defines no `default` variant, so the request runs the model's own options and states no
// effort. The choice applies at the next prompt, and no readback replaces it after a reload. The fixture pins High.
mimoTest('choosing Auto runs the model options and stays selected after a reload', async ({ native }) => {
  const { page } = native
  await waitForNativeSettingsHydrated(page)
  await chooseSettingsOption(page, 'effort-auto')
  await waitForSettingsIdle(page)
  await waitForNativeOptionApplied(native, 'effort', 'auto')
  await expectSettingsOptionChosen(page, 'effort-auto')
  const live = await sendNativeAnswer(native, 'Reply once at the automatic effort.', 'MiMo answered at the automatic effort.')
  expectModelOptions(live)
  await exerciseRestoredNativeOption(native, { groupId: 'effort', value: 'auto', nativeProof: expectModelOptions })
})

// A new agent that nobody chose an effort for states none, so MiMo runs the variant that its configuration gives the
// build agent. The agent observes that level and stores no effort, so the chip reads "Low (configured)" and every
// later prompt still states no variant. Auto then runs the model's own options in place of that variant.
mimoTest('a new agent runs the agent variant of the MiMo configuration, and Auto ignores it', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  const native = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await withNativeWorker(
    native.leapmuxServer,
    {
      dataDirPrefix: 'mimo-agent-variant-worker',
      workerName: 'MiMo agent variant Worker',
      env: {
        MIMOCODE_CONFIG_CONTENT: withBuildAgentVariant(native.leapmuxServer.agentEnv?.MIMOCODE_CONFIG_CONTENT),
      },
    },
    async ({ server }) => {
      const context = { ...native, leapmuxServer: server }
      await openNativeAgent(context, {
        directoryPrefix: 'mimo-agent-variant-',
        overrides: {
          optionValues: { effort: '' },
        },
      })
      await waitForUnsetEffort(context, CONFIGURED_VARIANT)
      await expectSettingsChip(page, CONFIGURED_CHIP)
      const configured = await sendNativeAnswer(context, 'Reply once at the configured variant.', 'MiMo answered at the configured variant.')
      expect(configured.body).toMatchObject({ model: MOCK_MODELS.zai, reasoning_effort: CONFIGURED_VARIANT })

      await chooseSettingsOption(page, 'effort-auto')
      await waitForSettingsIdle(page)
      await waitForNativeOptionApplied(context, 'effort', 'auto')
      await expectSettingsOptionChosen(page, 'effort-auto')
      const automatic = await sendNativeAnswer(context, 'Reply once at the automatic effort.', 'MiMo answered at the automatic effort.')
      expectModelOptions(automatic)
    },
  )
})
