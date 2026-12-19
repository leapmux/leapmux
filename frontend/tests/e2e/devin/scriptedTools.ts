import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { expect } from '@playwright/test'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { currentNativeAgent, nativeOptionValue } from '../helpers/nativeScenario'
import { applyPermissionPreset } from '../helpers/ui'

/** The LeapMux launch option that gives the model the script tool. It is off unless the user turns it on. */
export const SCRIPTED_TOOLS_OPTION = 'scriptedTools'

/** Open a new Devin agent with the script tool. Devin runs a script only in the Bypass mode. */
export async function openScriptingAgent(context: ManagedNativeScenarioContext): Promise<void> {
  await openNativeAgent(context, {
    directoryPrefix: 'devin-script-',
    overrides: {
      optionValues: { [SCRIPTED_TOOLS_OPTION]: 'true' },
    },
  })
  expect(nativeOptionValue(await currentNativeAgent(context), SCRIPTED_TOOLS_OPTION)).toBe('true')
  await applyPermissionPreset(context.page, 'bypass')
}
