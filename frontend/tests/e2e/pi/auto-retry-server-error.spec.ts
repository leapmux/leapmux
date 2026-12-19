import { exerciseAutomaticRetry } from '../helpers/automaticRetry'
import { piTest } from '../pi-fixtures'

piTest('checks automatic recovery after a server error', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'server-error')
})
