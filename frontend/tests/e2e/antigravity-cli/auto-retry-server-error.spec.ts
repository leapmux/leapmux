import { antigravityTest } from '../antigravity-fixtures'
import { exerciseAutomaticRetry } from '../helpers/automaticRetry'

antigravityTest('checks automatic recovery after a server error', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'server-error')
})
