import { OH_MY_PI_ALT_MODEL_ID } from '../helpers/mockAgentEnvironment'
import { exerciseReportedCost } from '../helpers/reportedCost'
import { ohMyPiTest } from '../ohmypi-fixtures'

ohMyPiTest('shows the cost of the session for a model with a price', async ({ native }) => {
  await exerciseReportedCost(native, { model: OH_MY_PI_ALT_MODEL_ID })
})
