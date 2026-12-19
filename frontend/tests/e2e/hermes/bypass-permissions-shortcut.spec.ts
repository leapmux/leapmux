import { expect } from '@playwright/test'
import { HERMES_PERMISSION_MODE } from '../../../src/generated/contracts/hermes-protocol'
import { exerciseBypassPermissions } from '../helpers/nativeBypassPermissions'
import { exerciseMidTurnBypass } from '../helpers/nativeMidTurnBypass'
import { nativeOptionValue } from '../helpers/nativeScenario'
import { hermesTest } from '../hermes-fixtures'
import { createRemoval } from './permissionScenarios'
import { nativeContext } from './scenarios'

hermesTest('selects the native YOLO mode and preserves it after reload', async ({ askingHermesWorkspace, page, modelScript, leapmuxServer }) => {
  const context = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: askingHermesWorkspace.workspaceId,
  })
  await exerciseBypassPermissions(context, {
    settingsProof: agent => expect(nativeOptionValue(agent, 'permissionMode')).toBe(HERMES_PERMISSION_MODE.Yolo),
  })
})

hermesTest('approves a pending command and the next one when Bypass changes during a turn', async ({ askingHermesWorkspace, page, modelScript, leapmuxServer }) => {
  const context = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: askingHermesWorkspace.workspaceId,
  })
  await exerciseMidTurnBypass(context, [await createRemoval(context, 'mid-bypass-0'), await createRemoval(context, 'mid-bypass-1')])
})
