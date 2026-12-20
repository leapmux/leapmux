import { antigravityTest } from '../antigravity-fixtures'
import { exerciseCompletedMessageRows } from '../helpers/completedMessageRows'
import { exerciseThinkingRows } from '../helpers/thinkingRows'

antigravityTest('preserves the native model thought in its own transcript row after reload', async ({ native }) => {
  await exerciseThinkingRows(native)
})

antigravityTest('shows completed thoughts, messages and tool results before the turn ends', async ({ native }) => {
  await exerciseCompletedMessageRows(native)
})
