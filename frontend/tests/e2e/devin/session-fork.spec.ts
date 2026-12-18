import { devinTest } from '../devin-fixtures'
import { exerciseNativeFork } from '../helpers/nativeFork'

devinTest('forks conversation history into an isolated native session', async ({ native }) => {
  await exerciseNativeFork(native)
})
