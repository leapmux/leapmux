import { exerciseSharedMemory } from '../helpers/sharedMemory'
import { zcodeTest } from '../zcode-fixtures'

zcodeTest('gives the shared memory to the model', async ({ native }) => {
  await exerciseSharedMemory(native, { start: 'user' })
})
