import { expect } from '@playwright/test'
import { HERMES_TOOL } from '../../../src/generated/contracts/hermes-protocol'
import { expectDecodedImageInBubble, expectPngInRequest, runToolImageTurn } from '../helpers/toolImages'
import { toolCallRow } from '../helpers/ui'
import { hermesTest } from '../hermes-fixtures'

hermesTest('shows the decoded image of a native tool result before and after reload', async ({ native, authenticatedHermesWorkspace }) => {
  const callId = 'native-image-view'
  const { resultRequest } = await runToolImageTurn(native, {
    workingDir: authenticatedHermesWorkspace.workingDir,
    marker: 'hermes-native',
    toolCall: image => ({
      id: callId,
      name: HERMES_TOOL.VisionAnalyze,
      arguments: { image_url: image.path, question: 'What does the image show?' },
    }),
  })
  expectPngInRequest(resultRequest)
  const bubble = toolCallRow(native.page, callId)
  await expect(bubble).toHaveCount(1)
  await expectDecodedImageInBubble(bubble)
  await native.page.reload()
  await expectDecodedImageInBubble(bubble)
})
