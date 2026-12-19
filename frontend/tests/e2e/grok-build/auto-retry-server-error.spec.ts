import { grokTest } from '../grok-fixtures'
import { exerciseAutomaticRetry } from '../helpers/automaticRetry'

grokTest('checks automatic recovery after a server error', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'server-error')
})
