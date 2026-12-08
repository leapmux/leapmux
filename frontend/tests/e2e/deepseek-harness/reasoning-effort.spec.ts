import { expect } from '@playwright/test'
import { deepseekHarnessTest } from '../deepseek-harness-fixtures'
import { DEEPSEEK_HARNESS_ALT_MODEL_ID, DEEPSEEK_HARNESS_MODEL_ID, DEEPSEEK_HARNESS_PLAIN_MODEL_ID } from '../helpers/deepseekHarnessEnvironment'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { currentNativeAgent, nativeOptionGroup } from '../helpers/nativeScenario'
import { chooseNativeModel, exerciseModelSwitchKeepsOption, exerciseNativeOption, expectEffortHiddenForModel, waitForNativeOptionApplied } from '../helpers/nativeSettings'
import { withNativeWorker } from '../helpers/nativeWorker'
import { uniqueMarker } from '../helpers/shellArguments'
import { chooseSettingsOption, expectSettingsChip, offeredSettingsOptions, waitForNativeSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { nativeContext } from './scenarios'

deepseekHarnessTest('uses the selected native reasoning effort before and after reload', async ({ native }) => {
  await exerciseNativeOption(native, {
    groupId: 'effort',
    value: 'low',
    nativeProof: request => expect(request.body).toMatchObject({
      thinking: { type: 'enabled' },
      output_config: { effort: 'low' },
    }),
  })
})

// Both models offer low. The second model starts at another default, so a reset shows.
deepseekHarnessTest('keeps the chosen effort after a model switch and a reload', async ({ native }) => {
  await exerciseModelSwitchKeepsOption(native, {
    kept: { groupId: 'effort', value: 'low' },
    model: DEEPSEEK_HARNESS_ALT_MODEL_ID,
    nativeProof: request => expect(request.body).toMatchObject({
      model: 'deepseek-v4-pro',
      thinking: { type: 'enabled' },
      output_config: { effort: 'low' },
    }),
  })
})

// The plain route declares a model that does not reason (`reasoningEfforts: false`), so the native catalog gives it no
// reasoning and LeapMux offers it no effort (`deepseekharness/catalog.go`). The Worker clears the chosen level on the
// switch to it (`clearEffortUnsupportedByModel`, DeepSeek Harness manages its effort), and the switch back carries no
// effort. A model that changes with no effort runs the default effort of its route, High (`modelCatalog.resolve`).
// Nobody chose that level, so the Worker stores no effort and observes High: the menu selects no level, and the chip
// states the level that runs.
//
// The suite Workers set `LEAPMUX_DEEPSEEK_HARNESS_DEFAULT_EFFORT`, and the Worker fills a cleared effort from it again,
// so the switch would carry High to the model without levels, which DeepSeek Harness refuses. A private Worker with an
// empty value keeps the cleared effort absent.
deepseekHarnessTest('hides the effort for a model without levels and observes the route default after the round trip', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  const native = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await withNativeWorker(
    native.leapmuxServer,
    {
      dataDirPrefix: 'deepseek-harness-unset-effort-worker',
      workerName: 'DeepSeek Harness unset effort Worker',
      env: { LEAPMUX_DEEPSEEK_HARNESS_DEFAULT_EFFORT: '' },
    },
    async ({ server }) => {
      const context = { ...native, leapmuxServer: server }
      await openNativeAgent(context)
      await waitForNativeSettingsHydrated(page)
      await chooseNativeModel(context, DEEPSEEK_HARNESS_MODEL_ID)
      await chooseSettingsOption(page, 'effort-low')
      await waitForSettingsIdle(page)
      await waitForNativeOptionApplied(context, 'effort', 'low')
      const menu = await offeredSettingsOptions(page, 'effort')

      await expectEffortHiddenForModel(context, { model: DEEPSEEK_HARNESS_PLAIN_MODEL_ID, effortGroupId: 'effort' })
      await chooseNativeModel(context, DEEPSEEK_HARNESS_MODEL_ID)
      await expect.poll(async () => {
        const group = nativeOptionGroup(await currentNativeAgent(context), 'effort')
        return { current: group?.currentValue, observed: group?.observedValue }
      }, 'the Worker stores no effort and observes the route default').toEqual({ current: '', observed: 'high' })
      await expect.poll(() => offeredSettingsOptions(page, 'effort'), 'the menu of the model after the trip').toEqual(menu)
      await expectSettingsChip(page, 'High (configured)')
      const request = await sendNativeAnswer(context, 'Reply once after the model round trip.', `The observed effort reached the next turn: ${uniqueMarker('ROUNDTRIP')}.`)
      expect(request.body).toMatchObject({
        model: 'deepseek-flash',
        thinking: { type: 'enabled' },
        output_config: { effort: 'high' },
      })
    },
  )
})
