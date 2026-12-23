import { claudeTest } from '../claude-fixtures'
import { exerciseReportedCost } from '../helpers/reportedCost'

claudeTest('shows the cost that Claude Code calculates for the session', async ({ native }) => {
  await exerciseReportedCost(native, { cost: /^Cost\$0\.0[1-9]\d{2}$/ })
})
