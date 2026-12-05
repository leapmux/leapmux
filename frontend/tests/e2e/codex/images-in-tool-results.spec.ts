import { existsSync, readFileSync } from 'node:fs'
import { readFile, unlink } from 'node:fs/promises'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { codexTest } from '../codex-fixtures'
import { invokeNativeMcpTool } from '../helpers/mcpExecution'
import { writeMcpImageServer } from '../helpers/mcpImageServer'
import { newNativeWorkingDir, openNativeAgent } from '../helpers/nativeAgentOpen'
import { assertPrivateNativeAncestor, withNativeConfigurationFile } from '../helpers/nativeConfigurationFile'
import { codexViewImageToolCall } from '../helpers/providerToolCalls'
import { getGlobalState } from '../helpers/server'
import { expectMcpToolImage, expectPngInRequest, expectToolRowImage, runToolImageTurn, writeToolImage } from '../helpers/toolImages'
import { visibleOnly } from '../helpers/ui'
import { nativeContext } from './scenarios'

codexTest.describe('Codex images in tool results', () => {
  // The mock scripts the Read call. The picture in the tool row is produced by
  // the CLI reading the PNG and by LeapMux rendering that result.
  codexTest('a Read of a PNG draws the picture in the tool row', async ({ native, authenticatedCodexWorkspace }) => {
    const { resultRequest } = await runToolImageTurn(native, {
      workingDir: authenticatedCodexWorkspace.workingDir,
      marker: 'codex-77',
      toolCall: image => codexViewImageToolCall('read-png', image.fileName),
    })
    // `view_image` exists to put the image into the model input, so the next model request holds the PNG.
    expectPngInRequest(resultRequest)
    await expectToolRowImage(native.page, 'tool-image-codex-77')
  })

  codexTest('reopens an embedded tool image and downloads the exact PNG after reload', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    const codexHome = leapmuxServer.agentEnv?.CODEX_HOME
    if (!codexHome)
      throw new Error('The embedded image test needs the isolated Codex home.')
    const runDir = getGlobalState().tmpDir
    const configPath = join(codexHome, 'config.toml')
    assertPrivateNativeAncestor(configPath, runDir)
    const directory = newNativeWorkingDir(context, 'codex-embedded-image-')
    const fileName = writeToolImage(directory, 'codex-artifact')
    const path = join(directory, fileName)
    const original = await readFile(path)
    const tool = writeMcpImageServer(directory, fileName)
    const config = [
      readFileSync(configPath, 'utf8'),
      `[mcp_servers.${tool.name}]`,
      `command = ${JSON.stringify(tool.command)}`,
      `args = ${JSON.stringify(tool.args)}`,
      '',
    ].join('\n')

    await withNativeConfigurationFile({ path: configPath, runDir, content: config }, async () => {
      await openNativeAgent(context, { workingDir: directory })
      await expect.poll(() => existsSync(tool.ready)).toBe(true)
      const callId = 'codex-embedded-image'
      const request = await invokeNativeMcpTool(context, {
        server: tool.name,
        tool: 'show',
        callId,
        input: {},
      })
      expectPngInRequest(request)
      await expectMcpToolImage(page, fileName, callId)
      const occurrence = visibleOnly(page.locator('[data-artifact-title="Generated image"]'))
      await expect(occurrence).toHaveCount(1)
      const revisionId = await occurrence.getAttribute('data-artifact-revision')
      if (!revisionId)
        throw new Error('The embedded image has no saved revision ID.')
      await occurrence.getByRole('button', { name: 'Open in tab', exact: true }).click()
      const reader = visibleOnly(page.getByRole('region', { name: 'Generated image' }))
      await expect(reader.getByRole('img')).toBeVisible()
      await expect(reader).toHaveAttribute('data-artifact-revision', revisionId)

      await unlink(path)
      await page.reload()
      await expect(reader.getByRole('img')).toBeVisible()
      await expect(reader).toHaveAttribute('data-artifact-revision', revisionId)
      const saved = page.waitForEvent('download')
      await reader.getByRole('button', { name: 'Download original' }).click()
      expect(await readFile(await (await saved).path())).toEqual(original)
    })
  })
})
