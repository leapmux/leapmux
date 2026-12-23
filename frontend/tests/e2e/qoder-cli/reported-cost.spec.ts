import { expectNoReportedCost } from '../helpers/reportedCost'
import { qoderTest } from '../qoder-fixtures'

qoderTest('shows no cost, because Qoder states credits and a constant zero', async ({ native }) => {
  await expectNoReportedCost(native)
})
