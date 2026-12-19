import { deepseekHarnessTest } from '../deepseek-harness-fixtures'
import { exerciseAutomaticRetry } from '../helpers/automaticRetry'

deepseekHarnessTest('checks automatic recovery after a usage limit', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'scheduled-quota')
})
