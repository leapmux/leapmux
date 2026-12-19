import { exerciseAutomaticRetry } from '../helpers/automaticRetry'
import { zcodeTest } from '../zcode-fixtures'

zcodeTest('checks automatic recovery after a usage limit', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'usage-limit')
})
