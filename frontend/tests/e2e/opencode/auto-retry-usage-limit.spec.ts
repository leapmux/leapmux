import { exerciseAutomaticRetry } from '../helpers/automaticRetry'
import { opencodeTest } from '../opencode-fixtures'

opencodeTest('checks automatic recovery after a usage limit', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'usage-limit')
})
