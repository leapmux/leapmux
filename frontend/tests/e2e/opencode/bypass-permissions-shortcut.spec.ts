import { existsSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { expect } from '@playwright/test'
import { OPENCODE_NATIVE_OPTION, OPENCODE_NATIVE_PERMISSION_MODE } from '../../../src/generated/contracts/opencode-native-protocol'
import { exerciseBypassPermissions } from '../helpers/nativeBypassPermissions'
import { exerciseMidTurnBypass } from '../helpers/nativeMidTurnBypass'
import { allowNativeOperation } from '../helpers/nativePermission'
import { currentNativeAgent, nativeOptionValue } from '../helpers/nativeScenario'
import { quotePosixShellArgument } from '../helpers/shellArguments'
import { applyPermissionPreset, expectPermissionShortcuts, waitForNativeSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { opencodeTest } from '../opencode-fixtures'
import { OUTSIDE_ACCESS_NEEDS_A_PERSON, outsideRemoval, outsideRemovalCommand, projectBesideProbe, withOutsideProjectAgent } from './outsideProject'

// Each command enters the parent of its private project before removing the outside file.
// The private profile requires approval before the removal unless Bypass answers the request.
opencodeTest('offers Bypass and runs an outside-directory command without a prompt before and after reload', async ({ authenticatedEmptyWorkspace, leapmuxServer, page, modelScript }) => {
  const { workingDir, file } = projectBesideProbe('opencode-bypass-', 'remove the first file')
  await withOutsideProjectAgent({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  }, workingDir, async (context) => {
    await waitForNativeSettingsHydrated(page)
    await expectPermissionShortcuts(page, { smart: 'absent', bypass: 'offered' })
    await exerciseBypassPermissions(context, {
      settingsProof: agent => expect(nativeOptionValue(agent, OPENCODE_NATIVE_OPTION.Permissions)).toBe(OPENCODE_NATIVE_PERMISSION_MODE.AutoApprove),
      commandProof: (target, pass) => {
        const outside = pass === 1
          ? file
          : join(dirname(file), 'opencode-bypass-second-probe.txt')
        if (pass !== 1)
          writeFileSync(outside, 'remove the second file')
        const output = `OPENCODE_BYPASS_${pass}_`
        return {
          command: `rm -r ${quotePosixShellArgument(target)}; ${outsideRemovalCommand(outside, output)}`,
          resultProof: (outcome) => {
            expect(outcome.text).toContain(`${output}42`)
            expect(existsSync(outside), 'the outside file goes only with an approved request').toBe(false)
          },
        }
      },
    })
  })
})

opencodeTest('approves a pending outside-directory command and the next one when Bypass changes during a turn', async ({ authenticatedEmptyWorkspace, leapmuxServer, page, modelScript }) => {
  const { workingDir, file } = projectBesideProbe('opencode-mid-bypass-', 'remove the first file')
  const second = join(dirname(file), 'opencode-mid-bypass-second-probe.txt')
  writeFileSync(second, 'remove the second file')
  await withOutsideProjectAgent({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  }, workingDir, async (context) => {
    await exerciseMidTurnBypass(context, [
      outsideRemoval(context, file, 'opencode-mid-bypass-0', 'OPENCODE_MID_BYPASS_0_'),
      outsideRemoval(context, second, 'opencode-mid-bypass-1', 'OPENCODE_MID_BYPASS_1_'),
    ])
  })
})

// A policy statement makes the request need a person. OpenCode marks it `required`, and Bypass leaves it for the person,
// as OpenCode's own `--auto` does. The person answers it through the ordinary permission banner.
opencodeTest('leaves an outside-directory command that a policy requires a person to approve for the person under Bypass', async ({ authenticatedEmptyWorkspace, leapmuxServer, page, modelScript }) => {
  const { workingDir, file } = projectBesideProbe('opencode-required-', 'remove the file after the person approves')
  await withOutsideProjectAgent({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  }, workingDir, async (context) => {
    await waitForNativeSettingsHydrated(page)
    await applyPermissionPreset(page, 'bypass')
    await waitForSettingsIdle(page)
    expect(nativeOptionValue(await currentNativeAgent(context), OPENCODE_NATIVE_OPTION.Permissions)).toBe(OPENCODE_NATIVE_PERMISSION_MODE.AutoApprove)
    await allowNativeOperation(context, outsideRemoval(context, file, 'opencode-required-removal', 'OPENCODE_REQUIRED_'))(async (banner) => {
      await expect(banner).toContainText('external_directory')
      expect(existsSync(file), 'Bypass did not approve the required request').toBe(true)
    })
  }, {
    policies: [OUTSIDE_ACCESS_NEEDS_A_PERSON],
  })
})

// Track the native route and its LeapMux integration: https://github.com/leapmux/leapmux/issues/515.
