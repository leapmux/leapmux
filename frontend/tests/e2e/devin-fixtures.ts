/**
 * Devin e2e test fixtures.
 */
import type { ManagedNativeScenarioContext } from './helpers/nativeScenario'
import { DEVIN_HOUSEKEEPING_RULES } from './devin/housekeeping'
import { DEVIN_AGENT, nativeContext } from './devin/scenarios'
import { createProviderTest } from './provider-fixture-factory'

export const devinTest = createProviderTest({
  agent: DEVIN_AGENT,
  nativeContext,
  workspaceName: 'authenticatedDevinWorkspace',
  // Devin controls when it asks for a summary or a judgment. Every test answers them with these rules.
  modelRules: DEVIN_HOUSEKEEPING_RULES,
}).extend<{
  /** The context of a workspace without an agent, for a scenario that opens its own one. */
  nativeWithoutAgent: ManagedNativeScenarioContext
}>({
  nativeWithoutAgent: async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }, use) => {
    await use(await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    }))
  },
})
