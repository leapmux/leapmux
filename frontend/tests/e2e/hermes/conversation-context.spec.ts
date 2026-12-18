import { exerciseConversationContext } from '../helpers/nativeConversation'
import { hermesTest } from '../hermes-fixtures'

hermesTest('uses prior user and assistant context in the next native request', async ({ native }) => {
  await exerciseConversationContext(native)
})
