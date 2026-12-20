import { deepseekHarnessTest } from '../deepseek-harness-fixtures'
import { exerciseCompletedMessageRows } from '../helpers/completedMessageRows'
import { exerciseThinkingRows } from '../helpers/thinkingRows'

deepseekHarnessTest('shows distinct native reasoning and answer blocks before and after reload', async ({ native }) => {
  await exerciseThinkingRows(native)
})

deepseekHarnessTest('shows completed thoughts, messages and tool results before the turn ends', async ({ native }) => {
  await exerciseCompletedMessageRows(native)
})
