import { exerciseImageAttachmentDelivery } from '../helpers/attachmentModelProbe'
import { expectUserMessage } from '../helpers/ui'
import { hermesTest } from '../hermes-fixtures'

hermesTest('sends the actual image pixels to the native model and keeps its attachment', async ({ native, page }) => {
  await exerciseImageAttachmentDelivery(native, 'hermes-colors.png')
  await page.reload()
  await expectUserMessage(page, 'hermes-colors.png')
})
