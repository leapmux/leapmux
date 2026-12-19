import { claudeTest } from '../claude-fixtures'
import { exerciseAutomaticRetry } from '../helpers/automaticRetry'

claudeTest('checks automatic recovery after a usage limit', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'usage-limit')
})
