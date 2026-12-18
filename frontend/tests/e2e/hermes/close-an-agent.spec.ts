import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { existsSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'
import { expect } from '@playwright/test'
import { HERMES_PERMISSION_MODE } from '../../../src/generated/contracts/hermes-protocol'
import { finishCleanup, withCleanup } from '../helpers/cleanup'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { closeBusyAgentTab, heldToolScript, waitForAgentClosed } from '../helpers/nativeLifecycle'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { isAlive } from '../helpers/processTree'
import { backgroundBashToolCall, bashToolCall, spawnSubagentToolCall } from '../helpers/providerToolCalls'
import { quotePosixShellArgument, uniqueMarker } from '../helpers/shellArguments'
import { sendMessage, tabById, waitForNativeSettingsHydrated } from '../helpers/ui'
import { openProviderAgent } from '../helpers/workspace'
import { hermesTest } from '../hermes-fixtures'
import { HERMES_AGENT, hermesHome } from './scenarios'

/** A command that runs until somebody stops it, and the file in which it writes its process ID. */
interface HeldCommand {
  command: string
  pid: () => Promise<number>
}

function heldCommand(workingDir: string, name: string): HeldCommand {
  const startedFile = join(workingDir, `${name}-${uniqueMarker()}.pid`)
  const script = heldToolScript({ startedFile, releaseFile: `${startedFile}.release` })
  return {
    command: `${quotePosixShellArgument(process.execPath)} -e ${quotePosixShellArgument(script)}`,
    pid: async () => {
      await expect.poll(() => existsSync(startedFile), `the command ${name} started`).toBe(true)
      return Number(readFileSync(startedFile, 'utf8'))
    },
  }
}

function gatewayPid(context: ManagedNativeScenarioContext): number {
  const record: unknown = JSON.parse(readFileSync(join(hermesHome(context), 'gateway.pid'), 'utf8'))
  return typeof record === 'number'
    ? record
    : (record as { pid: number }).pid
}

// One gateway of Hermes holds the sessions of every client of the user, so a close cannot end a process of the session
// alone: none exists. LeapMux ends what the agent started, and leaves the gateway and the other sessions running.
hermesTest('ends the work of the closed session and keeps the gateway and the other session', async ({ native }) => {
  const { page, modelScript } = native
  const closed = await currentNativeAgent(native)
  const [background, foreground] = [
    heldCommand(closed.workingDir, 'background'),
    heldCommand(closed.workingDir, 'foreground'),
  ]
  const started: number[] = []
  const childGate = `child-of-the-closed-agent-${uniqueMarker()}`
  const childTask = `HERMESCLOSEDCHILD${uniqueMarker()} wait for the close.`
  await withCleanup(async () => {
    // The second agent runs a command of its own on the same gateway.
    const other = await openProviderAgent(native.leapmuxServer, native.workspaceId, HERMES_AGENT, {
      optionValues: { permissionMode: HERMES_PERMISSION_MODE.Yolo },
    })
    await tabById(page, other.agentId).click()
    await waitForNativeSettingsHydrated(page)
    const otherCommand = heldCommand(other.workingDir, 'other')
    const otherStart = await modelScript.queue(
      {
        toolCalls: [
          backgroundBashToolCall(native.provider, 'other-background', otherCommand.command),
        ],
      },
      { text: 'The command of the other session runs.' },
    )
    await sendMessage(page, modelScript.prompt('Start the command of the other session.'))
    await modelScript.waitForSteps(otherStart + 2)
    const otherPid = await otherCommand.pid()
    started.push(otherPid)
    const gateway = gatewayPid(native)
    expect(isAlive(gateway)).toBe(true)

    await tabById(page, closed.id).click()
    await modelScript.rule({
      name: 'the child waits',
      when: { user: childTask },
      once: true,
      respond: { text: 'The child ended.', gate: childGate },
    })
    const start = await modelScript.queue(
      {
        toolCalls: [
          backgroundBashToolCall(native.provider, 'background-before-close', background.command),
        ],
      },
      {
        toolCalls: [
          spawnSubagentToolCall(native.provider, 'spawn-before-close', {
            description: 'Wait',
            prompt: modelScript.prompt(childTask),
          }),
        ],
      },
      {
        toolCalls: [
          bashToolCall(native.provider, 'held-close-tool', foreground.command),
        ],
      },
    )
    await sendMessage(page, modelScript.prompt('Start the two commands and the child.'))
    await modelScript.waitForSteps(start + 3)
    await modelScript.waitForGate(childGate)
    const ended = [await background.pid(), await foreground.pid()]
    started.push(...ended)

    await closeBusyAgentTab(native, closed.id)
    await waitForAgentClosed(native, closed.id)
    await expect.poll(() => ended.filter(isAlive), 'the commands of the closed session ended').toEqual([])
    await expect.poll(async () => (await modelScript.status()).pendingGates, 'the child of the closed session ended').not.toContain(childGate)

    expect(isAlive(gateway), 'the gateway of the user goes on').toBe(true)
    expect(gatewayPid(native)).toBe(gateway)
    expect(isAlive(otherPid), 'the command of the other session goes on').toBe(true)
    process.kill(otherPid, 'SIGTERM')
    await tabById(page, other.agentId).click()
    await sendNativeAnswer(native, 'Answer after the close of the other agent.', 'The other session goes on.')
  }, () => finishCleanup([
    modelScript.releaseGateIfHeld(childGate).then(() => undefined),
    (async () => {
      for (const pid of started) {
        if (isAlive(pid))
          process.kill(pid, 'SIGTERM')
      }
    })(),
  ]))
})
