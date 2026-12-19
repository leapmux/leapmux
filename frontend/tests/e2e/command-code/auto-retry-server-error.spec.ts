import { commandCodeTest } from '../command-code-fixtures'
import { exerciseAutomaticRetry } from '../helpers/automaticRetry'

commandCodeTest('checks automatic recovery after a server error', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'server-error')
})
