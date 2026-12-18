import { exerciseSessionReset } from '../helpers/nativeLifecycle'
import { hermesTest } from '../hermes-fixtures'

hermesTest('clears native context and preserves stored Worker rows', async ({ native }) => {
  await exerciseSessionReset(native)
})
