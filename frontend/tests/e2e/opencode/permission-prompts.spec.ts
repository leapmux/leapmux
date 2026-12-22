import { randomUUID } from 'node:crypto'
import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { expect } from '@playwright/test'
import { OPENCODE_NATIVE_OPTION, OPENCODE_NATIVE_PERMISSION_MODE } from '../../../src/generated/contracts/opencode-native-protocol'
import { expectNoNativeControl } from '../helpers/nativeControlObservation'
import { exerciseNativePermissionDecision, exerciseNativePermissionReason, exerciseRememberedAllow, expectSavedRefusalFeedback } from '../helpers/nativePermission'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { waitForNativeOptionApplied } from '../helpers/nativeSettings'
import { runNativeToolTurn } from '../helpers/nativeToolExecution'
import { bashToolCall, writeToolCall } from '../helpers/providerToolCalls'
import { uniqueMarker } from '../helpers/shellArguments'
import { chooseSettingsOption, expectSettingsOptionChosen, openWorkspace, savedControlAnswer, waitForNativeSettingsHydrated, waitForSettingsIdle } from '../helpers/ui'
import { openProviderAgent } from '../helpers/workspace'
import { opencodeTest } from '../opencode-fixtures'
import { outsideRemovalCommand, projectBesideProbe, withOutsideProjectAgent } from './outsideProject'
import { exerciseOpenCodeDenial } from './permissionDenial'
import { nativeContext, OPENCODE_AGENT } from './scenarios'

/** The settings option of one value of the Permissions option. */
function permissionsOption(value: string): string {
  return `${OPENCODE_NATIVE_OPTION.Permissions}-${value}`
}

opencodeTest('asks before a shell command touches a file outside the working directory', async ({ authenticatedEmptyWorkspace, leapmuxServer, page, modelScript }) => {
  const { workingDir, file } = projectBesideProbe('opencode-permission-', 'remove this test file')
  await withOutsideProjectAgent({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  }, workingDir, async (context) => {
  // The private profile requires approval for the outside directory before the removal.
    const command = outsideRemovalCommand(file, 'OPENCODE_PERMISSION_')
    await exerciseNativePermissionDecision(context, {
      toolCall: bashToolCall(context.provider, 'opencode-permission', command),
      decision: 'allow',
      beforeDecision: async (banner) => {
        await expect(banner).toContainText(dirname(file))
        expect(existsSync(file)).toBe(true)
      },
      nativeProof: () => {
        expect(existsSync(file)).toBe(false)
      },
      // The saved row reads the name of OpenCode's own `once` option.
      viewProof: () => expect(savedControlAnswer(page)).toHaveText('Allow'),
    })
  })
})

opencodeTest('keeps exact outside-directory bytes after a native Deny decision', async ({ authenticatedEmptyWorkspace, leapmuxServer, page, modelScript }) => {
  const original = `KEEP_THE_OUTSIDE_FILE_${randomUUID()}\n`
  const { workingDir, file } = projectBesideProbe('opencode-denied-permission-', original)
  await withOutsideProjectAgent({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  }, workingDir, async (context) => {
  // The private profile requires approval for the outside directory before the removal.
    const command = outsideRemovalCommand(file, 'OPENCODE_PERMISSION_')
    await exerciseOpenCodeDenial(context, {
      toolCall: bashToolCall(context.provider, 'opencode-denied-removal', command),
      prompt: 'Run the exact shell command in the scripted tool call.',
      bannerText: dirname(file),
      expectUnchanged: () => expect(readFileSync(file, 'utf8')).toBe(original),
    })
  })
})

// The native permission reply carries feedback as the refused tool result, so the same turn can continue.
opencodeTest('sends the reader\'s typed refusal reason in the native permission reply', async ({ authenticatedEmptyWorkspace, leapmuxServer, page, modelScript }) => {
  const original = `KEEP_THE_OUTSIDE_FILE_${randomUUID()}\n`
  const { workingDir, file } = projectBesideProbe('opencode-reason-permission-', original)
  await withOutsideProjectAgent({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  }, workingDir, async (context) => {
    const command = outsideRemovalCommand(file, 'OPENCODE_PERMISSION_')
    await exerciseNativePermissionReason(context, {
      toolCall: bashToolCall(context.provider, 'opencode-reason-removal', command),
      route: 'native-reply',
      afterRefusal: 'continues',
      beforeDecision: banner => expect(banner).toContainText(dirname(file)),
      expectNotRun: () => expect(readFileSync(file, 'utf8')).toBe(original),
      // The reason reached OpenCode in the native reply, so the saved answer states it as the feedback that it sent.
      viewProof: reason => expectSavedRefusalFeedback(page, reason),
    })
  })
})

