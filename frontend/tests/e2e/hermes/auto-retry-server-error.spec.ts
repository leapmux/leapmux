import { exerciseAutomaticRetry } from '../helpers/automaticRetry'
import { hermesTest } from '../hermes-fixtures'

hermesTest('checks automatic recovery after a server error', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'server-error')
})
