import { devinTest } from '../devin-fixtures'
import { exerciseCompletedMessageRows } from '../helpers/completedMessageRows'
import { exerciseThinkingRows } from '../helpers/thinkingRows'

devinTest('draws model reasoning in a thought row', async ({ native }) => {
  await exerciseThinkingRows(native)
})

devinTest('shows completed thoughts, messages and tool results before the turn ends', async ({ native }) => {
  await exerciseCompletedMessageRows(native)
})
