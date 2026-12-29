import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'
import { fileURLToPath } from 'node:url'
import { expect } from '@playwright/test'
import { PROVIDER_EXECUTABLES } from '../../../src/generated/contracts/providers'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { antigravityTest } from '../antigravity-fixtures'
import { mintCLITokenForAdmin, runCLI } from '../helpers/cli'
import { nativeStartupShellEnvironment } from '../helpers/nativeStartupWorker'
import { writeNodeLauncher } from '../helpers/nodeLauncher'
import { withPrivateNativeWorkspace } from '../helpers/privateNativeWorkspace'
import { hubSpawnEnv } from '../helpers/server'
import { applyPermissionPreset, chooseSettingsOption, closeComposerMenus, expectPermissionShortcuts, expectSettingsOptionChosen, openSettingsMenu, sendMessage, waitForAgentIdle, waitForSettingsHydrated } from '../helpers/ui'
import { ANTIGRAVITY_AGENT } from './scenarios'

for (const autoAvailable of [true, false]) {
  antigravityTest(autoAvailable
    ? 'selects native Auto on preferred launch and through the Smart shortcut'
    : 'uses Default when the confirmed account catalog omits Auto', async ({ page, leapmuxServer }) => {
    await withPrivateNativeWorkspace(page, leapmuxServer, {
      prefix: 'antigravity-smart',
      workerName: 'Antigravity Auto fixture',
      providerAgent: ANTIGRAVITY_AGENT,
      prepare: (directory) => {
        const receipt = join(directory, 'tool-config.json')
        const home = join(directory, 'home')
        const settingsDir = join(home, '.gemini', 'antigravity-cli')
        mkdirSync(settingsDir, { recursive: true })
        writeFileSync(join(settingsDir, 'settings.json'), JSON.stringify({
          permissions: {
            allow: ['command(git)'],
          },
        }))
        writeNodeLauncher(directory, PROVIDER_EXECUTABLES[AgentProvider.ANTIGRAVITY_CLI][0], {
          node: process.execPath,
          script: fileURLToPath(new URL('./autoPermissionPeer.mjs', import.meta.url)),
        })
        return {
          setup: receipt,
          env: {
            ...nativeStartupShellEnvironment(join(directory, 'shell'), directory, hubSpawnEnv(leapmuxServer.agentEnv)),
            HOME: home,
            USERPROFILE: home,
            AGY_SMART_TEST_RECEIPT: receipt,
            AGY_SMART_TEST_AUTO: String(autoAvailable),
          },
        }
      },
      openAgent: async (server, workspaceId, workingDir) => {
        const cli = await mintCLITokenForAdmin(server)
        await runCLI(cli, [
          'agent',
          'permissions',
          '--worker',
          server.workerId,
          '--new-tabs',
          'smart',
        ])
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
        ]) as { id: string }
        return opened.id
      },
    }, async ({ setup: receipt, server, agentId }) => {
      const expectNativePolicy = async (prompt: string, auto: boolean) => {
        await sendMessage(page, prompt)
        await expect.poll(() => existsSync(receipt)
          ? JSON.parse(readFileSync(receipt, 'utf8'))
          : undefined).toMatchObject({
          runCommand: {
            enableTerminalSandbox: auto,
            autoCommandConfig: {
              autoExecutionPolicy: auto ? 'CASCADE_COMMANDS_AUTO_EXECUTION_AUTO' : 'CASCADE_COMMANDS_AUTO_EXECUTION_OFF',
            },
          },
          permissionConfig: {
            enterpriseConfig: auto
              ? { enforceOutsideWorkspaceFileReview: true }
              : { enforceWorkspaceValidation: true },
            ...(auto
              ? {
                  effectiveGrants: {
                    allow: expect.arrayContaining(['command(git)']),
                  },
                }
              : {}),
          },
          autoAllowAllInteractions: false,
        })
        await waitForAgentIdle(page)
        rmSync(receipt)
      }
      await waitForSettingsHydrated(page, 'permissionMode')
      if (!autoAvailable) {
        await expectSettingsOptionChosen(page, 'permissionMode-default')
        await expectPermissionShortcuts(page, { smart: 'absent' })
        const cli = await mintCLITokenForAdmin(server)
        await expect(runCLI(cli, [
          'agent',
          'set',
          agentId,
          '--permissions',
          'smart',
        ]))
          .rejects
          .toMatchObject({ code: 'invalid_argument' })
        await expectNativePolicy('Inspect the ordinary policy after preferred fallback.', false)
        return
      }
      await expectSettingsOptionChosen(page, 'permissionMode-auto')
      await expectPermissionShortcuts(page, { smart: 'disabled' })
      await expectNativePolicy('Inspect the permission policy at native startup.', true)
      const menu = await openSettingsMenu(page, 'permissionMode')
      await menu.getByTestId('permissionMode-default').hover()
      await expect(page.getByRole('tooltip')).toContainText('The native policy applies to new inputs.')
      await closeComposerMenus(page)
      await chooseSettingsOption(page, 'permissionMode-default')
      await expectNativePolicy('Inspect the native policy after switching to Default.', false)
      await expectPermissionShortcuts(page, { smart: 'offered' })
      await applyPermissionPreset(page, 'smart')
      await expectSettingsOptionChosen(page, 'permissionMode-auto')
      await expectNativePolicy('Inspect the permission policy after the live shortcut.', true)
    })
  })
}
