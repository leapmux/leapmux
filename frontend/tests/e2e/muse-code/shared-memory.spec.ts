import { join } from 'node:path'
import { exerciseOwnMemory, writeOwnNote } from '../helpers/ownMemory'
import { exerciseSharedMemory } from '../helpers/sharedMemory'
import { museTest } from '../muse-fixtures'

museTest('gives the shared memory to the model', async ({ native }) => {
  await exerciseSharedMemory(native, { start: 'user' })
})

museTest('starts without its own memory while the shared memory is on', async ({ native }) => {
  await exerciseOwnMemory(native, {
    writeNote: (workingDir, marker) => {
      writeOwnNote(join(workingDir, '.agents/memory'), 'MEMORY.md', `- [Port](port.md): The port is ${marker}\n`)
      return [marker]
    },
    tools: ['read_memory', 'add_memory', 'edit_memory'],
  })
})
