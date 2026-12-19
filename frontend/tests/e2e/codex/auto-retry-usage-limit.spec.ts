import { codexTest } from '../codex-fixtures'
import { exerciseAutomaticRetry } from '../helpers/automaticRetry'

codexTest('checks automatic recovery after a usage limit', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'scheduled-quota')
})
