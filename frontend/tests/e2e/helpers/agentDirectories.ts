import type { AgentInfo } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import type { ManagedNativeScenarioContext } from './nativeScenario'
import type { ProviderWorkingDir } from './providerWorkingDir'
import { randomUUID } from 'node:crypto'
import { realpathSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { OPTION_ID_MODEL, OPTION_ID_PERMISSION_MODE } from '../../../src/components/chat/settingsGroups'
import { AgentProvider, AgentStatus, WorkerAgentService } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { TabInsertion } from '../../../src/generated/proto/leapmux/v1/tab_creation_pb'
import { agentOpenOptions } from '../agentSettings'
import { getTestChannel } from './api'
import { newNativeWorkingDir } from './nativeAgentOpen'
import { sendNativeAnswer } from './nativeConversation'
import { exerciseNativePermissionDecision } from './nativePermission'
import { currentNativeAgent, nativeAgentById, nativeOptionValue, nativeToolOutcome } from './nativeScenario'
import { runNativeToolSteps } from './nativeToolExecution'
import { readToolCall } from './providerToolCalls'
import { deliberateWorkingDir } from './providerWorkingDir'
import { retryUntilPass } from './retryUntilPass'
import { uniqueMarker } from './shellArguments'
import { archiveWorkspaceViaUI, clickWorkspaceMenuItem, closeDraftTab, openAgentLauncher, sendMessage, tabById, visibleOnly } from './ui'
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

// These are the expected outcomes of the installed provider fixtures. A
// catalog change must update this test only after the native result changes.
const checksGrantAtStartup = {
  fresh: true,
  resume: true,
  fork: false,
  checkAtStart: true,
  acceptsGrant: false,
}
const directGrant = {
  fresh: true,
  resume: true,
  fork: false,
  checkAtStart: false,
  acceptsGrant: true,
}
const singleRoot = {
  fresh: false,
  resume: false,
  fork: false,
  checkAtStart: false,
  acceptsGrant: false,
}
const expectedDirectorySupport: Partial<Record<AgentProvider, typeof checksGrantAtStartup>> = {
  [AgentProvider.ANTIGRAVITY_CLI]: directGrant,
  [AgentProvider.CLAUDE_CODE]: { ...directGrant, fork: true },
  [AgentProvider.CODEX]: { ...checksGrantAtStartup, acceptsGrant: true, fork: true },
  [AgentProvider.CURSOR]: checksGrantAtStartup,
  [AgentProvider.DIRAC]: checksGrantAtStartup,
  [AgentProvider.FAST_AGENT]: checksGrantAtStartup,
  [AgentProvider.GEMINI_CLI]: directGrant,
  [AgentProvider.GOOSE]: checksGrantAtStartup,
  [AgentProvider.GROK_BUILD]: checksGrantAtStartup,
  [AgentProvider.JUNIE]: { ...checksGrantAtStartup, acceptsGrant: true },
  [AgentProvider.KILO]: checksGrantAtStartup,
  [AgentProvider.QWEN_CODE]: directGrant,
  [AgentProvider.REASONIX]: { ...checksGrantAtStartup, acceptsGrant: true },
}

async function proveReads(context: ManagedNativeScenarioContext, allowed: string[], denied?: string) {
  const roots = denied === undefined
    ? allowed
    : [...allowed, denied]
  const markers = roots.map(() => uniqueMarker('DIRECTORY'))
  const reads = roots.map((root, index) => {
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
    prompt: 'Read the indicated test files in order.',
    steps: reads,
    answer: uniqueMarker('DONE'),
    permissions: context.provider === AgentProvider.JUNIE
      ? 'allow'
      : 'none',
  })
  const results = await Promise.all(reads.map(async ({ callId }, index) => {
    const request = await context.modelScript.requestAt(start + index + 1)
    return await nativeToolOutcome(context, request, callId)
  }))
  if (allowed.length === 2)
    expect(directoryVerdict(results[0]!.text, results[1]!.text, markers[0]!, markers[1]!)).toBe(true)
  for (const [index, result] of results.entries()) {
    if (index < allowed.length)
      expect(result.text).toContain(markers[index]!)
    else
      expect(result.text).toMatch(/permission|denied|reject/i)
    for (const [markerIndex, marker] of markers.entries()) {
      if (index >= allowed.length || markerIndex !== index)
        expect(result.text).not.toContain(marker)
    }
  }
}

export async function exerciseAgentDirectories(
  context: ManagedNativeScenarioContext,
  extraRoot?: string,
  scenario: 'lifecycle' | 'fresh' | 'clear' | 'restart' | 'resume' | 'permission-refusal' = 'lifecycle',
) {
  const { page, workspaceId, provider, leapmuxServer: server } = context
  const { workerId } = server
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  const catalog = await channel.callWorker(workerId, WorkerAgentService.method.listAvailableProviders, {})
  const record = catalog.providers.find(entry => entry.provider === provider)
  if (!record)
    throw new Error(`The fixture Worker cannot find ${AgentProvider[provider]}.`)
  const expected = expectedDirectorySupport[provider] ?? singleRoot
  expect({
    fresh: record.supportsAdditionalDirs,
    resume: record.supportsAdditionalDirsOnResume,
    fork: record.supportsAdditionalDirsOnFork,
    checkAtStart: record.checksAdditionalDirsAtStart,
  }).toEqual({
    fresh: expected.fresh,
    resume: expected.resume,
    fork: expected.fork,
    checkAtStart: expected.checkAtStart,
  })
  const initial = await currentNativeAgent(context)
  const primary = newNativeWorkingDir(context, 'directory-primary-')
  const extra = extraRoot ?? newNativeWorkingDir(context, 'directory-extra-')
  const claude = provider === AgentProvider.CLAUDE_CODE
  const permissionMode = claude
    ? 'dontAsk'
    : nativeOptionValue(initial, OPTION_ID_PERMISSION_MODE)
  const settings = agentOpenOptions(provider, claude
    ? {
        optionValues: { [OPTION_ID_PERMISSION_MODE]: 'dontAsk' },
      }
    : {})

  function requireActive(agent: AgentInfo) {
    expect(agent.status, agent.startupError).toBe(AgentStatus.ACTIVE)
    expect(nativeOptionValue(agent, OPTION_ID_PERMISSION_MODE)).toBe(permissionMode)
  }

  async function open(path: ProviderWorkingDir | undefined, additionalDirs: string[], resume?: string, fork?: string, tabId = randomUUID()) {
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
    const info = await retryUntilPass(async () => {
      const launched = await nativeAgentById(context, tabId)
      if (!launched)
        throw new Error('The published agent is absent from the Worker.')
      expect([AgentStatus.ACTIVE, AgentStatus.STARTUP_FAILED], launched.startupMessage).toContain(launched.status)
      return launched
    })
    expect(info.additionalDirs).toEqual(additionalDirs.map(dir => realpathSync(dir)))
    if (path !== undefined)
      expect(info.workingDir).toBe(realpathSync(path))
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
  async function refuse(path: ProviderWorkingDir, resume?: string, fork?: string) {
    const before = await context.modelScript.status()
    const tabId = randomUUID()
    const error: unknown = await open(path, [extra], resume, fork, tabId).then(() => undefined, (err: unknown) => err)
    expect(error).toBeInstanceOf(Error)
    expect(directoryRefusal((error as Error).message, false), String(error)).toBe(true)
    expect(await nativeAgentById(context, tabId)).toBeNull()
    const after = await context.modelScript.status()
    expect(after.nextStep).toBe(before.nextStep)
    expect(after.unexpectedRequests).toEqual(before.unexpectedRequests)
  }
  expect(initial.additionalDirs).toEqual([])
  expect(initial.scratchId).toBe('')
  if (scenario === 'lifecycle' || scenario === 'fresh') {
    const scratch = await open(undefined, [])
    expect(scratch.status, scratch.startupError).toBe(AgentStatus.ACTIVE)
    expect(scratch.scratchId).toMatch(/^[a-z0-9]{48}$/i)
    expect(scratch.workingDir).toContain(scratch.scratchId)
    await closeAgent(scratch.id)
  }
  if (!expected.fresh) {
    const dialog = await openAgentLauncher(page)
    await dialog.getByTestId('launcher-model-picker-trigger').click()
    await page.getByTestId(`agent-provider-option-${provider}`).click()
    const addFolder = dialog.getByRole('button', { name: 'Add folder' })
    if (!await addFolder.isVisible())
      await dialog.getByTestId('primary-directory').click()
    await expect(addFolder).toBeDisabled()
    await closeDraftTab(page)
    await refuse(primary)
    await refuse(primary, undefined, initial.id)
    const handle = initial.resumeHandle || initial.agentSessionId
    if (handle)
      await refuse(primary, handle)
    return
  }
  if (scenario === 'restart') {
    expect(expected.acceptsGrant).toBe(true)
    await closeAgent(initial.id)
  }
  else if (!expected.fork) {
    await refuse(primary, undefined, initial.id)
  }
  if (!expected.acceptsGrant) {
    async function expectNegotiationRefusal(path: ProviderWorkingDir, resume?: string) {
      const refused = await open(path, [extra], resume)
      expect(refused.status).toBe(AgentStatus.STARTUP_FAILED)
      expect(directoryRefusal(refused.startupError, true), refused.startupError).toBe(true)
    }
    if (scenario !== 'resume')
      await expectNegotiationRefusal(primary)
    if (scenario === 'fresh')
      return

    let source = initial
    if (scenario === 'resume' || provider === AgentProvider.CURSOR) {
      await tabById(page, initial.id).click()
      await sendNativeAnswer(context, 'Save this directory test session.', uniqueMarker('SAVED'))
      source = await currentNativeAgent(context)
      await context.waitForNativeCheckpoint?.(source.agentSessionId)
    }
    const handle = source.resumeHandle || source.agentSessionId
    if (scenario === 'resume')
      expect(handle).not.toBe('')
    if (handle) {
      await closeAgent(source.id)
      const path = deliberateWorkingDir(source.workingDir, 'Use the directory of the saved native session.')
      await expectNegotiationRefusal(path, handle)
    }
    return
  }
  const agent = await open(primary, [extra])
  requireActive(agent)
  await tabById(page, agent.id).click()
  if (scenario === 'restart') {
    await proveReads(context, [primary, extra])
    const beforeRestart = await currentNativeAgent(context)
    expect(beforeRestart.agentSessionId).not.toBe('')
    await context.waitForNativeCheckpoint?.(beforeRestart.agentSessionId)
    await archiveWorkspaceViaUI(page, workspaceId)
    await retryUntilPass(async () => {
      expect((await nativeAgentById(context, agent.id))?.status).toBe(AgentStatus.INACTIVE)
    })
    await clickWorkspaceMenuItem(page, workspaceId, 'Unarchive')
    const restarted = await retryUntilPass(async () => {
      const current = await nativeAgentById(context, agent.id)
      if (!current)
        throw new Error('The Worker did not restore the same agent tab.')
      requireActive(current)
      return current
    })
    expect(restarted.agentSessionId).toBe(beforeRestart.agentSessionId)
    expect(restarted.additionalDirs).toEqual(beforeRestart.additionalDirs)
    await tabById(page, agent.id).click()
    await proveReads(context, [primary, extra])
    return
  }
  if (scenario === 'permission-refusal') {
    expect(provider).toBe(AgentProvider.JUNIE)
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
    return
  }
  if (scenario !== 'clear')
    await proveReads(context, [primary, extra])
  if (scenario === 'fresh')
    return
  if (scenario !== 'resume') {
    await sendMessage(page, '/clear')
    await expect(visibleOnly(page.getByText('Context cleared', { exact: true })).first()).toBeVisible()
    await proveReads(context, [primary, extra])
  }
  if (scenario === 'clear')
    return
  const stored = await currentNativeAgent(context)
  await context.waitForNativeCheckpoint?.(stored.agentSessionId)
  if (expected.fork) {
    const next = newNativeWorkingDir(context, 'directory-fork-')
    const fork = await open(primary, [next], undefined, agent.id)
    requireActive(fork)
    expect(fork.agentSessionId).not.toBe(stored.agentSessionId)
    await tabById(page, fork.id).click()
    await proveReads(context, [primary, next], claude ? extra : undefined)
    await closeAgent(fork.id)
  }
  await closeAgent(agent.id)
  const handle = stored.resumeHandle || stored.agentSessionId
  if (expected.resume) {
    const resumed = await open(primary, claude
      ? []
      : [extra], handle)
    requireActive(resumed)
    expect(resumed.agentSessionId).toBe(stored.agentSessionId)
    await tabById(page, resumed.id).click()
    await proveReads(context, claude
      ? [primary]
      : [primary, extra], claude ? extra : undefined)
  }
  else {
    await refuse(primary, handle)
  }
}
