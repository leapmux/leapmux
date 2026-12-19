import { exerciseThinkingRows } from '../helpers/thinkingRows'
import { hermesTest } from '../hermes-fixtures'

hermesTest('shows distinct native reasoning and answer rows before and after reload', async ({ native }) => {
  await exerciseThinkingRows(native)
})
