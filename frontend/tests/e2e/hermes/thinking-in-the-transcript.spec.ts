import { exerciseCompletedMessageRows } from '../helpers/completedMessageRows'
import { exerciseThinkingRows } from '../helpers/thinkingRows'
import { hermesTest } from '../hermes-fixtures'

hermesTest('shows distinct native reasoning and answer rows before and after reload', async ({ native }) => {
  await exerciseThinkingRows(native)
})

hermesTest('shows completed thoughts, messages and tool results before the turn ends', async ({ native }) => {
  await exerciseCompletedMessageRows(native)
})
