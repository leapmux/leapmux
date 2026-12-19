import type { ManagedNativeScenarioContext } from './nativeScenario'
import { randomUUID } from 'node:crypto'
import { existsSync, readFileSync, realpathSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider, AgentStatus } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { agentOpenOptions } from '../agentSettings'
import { openAgentViaAPI } from './api'
import { openNativeAgent } from './nativeAgentOpen'
import { sendNativeAnswer } from './nativeConversation'
import { currentNativeAgent, nativeAgentById } from './nativeScenario'
import { runNativeToolTurn } from './nativeToolExecution'
import { bashToolCall } from './providerToolCalls'
import { gitRepositoryWorkingDir } from './providerWorkingDir'
import { retryUntilPass } from './retryUntilPass'
import { uniqueMarker } from './shellArguments'
import { archiveWorkspaceViaUI, clickWorkspaceMenuItem, tabById } from './ui'
import { waitForWorkerAgentsClosed } from './workerTabs'
import { managedWorktreePath } from './worktree'

export async function exerciseForkDirectory(context: ManagedNativeScenarioContext, destination: 'same' | 'existing' | 'worktree', restricted: boolean) {
  const { provider, workspaceId, leapmuxServer, page } = context
  const original = gitRepositoryWorkingDir('fork-source-')
  await openNativeAgent(context, { workingDir: original })
  const history = uniqueMarker('ORIGINAL')
  await sendNativeAnswer(context, 'Prepare to fork.', history)
  const source = await currentNativeAgent(context)
  await context.waitForNativeCheckpoint?.(source.agentSessionId)
  expect(source.forkCapabilities?.activeSource).toBe(true)
  expect(source.forkCapabilities?.storedSource).toBe(true)
  if (destination === 'same') {
    await tabById(page, source.id).getByTestId('tab-close').click()
    await waitForWorkerAgentsClosed(context, [source.id])
  }
  const branch = 'test-fork'
  const worktree = destination === 'worktree'
  const target = worktree || destination === 'same'
    ? original
    : gitRepositoryWorkingDir('fork-target-')
  const expected = worktree
    ? managedWorktreePath(original, branch)
    : target
  const tabId = randomUUID()
  expect(source.forkCapabilities?.differentDirectory).toBe(!restricted)
  expect(source.forkCapabilities?.newWorktree).toBe(!restricted)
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
  if (restricted && destination !== 'same') {
    await expect(opening).rejects.toThrow(/source directory/)
    expect(await nativeAgentById(context, tabId)).toBeNull()
    if (worktree)
      expect(existsSync(expected)).toBe(false)
    return
  }
  const id = await opening
  async function verify() {
    const agent = await retryUntilPass(async () => {
      const info = await nativeAgentById(context, id)
      if (!info || info.status === AgentStatus.STARTING || info.status === AgentStatus.INACTIVE)
        throw new Error('Waiting for the destination agent.')
      return info
    })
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
      answer: uniqueMarker('DONE'),
    })
    expect(JSON.stringify(request.toolRequest.body)).toContain(history)
    if (destination !== 'same')
      expect(existsSync(join(original, file)), 'the original working directory must stay untouched').toBe(false)
    expect(readFileSync(join(expected, file), 'utf8').trim()).toBe(realpathSync(expected))
    const current = await currentNativeAgent(context)
    expect(current.agentSessionId).not.toBe(source.agentSessionId)
    return current.agentSessionId
  }
  const session = await verify()
  await context.waitForNativeCheckpoint?.(session)
  await archiveWorkspaceViaUI(page, workspaceId)
  await retryUntilPass(async () => {
    expect((await nativeAgentById(context, id))?.status).toBe(AgentStatus.INACTIVE)
  })
  await clickWorkspaceMenuItem(page, workspaceId, 'Unarchive')
  expect(await verify()).toBe(session)
}
