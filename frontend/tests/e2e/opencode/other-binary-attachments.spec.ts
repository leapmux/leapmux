import { expect } from '@playwright/test'
import { OPTION_ID_EFFORT } from '../../../src/components/chat/settingsGroups'
import { exerciseAttachmentDelivery, exerciseAttachmentRefusal, nativeUserStrings } from '../helpers/attachmentModelProbe'
import { expectAttachmentOutcome, sendWithAttachment, writeVideoAttachmentFixture } from '../helpers/attachments'
import { openNativeAgent } from '../helpers/nativeAgentOpen'
import { expectNativeInputRefusal } from '../helpers/nativeInputQueueRefusal'
import { OPENCODE_MEDIA_MODEL_ID, withOpenCodeMediaCatalog } from '../helpers/openCodeMediaConfiguration'
import { userBubbles } from '../helpers/ui'
import { opencodeTest } from '../opencode-fixtures'
import { nativeContext } from './scenarios'

// OpenCode 2.5.1 sends a video file as inline media to a model that lists video input on a Gemini API
// (packages/core/src/session/model-request.ts). The fixture model is a Google model with video input.
opencodeTest('delivers a complete MP4 with its exact native MIME type and bytes and retains it after reload', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  await withOpenCodeMediaCatalog(leapmuxServer, ['video'], async () => {
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer,
      workspaceId: authenticatedEmptyWorkspace.workspaceId,
    })
    await openNativeAgent(context, {
      directoryPrefix: 'opencode-video-',
      overrides: {
        model: OPENCODE_MEDIA_MODEL_ID,
        optionValues: { [OPTION_ID_EFFORT]: 'auto' },
      },
    })
    const name = 'native-video.mp4'
    const file = writeVideoAttachmentFixture(name)
    const request = await exerciseAttachmentDelivery(context, 'binary', name, { fixturePath: file, protocol: 'google-generative-language', mediaType: 'video/mp4' })
    expect(nativeUserStrings(request.body).filter(value => value === 'video/mp4')).toHaveLength(1)
    await page.reload()
    await expect(userBubbles(page).filter({ hasText: name })).toHaveCount(1)
  })
})

// The Worker refuses a video for a model whose catalog lists no video input, and keeps it in the queue.
opencodeTest('retains an MP4 for a model without video input and sends nothing to the model', async ({ native }) => {
  const name = 'refused-video.mp4'
  const file = writeVideoAttachmentFixture(name)
  await expectAttachmentOutcome(native.page, 'binary', { supported: true, fileName: name, fixturePath: file })
  await sendWithAttachment(native.page, native.modelScript.prompt('Watch the clip after choosing a model that accepts video.'))
  const reason = 'does not accept video attachments; choose a model that accepts video input'
  const refused = await expectNativeInputRefusal(native, reason)
  expect(refused.attachments).toMatchObject([
    { filename: name },
  ])
  await native.page.reload()
  expect((await expectNativeInputRefusal(native, reason)).id).toBe(refused.id)
  const status = await native.modelScript.status()
  expect(status.requests).toHaveLength(0)
  expect(status.unexpectedRequests).toHaveLength(0)
})

// OpenCode leaves any other binary file out of the model request, so the composer refuses it.
opencodeTest('refuses a generic binary attachment before it enters the queue', async ({ native }) => {
  await exerciseAttachmentRefusal(native, { kind: 'binary', fileName: 'opencode-blob.bin' })
})
