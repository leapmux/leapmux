import { copilotTest } from '../copilot-fixtures'
import { expectNoReportedCost } from '../helpers/reportedCost'

copilotTest('shows no cost, because Copilot states none in US dollars', async ({ native }) => {
  await expectNoReportedCost(native)
})
