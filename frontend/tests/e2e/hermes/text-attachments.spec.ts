import { exerciseAttachmentDelivery } from '../helpers/attachmentModelProbe'
import { expectUserMessage } from '../helpers/ui'
import { hermesTest } from '../hermes-fixtures'

hermesTest('puts the whole text file into the native prompt and keeps the attachment after reload', async ({ native, page }) => {
  await exerciseAttachmentDelivery(native, 'text', 'hermes-notes.txt')
  await page.reload()
  await expectUserMessage(page, 'hermes-notes.txt')
})
