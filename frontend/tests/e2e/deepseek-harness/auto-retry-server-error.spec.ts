import { deepseekHarnessTest } from '../deepseek-harness-fixtures'
import { exerciseAutomaticRetry } from '../helpers/automaticRetry'

deepseekHarnessTest('checks automatic recovery after a server error', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'server-error')
})
