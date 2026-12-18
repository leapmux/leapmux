import { exerciseNativeFork } from '../helpers/nativeFork'
import { hermesTest } from '../hermes-fixtures'

hermesTest('copies the native conversation into a separate session', async ({ native }) => {
  await exerciseNativeFork(native)
})
