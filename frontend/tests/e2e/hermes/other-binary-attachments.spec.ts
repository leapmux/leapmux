import { hermesTest } from '../hermes-fixtures'
import { exerciseStoredAttachment } from './attachmentScenarios'

hermesTest('lets the tools of the agent read every byte of an attached binary file', async ({ native }) => {
  await exerciseStoredAttachment(native, 'binary', 'hermes-bytes.bin')
})
