import { antigravityTest } from '../antigravity-fixtures'
import { expectNoReportedCost } from '../helpers/reportedCost'

antigravityTest('shows no cost, because Antigravity states none', async ({ native }) => {
  await expectNoReportedCost(native)
})
