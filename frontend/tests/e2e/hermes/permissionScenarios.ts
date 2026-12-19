import type { NativePermissionOperationPlan } from '../helpers/nativePermission'
import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { chmodSync, existsSync, mkdirSync, statSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { assertPrivateNativePath } from '../helpers/nativePrivatePath'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { nativeToolResult } from '../helpers/nativeToolResult'
import { bashToolCall } from '../helpers/providerToolCalls'
import { getGlobalState } from '../helpers/server'
import { printfMarkerCommand, quotePosixShellArgument } from '../helpers/shellArguments'

/** A command that Hermes asks about. It changes one directory that its test creates in the private working directory. */
export interface RiskyOperation extends NativePermissionOperationPlan {
  /** Prove that the command did not run. */
  expectKept: () => void
}

async function privateDirectory(context: ManagedNativeScenarioContext, name: string): Promise<string> {
  const { workingDir } = await currentNativeAgent(context)
  assertPrivateNativePath(workingDir, getGlobalState().tmpDir)
  const directory = join(workingDir, name)
  mkdirSync(directory)
  return directory
}

/** A recursive removal. The command ends with `note`, which changes nothing, for a model call that reads the command. */
export async function createRemoval(context: ManagedNativeScenarioContext, callId: string, note?: string): Promise<RiskyOperation> {
  const target = await privateDirectory(context, `removal-${callId}`)
  writeFileSync(join(target, 'keep.txt'), 'Only the approved command may remove this file.\n')
  const command = [
    `rm -rf ${quotePosixShellArgument(target)}`,
    printfMarkerCommand('REMOVED-', 42),
    ...(note === undefined
      ? []
      : [`: ${quotePosixShellArgument(note)}`]),
  ].join('; ')
  const expectKept = () => expect(existsSync(join(target, 'keep.txt'))).toBe(true)
  return {
    toolCall: bashToolCall(context.provider, callId, command),
    expectKept,
    beforeDecision: expectKept,
    nativeProof: (request) => {
      expect(nativeToolResult(request, callId)).toContain('REMOVED-42')
      expect(existsSync(target)).toBe(false)
    },
  }
}

/**
 * A change that makes a directory writable for every user. Hermes asks about it under a rule of its own, so a test that
 * keeps this rule leaves the requests of {@link createRemoval} to the other tests of the same gateway.
 */
export async function createModeChange(context: ManagedNativeScenarioContext, callId: string): Promise<RiskyOperation> {
  const target = await privateDirectory(context, `mode-${callId}`)
  chmodSync(target, 0o700)
  const mode = () => statSync(target).mode & 0o777
  const expectKept = () => expect(mode()).toBe(0o700)
  return {
    toolCall: bashToolCall(context.provider, callId, `chmod 777 ${quotePosixShellArgument(target)}; ${printfMarkerCommand('CHANGED-', 42)}`),
    expectKept,
    beforeDecision: expectKept,
    nativeProof: (request) => {
      expect(nativeToolResult(request, callId)).toContain('CHANGED-42')
      expect(mode()).toBe(0o777)
    },
  }
}
