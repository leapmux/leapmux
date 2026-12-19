import { exerciseBasicChat } from '../helpers/nativeConversation'
import { hermesTest } from '../hermes-fixtures'

hermesTest('ends the native turn and keeps its answer after reload', async ({ native }) => {
  await exerciseBasicChat(native, { timedDivider: true })
})
