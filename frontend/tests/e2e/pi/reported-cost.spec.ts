import { PI_PLAIN_MODEL_ID } from '../helpers/mockAgentEnvironment'
import { exerciseReportedCost } from '../helpers/reportedCost'
import { piTest } from '../pi-fixtures'

piTest('shows the cost of the session for a model with a price', async ({ native }) => {
  await exerciseReportedCost(native, { model: PI_PLAIN_MODEL_ID })
})
