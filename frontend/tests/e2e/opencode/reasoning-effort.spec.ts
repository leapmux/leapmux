import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import { expect } from '@playwright/test'
import { MOCK_MODELS, MOCK_PROVIDER_IDS, OPENCODE_FAMILY_PLAIN_MODEL_ID } from '../helpers/mockAgentEnvironment'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { chooseNativeModel, exerciseEffortModelRoundTrip, exerciseModelSwitchKeepsOption, exerciseRestoredNativeOption, waitForNativeOptionApplied, waitForUnsetEffort } from '../helpers/nativeSettings'
import { withNativeWorker } from '../helpers/nativeWorker'
import { chooseSettingsOption, expectSettingsOptionChosen, expectUnsetEffortChip, waitForNativeSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { opencodeTest } from '../opencode-fixtures'
import { nativeContext } from './scenarios'
import { exercisePlanAndEffort } from './settingsScenario'

/** Require a request on `model` that runs no variant: the mock model receives no `reasoning_effort`. */
function expectModelDefault(request: MockModelRequestRecord, model: string): void {
  expect(request.body).toMatchObject({ model })
  expect(request.body).not.toHaveProperty('reasoning_effort')
}

/** The variant that the OpenCode configuration of the private Worker below gives the build agent. */
const CONFIGURED_VARIANT = 'low'

/**
 * Return the inline OpenCode configuration `content` with the build agent configured on the fixture model at
 * {@link CONFIGURED_VARIANT}. A session that states no model inherits the agent's model and runs that variant.
 */
function withBuildAgentVariant(content: string | undefined): string {
  if (!content)
    throw new Error('The OpenCode agent variant test requires the inline OpenCode configuration of the suite.')
  const config = JSON.parse(content) as { agents?: Record<string, unknown> }
  return JSON.stringify({
    ...config,
    agents: {
      ...config.agents,
      build: {
        model: { providerID: MOCK_PROVIDER_IDS.openCode, model: MOCK_MODELS.zai, variant: CONFIGURED_VARIANT },
      },
    },
  })
}

opencodeTest('keeps its Plan mode and effort after a turn and reload', async ({ native }) => {
  await exercisePlanAndEffort(native, 'effort')
})

// OpenCode resets the effort to its first variant when the model changes, and it sends the reset in a
// notification before it answers the model request. Both models offer high, which differs from that reset.
opencodeTest('keeps the chosen effort after a model switch and a reload', async ({ native }) => {
  await exerciseModelSwitchKeepsOption(native, {
    kept: { groupId: 'effort', value: 'variant:high' },
    model: `${MOCK_PROVIDER_IDS.openCode}/${MOCK_MODELS.pi}`,
    nativeProof: (request) => {
      expect(request.body).toMatchObject({ model: MOCK_MODELS.pi, reasoning_effort: 'high' })
    },
  })
})

// Native clients keep an independent effort preference for each model. Returning to the reasoning model restores
// its previous choice after a model without variants hid the control.
opencodeTest('hides the effort for a model without variants and restores the previous model preference', async ({ native }) => {
  await exerciseEffortModelRoundTrip(native, {
    effortGroupId: 'effort',
    model: `${MOCK_PROVIDER_IDS.openCode}/${MOCK_MODELS.zai}`,
    chosen: 'variant:low',
    via: OPENCODE_FAMILY_PLAIN_MODEL_ID,
    viaEfforts: 'hidden',
    settled: 'variant:low',
    nativeProof: (request) => {
      expect(request.body).toMatchObject({ model: MOCK_MODELS.zai })
      expect(request.body).toMatchObject({ reasoning_effort: 'low' })
    },
  })
})

// Auto selects the model without a variant, live (`opencode/settings.go`, `UpdateSettings`), so the model runs its
// own settings. The agent keeps its own record of the choice, because OpenCode reports Auto only as a selection
// without a variant. No readback replaces Auto after a reload or a model switch. The fixture pins High.
opencodeTest('choosing Auto runs the model default and stays after a reload and a model switch', async ({ native }) => {
  const { page } = native
  await waitForNativeSettingsHydrated(page)
  await chooseSettingsOption(page, 'effort-auto')
  await waitForSettingsIdle(page)
  await waitForNativeOptionApplied(native, 'effort', 'auto')
  await expectSettingsOptionChosen(page, 'effort-auto')
  const live = await sendNativeAnswer(native, 'Reply once at the automatic effort.', 'OpenCode answered at the automatic effort.')
  expectModelDefault(live, MOCK_MODELS.zai)
  await exerciseRestoredNativeOption(native, {
    groupId: 'effort',
    value: 'auto',
    nativeProof: request => expectModelDefault(request, MOCK_MODELS.zai),
  })

  await chooseNativeModel(native, `${MOCK_PROVIDER_IDS.openCode}/${MOCK_MODELS.pi}`)
  await waitForNativeOptionApplied(native, 'effort', 'auto')
  await expectSettingsOptionChosen(page, 'effort-auto')
  const switched = await sendNativeAnswer(native, 'Reply once after the model switch.', 'OpenCode answered on the new model.')
  expectModelDefault(switched, MOCK_MODELS.pi)
})

// A new agent that nobody chose an effort for states none. OpenCode then runs the model without a variant, and the
// agent reports no level instead of an Auto that nobody chose, so the chip says the configuration decides.
opencodeTest('a new agent that nobody chose an effort for reports none', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  const native = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await openNativeAgent(native, {
    directoryPrefix: 'opencode-unset-effort-',
    overrides: {
      optionValues: { effort: '' },
    },
  })
  await waitForUnsetEffort(native, '')
  await expectUnsetEffortChip(page)
  const request = await sendNativeAnswer(native, 'Reply once with no chosen effort.', 'OpenCode answered with no chosen effort.')
  expectModelDefault(request, MOCK_MODELS.zai)
})

