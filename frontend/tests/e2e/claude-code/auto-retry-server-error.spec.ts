import { claudeTest } from '../claude-fixtures'
import { exerciseAutomaticRetry } from '../helpers/automaticRetry'

claudeTest('checks automatic recovery after a server error', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'server-error')
})
