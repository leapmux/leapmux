import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import { create } from '@bufbuild/protobuf'
import { expect } from '@playwright/test'
import { UNSET_EFFORT_LABEL, unsetEffortLabel } from '../../../src/components/chat/settingsGroups'
import { AvailableOptionGroupSchema, AvailableOptionSchema } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { MOCK_MODELS } from '../helpers/mockAgentEnvironment'
import { MUSE_CONFIGURED_EFFORT, MUSE_MODEL_EFFORTS } from '../helpers/museEnvironment'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { chooseNativeModel, exerciseNativeOption, exerciseRestoredNativeOption, waitForNativeOptionApplied, waitForUnsetEffort } from '../helpers/nativeSettings'
import { exerciseWorkerRestart } from '../helpers/nativeWorkerRestart'
import { uniqueMarker } from '../helpers/shellArguments'
import { chooseSettingsOption, expectSettingsChip, expectSettingsOptionChosen, waitForNativeSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { museTest } from '../muse-fixtures'
import { createProviderProcessTest } from '../provider-fixture-factory'
import { MUSE_AGENT, nativeContext } from './scenarios'

/** Open overrides that remove the pinned effort, so the agent opens as one that nobody chose an effort for. */
const UNSET_EFFORT = {
  optionValues: { effort: '' },
}

/**
 * The effort chip of an agent that nobody chose an effort for, while it runs `level`, as the browser labels it. Muse
 * labels a tier with its capitalized ID.
 */
function unsetEffortChip(level: string): string {
  const name = level.charAt(0).toUpperCase() + level.slice(1)
  return unsetEffortLabel(create(AvailableOptionGroupSchema, {
    observedValue: level,
    options: [
      create(AvailableOptionSchema, { id: level, name }),
    ],
  }))
}

/** Require a native Responses request of `model` at `effort`. */
function expectModelAtEffort(request: MockModelRequestRecord, model: string, effort: string): void {
  expect(request.protocol).toBe('openai-responses')
  expect(request.path).toBe('/v1/responses')
  expect(request.body).toHaveProperty('model', model)
  expect(request.body).toHaveProperty('reasoning.effort', effort)
}

museTest('applies both native reasoning tiers to model requests before and after reload', async ({ native }) => {
  for (const effort of ['high', 'low']) {
    await exerciseNativeOption(native, {
      groupId: 'effort',
      value: effort,
      nativeProof: (request) => {
        expect(request.protocol).toBe('openai-responses')
        expect(request.path).toBe('/v1/responses')
        expect(request.body).toHaveProperty('reasoning.effort', effort)
        expect(request.mockCredential?.accepted).toBe(true)
      },
    })
  }
})

// Muse has no request that names a model's default effort. Auto sends the catalog default of the model as the standing
// default of the session, which overrides the level of the Muse configuration. Muse reports that level as a concrete
// one, so the menu keeps Auto by itself. The standing default survives a model switch, so Auto states the default of
// the new model again.
museTest('applies Auto live as the model default and keeps it after a model switch and a reload', async ({ native }) => {
  const { page } = native
  await waitForNativeSettingsHydrated(page)
  // Low first, so that the next request proves a change: Auto runs High, the catalog default of the model.
  await chooseSettingsOption(page, 'effort-low')
  await waitForSettingsIdle(page)
  await waitForNativeOptionApplied(native, 'effort', 'low')

  await chooseSettingsOption(page, 'effort-auto')
  await waitForSettingsIdle(page)
  await waitForNativeOptionApplied(native, 'effort', 'auto')
  await expectSettingsOptionChosen(page, 'effort-auto')
  const first = await sendNativeAnswer(native, 'Reply once at Auto.', `Auto reached this turn: ${uniqueMarker('AUTO')}.`)
  expectModelAtEffort(first, MOCK_MODELS.muse, MUSE_MODEL_EFFORTS.primary.catalogDefault)

  await chooseNativeModel(native, MOCK_MODELS.museAlt)
  await waitForNativeOptionApplied(native, 'effort', 'auto')
  await expectSettingsOptionChosen(page, 'effort-auto')
  const switched = await sendNativeAnswer(native, 'Reply once at Auto after the switch.', `Auto reached the new model: ${uniqueMarker('AUTOSWITCH')}.`)
  expectModelAtEffort(switched, MOCK_MODELS.museAlt, MUSE_MODEL_EFFORTS.alternate.catalogDefault)

  await exerciseRestoredNativeOption(native, {
    groupId: 'effort',
    value: 'auto',
    nativeProof: request => expectModelAtEffort(request, MOCK_MODELS.museAlt, MUSE_MODEL_EFFORTS.alternate.catalogDefault),
  })
})

// The alternate model offers no High, so the Worker clears the chosen High on the switch. Muse keeps a standing default
// across a model switch and sends it even when the new model does not offer it, and no request removes it. The provider
// states the catalog default of the new model instead. Nobody chose that level, so the agent stores no effort and shows
// the level as the configured one.
museTest('runs the catalog default of a model that lacks the chosen level', async ({ native }) => {
  const { page } = native
  await waitForNativeSettingsHydrated(page)
  await waitForNativeOptionApplied(native, 'effort', 'high')

  await chooseNativeModel(native, MOCK_MODELS.museAlt)
  await waitForUnsetEffort(native, MUSE_MODEL_EFFORTS.alternate.catalogDefault)
  await expectSettingsChip(page, unsetEffortChip(MUSE_MODEL_EFFORTS.alternate.catalogDefault))
  const request = await sendNativeAnswer(native, 'Reply once on the model without High.', `The default of the new model reached this turn: ${uniqueMarker('DEFAULT')}.`)
  expectModelAtEffort(request, MOCK_MODELS.museAlt, MUSE_MODEL_EFFORTS.alternate.catalogDefault)
})

// An agent that nobody chose an effort for states no level, so Muse runs the `reasoning_effort` of its configuration.
// Muse reports no level for such a session, so the chip states that the configuration decides.
museTest('runs the configured level for a new agent with no effort', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  const native = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await openNativeAgent(native, { overrides: UNSET_EFFORT })
  await waitForNativeSettingsHydrated(page)
  await waitForUnsetEffort(native, '')
  await expectSettingsChip(page, UNSET_EFFORT_LABEL)
  const request = await sendNativeAnswer(native, 'Reply once at the configured level.', `The configured level reached this turn: ${uniqueMarker('CONFIGURED')}.`)
  expectModelAtEffort(request, MOCK_MODELS.muse, MUSE_CONFIGURED_EFFORT)
})

const autoRestartTest = createProviderProcessTest({
  agent: MUSE_AGENT,
  nativeContext,
  openOptions: {
    optionValues: { effort: 'auto' },
  },
})

// A startup with a stored Auto states the catalog default in its handshake. Without it, the session would run the
// configured level.
autoRestartTest('states a stored Auto at startup and after a Worker restart', async ({ native, separateHubWorker }) => {
  await waitForNativeSettingsHydrated(native.page)
  await waitForNativeOptionApplied(native, 'effort', 'auto')
  const first = await sendNativeAnswer(native, 'Reply once at the stored Auto.', `The stored Auto reached this turn: ${uniqueMarker('STORED')}.`)
  expectModelAtEffort(first, MOCK_MODELS.muse, MUSE_MODEL_EFFORTS.primary.catalogDefault)

  await exerciseWorkerRestart(native, separateHubWorker, 'worker')
  await exerciseRestoredNativeOption(native, {
    groupId: 'effort',
    value: 'auto',
    nativeProof: request => expectModelAtEffort(request, MOCK_MODELS.muse, MUSE_MODEL_EFFORTS.primary.catalogDefault),
  })
})
