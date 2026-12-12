import type { ManagedNativeScenarioContext } from './nativeScenario'
import type { ProviderWorkingDir } from './providerWorkingDir'
import { randomUUID } from 'node:crypto'
import { realpathSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { OPTION_ID_MODEL } from '../../../src/components/chat/settingsGroups'
import { AgentProvider, AgentStatus, WorkerAgentService } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { TabInsertion } from '../../../src/generated/proto/leapmux/v1/tab_creation_pb'
import { agentOpenOptions } from '../agentSettings'
import { getTestChannel } from './api'
import { newNativeWorkingDir } from './nativeAgentOpen'
import { exerciseNativePermissionDecision } from './nativePermission'
import { currentNativeAgent, nativeAgentById, nativeToolOutcome } from './nativeScenario'
import { runNativeToolSteps } from './nativeToolExecution'
import { readToolCall } from './providerToolCalls'
import { uniqueMarker } from './shellArguments'
import { openAgentLauncher, sendMessage, tabById, visibleOnly } from './ui'
import { waitForWorkerAgentsClosed } from './workerTabs'

const refused = 'the selected provider does not support additional directories for this launch'
const unadvertised = 'the provider did not advertise ACP additional directories'

export function directoryVerdict(first: string, second: string, a: string, b: string) {
  return !!a && !!b && a !== b && first.includes(a) && !first.includes(b) && second.includes(b) && !second.includes(a)
}

export function directoryRefusal(message: string, negotiated: boolean) {
  const reason = negotiated ? unadvertised : refused
  return message === reason || message.endsWith(`: ${reason}`)
}

async function proveReads(context: ManagedNativeScenarioContext, primary: string, extra: string) {
  const markers = [
    uniqueMarker('FIRST'),
    uniqueMarker('SECOND'),
  ] as const
  const reads = [primary, extra].map((root, index) => {
    const path = join(root, `directory-proof-${index}.txt`)
    writeFileSync(path, markers[index]!)
    const callId = uniqueMarker('read')
    return {
      callId,
      toolCalls: [
        readToolCall(context.provider, callId, path),
      ],
    }
  })
  const start = await runNativeToolSteps(context, {
    prompt: 'Read both indicated test files in order.',
    steps: reads,
    answer: uniqueMarker('DONE'),
    permissions: context.provider === AgentProvider.JUNIE
      ? 'allow'
      : 'none',
  })
  const results = await Promise.all(reads.map(async ({ callId }, index) => {
    const request = await context.modelScript.requestAt(start + index + 1)
    return (await nativeToolOutcome(context, request, callId)).text
  }))
  expect(directoryVerdict(results[0]!, results[1]!, ...markers), JSON.stringify(results)).toBe(true)
}

export async function exerciseAgentDirectories(context: ManagedNativeScenarioContext, extraRoot?: string) {
  const { page, workspaceId, provider, leapmuxServer: server } = context
  const { workerId } = server
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  const catalog = await channel.callWorker(workerId, WorkerAgentService.method.listAvailableProviders, {})
  const record = catalog.providers.find(entry => entry.provider === provider)
  if (!record)
    throw new Error(`The fixture Worker cannot find ${AgentProvider[provider]}.`)
  const primary = newNativeWorkingDir(context, 'directory-primary-')
  const extra = extraRoot ?? newNativeWorkingDir(context, 'directory-extra-')
  const settings = agentOpenOptions(provider)

  async function open(path: ProviderWorkingDir | undefined, additionalDirs: string[], resume?: string, fork?: string) {
    const tabId = randomUUID()
    const response = await channel.callWorker(workerId, WorkerAgentService.method.openAgent, {
      creation: {
        tabId,
        placement: {
          workspaceId,
          destination: { case: 'firstLeaf', value: {} },
          insertion: TabInsertion.LAST,
        },
      },
      agentProvider: provider,
      options: { ...settings.optionValues, [OPTION_ID_MODEL]: settings.model },
      workingDir: path ?? '',
      scratch: path === undefined,
      additionalDirs,
      ...(resume
        ? {
            sessionSource: { case: 'resumeSessionId' as const, value: resume },
          }
        : {}),
      ...(fork
        ? {
            sessionSource: {
              case: 'forkSource' as const,
              value: { sourceAgentId: fork },
            },
          }
        : {}),
    })
    expect(response.publication?.tab?.tabId).toBe(tabId)
    expect(response.publication?.workspaceId).toBe(workspaceId)
    expect(response.agent?.id).toBe(tabId)
    await expect.poll(async () => {
      const state = (await nativeAgentById(context, tabId))?.status
      return state === AgentStatus.ACTIVE || state === AgentStatus.STARTUP_FAILED
    }).toBe(true)
    const info = await nativeAgentById(context, tabId)
    if (!info)
      throw new Error('The published agent is absent from the Worker.')
    expect(info.additionalDirs).toEqual(additionalDirs.map(dir => realpathSync(dir)))
    return info
  }
  async function closeAgent(id: string) {
    // A Worker close requires the Hub retirement that the tab action submits.
    const row = tabById(page, id)
    await row.getByTestId('tab-close').click()
    const review = page.getByRole('dialog', { name: 'Close last tab' })
    await expect.poll(async () => !await row.count() || await review.isVisible()).toBe(true)
    if (await review.isVisible()) {
      await review.getByRole('button', { name: 'Close anyway' }).click()
      await review.getByRole('button', { name: 'Confirm?' }).click()
    }
    await expect(row).toHaveCount(0)
    await waitForWorkerAgentsClosed(context, [id])
  }
  const initial = await currentNativeAgent(context)
  expect(initial.additionalDirs).toEqual([])
  expect(initial.scratchId).toBe('')
  const scratch = await open(undefined, [])
  expect(scratch.status, scratch.startupError).toBe(AgentStatus.ACTIVE)
  expect(scratch.scratchId).toMatch(/^[a-z0-9]{48}$/i)
  expect(scratch.workingDir).toContain(scratch.scratchId)
  await closeAgent(scratch.id)
  if (!record.supportsAdditionalDirs) {
    const dialog = await openAgentLauncher(page)
    await dialog.getByTestId('agent-provider-selector-trigger').click()
    await page.getByTestId(`agent-provider-option-${provider}`).click()
    await expect(dialog.getByRole('button', { name: 'Add folder' })).toBeDisabled()
    await dialog.getByRole('button', { name: 'Cancel', exact: true }).click()
    const error: unknown = await open(primary, [extra]).then(() => undefined, (err: unknown) => err)
    expect(error).toBeInstanceOf(Error)
    expect(directoryRefusal((error as Error).message, false), String(error)).toBe(true)
    return
  }
  const agent = await open(primary, [extra])
  if (record.checksAdditionalDirsAtStart && provider !== AgentProvider.CODEX && agent.status === AgentStatus.STARTUP_FAILED) {
    expect(directoryRefusal(agent.startupError, true), agent.startupError).toBe(true)
    return
  }
  expect(agent.status, agent.startupError).toBe(AgentStatus.ACTIVE)
  await tabById(page, agent.id).click()
  if (provider === AgentProvider.JUNIE) {
    // Junie requests permission for an additional directory even when it
    // advertises the ACP capability. Denying that read must still work.
    const path = join(extra, 'not-approved.txt')
    const marker = uniqueMarker('PRIVATE')
    const callId = uniqueMarker('denied')
    writeFileSync(path, marker)
    await exerciseNativePermissionDecision(context, {
      toolCall: readToolCall(provider, callId, path),
      decision: 'deny',
      nativeProof: async (request) => {
        const result = await nativeToolOutcome(context, request, callId)
        expect(result.text).toContain(`accessing ${path} was explicitly rejected by user.`)
        expect(JSON.stringify(request.body)).not.toContain(marker)
      },
    })
  }
  await proveReads(context, primary, extra)
  await sendMessage(page, '/clear')
  await expect(visibleOnly(page.getByText('Context cleared', { exact: true })).first()).toBeVisible()
  await proveReads(context, primary, extra)
  const stored = await currentNativeAgent(context)
  expect(stored.agentSessionId).not.toBe('')
  await context.waitForNativeCheckpoint?.(stored.agentSessionId)
  if (record.supportsAdditionalDirsOnFork) {
    const next = newNativeWorkingDir(context, 'directory-fork-')
    const fork = await open(primary, [next], undefined, agent.id)
    expect(fork.status, fork.startupError).toBe(AgentStatus.ACTIVE)
    await tabById(page, fork.id).click()
    await proveReads(context, primary, next)
    await closeAgent(fork.id)
  }
  await closeAgent(agent.id)
  if (record.supportsAdditionalDirsOnResume) {
    const resumed = await open(primary, [extra], stored.resumeHandle || stored.agentSessionId)
    expect(resumed.status, resumed.startupError).toBe(AgentStatus.ACTIVE)
    await tabById(page, resumed.id).click()
    await proveReads(context, primary, extra)
  }
}
