import { expectNoReportedCost } from '../helpers/reportedCost'
import { zcodeTest } from '../zcode-fixtures'

zcodeTest('shows no cost, because ZCode always states an empty cost', async ({ native }) => {
  await expectNoReportedCost(native)
})
