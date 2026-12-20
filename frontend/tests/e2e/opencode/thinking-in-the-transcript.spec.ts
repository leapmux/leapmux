import { exerciseCompletedMessageRows } from '../helpers/completedMessageRows'
import { exerciseThinkingRows } from '../helpers/thinkingRows'
import { opencodeTest } from '../opencode-fixtures'

opencodeTest('keeps a thought before its answer after reload', async ({ native }) => {
  await exerciseThinkingRows(native)
})

opencodeTest('shows completed thoughts, messages and tool results before the turn ends', async ({ native }) => {
  await exerciseCompletedMessageRows(native)
})
