import { expect } from '@playwright/test'
import { UNSET_EFFORT_LABEL } from '../../../src/components/chat/settingsGroups'
import { clineTest } from '../cline-fixtures'
import { MOCK_MODELS } from '../helpers/mockAgentEnvironment'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { currentNativeAgent, nativeOptionValue } from '../helpers/nativeScenario'
import { chooseNativeModel, exerciseModelSwitchKeepsOption, exerciseNativeOption, expectEffortHiddenForModel, waitForNativeOptionApplied } from '../helpers/nativeSettings'
import { retryUntilPass } from '../helpers/retryUntilPass'
import { chooseSettingsOption, expectSettingsChip, waitForSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { nativeContext } from './scenarios'

/**
 * The selected effort must reach an actual native model request.
 *
 * Cline exposes native reasoning effort for catalog models that support it.
 * The configured custom model exposes no effort ladder.
 */
clineTest.describe('Cline settings', () => {
  clineTest('applies reasoning effort to the native model request', async ({ askingClineWorkspace, page, modelScript, leapmuxServer }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: askingClineWorkspace.workspaceId,
    })
    await exerciseNativeOption(context, {
      groupId: 'effort',
      value: 'high',
      prepare: async () => {
        await waitForSettingsHydrated(page)
        await chooseSettingsOption(page, 'model-deepseek-v4-pro')
        await waitForSettingsIdle(page)
        // A turn at the default effort states no effort, so the selected effort below is a change.
        const baseline = await sendNativeAnswer(context, 'Reply once at default effort.', 'Default effort answered.')
        expect(baseline.body).not.toHaveProperty('reasoning_effort')
      },
      nativeProof: request => expect(request.body).toMatchObject({ model: 'deepseek-v4-pro', reasoning_effort: 'high' }),
    })
    await expectSettingsChip(page, 'High')
  })
})

clineTest.describe('Cline model switch', () => {
  // Both catalog models offer high. Cline merges each field of a connection update alone, so a model switch keeps the effort.
  clineTest('keeps the chosen effort after a model switch and a reload', async ({ askingClineWorkspace, page, modelScript, leapmuxServer }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: askingClineWorkspace.workspaceId,
    })
    await exerciseModelSwitchKeepsOption(context, {
      prepare: async () => {
        await waitForSettingsHydrated(page)
        await chooseSettingsOption(page, 'model-deepseek-v4-pro')
        await waitForSettingsIdle(page)
      },
      kept: { groupId: 'effort', value: 'high' },
      model: 'deepseek-flash',
      nativeProof: (request) => {
        expect(request.body).toMatchObject({ model: 'deepseek-flash', reasoning_effort: 'high' })
      },
    })
  })

  // The configured custom model has no effort ladder (`cline/catalog.go`), so it offers no effort. The Worker clears High
  // on the switch to it (`clearEffortUnsupportedByModel`), so the update states the model alone, and Cline builds the
  // session again with the level of its own settings (`needsReasoningRebuild`). The mock settings state no level, and
  // Cline reports none, so back on deepseek-v4-pro the effort shows "Configured" and the next request states no effort.
  clineTest('hides the effort for a model without levels and leaves the cleared effort to the Cline settings', async ({ askingClineWorkspace, page, modelScript, leapmuxServer }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: askingClineWorkspace.workspaceId,
    })
    await waitForSettingsHydrated(page)
    await chooseNativeModel(context, 'deepseek-v4-pro')
    await chooseSettingsOption(page, 'effort-high')
    await waitForSettingsIdle(page)
    await waitForNativeOptionApplied(context, 'effort', 'high')
    expect((await sendNativeAnswer(context, 'Reply once at High before the trip.', 'High answered before the trip.')).body)
      .toMatchObject({ model: 'deepseek-v4-pro', reasoning_effort: 'high' })
    await expectEffortHiddenForModel(context, { model: MOCK_MODELS.cline, effortGroupId: 'effort' })
    await chooseNativeModel(context, 'deepseek-v4-pro')
    await retryUntilPass(async () => {
      expect(nativeOptionValue(await currentNativeAgent(context), 'effort') ?? '', 'the Worker reports no effort').toBe('')
    })
    await expectSettingsChip(page, UNSET_EFFORT_LABEL)
    const request = await sendNativeAnswer(context, 'Reply once after the model round trip.', 'The round trip answered.')
    expect(request.body).toMatchObject({ model: 'deepseek-v4-pro' })
    expect(request.body).not.toHaveProperty('reasoning_effort')
  })
})
