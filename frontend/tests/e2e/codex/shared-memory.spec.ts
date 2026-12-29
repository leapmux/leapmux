import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { codexTest } from '../codex-fixtures'
import { withNativeConfigurationFile } from '../helpers/nativeConfigurationFile'
import { exerciseOwnMemory, writeOwnNote } from '../helpers/ownMemory'
import { getGlobalState } from '../helpers/server'
import { exerciseSharedMemory } from '../helpers/sharedMemory'

codexTest('gives the shared memory to the model', async ({ native }) => {
  await exerciseSharedMemory(native, { start: 'system', change: 'system' })
})

codexTest('starts without its own memory while the shared memory is on', async ({ native, leapmuxServer }) => {
  const home = leapmuxServer.agentEnv.CODEX_HOME!
  const path = join(home, 'config.toml')
  // The configuration of the suite turns the own memory off.
  const content = readFileSync(path, 'utf8').replace('use_memories = false', 'use_memories = true')
  expect(content).toContain('use_memories = true')
  await withNativeConfigurationFile({ path, content, runDir: getGlobalState().tmpDir }, () => exerciseOwnMemory(native, {
    writeNote: (_, marker) => {
      const folder = join(home, 'memories')
      writeOwnNote(folder, 'memory_summary.md', `v1\n\n## User Profile\n\nThe port is ${marker}.\n`)
      return [marker, folder]
    },
  }))
})
