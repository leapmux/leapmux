import { expect } from '@playwright/test'
import { deepseekHarnessTest } from '../deepseek-harness-fixtures'
import { DEEPSEEK_HARNESS_ALT_MODEL_ID, DEEPSEEK_HARNESS_MODEL_ID, DEEPSEEK_HARNESS_PLAIN_MODEL_ID } from '../helpers/deepseekHarnessEnvironment'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { exerciseEffortModelRoundTrip, exerciseModelSwitchKeepsOption, exerciseNativeOption } from '../helpers/nativeSettings'
import { withUnsetEffortWorker } from '../helpers/unsetEffortWorker'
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
  await withUnsetEffortWorker(native, 'LEAPMUX_DEEPSEEK_HARNESS_DEFAULT_EFFORT', async (context) => {
    await openNativeAgent(context)
    await exerciseEffortModelRoundTrip(context, {
      effortGroupId: 'effort',
      model: DEEPSEEK_HARNESS_MODEL_ID,
      chosen: 'low',
      via: DEEPSEEK_HARNESS_PLAIN_MODEL_ID,
      viaEfforts: 'hidden',
      settled: { observed: 'high', chip: 'High (configured)' },
      nativeProof: request => expect(request.body).toMatchObject({
        model: 'deepseek-flash',
        thinking: { type: 'enabled' },
        output_config: { effort: 'high' },
      }),
    })
  })
})
