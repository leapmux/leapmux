import { Buffer } from 'node:buffer'
import { writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { animatedGif, stillGif } from '../../../src/test-support/gifFixture'
import { claudeTest } from '../claude-fixtures'
import { markedParagraphs, readRowBox, recordPremeasureCommits, recordRowHeightChanges, sendLongTurn, waitForScrollRest } from '../helpers/chatScrollStability'
import { settleFrames, settleTransitions } from '../helpers/frames'
import { runNativeToolTurn } from '../helpers/nativeToolExecution'
import { readToolCall } from '../helpers/providerToolCalls'
import { expectPngInRequest, expectToolRowImage, openToolImageInTab, runToolImageTurn, solidPngBytes, toolResultImageForName } from '../helpers/toolImages'
import { chatScrollContainer, readAttached, selectedTabRow, visibleOnly } from '../helpers/ui'

claudeTest.describe('Claude Code images in tool results', () => {
  claudeTest('preserves viewer position when an absolute Read image changes on disk', async ({ native, authenticatedClaudeWorkspace }) => {
    const { page } = native
    const image = await runToolImageTurn(native, {
      workingDir: authenticatedClaudeWorkspace.workingDir,
      marker: 'absolute-refresh',
      toolCall: input => readToolCall(native.provider, 'absolute-read', input.path),
    })
    await expectToolRowImage(page, image.fileName)
    const toolImage = await toolResultImageForName(page, image.fileName)
    await openToolImageInTab(toolImage)
    await expect(selectedTabRow(page)).toHaveAttribute('data-tab-type', 'file')
    const file = visibleOnly(page.getByTestId('file-viewer-content'))
    const surface = file.locator('[data-panzoom-surface]')
    const img = surface.locator('img:visible')
    const decoded = () => img.evaluate(el => el instanceof HTMLImageElement && el.complete && el.naturalWidth === 64
      ? el.src
      : '')
    const transform = () => surface.evaluate((el) => {
      const matrix = new DOMMatrixReadOnly(getComputedStyle(el).transform)
      return {
        scaleX: matrix.a,
        scaleY: matrix.d,
        x: matrix.e,
        y: matrix.f,
      }
    })
    await expect.poll(decoded).toMatch(/^blob:/u)
    const url = await decoded()
    await file.getByRole('button', { name: 'Actual Size (100%)' }).click()
    await file.getByRole('button', { name: 'Zoom In' }).click()
    await settleFrames(page)
    await settleTransitions(surface)
    const stage = file.locator('[data-panzoom-stage]')
    await stage.dispatchEvent('wheel', { bubbles: true, deltaX: -42, deltaY: 31 })
    await settleFrames(page)
    const before = await transform()
    expect(before.scaleX).toBeCloseTo(1.25, 3)
    expect(before.scaleY).toBeCloseTo(1.25, 3)
    expect(before.x).toBeGreaterThan(1)
    expect(before.y).toBeLessThan(-1)

    writeFileSync(image.path, solidPngBytes(64, 64))
    await expect.poll(async () => {
      const current = await decoded()
      return current.startsWith('blob:') && current !== url
    }).toBe(true)
    await settleFrames(page)
    const after = await transform()
    for (const axis of Object.keys(before) as (keyof typeof before)[])
      expect(after[axis]).toBeCloseTo(before[axis], 3)
    await claudeTest.info().attach('Image transforms', {
      body: JSON.stringify({ before, after }),
      contentType: 'application/json',
    })
  })

  // The mock scripts the Read call. The picture in the tool row is produced by
  // the CLI reading the PNG and by LeapMux rendering that result, so the `img`
  // is not something the prompt or the scripted reply can fake.
  claudeTest('a Read of a PNG draws the picture in the tool row', async ({ native, authenticatedClaudeWorkspace }) => {
    const { resultRequest } = await runToolImageTurn(native, {
      workingDir: authenticatedClaudeWorkspace.workingDir,
      marker: 'claude-42',
      toolCall: image => readToolCall(native.provider, 'read-png', image.fileName),
    })
    // An Anthropic tool result carries the image block of the Read, so the next model request holds the PNG.
    expectPngInRequest(resultRequest)
    await expectToolRowImage(native.page, 'tool-image-claude-42')
  })
})

claudeTest.describe('embedded GIF row heights', () => {
  claudeTest.use({ reducedMotion: 'no-preference' })

  for (const [name, data] of [
    ['animated', animatedGif],
    ['still', stillGif],
  ] as const) {
    claudeTest(`preserves the hidden measurement of the ${name} GIF when it appears`, async ({ native, authenticatedClaudeWorkspace }) => {
      const { page } = native
      const filename = `${name}.gif`
      writeFileSync(join(authenticatedClaudeWorkspace.workingDir!, filename), Buffer.from(data, 'base64'))
      const measured = await recordPremeasureCommits(page)
      await runNativeToolTurn(native, {
        toolCalls: [
          readToolCall(native.provider, 'read-gif', filename),
        ],
        prompt: `Read ${filename} and describe it.`,
        answer: 'I inspected the image.',
      })
      const list = chatScrollContainer(page)
      const image = visibleOnly(list.locator('[data-seq] img')).first()
      await expect(image).toBeVisible()
      const play = list.getByRole('button', { name: 'Play', exact: true })
      if (name === 'animated') {
        await expect(play).toBeEnabled()
        await list.getByRole('button', { name: 'Open Image' }).click()
        const dialog = page.getByRole('dialog', { name: 'Image', exact: true })
        await dialog.getByRole('button', { name: 'Play', exact: true }).click()
        await expect(dialog.getByRole('button', { name: 'Pause' })).toBeEnabled()
        await dialog.getByRole('button', { name: 'Close' }).click()
        await expect(dialog).toBeHidden()
        await expect(play).toBeEnabled()
      }
      else {
        await expect(play).toHaveCount(0)
      }
      const seq = await readAttached(image, 'GIF row sequence', images =>
        images.find(el => el.isConnected)?.closest('[data-seq]')?.getAttribute('data-seq') ?? null)
      await waitForScrollRest(page)
      const hidden = await measured.commitOf(seq)
      expect(hidden).not.toBeNull()
      const mounted = await readRowBox(page, seq)
      expect(Math.abs(mounted!.height - hidden!.height)).toBeLessThanOrEqual(1)
      const changes = await recordRowHeightChanges(page)
      const answer = markedParagraphs('G', 28, 'The image row moves above the reader while this answer grows.')
      await sendLongTurn(page, native.modelScript, 'Write a long answer.', answer, 'G27:')
      await expect(image).toHaveCount(0)
      await list.evaluate(el => el.scrollTop = 0)
      await expect(image).toBeVisible()
      await waitForScrollRest(page)
      const restored = await readRowBox(page, seq)
      expect(Math.abs(restored!.height - hidden!.height)).toBeLessThanOrEqual(1)
      expect((await changes.all()).filter(change => change.seq === seq && change.source === 'visible')).toEqual([])
      await claudeTest.info().attach('image-heights', {
        body: JSON.stringify({ hidden: hidden!.height, mounted: mounted!.height, restored: restored!.height }),
        contentType: 'application/json',
      })
    })
  }
})
