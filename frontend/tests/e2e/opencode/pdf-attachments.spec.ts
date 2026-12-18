import { exerciseAttachmentDelivery } from '../helpers/attachmentModelProbe'
import { opencodeTest } from '../opencode-fixtures'

opencodeTest('accepts a PDF attachment and carries it through the turn', async ({ native }) => {
  // LeapMux sends the PDF as a data URL file of the native prompt, and the Chat Completions
  // serializer of OpenCode sends it unchanged as a `file` part with a PDF data URI.
  await exerciseAttachmentDelivery(native, 'pdf', 'opencode-doc.pdf', { protocol: 'openai-chat-completions' })
})
