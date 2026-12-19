import type { ManagedNativeScenarioContext } from './nativeScenario'
import { randomUUID } from 'node:crypto'
import { existsSync, readFileSync, realpathSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'
import { expect } from '@playwright/test'
import { AgentProvider, AgentStatus } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { agentOpenOptions } from '../agentSettings'
import checklist from '../feature-matrix/checklist.json' with { type: 'json' }
import { openAgentViaAPI } from './api'
import { sendNativeAnswer } from './nativeConversation'
import { exerciseNativeFork } from './nativeFork'
import { currentNativeAgent, nativeAgentById } from './nativeScenario'
import { runNativeToolTurn } from './nativeToolExecution'
import { bashToolCall } from './providerToolCalls'
import { deliberateWorkingDir, gitRepositoryWorkingDir } from './providerWorkingDir'
import { retryUntilPass } from './retryUntilPass'
import { uniqueMarker } from './shellArguments'
import { archiveWorkspaceViaUI, clickWorkspaceMenuItem, tabById } from './ui'
import { closeNativeAgentAndWait } from './workerTabs'
import { managedWorktreePath } from './worktree'

type ForkDestination = 'same' | 'existing' | 'worktree'

export function forkTests(provider: keyof typeof checklist.cells['session-fork']) {
  const destinations = checklist.cells['session-fork'][provider].evidence.destinations
  const cases = [
    { title: 'forks conversation history into an isolated native session', run: exerciseNativeFork },
  ]
  for (const destination of ['same', 'existing', 'worktree'] as const) {
    cases.push({
      title: `checks the fork directory before and after restart for ${destination}`,
      run: native => exerciseForkDirectory(native, destination, destinations),
    })
  }
  return cases
}

export async function restartDirectoryAgent(context: ManagedNativeScenarioContext, id: string) {
  const { page, workspaceId } = context
  await archiveWorkspaceViaUI(page, workspaceId)
  await retryUntilPass(async () => {
    expect((await nativeAgentById(context, id))?.status).toBe(AgentStatus.INACTIVE)
  })
  await clickWorkspaceMenuItem(page, workspaceId, 'Unarchive')
  const agent = await waitForDirectoryAgent(context, id)
  expect(agent.status, agent.startupError).toBe(AgentStatus.ACTIVE)
  await tabById(page, id).click()
  return agent
}

export async function waitForDirectoryAgent(context: ManagedNativeScenarioContext, id: string) {
  return retryUntilPass(async () => {
    const agent = await nativeAgentById(context, id)
    if (!agent || ![AgentStatus.ACTIVE, AgentStatus.STARTUP_FAILED].includes(agent.status))
      throw new Error('Waiting for the destination agent.')
    return agent
  })
}

async function exerciseForkDirectory(context: ManagedNativeScenarioContext, destination: ForkDestination, destinations: string[]) {
  const { provider, workspaceId, leapmuxServer, page } = context
  const original = deliberateWorkingDir((await currentNativeAgent(context)).workingDir, 'The fork fixture starts in a private Git checkout.')
  const history = uniqueMarker('ORIGINAL')
  await sendNativeAnswer(context, 'Prepare to fork.', history)
  const source = await currentNativeAgent(context)
  await context.waitForNativeCheckpoint?.(source.agentSessionId)
  expect(source.forkCapabilities?.activeSource).toBe(true)
  expect(source.forkCapabilities?.storedSource).toBe(true)
  if (destination === 'same')
    await closeNativeAgentAndWait(context, source.id)
  const branch = 'test-fork'
  const worktree = destination === 'worktree'
  const target = worktree || destination === 'same'
    ? original
    : gitRepositoryWorkingDir('fork-target-')
  const expected = worktree
    ? managedWorktreePath(original, branch)
    : target
  const tabId = randomUUID()
  expect(source.forkCapabilities?.differentDirectory).toBe(destinations.includes('existing'))
  expect(source.forkCapabilities?.newWorktree).toBe(destinations.includes('worktree'))
  const opening = openAgentViaAPI(leapmuxServer, workspaceId, target, {
    ...agentOpenOptions(provider, provider === AgentProvider.COMMAND_CODE
      ? {
          optionValues: { permissionMode: 'bypass' },
        }
      : {}),
    tabId,
    forkSource: { sourceAgentId: source.id },
    ...(worktree
      ? {
          gitSetup: {
            mode: {
              case: 'createWorktree' as const,
              value: { branch },
            },
          },
        }
      : {}),
  })
  if (!destinations.includes(destination)) {
    await expect(opening).rejects.toThrow(/source directory/)
    expect(await nativeAgentById(context, tabId)).toBeNull()
    if (worktree)
      expect(existsSync(expected)).toBe(false)
    return
  }
  const id = await opening
  const forkAnswer = uniqueMarker('FORKANSWER')
  async function verify(restarted: boolean) {
    const agent = await waitForDirectoryAgent(context, id)
    expect(agent.status, agent.startupError).toBe(AgentStatus.ACTIVE)
    expect(agent.workingDir).toBe(realpathSync(expected))
    await tabById(page, id).click()
    const marker = uniqueMarker('CHECK')
    const file = `${marker}.txt`
    const request = await runNativeToolTurn(context, {
      prompt: 'Verify the current directory with the requested marker.',
      toolCalls: [
        bashToolCall(provider, marker, `pwd -P > ${file} && cat ${file}`),
      ],
      answer: restarted
        ? uniqueMarker('DONE')
        : forkAnswer,
    })
    const body = JSON.stringify(request.toolRequest.body)
    expect(body).toContain(history)
    if (restarted)
      expect(body).toContain(forkAnswer)
    if (destination !== 'same')
      expect(existsSync(join(original, file)), 'the original working directory must stay untouched').toBe(false)
    const actual = readFileSync(join(expected, file), 'utf8').trim()
    const normalized = process.platform === 'win32'
      ? actual.replace(/^\/([a-z])\//i, '$1:/')
      : actual
    expect(realpathSync(normalized)).toBe(realpathSync(expected))
    const current = await currentNativeAgent(context)
    expect(current.agentSessionId).not.toBe('')
    expect(current.agentSessionId).not.toBe(source.agentSessionId)
    return current.agentSessionId
  }
  if (provider === AgentProvider.CLAUDE_CODE && destination === 'same') {
    await waitForDirectoryAgent(context, id)
    await restartDirectoryAgent(context, id)
  }
  const session = await verify(false)
  await context.waitForNativeCheckpoint?.(session)
  if (destination !== 'same') {
    await tabById(page, source.id).click()
    const request = await sendNativeAnswer(context, 'Check the original conversation.', uniqueMarker('SOURCE'))
    const body = JSON.stringify(request.body)
    expect(body).toContain(history)
    expect(body).not.toContain(forkAnswer)
  }
  await restartDirectoryAgent(context, id)
  expect(await verify(true)).toBe(session)
}
