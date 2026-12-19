import { antigravityTest } from '../antigravity-fixtures'
import { exerciseAutomaticRetry } from '../helpers/automaticRetry'

antigravityTest('checks automatic recovery after a usage limit', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'scheduled-quota')
})
