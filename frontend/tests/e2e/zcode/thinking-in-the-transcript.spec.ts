import { exerciseCompletedMessageRows } from '../helpers/completedMessageRows'
import { exerciseThinkingRows } from '../helpers/thinkingRows'
import { zcodeTest } from '../zcode-fixtures'

zcodeTest('keeps a thought before its answer after reload', async ({ native }) => {
  await exerciseThinkingRows(native)
})

zcodeTest('shows completed thoughts, messages and tool results before the turn ends', async ({ native }) => {
  await exerciseCompletedMessageRows(native)
})
