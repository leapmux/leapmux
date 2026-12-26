import { exerciseSharedMemory } from '../helpers/sharedMemory'
import { piTest } from '../pi-fixtures'

piTest('gives the shared memory to the model', async ({ native }) => {
  await exerciseSharedMemory(native, { start: 'user' })
})
