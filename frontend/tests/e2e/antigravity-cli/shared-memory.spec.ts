import { antigravityTest } from '../antigravity-fixtures'
import { exerciseSharedMemory } from '../helpers/sharedMemory'

antigravityTest('gives the shared memory to the model', async ({ native }) => {
  await exerciseSharedMemory(native, { start: 'system' })
})
