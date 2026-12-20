import { commandCodeTest } from '../command-code-fixtures'
import { exerciseCompletedMessageRows } from '../helpers/completedMessageRows'
import { exerciseThinkingRows } from '../helpers/thinkingRows'

commandCodeTest('shows native thinking and answer rows before and after reload', async ({ native }) => {
  await exerciseThinkingRows(native)
})

commandCodeTest('shows completed thoughts, messages and tool results before the turn ends', async ({ native }) => {
  await exerciseCompletedMessageRows(native)
})
