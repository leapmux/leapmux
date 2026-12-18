import { devinTest } from '../devin-fixtures'
import { exerciseCloseAgent } from '../helpers/nativeLifecycle'

devinTest('closes the UI tab and waits for owned process exit and Worker close', async ({ native }) => {
  await exerciseCloseAgent(native)
})