// A new agent opened on Auto keeps Auto from its first readback (`opencode/start.go`, `openRootSession`).
opencodeTest('a new agent opened on Auto reports Auto', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  const native = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await openNativeAgent(native, {
    directoryPrefix: 'opencode-auto-effort-',
    overrides: {
      optionValues: { effort: 'auto' },
    },
  })
  await waitForNativeOptionApplied(native, 'effort', 'auto')
  await expectSettingsOptionChosen(page, 'effort-auto')
  const request = await sendNativeAnswer(native, 'Reply once at the automatic effort.', 'OpenCode answered at the automatic effort.')
  expectModelDefault(request, MOCK_MODELS.zai)
})

// A new agent on the build agent's configured model states no model (`opencode/start.go`, `openRootSession`), so the
// session inherits the model and the variant that the OpenCode configuration gives the agent. Nobody chose an effort,
// so the agent observes that level and stores none, and the chip reads "Low (configured)". A model switch in LeapMux
// then pins the new model, which OpenCode runs without the agent's variant.
opencodeTest('a new agent runs the agent variant of the OpenCode configuration', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  const native = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await withNativeWorker(
    native.leapmuxServer,
    {
      dataDirPrefix: 'opencode-agent-variant-worker',
      workerName: 'OpenCode agent variant Worker',
      env: {
        OPENCODE_CONFIG_CONTENT: withBuildAgentVariant(native.leapmuxServer.agentEnv?.OPENCODE_CONFIG_CONTENT),
      },
    },
    async ({ server }) => {
      const context = { ...native, leapmuxServer: server }
      await openNativeAgent(context, {
        directoryPrefix: 'opencode-agent-variant-',
        overrides: {
          optionValues: { effort: '' },
        },
      })
      await waitForUnsetEffort(context, `variant:${CONFIGURED_VARIANT}`)
      await expectUnsetEffortChip(page, 'Low')
      const configured = await sendNativeAnswer(context, 'Reply once at the configured variant.', 'OpenCode answered at the configured variant.')
      expect(configured.body).toMatchObject({ model: MOCK_MODELS.zai, reasoning_effort: CONFIGURED_VARIANT })

      await chooseNativeModel(context, `${MOCK_PROVIDER_IDS.openCode}/${MOCK_MODELS.pi}`)
      await waitForUnsetEffort(context, '')
      await expectUnsetEffortChip(page)
      const switched = await sendNativeAnswer(context, 'Reply once after the model switch.', 'OpenCode answered on the new model.')
      expectModelDefault(switched, MOCK_MODELS.pi)
    },
  )
})
