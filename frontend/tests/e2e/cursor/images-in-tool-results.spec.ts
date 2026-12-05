import { join } from 'node:path'
import { expect } from '@playwright/test'
import { cursorTest } from '../cursor-fixtures'
import { cursorGenerateImageToolCall } from '../helpers/providerToolCalls'
import { expectToolRowImage, toolResultImageForName, writeToolImage } from '../helpers/toolImages'
import { messageBubbles, sendMessage, toolRows, visibleOnly, waitForAgentIdle } from '../helpers/ui'

cursorTest('opens a path-only native GenerateImage result in the file viewer after reload', async ({ authenticatedCursorWorkspace, page, modelScript }) => {
  const workingDir = authenticatedCursorWorkspace.workingDir
  if (!workingDir)
    throw new Error('The Cursor image test needs a working directory.')
  const fileName = writeToolImage(workingDir, 'cursor-native')
  const initial = await modelScript.queue({
    toolCalls: [
      cursorGenerateImageToolCall('cursor-image-1', 'A teal square', join(workingDir, fileName), ''),
    ],
    text: 'The image is ready.',
  })
  await sendMessage(page, modelScript.prompt('Generate the teal square image.'))
  await modelScript.waitForSteps(initial + 1)
  await waitForAgentIdle(page)
  await expect(toolRows(page).filter({ hasText: 'A teal square' }).first()).toBeVisible()
  await expectToolRowImage(page, 'A teal square')

  await page.reload()
  await expect(toolRows(page).filter({ hasText: 'A teal square' }).first()).toBeVisible()
  await expectToolRowImage(page, 'A teal square')
  const image = await toolResultImageForName(page, 'A teal square')
  await expect(image).toHaveAttribute('alt', 'A teal square')
  await expect(visibleOnly(page.getByTestId('result-divider')).last()).toBeVisible()
  const result = messageBubbles(page).filter({
    has: page.getByRole('img', { name: 'A teal square', exact: true }),
  })
  await expect(result).toHaveCount(1)
  await expect(result.locator('[data-artifact-revision]')).toHaveCount(0)
  await expect(result.getByRole('button', { name: 'Open in tab', exact: true })).toHaveCount(0)
  await expect(visibleOnly(page.locator('[data-artifact-title="Generated image"]'))).toHaveCount(0)
  await image.locator('..').click()
  const file = visibleOnly(page.getByTestId('file-viewer-content'))
  await expect(file.getByRole('img')).toBeVisible()
})
