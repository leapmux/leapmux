import { codexTest } from '../codex-fixtures'
import { exerciseSharedMemory } from '../helpers/sharedMemory'

codexTest('gives the shared memory to the model', async ({ native }) => {
  await exerciseSharedMemory(native, { start: 'system', change: 'system' })
})
