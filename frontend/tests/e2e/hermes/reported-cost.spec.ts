import { expectNoReportedCost } from '../helpers/reportedCost'
import { hermesTest } from '../hermes-fixtures'

hermesTest('shows no cost, because the usage message of the gateway states none', async ({ native }) => {
  await expectNoReportedCost(native)
})
