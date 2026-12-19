import { exerciseAutomaticRetry } from '../helpers/automaticRetry'
import { museTest } from '../muse-fixtures'

museTest('checks automatic recovery after a server error', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'server-error')
})
