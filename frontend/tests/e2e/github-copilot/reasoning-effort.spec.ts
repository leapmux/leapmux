import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { expect } from '@playwright/test'
import { UNSET_EFFORT_LABEL } from '../../../src/components/chat/settingsGroups'
import { copilotTest } from '../copilot-fixtures'
import { MOCK_MODELS } from '../helpers/mockAgentEnvironment'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { currentNativeAgent, nativeOptionValue } from '../helpers/nativeScenario'
import { chooseNativeModel, exerciseModelSwitchKeepsOption, expectEffortHiddenForModel, waitForNativeOptionApplied } from '../helpers/nativeSettings'
import { withNativeWorker } from '../helpers/nativeWorker'
import { retryUntilPass } from '../helpers/retryUntilPass'
import { chooseSettingsOption, expectSettingsChip, expectSettingsOptionChosen, waitForNativeSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { nativeContext } from './scenarios'
import { exerciseCopilotPlanAndEffort } from './settingsScenario'

copilotTest('keeps Plan mode and low effort after a turn and reload', async ({ native }) => {
  await exerciseCopilotPlanAndEffort(native, 'effort')
})

// Both models offer High. The first model defaults to Medium, so the preserved tier differs from a reset.
copilotTest('keeps the chosen effort after a model switch and a reload', async ({ native }) => {
  await exerciseModelSwitchKeepsOption(native, {
    prepare: async () => {
      await chooseSettingsOption(native.page, `model-${MOCK_MODELS.gooseReasoning}`)
      await waitForSettingsIdle(native.page)
    },
    kept: { groupId: 'effort', value: 'high' },
    model: MOCK_MODELS.openai,
    nativeProof(request) {
      expect(request.body).toMatchObject({ model: MOCK_MODELS.openai, reasoning_effort: 'high' })
    },
  })
})

/** Choose `value` in the effort menu, and wait until the Worker applies it. */
async function chooseEffort(native: ManagedNativeScenarioContext, value: string): Promise<void> {
  await chooseSettingsOption(native.page, `effort-${value}`)
  await waitForSettingsIdle(native.page)
  await expectSettingsOptionChosen(native.page, `effort-${value}`)
  await waitForNativeOptionApplied(native, 'effort', value)
}

// Auto clears the session's effort override (`session.model.switchTo` with a null `reasoningEffort`), live, so the
// model's own default runs. Copilot runs Medium on gpt-5.6-luna and High on gpt-5.4 with no override in the mock
// catalog (the new agent below shows the first), and Low differs from both, so each request below tells the chosen
// level from the default. The Worker keeps Auto through a model switch and a reload.
copilotTest('applies Auto live and keeps it through a model switch and a reload', async ({ native }) => {
  await waitForNativeSettingsHydrated(native.page)
  await chooseEffort(native, 'low')
  expect((await sendNativeAnswer(native, 'Reply once at the Low effort.', 'The Low effort answered.')).body)
    .toMatchObject({ model: MOCK_MODELS.openai, reasoning_effort: 'low' })

  await chooseEffort(native, 'auto')
  await expectSettingsChip(native.page, 'Auto')
  expect((await sendNativeAnswer(native, 'Reply once at the Auto effort.', 'The Auto effort answered.')).body)
    .toMatchObject({ model: MOCK_MODELS.openai, reasoning_effort: 'medium' })

  // gpt-5.4 offers Low and High, and Auto. Auto stays selected and runs the default of gpt-5.4.
  await chooseNativeModel(native, MOCK_MODELS.gooseReasoning)
  await waitForNativeOptionApplied(native, 'effort', 'auto')
  await expectSettingsOptionChosen(native.page, 'effort-auto')
  expect((await sendNativeAnswer(native, 'Reply once at Auto after the model switch.', 'Auto followed the model switch.')).body)
    .toMatchObject({
      model: MOCK_MODELS.gooseReasoning,
      reasoning: { effort: 'high' },
    })

  await native.page.reload()
  await waitForNativeSettingsHydrated(native.page)
  await expectSettingsOptionChosen(native.page, 'effort-auto')
  await waitForNativeOptionApplied(native, 'effort', 'auto')
})

/** Open overrides that remove the pinned effort, so the agent opens as one that nobody chose an effort for. */
const UNSET_EFFORT = {
  optionValues: { effort: '' },
}

/**
 * Run `use` against a private Worker that has no operator default effort, in an empty workspace.
 * The suite Workers set `LEAPMUX_COPILOT_DEFAULT_EFFORT`, which gives every new agent a pinned effort and fills an
 * effort that the Worker clears on a model switch again. An empty value reads as unset.
 */
async function withUnsetEffortWorker(native: ManagedNativeScenarioContext, use: (context: ManagedNativeScenarioContext) => Promise<void>): Promise<void> {
  await withNativeWorker(
    native.leapmuxServer,
    {
      dataDirPrefix: 'copilot-unset-effort-worker',
      workerName: 'Copilot unset effort Worker',
      env: { LEAPMUX_COPILOT_DEFAULT_EFFORT: '' },
    },
    async ({ server }) => {
      await use({ ...native, leapmuxServer: server })
    },
  )
}

// The mock catalog gives gpt-4o no reasoning tier, so Copilot offers no effort control (`copilot/catalog.go`).
// The Worker clears Low on the switch to gpt-4o (`clearEffortUnsupportedByModel`), so the update states the model
// alone, and the switch clears the session's override (`modelSwitchEffort`). Back on gpt-5.4 the session runs the
// default of gpt-5.4, High, not the Low that nobody chose for it again. Copilot reports no level for a session with no
// override, so the effort shows "Configured".
copilotTest('hides the effort for a model without levels and stops stating the cleared tier', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  const native = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await withUnsetEffortWorker(native, async (context) => {
    await openNativeAgent(context, { directoryPrefix: 'copilot-effort-trip-', overrides: UNSET_EFFORT })
    await waitForNativeSettingsHydrated(page)
    await chooseNativeModel(context, MOCK_MODELS.gooseReasoning)
    await chooseEffort(context, 'low')
    expect((await sendNativeAnswer(context, 'Reply once at Low before the trip.', 'Low answered before the trip.')).body)
      .toMatchObject({
        model: MOCK_MODELS.gooseReasoning,
        reasoning: { effort: 'low' },
      })
    await expectEffortHiddenForModel(context, { model: MOCK_MODELS.goose, effortGroupId: 'effort' })
    await chooseNativeModel(context, MOCK_MODELS.gooseReasoning)
    await retryUntilPass(async () => {
      expect(nativeOptionValue(await currentNativeAgent(context), 'effort') ?? '', 'the Worker reports no effort').toBe('')
    })
    await expectSettingsChip(page, UNSET_EFFORT_LABEL)
    expect((await sendNativeAnswer(context, 'Reply once after the model round trip.', 'The round trip answered.')).body)
      .toMatchObject({
        model: MOCK_MODELS.gooseReasoning,
        reasoning: { effort: 'high' },
      })
  })
})

// A new agent states no effort, so Copilot's own default decides: Medium on gpt-5.6-luna. Copilot reports no level for
// a session with no override, so the Worker reports no effort, which the chip shows as "Configured", and never Auto.
copilotTest('a new agent runs the effort that Copilot chooses', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  const native = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await withUnsetEffortWorker(native, async (context) => {
    await openNativeAgent(context, { directoryPrefix: 'copilot-unset-effort-', overrides: UNSET_EFFORT })
    await waitForNativeSettingsHydrated(page)
    await retryUntilPass(async () => {
      const current = await currentNativeAgent(context)
      expect(nativeOptionValue(current, 'model')).toBe(MOCK_MODELS.openai)
      expect(nativeOptionValue(current, 'effort') ?? '', 'the Worker reports no effort').toBe('')
    })
    await expectSettingsChip(page, UNSET_EFFORT_LABEL)
    expect((await sendNativeAnswer(context, 'Reply once at the effort that Copilot chooses.', 'Copilot chose the effort.')).body)
      .toMatchObject({ model: MOCK_MODELS.openai, reasoning_effort: 'medium' })
    expect(nativeOptionValue(await currentNativeAgent(context), 'effort') ?? '').toBe('')
  })
})
