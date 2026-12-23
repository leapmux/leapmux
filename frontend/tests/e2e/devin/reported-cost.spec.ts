import { devinTest } from '../devin-fixtures'
import { expectNoReportedCost } from '../helpers/reportedCost'

devinTest('shows no cost, because Devin states none in US dollars', async ({ native }) => {
  await expectNoReportedCost(native)
})
