import { copilotTest } from '../copilot-fixtures'
import { exerciseAutomaticRetry } from '../helpers/automaticRetry'

copilotTest('checks automatic recovery after a server error', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'server-error')
})
