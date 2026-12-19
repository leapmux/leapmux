import { exerciseAgentDirectories } from '../helpers/agentDirectories'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { withNativeWorker } from '../helpers/nativeWorker'
import { museTest } from '../muse-fixtures'
import { nativeContext } from './scenarios'

for (const restart of [false, true]) {
  const title = restart
    ? 'retains its directory grant after restarting the same native agent'
    : 'applies only the verified directory grants through the native provider'
  museTest(title, async ({ page, modelScript, leapmuxServer, authenticatedEmptyWorkspace }) => {
    await withNativeWorker(leapmuxServer, {
      dataDirPrefix: 'muse-code-roots',
      workerName: 'muse-code directory grants',
      env: { LEAPMUX_E2E_MUSE_SANDBOX: '1' },
    }, async ({ server }) => {
      const context = await nativeContext({
        page,
        modelScript,
        leapmuxServer: server,
        workspaceId: authenticatedEmptyWorkspace.workspaceId,
      })
      await openNativeAgent(context)
      await exerciseAgentDirectories(context, { restart })
    })
  })
}
