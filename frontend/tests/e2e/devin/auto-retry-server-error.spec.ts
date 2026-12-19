import { devinTest } from '../devin-fixtures'
import { exerciseAutomaticRetry } from '../helpers/automaticRetry'

devinTest('checks automatic recovery after a server error', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'server-error')
})
