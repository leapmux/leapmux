import { exerciseCompletedMessageRows } from '../helpers/completedMessageRows'
import { exerciseThinkingRows } from '../helpers/thinkingRows'
import { museTest } from '../muse-fixtures'

museTest('shows native reasoning and answer rows before and after reload', async ({ native }) => {
  await exerciseThinkingRows(native)
})

museTest('shows completed thoughts, messages and tool results before the turn ends', async ({ native }) => {
  // Muse emits the summary and full reasoning as separate completed items.
  await exerciseCompletedMessageRows(native, 'Compare the entries with the shell result.')
})
