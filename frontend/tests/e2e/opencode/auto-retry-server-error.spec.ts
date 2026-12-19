import { exerciseAutomaticRetry } from '../helpers/automaticRetry'
import { opencodeTest } from '../opencode-fixtures'

opencodeTest('checks automatic recovery after a server error', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'server-error')
})
