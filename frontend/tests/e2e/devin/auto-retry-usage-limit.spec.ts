import { devinTest } from '../devin-fixtures'
import { exerciseAutomaticRetry } from '../helpers/automaticRetry'

devinTest('checks automatic recovery after a usage limit', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'usage-limit')
})
