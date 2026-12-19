import { devinTest } from '../devin-fixtures'
import { exerciseAttachmentRefusal } from '../helpers/attachmentModelProbe'

// Devin gives the model the text `[Binary resource: <uri>]` in place of the bytes of a file.
devinTest('refuses an unsupported binary file and keeps its bytes out of the next request', async ({ native }) => {
  await exerciseAttachmentRefusal(native, { kind: 'binary', fileName: 'devin-refused-binary.bin' })
})
