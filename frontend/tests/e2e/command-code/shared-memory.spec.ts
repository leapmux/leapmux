import { commandCodeTest } from '../command-code-fixtures'
import { exerciseSharedMemory } from '../helpers/sharedMemory'

commandCodeTest('gives the shared memory to the model', async ({ native }) => {
  await exerciseSharedMemory(native, { start: 'system' })
})
