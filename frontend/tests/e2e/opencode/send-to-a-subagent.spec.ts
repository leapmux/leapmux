import { opencodeTest } from '../opencode-fixtures'
import { openCodeChildReportRule } from './childScenario'
import { exerciseOpenCodeChildSend } from './childSend'

// The Worker steers the native child session with another prompt on that session.
opencodeTest('sends a queued message into a running subagent', async ({ native }) => {
  await native.modelScript.rule(openCodeChildReportRule('Answer the message from the child tab'))
  await exerciseOpenCodeChildSend(native)
})

// Track the native route and its LeapMux integration: https://github.com/leapmux/leapmux/issues/517.
