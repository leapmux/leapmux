import { join } from 'node:path'
import { claudeTest } from '../claude-fixtures'
import { exerciseOwnMemory, writeOwnNote } from '../helpers/ownMemory'
import { exerciseSharedMemory } from '../helpers/sharedMemory'

claudeTest('gives the shared memory to the model', async ({ native }) => {
  await exerciseSharedMemory(native, { start: 'system' })
})

claudeTest('starts without its own memory while the shared memory is on', async ({ native, leapmuxServer }) => {
  await exerciseOwnMemory(native, {
    writeNote: (workingDir, marker) => {
      const folder = join(leapmuxServer.agentEnv.CLAUDE_CONFIG_DIR!, 'projects', workingDir.replaceAll(/[^a-z0-9]/gi, '-'), 'memory')
      writeOwnNote(folder, 'MEMORY.md', `- [Port](port.md): The port is ${marker}\n`)
      return [marker, folder]
    },
  })
})