// OpenCode keeps an always answer for the outside directory that its request states, so a later removal in the same
// directory asks nothing.
opencodeTest('an always answer covers a later removal in the same outside directory', async ({ authenticatedEmptyWorkspace, leapmuxServer, page, modelScript }) => {
  const { workingDir, file: first } = projectBesideProbe('opencode-always-permission-', 'remove the first file')
  const second = join(dirname(first), 'opencode-always-second.txt')
  writeFileSync(second, 'remove the second file')
  await withOutsideProjectAgent({
    page,
    modelScript,
    leapmuxServer,
    workspaceId: authenticatedEmptyWorkspace.workspaceId,
  }, workingDir, async (context) => {
    await exerciseRememberedAllow(context, {
      scope: 'Project',
      firstCall: bashToolCall(context.provider, 'opencode-always-first', outsideRemovalCommand(first, 'OPENCODE_ALWAYS_FIRST_')),
      secondCall: bashToolCall(context.provider, 'opencode-always-second', outsideRemovalCommand(second, 'OPENCODE_ALWAYS_SECOND_')),
      beforeDecision: () => {
        expect(existsSync(first)).toBe(true)
        expect(existsSync(second)).toBe(true)
      },
      firstProof: () => {
        expect(existsSync(first)).toBe(false)
        expect(existsSync(second)).toBe(true)
      },
      secondProof: () => expect(existsSync(second)).toBe(false),
      viewProof: () => expect(savedControlAnswer(page)).toHaveText('Always allow'),
    })
  })
})

// The private profile holds no permission rule, so only the choice of the launcher makes OpenCode ask.
opencodeTest('a new agent with Ask Before Changes asks before it changes a file', async ({ authenticatedEmptyWorkspace, leapmuxServer, page, modelScript }) => {
  const { workspaceId } = authenticatedEmptyWorkspace
  const { workingDir } = await openProviderAgent(leapmuxServer, workspaceId, OPENCODE_AGENT, {
    optionValues: { [OPENCODE_NATIVE_OPTION.Permissions]: OPENCODE_NATIVE_PERMISSION_MODE.AskBeforeChanges },
  })
  await openWorkspace(page, workspaceId)
  await expectSettingsOptionChosen(page, permissionsOption(OPENCODE_NATIVE_PERMISSION_MODE.AskBeforeChanges))
  const context = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId,
  })
  const name = 'opencode-ask-before-changes.txt'
  const file = join(workingDir, name)
  const content = uniqueMarker('ASKED')
  await exerciseNativePermissionDecision(context, {
    toolCall: writeToolCall(context.provider, 'opencode-ask-write', { path: file, content }),
    decision: 'allow',
    beforeDecision: async (banner) => {
      await expect(banner).toContainText(name)
      expect(existsSync(file), 'OpenCode waits for the answer').toBe(false)
    },
    nativeProof: () => expect(readFileSync(file, 'utf8')).toBe(content),
    viewProof: () => expect(savedControlAnswer(page)).toHaveText('Allow'),
  })
})

opencodeTest('a change of the Permissions option applies to the next file change of the session', async ({ native, page }) => {
  const { workingDir } = await currentNativeAgent(native)
  const choosePermissions = async (value: string) => {
    await chooseSettingsOption(page, permissionsOption(value))
    await waitForSettingsIdle(page)
    await waitForNativeOptionApplied(native, OPENCODE_NATIVE_OPTION.Permissions, value)
  }
  const writeUnasked = async (name: string) => {
    const file = join(workingDir, name)
    const content = uniqueMarker('UNASKED')
    await expectNoNativeControl(native, {
      testId: 'control-banner',
      relatedProof: async () => {
        await runNativeToolTurn(native, {
          toolCalls: [
            writeToolCall(native.provider, `call-${name}`, { path: file, content }),
          ],
          prompt: 'Run the scripted file change.',
          answer: `The file change of ${name} ended.`,
          permissions: 'none',
        })
        expect(readFileSync(file, 'utf8')).toBe(content)
      },
    })
  }
  const writeAsked = async (name: string) => {
    const file = join(workingDir, name)
    await exerciseNativePermissionDecision(native, {
      toolCall: writeToolCall(native.provider, `call-${name}`, { path: file, content: name }),
      decision: 'allow',
      beforeDecision: async (banner) => {
        await expect(banner).toContainText(name)
        expect(existsSync(file), 'OpenCode waits for the answer').toBe(false)
      },
      nativeProof: () => expect(readFileSync(file, 'utf8')).toBe(name),
    })
  }

  await waitForNativeSettingsHydrated(page)
  await expectSettingsOptionChosen(page, permissionsOption(OPENCODE_NATIVE_PERMISSION_MODE.Rules))
  await writeUnasked('opencode-rules.txt')
  await choosePermissions(OPENCODE_NATIVE_PERMISSION_MODE.AskBeforeChanges)
  await writeAsked('opencode-asked.txt')
  await choosePermissions(OPENCODE_NATIVE_PERMISSION_MODE.AutoApprove)
  await writeUnasked('opencode-approved.txt')
  await choosePermissions(OPENCODE_NATIVE_PERMISSION_MODE.AskBeforeChanges)
  await writeAsked('opencode-asked-again.txt')
})
