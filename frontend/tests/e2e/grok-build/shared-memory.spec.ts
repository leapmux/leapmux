import { grokTest } from '../grok-fixtures'
import { exerciseSharedMemory } from '../helpers/sharedMemory'

grokTest('gives the shared memory to the model', async ({ native }) => {
  await exerciseSharedMemory(native, { start: 'user' })
})
