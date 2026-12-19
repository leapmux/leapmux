import { expect } from '@playwright/test'
import { devinTest } from '../devin-fixtures'
import { exerciseNativeCodeExecution, expectNativeCodeExecutionAbsent, nativeCodeExecutionSchema, nativeJavaScriptTextCases } from '../helpers/nativeCodeExecution'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { currentNativeAgent, nativeOptionValue } from '../helpers/nativeScenario'
import { applyPermissionPreset, waitForNativeSettingsHydrated } from '../helpers/ui'
import { openScriptingAgent, SCRIPTED_TOOLS_OPTION } from './scriptedTools'

const SCRIPT_TOOL = 'scripted_tools'

devinTest('runs native JavaScript and retains computed output and errors after reload', async ({ nativeWithoutAgent: native }) => {
  await openScriptingAgent(native)
  await exerciseNativeCodeExecution(native, {
    scripts: nativeJavaScriptTextCases,
    catalogProof: (request) => {
      nativeCodeExecutionSchema(request, SCRIPT_TOOL, { script: 'string' })
    },
  })
})

devinTest('offers no script tool until the user turns it on', async ({ native, page }) => {
  await waitForNativeSettingsHydrated(page)
  await applyPermissionPreset(page, 'bypass')
  expect(nativeOptionValue(await currentNativeAgent(native), SCRIPTED_TOOLS_OPTION)).toBe('false')
  expectNativeCodeExecutionAbsent(await sendNativeAnswer(native, 'Reply once with the default launch option.', 'The default catalog turn completed.'), [SCRIPT_TOOL])
})
