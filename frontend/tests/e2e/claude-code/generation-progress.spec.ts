import { claudeTest } from '../claude-fixtures'
import { exerciseTokenProgress } from '../helpers/generationProgress'

/**
 * Hold twice inside the thinking block. The counter must advance while the thought stays hidden.
 */
const THINKING = 'NATIVEPROGRESSTHINKING weighs the scripted answer. '.repeat(6)

claudeTest('advances the native model counter while each output segment remains held', async ({ native }) => {
  await exerciseTokenProgress(native, {
    supported: true,
    step: { reasoning: THINKING },
  })
})
