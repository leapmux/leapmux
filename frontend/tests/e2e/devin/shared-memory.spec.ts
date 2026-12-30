import { devinTest } from '../devin-fixtures'
import { exerciseSharedMemory } from '../helpers/sharedMemory'

devinTest('gives the shared memory to the model', async ({ native }) => {
  await exerciseSharedMemory(native, { start: 'user' })
})
