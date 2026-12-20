import { grokTest } from '../grok-fixtures'
import { exerciseCompletedMessageRows } from '../helpers/completedMessageRows'
import { exerciseThinkingRows } from '../helpers/thinkingRows'

grokTest.describe('Grok Build Basic Chat', () => {
  grokTest('draws model reasoning in a thought row', async ({ native }) => {
    await exerciseThinkingRows(native)
  })
})

grokTest('shows completed thoughts, messages and tool results before the turn ends', async ({ native }) => {
  await exerciseCompletedMessageRows(native)
})
