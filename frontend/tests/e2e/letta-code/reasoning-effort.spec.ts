import { expect } from '@playwright/test'
import { UNSET_EFFORT_LABEL } from '../../../src/components/chat/settingsGroups'
import { LETTA_REASONING_MODEL_ID, LETTA_VISION_MODEL_ID } from '../helpers/mockAgentEnvironment'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { currentNativeAgent, nativeOptionGroup } from '../helpers/nativeScenario'
import { chooseNativeModel, exerciseModelSwitchKeepsOption, exerciseNativeOptionSequence, exerciseRestoredNativeOption, expectEffortHiddenForModel, waitForNativeOptionApplied } from '../helpers/nativeSettings'
import { exerciseWorkerRestart } from '../helpers/nativeWorkerRestart'
import { retryUntilPass } from '../helpers/retryUntilPass'
import { uniqueMarker } from '../helpers/shellArguments'
import { chooseSettingsOption, expectSettingsChip, expectSettingsOptionChosen, offeredSettingsOptions, waitForNativeSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { lettaTest } from '../letta-fixtures'
import { createProviderProcessTest } from '../provider-fixture-factory'
import { LETTA_TITLE_RULE } from './housekeeping'
import { LETTA_AGENT, nativeContext } from './scenarios'

/** The second reasoning model of the mock, which keeps the levels of the first. */
const LETTA_SECOND_REASONING_MODEL_ID = 'openai/gpt-5.5'

// The agent of this workspace opens with no effort. Letta Code has no configured level, and the record of a new agent
// holds no effort field, so the agent reports no level: the chip states that the configuration decides, and nothing
// stores Auto for a choice that nobody made.
lettaTest('shows no effort for a new agent and runs the model default', async ({ authenticatedReasoningLettaWorkspace, page, modelScript, leapmuxServer }) => {
  const context = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedReasoningLettaWorkspace.workspaceId,
  })
  await waitForNativeSettingsHydrated(page)
  await waitForNativeOptionApplied(context, 'effort', '')
  await expectSettingsChip(page, UNSET_EFFORT_LABEL)
  const request = await sendNativeAnswer(context, 'Reply once with no effort.', `The unset effort reached this turn: ${uniqueMarker('UNSET')}.`)
  expect(request.body).toHaveProperty('model', 'gpt-5.4')
  expect(request.body).toHaveProperty('reasoning.effort', 'none')
})

// Auto writes null into every effort field of the conversation, live. A model switch applies a preset of the new
// model, which replaces those nulls, so the provider writes them again, and Auto stays selected.
lettaTest('keeps Auto across a model switch and a reload', async ({ authenticatedReasoningLettaWorkspace, page, modelScript, leapmuxServer }) => {
  const context = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedReasoningLettaWorkspace.workspaceId,
  })
  await waitForNativeSettingsHydrated(page)
  await chooseSettingsOption(page, 'effort-high')
  await waitForSettingsIdle(page)
  const before = await waitForNativeOptionApplied(context, 'effort', 'high')

  await chooseSettingsOption(page, 'effort-auto')
  await waitForSettingsIdle(page)
  const auto = await waitForNativeOptionApplied(context, 'effort', 'auto')
  expect(auto.agentSessionId, 'Auto applies without a new session').toBe(before.agentSessionId)
  const first = await sendNativeAnswer(context, 'Reply once at Auto.', `Auto reached this turn: ${uniqueMarker('AUTO')}.`)
  expect(first.body).toHaveProperty('model', 'gpt-5.4')
  expect(first.body).toHaveProperty('reasoning.effort', 'none')

  await chooseNativeModel(context, LETTA_SECOND_REASONING_MODEL_ID)
  await waitForNativeOptionApplied(context, 'effort', 'auto')
  await expectSettingsOptionChosen(page, 'effort-auto')
  const switched = await sendNativeAnswer(context, 'Reply once at Auto after the switch.', `Auto reached the new model: ${uniqueMarker('AUTOSWITCH')}.`)
  expect(switched.body).toHaveProperty('model', 'gpt-5.5')
  expect(switched.body).toHaveProperty('reasoning.effort', 'none')

  await exerciseRestoredNativeOption(context, {
    groupId: 'effort',
    value: 'auto',
    nativeProof: (request) => {
      expect(request.body).toHaveProperty('model', 'gpt-5.5')
      expect(request.body).toHaveProperty('reasoning.effort', 'none')
    },
  })
})

