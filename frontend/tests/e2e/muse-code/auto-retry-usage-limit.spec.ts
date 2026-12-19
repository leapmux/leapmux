import { exerciseAutomaticRetry } from '../helpers/automaticRetry'
import { museTest } from '../muse-fixtures'

museTest('checks automatic recovery after a usage limit', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'scheduled-quota')
})
