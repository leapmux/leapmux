import { devinTest } from '../devin-fixtures'
import { exerciseConversationContext } from '../helpers/nativeConversation'

devinTest('proves both prior markers reach the next native request', async ({ native }) => {
  await exerciseConversationContext(native)
})
