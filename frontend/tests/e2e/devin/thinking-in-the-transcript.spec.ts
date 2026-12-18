import { devinTest } from '../devin-fixtures'
import { exerciseThinkingRows } from '../helpers/thinkingRows'

devinTest('draws model reasoning in a thought row', async ({ native }) => {
  await exerciseThinkingRows(native)
})
