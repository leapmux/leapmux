import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import { expect } from '@playwright/test'
import { commandCodeTest } from '../command-code-fixtures'
import { COMMAND_CODE_ALT_MODEL_ID, COMMAND_CODE_MODEL_ID, COMMAND_CODE_REASONING_MODEL_ID } from '../helpers/mockAgentEnvironment'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { currentNativeAgent, nativeOptionGroup } from '../helpers/nativeScenario'
import { chooseNativeModel, exerciseModelSwitchKeepsOption, exerciseNativeOption, exerciseNativePlanWithEffort, expectEffortHiddenForModel, waitForNativeOptionApplied } from '../helpers/nativeSettings'
import { withNativeWorker } from '../helpers/nativeWorker'
import { uniqueMarker } from '../helpers/shellArguments'
import { chooseSettingsOption, expectSettingsChip, offeredSettingsOptions, waitForNativeSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { nativeContext } from './scenarios'

/** The wire ID of a Command Code model, which drops the provider of the mock catalog. */
function wireModel(modelID: string): string {
  return modelID.slice(modelID.indexOf('/') + 1)
}

/** Require a native request of `modelID` at `effort`. */
function expectModelAtEffort(request: MockModelRequestRecord, modelID: string, effort: string): void {
  expect(request.body).toMatchObject({
    model: wireModel(modelID),
    reasoning_effort: effort,
  })
}

commandCodeTest('uses the selected native effort before and after reload', async ({ native: context }) => {
  await exerciseNativeOption(context, {
    groupId: 'effort',
    value: 'low',
    nativeProof: request => expect(request.body).toMatchObject({ model: 'command-code-e2e', reasoning_effort: 'low' }),
  })
})

// The host keeps its effort across `set_model` when the new model offers it. Without a pinned effort the host runs a
// model at High (the round trip below shows it), so Low differs from what the new model would start at.
commandCodeTest('keeps the chosen effort after a model switch and a reload', async ({ native }) => {
  await exerciseModelSwitchKeepsOption(native, {
    kept: { groupId: 'effort', value: 'low' },
    model: COMMAND_CODE_REASONING_MODEL_ID,
    nativeProof: request => expectModelAtEffort(request, COMMAND_CODE_REASONING_MODEL_ID, 'low'),
  })
})

// The alternate model declares no reasoning, so it offers no effort. The Worker clears the chosen level on the switch
// to it (`clearEffortUnsupportedByModel`, Command Code manages its effort), and the switch back carries no effort.
// Command Code then sends no setter (`commandcode/settings.go`), so the host settles the default model at the level
// that the session holds for it, Low. Nobody chose that level any more, so the Worker stores no effort and observes
// Low: the menu selects no level, and the chip states the level that runs. The menu of the default model must be the
// same after the trip as before it.
//
// The suite Workers set `LEAPMUX_COMMANDCODE_DEFAULT_EFFORT`, and the Worker fills a cleared effort from it again, so
// the switch would carry High to the model without levels. A private Worker with an empty value keeps the cleared
// effort absent.
commandCodeTest('hides the effort for a model without levels and observes the level that runs after the round trip', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  const native = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  })
  await withNativeWorker(
    native.leapmuxServer,
    {
      dataDirPrefix: 'command-code-unset-effort-worker',
      workerName: 'Command Code unset effort Worker',
      env: { LEAPMUX_COMMANDCODE_DEFAULT_EFFORT: '' },
    },
    async ({ server }) => {
      const context = { ...native, leapmuxServer: server }
      await openNativeAgent(context)
      await waitForNativeSettingsHydrated(page)
      await chooseNativeModel(context, COMMAND_CODE_MODEL_ID)
      await chooseSettingsOption(page, 'effort-low')
      await waitForSettingsIdle(page)
      await waitForNativeOptionApplied(context, 'effort', 'low')
      const menu = await offeredSettingsOptions(page, 'effort')

      await expectEffortHiddenForModel(context, { model: COMMAND_CODE_ALT_MODEL_ID, effortGroupId: 'effort' })
      await chooseNativeModel(context, COMMAND_CODE_MODEL_ID)
      await expect.poll(async () => {
        const group = nativeOptionGroup(await currentNativeAgent(context), 'effort')
        return { current: group?.currentValue, observed: group?.observedValue }
      }, 'the Worker stores no effort and observes the level that runs').toEqual({ current: '', observed: 'low' })
      await expect.poll(() => offeredSettingsOptions(page, 'effort'), 'the menu of the default model after the trip').toEqual(menu)
      await expectSettingsChip(page, 'Low (configured)')
      const request = await sendNativeAnswer(context, 'Reply once after the model round trip.', `The observed effort reached the next turn: ${uniqueMarker('ROUNDTRIP')}.`)
      expectModelAtEffort(request, COMMAND_CODE_MODEL_ID, 'low')
    },
  )
})

// A new permission mode relaunches the host (`commandcode/settings.go`), and the effort is a launch option
// (`--effort`, `commandcode/start.go`), so the relaunch must carry the chosen effort.
commandCodeTest('keeps the chosen effort over the relaunch of a mode change', async ({ native }) => {
  await exerciseNativePlanWithEffort(native, {
    mode: { groupId: 'permissionMode', value: 'plan' },
    effort: { groupId: 'effort', value: 'low' },
    restore: 'effort',
    nativeBuildProof: request => expectModelAtEffort(request, COMMAND_CODE_MODEL_ID, 'high'),
    nativePlanProof: request => expectModelAtEffort(request, COMMAND_CODE_MODEL_ID, 'low'),
  })
})
