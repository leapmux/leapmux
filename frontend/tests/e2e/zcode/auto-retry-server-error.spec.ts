import { exerciseAutomaticRetry } from '../helpers/automaticRetry'
import { zcodeTest } from '../zcode-fixtures'

zcodeTest('checks automatic recovery after a server error', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'server-error')
})
