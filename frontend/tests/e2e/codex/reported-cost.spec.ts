import { codexTest } from '../codex-fixtures'
import { expectNoReportedCost } from '../helpers/reportedCost'

codexTest('shows no cost, because LeapMux does not ask for the account usage', async ({ native }) => {
  await expectNoReportedCost(native)
})
