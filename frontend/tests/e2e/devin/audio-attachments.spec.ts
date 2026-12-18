import { devinTest } from '../devin-fixtures'
import { exerciseAttachmentRefusal } from '../helpers/attachmentModelProbe'

// Devin advertises no audio input, and it gives the model the text `[Audio content]` in place of a recording.
devinTest('refuses unsupported native audio and keeps its bytes out of the next request', async ({ native }) => {
  await exerciseAttachmentRefusal(native, { kind: 'audio', fileName: 'devin-refused-audio.wav' })
})
