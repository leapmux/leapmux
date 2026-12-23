import { HERMES_PLAIN_MODEL_ID } from '../helpers/mockAgentEnvironment'
import { exerciseReportedCost } from '../helpers/reportedCost'
import { hermesTest } from '../hermes-fixtures'

hermesTest('shows the cost that Hermes stores in its database', async ({ native }) => {
  await exerciseReportedCost(native, { model: HERMES_PLAIN_MODEL_ID })
})
