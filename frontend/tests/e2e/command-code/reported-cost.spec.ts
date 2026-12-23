import { commandCodeTest } from '../command-code-fixtures'
import { expectNoReportedCost } from '../helpers/reportedCost'

commandCodeTest('shows no cost, because its RPC interface states none', async ({ native }) => {
  await expectNoReportedCost(native)
})
