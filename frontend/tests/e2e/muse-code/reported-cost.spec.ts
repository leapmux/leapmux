import { expectNoReportedCost } from '../helpers/reportedCost'
import { museTest } from '../muse-fixtures'

museTest('shows no cost, because Muse Code has no price for its models', async ({ native }) => {
  await expectNoReportedCost(native)
})
