import { existsSync, readFileSync, rmSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'
import { fileURLToPath } from 'node:url'
import { expect } from '@playwright/test'
import { PROVIDER_EXECUTABLES } from '../../../src/generated/contracts/providers'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { antigravityTest } from '../antigravity-fixtures'
import { mintCLITokenForAdmin, runCLI } from '../helpers/cli'
import { exerciseNativePermissionWrite } from '../helpers/nativePermission'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { nativeStartupShellEnvironment } from '../helpers/nativeStartupWorker'
import { writeNodeLauncher } from '../helpers/nodeLauncher'
import { withPrivateNativeWorkspace } from '../helpers/privateNativeWorkspace'
import { hubSpawnEnv } from '../helpers/server'
import { applyPermissionPreset, chooseSettingsOption, expectPermissionShortcuts, expectSettingsOptionChosen, sendMessage, tabById, waitForAgentIdle, waitForSettingsHydrated } from '../helpers/ui'
import { expectMissingPermissionShortcut } from '../helpers/unsupportedConfiguration'
import { ANTIGRAVITY_AGENT } from './scenarios'

antigravityTest('uses Default when the native account does not offer Smart', async ({ native, authenticatedAntigravityWorkspace, leapmuxServer }) => {
  const { workspaceId, workingDir } = authenticatedAntigravityWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const opened = await runCLI(cli, [
    'agent',
    'open',
    '--worker',
    leapmuxServer.workerId,
    '--workspace',
    workspaceId,
    '--provider',
    'antigravity-cli',
    '--dir',
    workingDir,
    '--prefer-permissions',
    'smart',
  ]) as { id: string }
  await tabById(native.page, opened.id).click()
  await currentNativeAgent(native)
  await waitForSettingsHydrated(native.page, 'permissionMode')
  await expect(runCLI(cli, [
    'agent',
    'set',
    opened.id,
    '--permissions',
    'smart',
  ]))
    .rejects
    .toMatchObject({ code: 'invalid_argument' })
  await expectSettingsOptionChosen(native.page, 'permissionMode-default')
  await expectMissingPermissionShortcut(native, {
    preset: 'smart',
    relatedProof: () => exerciseNativePermissionWrite(native),
  })
})

antigravityTest('selects native Auto on preferred launch and through the Smart shortcut', async ({ page, leapmuxServer }) => {
  await withPrivateNativeWorkspace(page, leapmuxServer, {
    prefix: 'antigravity-smart',
    workerName: 'Antigravity Auto fixture',
    providerAgent: ANTIGRAVITY_AGENT,
    prepare: (directory) => {
      const receipt = join(directory, 'tool-config.json')
      writeNodeLauncher(directory, PROVIDER_EXECUTABLES[AgentProvider.ANTIGRAVITY_CLI][0], {
        node: process.execPath,
        script: fileURLToPath(new URL('./autoPermissionPeer.mjs', import.meta.url)),
      })
      return {
        setup: receipt,
        env: {
          ...nativeStartupShellEnvironment(join(directory, 'shell'), directory, hubSpawnEnv(leapmuxServer.agentEnv)),
          AGY_SMART_TEST_RECEIPT: receipt,
        },
      }
    },
    openAgent: async (server, workspaceId, workingDir) => {
      const cli = await mintCLITokenForAdmin(server)
      const opened = await runCLI(cli, [
        'agent',
        'open',
        '--worker',
        server.workerId,
        '--workspace',
        workspaceId,
        '--provider',
        'antigravity-cli',
        '--dir',
        workingDir,
        '--prefer-permissions',
        'smart',
      ]) as { id: string }
      return opened.id
    },
  }, async ({ setup: receipt }) => {
    const expectAutoConfig = async (prompt: string) => {
      await sendMessage(page, prompt)
      await expect.poll(() => existsSync(receipt)
        ? JSON.parse(readFileSync(receipt, 'utf8'))
        : undefined).toMatchObject({
        runCommand: {
          enableTerminalSandbox: true,
          autoCommandConfig: { autoExecutionPolicy: 'CASCADE_COMMANDS_AUTO_EXECUTION_AUTO' },
        },
        permissionConfig: {
          enterpriseConfig: { enforceOutsideWorkspaceFileReview: true },
        },
        autoAllowAllInteractions: false,
      })
      await waitForAgentIdle(page)
      rmSync(receipt)
    }
    await waitForSettingsHydrated(page, 'permissionMode')
    await expectSettingsOptionChosen(page, 'permissionMode-auto')
    await expectPermissionShortcuts(page, { smart: 'disabled' })
    await expectAutoConfig('Inspect the permission policy at native startup.')
    await chooseSettingsOption(page, 'permissionMode-default')
    await expectPermissionShortcuts(page, { smart: 'offered' })
    await applyPermissionPreset(page, 'smart')
    await expectSettingsOptionChosen(page, 'permissionMode-auto')
    await expectAutoConfig('Inspect the permission policy after the live shortcut.')
  })
})