lettaTest('applies effort and restores the native default without replacing the session', async ({ authenticatedReasoningLettaWorkspace, page, modelScript, leapmuxServer }) => {
  const context = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedReasoningLettaWorkspace.workspaceId,
  })
  const before = await currentNativeAgent(context)
  await exerciseNativeOptionSequence(context, {
    groupId: 'effort',
    steps: [
      { value: 'low', via: 'choose' },
      { value: 'high', via: 'choose' },
      { value: 'high', via: 'reload' },
      { value: 'auto', via: 'choose' },
      { value: 'auto', via: 'reload' },
    ],
    nativeProof: (request, step) => {
      expect(request.body).toHaveProperty('model', 'gpt-5.4')
      expect(request.body).toHaveProperty('reasoning.effort', step.value === 'auto'
        ? 'none'
        : step.value)
    },
  })
  expect((await currentNativeAgent(context)).agentSessionId).toBe(before.agentSessionId)
})

// The plain model offers no level, so the Worker clears the chosen High on the switch to it. The switch back states no
// level, so Letta Code applies the handle's own entry, which runs None. Nobody chose None, so the Worker observes it
// and stores no effort.
lettaTest('hides effort on a plain model and observes the level of the handle on return', async ({ authenticatedReasoningLettaWorkspace, page, modelScript, leapmuxServer }) => {
  const context = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedReasoningLettaWorkspace.workspaceId,
  })
  await waitForNativeSettingsHydrated(page)
  await chooseSettingsOption(page, 'effort-high')
  await waitForSettingsIdle(page)
  await waitForNativeOptionApplied(context, 'effort', 'high')
  const levels = await offeredSettingsOptions(page, 'effort')
  await expectEffortHiddenForModel(context, { model: LETTA_VISION_MODEL_ID, effortGroupId: 'effort' })

  await chooseNativeModel(context, LETTA_REASONING_MODEL_ID)
  await retryUntilPass(async () => {
    const group = nativeOptionGroup(await currentNativeAgent(context), 'effort')
    expect(group?.currentValue ?? '', 'the Worker reports no effort that nobody chose').toBe('')
    expect(group?.observedValue, 'the Worker observes the level of the handle').toBe('none')
  })
  await retryUntilPass(async () => {
    expect(await offeredSettingsOptions(page, 'effort'), 'the menu offers the levels of the model again').toEqual(levels)
  })
  await expectSettingsChip(page, 'None (configured)')
  const request = await sendNativeAnswer(context, 'Reply once after the model round trip.', `The level of the handle reached the next turn: ${uniqueMarker('ROUNDTRIP')}.`)
  expect(request.body).toHaveProperty('model', 'gpt-5.4')
  expect(request.body).toHaveProperty('reasoning.effort', 'none')
})

lettaTest('keeps an offered effort when switching reasoning models', async ({ authenticatedReasoningLettaWorkspace, page, modelScript, leapmuxServer }) => {
  const context = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedReasoningLettaWorkspace.workspaceId,
  })
  await exerciseModelSwitchKeepsOption(context, {
    kept: { groupId: 'effort', value: 'high' },
    model: LETTA_SECOND_REASONING_MODEL_ID,
    nativeProof: (request) => {
      expect(request.body).toHaveProperty('model', 'gpt-5.5')
      expect(request.body).toHaveProperty('reasoning.effort', 'high')
    },
  })
})

const restartTest = createProviderProcessTest({
  agent: LETTA_AGENT,
  nativeContext,
  modelRules: [LETTA_TITLE_RULE],
  openOptions: {
    model: LETTA_REASONING_MODEL_ID,
    optionValues: { effort: 'high' },
  },
})

restartTest('applies a configured startup effort and retains it across a worker restart', async ({ native, separateHubWorker }) => {
  await exerciseNativeOptionSequence(native, {
    groupId: 'effort',
    steps: [
      { value: 'high', via: 'default' },
    ],
    nativeProof: request => expect(request.body).toHaveProperty('reasoning.effort', 'high'),
  })
  await exerciseWorkerRestart(native, separateHubWorker, 'worker')
  await exerciseRestoredNativeOption(native, {
    groupId: 'effort',
    value: 'high',
    nativeProof: request => expect(request.body).toHaveProperty('reasoning.effort', 'high'),
  })
})
