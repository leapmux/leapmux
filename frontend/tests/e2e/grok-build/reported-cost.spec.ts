import { grokTest } from '../grok-fixtures'
import { expectNoReportedCost } from '../helpers/reportedCost'

// The service of xAI decides whether an answer has a cost. TestGrokPromptEndedRecordsUsageAndTotalCost covers an answer
// with one.
grokTest('shows no cost, because the answer of Grok states none', async ({ native }) => {
  await expectNoReportedCost(native)
})
