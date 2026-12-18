import { exerciseAttachmentDelivery } from '../helpers/attachmentModelProbe'
import { expectUserMessage } from '../helpers/ui'
import { hermesTest } from '../hermes-fixtures'

hermesTest('sends every byte of a recording to the native model and keeps its attachment', async ({ native, page }) => {
  await exerciseAttachmentDelivery(native, 'audio', 'hermes-recording.wav', { mediaType: 'audio/wav' })
  await page.reload()
  await expectUserMessage(page, 'hermes-recording.wav')
})
