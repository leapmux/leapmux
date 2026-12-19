import { commandCodeTest } from '../command-code-fixtures'
import { exerciseAutomaticRetry } from '../helpers/automaticRetry'

commandCodeTest('checks automatic recovery after a usage limit', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'usage-limit')
})
