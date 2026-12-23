import { deepseekHarnessTest } from '../deepseek-harness-fixtures'
import { expectNoReportedCost } from '../helpers/reportedCost'

deepseekHarnessTest('shows no cost, because DeepSeek Harness states none', async ({ native }) => {
  await expectNoReportedCost(native)
})
