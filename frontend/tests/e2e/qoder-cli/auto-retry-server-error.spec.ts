import { exerciseAutomaticRetry } from '../helpers/automaticRetry'
import { qoderTest } from '../qoder-fixtures'

qoderTest('checks automatic recovery after a server error', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'server-error')
})
