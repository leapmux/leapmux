import { copilotTest } from '../copilot-fixtures'
import { exerciseAutomaticRetry } from '../helpers/automaticRetry'

copilotTest('checks automatic recovery after a usage limit', async ({ native }) => {
  await exerciseAutomaticRetry(native, 'usage-limit')
})
