import { readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { exerciseAgentDirectories } from '../helpers/agentDirectories'
import { readToolCall } from '../helpers/providerToolCalls'
import { uniqueMarker } from '../helpers/shellArguments'
import { opencodeTest } from '../opencode-fixtures'
import { projectBesideProbe, withOutsideProjectAgent } from './outsideProject'
import { exerciseOpenCodeDenial } from './permissionDenial'

opencodeTest('applies only the verified directory grants through the native provider', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
  const { workingDir } = projectBesideProbe('directory-access-', 'private')
  await withOutsideProjectAgent({
    page,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
    leapmuxServer,
    modelScript,
  }, workingDir, async (native) => {
    await exerciseAgentDirectories(native, {
      verifyRemoved: async (removed) => {
        const secret = uniqueMarker('REMOVED')
        const path = join(removed, 'removed.txt')
        writeFileSync(path, secret)
        await exerciseOpenCodeDenial(native, {
          toolCall: readToolCall(native.provider, uniqueMarker('denied'), path),
          prompt: 'Read the test file in the previous directory.',
          expectUnchanged: () => { expect(readFileSync(path, 'utf8')).toBe(secret) },
        })
      },
    })
  })
})

opencodeTest('retains its directory grant after restarting the same native agent', async ({ native }) => {
  await exerciseAgentDirectories(native, { restart: true })
})
