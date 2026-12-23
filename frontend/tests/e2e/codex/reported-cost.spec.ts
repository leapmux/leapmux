import { codexTest } from '../codex-fixtures'
import { withCodexAuthEnvironment } from '../helpers/codexAuthEnvironment'
import { withNativeStartupWorker } from '../helpers/nativeStartupWorker'
import { exerciseReportedCost, expectNoReportedCost, PRICED_USAGE_USD } from '../helpers/reportedCost'
import { createTestDirectory } from '../helpers/runDirectory'
import { openWorkspace, tabById } from '../helpers/ui'
import { openProviderAgent } from '../helpers/workspace'
import { CODEX_AGENT, nativeContext, passThroughLaunch } from './scenarios'

codexTest('shows the cost of the thread that the ChatGPT backend states', async ({
  page,
  modelScript,
  leapmuxServer,
  authenticatedEmptyWorkspace,
}) => {
  const { workspaceId } = authenticatedEmptyWorkspace
  const initial = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId,
  })
  await withCodexAuthEnvironment({
    mockModelURL: leapmuxServer.mockModelUrl!,
    homeDir: createTestDirectory('codex-reported-cost-auth-'),
    threadCostUSDMicros: Math.round(PRICED_USAGE_USD * 1e6),
  }, async (auth) => {
    await withNativeStartupWorker(initial, passThroughLaunch(initial), {
      workerEnvironment: () => auth.workerEnvironment,
    }, async (workerId) => {
      const server = { ...leapmuxServer, workerId }
      const context = await nativeContext({
        page,
        modelScript,
        leapmuxServer: server,
        workspaceId,
      })
      const { agentId } = await openProviderAgent(server, workspaceId, CODEX_AGENT, { directoryPrefix: 'codex-reported-cost-' })
      await openWorkspace(page, workspaceId)
      await tabById(page, agentId).click()
      await exerciseReportedCost(context)
    })
  })
})

codexTest('shows no cost with an API key, because Codex then states none', async ({ native }) => {
  await expectNoReportedCost(native)
})
