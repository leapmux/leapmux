import { exerciseAutomaticRetry } from '../helpers/automaticRetry'
import { qoderTest } from '../qoder-fixtures'

qoderTest('checks automatic recovery after a usage limit', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'usage-limit')
})
