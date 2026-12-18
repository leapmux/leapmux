import { join } from 'node:path'
import { devinTest } from '../devin-fixtures'
import { invokeNativeMcpTool } from '../helpers/mcpExecution'
import { writeMcpImageServer } from '../helpers/mcpImageServer'
import { mcpServersConfig } from '../helpers/mcpProbeServer'
import { newNativeWorkingDir, openNativeAgent } from '../helpers/nativeAgentOpen'
import { withNativeConfigurationFile } from '../helpers/nativeConfigurationFile'
import { readToolCall } from '../helpers/providerToolCalls'
import { getGlobalState } from '../helpers/server'
import { expectMcpToolImage, expectPngInRequest, expectToolRowImage, runToolImageTurn, writeToolImage } from '../helpers/toolImages'
import { waitForNativeSettingsHydrated } from '../helpers/ui'
import { devinConfigDirectory } from './scenarios'

// Devin shows a client only the size of the picture. The Worker reads the bytes from the session store of Devin.
devinTest('renders an image that the native read tool loads, before and after reload', async ({ native, authenticatedDevinWorkspace }) => {
  const { fileName, resultRequest } = await runToolImageTurn(native, {
    workingDir: authenticatedDevinWorkspace.workingDir,
    marker: 'devin-read',
    toolCall: image => readToolCall(native.provider, 'devin-read-image', image.path),
  })
  expectPngInRequest(resultRequest)
  await expectToolRowImage(native.page, fileName)
  await native.page.reload()
  await waitForNativeSettingsHydrated(native.page)
  await expectToolRowImage(native.page, fileName)
})

devinTest('renders an image that an MCP tool returns', async ({ nativeWithoutAgent: native }) => {
  const workingDir = newNativeWorkingDir(native, 'devin-mcp-image-')
  const fileName = writeToolImage(workingDir, 'devin-mcp')
  const server = writeMcpImageServer(workingDir, fileName)
  await withNativeConfigurationFile({
    path: join(devinConfigDirectory(native), 'mcp_config.json'),
    runDir: getGlobalState().tmpDir,
    content: JSON.stringify(mcpServersConfig(server)),
  }, async () => {
    await openNativeAgent(native, { workingDir })
    // Devin starts a server for the first call of one of its tools, so no check waits for its catalog.
    const callId = 'devin-mcp-image'
    expectPngInRequest(await invokeNativeMcpTool(native, {
      server: server.name,
      tool: 'show',
      callId,
      input: {},
    }))
    await expectMcpToolImage(native.page, fileName, callId)
  })
})
