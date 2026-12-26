import { exerciseSharedMemory } from '../helpers/sharedMemory'
import { ohMyPiTest } from '../ohmypi-fixtures'

ohMyPiTest('gives the shared memory to the model', async ({ native }) => {
  await exerciseSharedMemory(native, { start: 'user' })
})
