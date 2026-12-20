import { exerciseCompletedMessageRows } from '../helpers/completedMessageRows'
import { exerciseThinkingRows } from '../helpers/thinkingRows'
import { qoderTest } from '../qoder-fixtures'

qoderTest.describe('Qoder CLI basic chat', () => {
  qoderTest('draws model reasoning in a thought band', async ({ native }) => {
    await exerciseThinkingRows(native)
  })
})

qoderTest('shows completed thoughts, messages and tool results before the turn ends', async ({ native }) => {
  await exerciseCompletedMessageRows(native)
})
