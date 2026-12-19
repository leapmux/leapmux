import { codexTest } from '../codex-fixtures'
import { exerciseAutomaticRetry } from '../helpers/automaticRetry'

codexTest('checks automatic recovery after a server error', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'server-error')
})
