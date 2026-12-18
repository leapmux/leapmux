import { devinTest } from '../devin-fixtures'
import { exerciseSessionReset } from '../helpers/nativeLifecycle'

devinTest('clears the native context while the saved transcript stays visible', async ({ native }) => {
  await exerciseSessionReset(native)
})
