import { expect } from '@playwright/test'
import { codexTest } from '../codex-fixtures'
import { mintCLITokenForAdmin, runCLI } from '../helpers/cli'
import { expectPermissionShortcuts, expectSettingsOptionChosen, tabById, waitForSettingsHydrated } from '../helpers/ui'

codexTest('discovers permission presets and prefers smart before opening an agent', async ({ authenticatedCodexWorkspace, native, leapmuxServer }) => {
  const { workspaceId, workingDir } = authenticatedCodexWorkspace
  const { page } = native
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const providers = await runCLI(cli, [
    'agent',
    'providers',
    '--worker',
    leapmuxServer.workerId,
  ])
  expect(providers).toMatchObject({
    providers: expect.arrayContaining([
      expect.objectContaining({
        aliases: expect.arrayContaining(['codex']),
        permission_presets: ['smart', 'bypass'],
      }),
    ]),
  })
  await runCLI(cli, [
    'agent',
    'permissions',
    '--worker',
    leapmuxServer.workerId,
    '--new-tabs',
    'smart',
  ])
  const opened = await runCLI(cli, [
    'agent',
    'open',
    '--workspace',
    workspaceId,
    '--worker',
    leapmuxServer.workerId,
    '--provider',
    'codex',
    '--dir',
    workingDir,
  ]) as { id: string }
  await tabById(page, opened.id).click()
  await waitForSettingsHydrated(page, 'permissionMode')
  await expectSettingsOptionChosen(page, 'permissionMode-auto-review')
  await expectSettingsOptionChosen(page, 'permission_profile-:workspace')
})

codexTest('selects complete permission presets on open, fork, and set', async ({ authenticatedCodexWorkspace, native, leapmuxServer }) => {
  const { workspaceId, workingDir } = authenticatedCodexWorkspace
  const { page } = native
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const opened = await runCLI(cli, [
    'agent',
    'open',
    '--workspace',
    workspaceId,
    '--worker',
    leapmuxServer.workerId,
    '--provider',
    'codex',
    '--dir',
    workingDir,
    '--permissions',
    'smart',
  ]) as { id: string }
  await tabById(page, opened.id).click()
  await waitForSettingsHydrated(page, 'permissionMode')
  await expectSettingsOptionChosen(page, 'permissionMode-auto-review')
  await expectSettingsOptionChosen(page, 'permission_profile-:workspace')

  const forked = await runCLI(cli, [
    'agent',
    'fork',
    opened.id,
    '--fresh',
    '--permissions',
    'bypass',
  ]) as { id: string }
  await tabById(page, forked.id).click()
  await waitForSettingsHydrated(page, 'permissionMode')
  await expectSettingsOptionChosen(page, 'permissionMode-never')
  await expectSettingsOptionChosen(page, 'permission_profile-:danger-full-access')

  await expect(runCLI(cli, [
    'agent',
    'set',
    forked.id,
    '--permissions',
    'smart',
    '--permission-mode',
    'never',
  ]))
    .rejects
    .toMatchObject({ code: 'invalid_argument' })
  await expectSettingsOptionChosen(page, 'permissionMode-never')
  await expectSettingsOptionChosen(page, 'permission_profile-:danger-full-access')
  expect(await runCLI(cli, [
    'agent',
    'set',
    forked.id,
    '--permissions',
    'smart',
  ]))
    .toMatchObject({ permission_preset_status: 'applied' })
  await expectSettingsOptionChosen(page, 'permissionMode-auto-review')
  await expectSettingsOptionChosen(page, 'permission_profile-:workspace')
  await expectPermissionShortcuts(page, { smart: 'disabled', bypass: 'offered' })
})
