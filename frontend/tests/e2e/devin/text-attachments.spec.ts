import { devinTest } from '../devin-fixtures'
import { exerciseAttachmentDelivery } from '../helpers/attachmentModelProbe'

devinTest('accepts a text attachment and carries it through the turn', async ({ native }) => {
  await exerciseAttachmentDelivery(native, 'text', 'devin-notes.txt')
})
