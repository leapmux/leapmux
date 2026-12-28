import { existsSync, readFileSync } from 'node:fs'
import { readFile, unlink } from 'node:fs/promises'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { codexTest } from '../codex-fixtures'
import { settleFrames, settleTransitions } from '../helpers/frames'
import { invokeNativeMcpTool } from '../helpers/mcpExecution'
import { writeMcpImageServer } from '../helpers/mcpImageServer'
import { newNativeWorkingDir, openNativeAgent } from '../helpers/nativeAgentOpen'
import { assertPrivateNativeAncestor, withNativeConfigurationFile } from '../helpers/nativeConfigurationFile'
import { codexViewImageToolCall } from '../helpers/providerToolCalls'
import { sendScriptedTurn } from '../helpers/scriptedTurn'
import { getGlobalState } from '../helpers/server'
import { expectMcpToolImage, expectPngInRequest, expectToolRowImage, mcpResultImage, openToolImageInTab, runToolImageTurn, writeToolImage } from '../helpers/toolImages'
import { agentTabs, selectedTabRow, tabById, visibleOnly } from '../helpers/ui'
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

  for (const scenario of ['preserves viewer position for a pathless image during another turn', 'reopens an embedded tool image and downloads the exact PNG after reload']) {
    codexTest(scenario, async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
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
        if (scenario.startsWith('preserves')) {
          await openToolImageInTab((await mcpResultImage(page, fileName, callId)).first())
          const selected = selectedTabRow(page)
          await expect(selected).toHaveAttribute('data-tab-type', 'image')
          const header = page.getByTestId('image-tab-header')
          await expect(header.getByRole('heading')).toContainText('show')
          await expect(header).toHaveCSS('height', '40px')
          const id = await selected.getAttribute('data-tab-id')
          const surface = visibleOnly(page.locator('[data-panzoom-surface]'))
          const img = surface.locator('img')
          await expect(img).toBeVisible()
          await page.getByRole('button', { name: 'Actual Size (100%)' }).click()
          await page.getByRole('button', { name: 'Zoom In' }).click()
          const zoomLabel = visibleOnly(page.getByTestId('panzoom-label'))
          await expect(zoomLabel).toHaveText('125%')
          await settleFrames(page)
          await settleTransitions(surface)
          const stage = visibleOnly(page.locator('[data-panzoom-stage]'))
          const box = (await stage.boundingBox())!
          const x = box.x + box.width / 2
          const y = box.y + box.height / 2
          await page.mouse.move(x, y)
          await page.mouse.down()
          await page.mouse.move(x + 45, y + 35, { steps: 6 })
          await page.mouse.up()
          await settleFrames(page)
          const matrix = () => surface.evaluate((el) => {
            const m = new DOMMatrixReadOnly(getComputedStyle(el).transform)
            return [m.a, m.d, m.e, m.f]
          })
          const before = await matrix()
          expect(before.every(Number.isFinite)).toBe(true)
          expect(before[0]).toBeCloseTo(1.25, 3)
          expect(before[1]).toBeCloseTo(1.25, 3)
          expect(Math.hypot(before[2]!, before[3]!)).toBeGreaterThan(0)
          const node = await img.elementHandle()
          const url = await img.getAttribute('src')
          await agentTabs(page).first().click()
          await sendScriptedTurn(page, modelScript)
          await tabById(page, id!).click()
          await expect(selected).toHaveAttribute('data-tab-id', id!)
          await expect(img).toHaveAttribute('src', url!)
          await expect(zoomLabel).toHaveText('125%')
          expect(await img.evaluate((el, previous) => el === previous, node)).toBe(true)
          await settleFrames(page)
          const after = await matrix()
          expect(after).toEqual(before)
          await codexTest.info().attach('Message image transform', {
            body: JSON.stringify({ before, after }),
            contentType: 'application/json',
          })
          return
        }
        const occurrence = visibleOnly(page.locator('[data-artifact-title="Generated image"]'))
        await expect(occurrence).toHaveCount(1)
        // The image becomes an artifact when the user asks for it, and its tab then opens.
        await occurrence.getByRole('button', { name: 'Turn into Artifact' }).click()
        const reader = visibleOnly(page.getByRole('region', { name: 'Generated image' }))
        await expect(reader.getByRole('img')).toBeVisible()
        await expect(reader).toHaveAttribute('data-artifact-revision', /\S/)
        const revisionId = (await reader.getAttribute('data-artifact-revision'))!

        await unlink(path)
        await page.reload()
        await expect(reader.getByRole('img')).toBeVisible()
        await expect(reader).toHaveAttribute('data-artifact-revision', revisionId)
        const saved = page.waitForEvent('download')
        await reader.getByRole('button', { name: 'Download Original' }).click()
        expect(await readFile(await (await saved).path())).toEqual(original)
      })
    })
  }
})
