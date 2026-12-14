import { mkdirSync, rmSync } from 'node:fs'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'
import { reasonixTest } from '../reasonix-fixtures'

reasonixTest('applies only the verified directory grants through the native provider', async ({ native }, testInfo) => {
  // Reasonix rejects additional roots inside the writable system temporary directory.
  const extra = testInfo.outputPath('directory-extra')
  mkdirSync(extra)
  try {
    await exerciseAgentDirectories(native, extra)
  }
  finally {
    rmSync(extra, { recursive: true, force: true })
  }
})

reasonixTest('retains its directory grant after restarting the same native agent', async ({ native }, testInfo) => {
  const extra = testInfo.outputPath('directory-restart-extra')
  mkdirSync(extra)
  try {
    await exerciseAgentDirectories(native, extra, 'restart')
  }
  finally {
    rmSync(extra, { recursive: true, force: true })
  }
})
