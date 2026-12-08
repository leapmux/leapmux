import { CODEX_AGENT, nativeContext } from './codex/scenarios'
import { createProviderProcessTest, createProviderTest } from './provider-fixture-factory'

export const codexTest = createProviderTest({
  agent: CODEX_AGENT,
  nativeContext,
  workspaceName: 'authenticatedCodexWorkspace',
})

/**
 * The test base of a Codex spec that restarts its own Hub or Worker.
 * Its `native` context belongs to the Codex agent in `authenticatedWorkspace`.
 * The separate Hub and Worker run that agent.
 */
export const codexProcessTest = createProviderProcessTest({
  agent: CODEX_AGENT,
  nativeContext,
})
