import { exerciseAutomaticRetry } from '../helpers/automaticRetry'
import { piTest } from '../pi-fixtures'

piTest('checks automatic recovery after a usage limit', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'usage-limit')
})
