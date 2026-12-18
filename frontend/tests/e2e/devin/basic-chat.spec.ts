import { devinTest } from '../devin-fixtures'
import { exerciseBasicChat } from '../helpers/nativeConversation'

devinTest.describe('Devin Basic Chat', () => {
  devinTest('send message and receive response', async ({ native }) => {
    await exerciseBasicChat(native)
  })
})
