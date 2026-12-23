import { OPENCODE_PLAIN_MODEL_ID } from '../helpers/mockAgentEnvironment'
import { exerciseReportedCost } from '../helpers/reportedCost'
import { opencodeTest } from '../opencode-fixtures'

opencodeTest('shows the cost of the session for a model with a price', async ({ native }) => {
  await exerciseReportedCost(native, { model: OPENCODE_PLAIN_MODEL_ID })
})
