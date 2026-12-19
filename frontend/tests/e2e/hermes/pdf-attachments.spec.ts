import { hermesTest } from '../hermes-fixtures'
import { exerciseStoredAttachment } from './attachmentScenarios'

hermesTest('lets the tools of the agent read every byte of an attached PDF', async ({ native }) => {
  await exerciseStoredAttachment(native, 'pdf', 'hermes-document.pdf')
})
