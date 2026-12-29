import { exerciseSharedMemory } from '../helpers/sharedMemory'
import { qoderTest } from '../qoder-fixtures'

qoderTest('gives the shared memory to the model', async ({ native }) => {
  await exerciseSharedMemory(native, { start: 'system' })
})
