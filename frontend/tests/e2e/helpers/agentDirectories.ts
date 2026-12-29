import type { AgentInfo } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import type { ManagedNativeScenarioContext } from './nativeScenario'
import type { ProviderWorkingDir } from './providerWorkingDir'
import { randomUUID } from 'node:crypto'
import { existsSync, mkdirSync, readFileSync, realpathSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect, test } from '@playwright/test'
import { OPTION_ID_MODEL, OPTION_ID_PERMISSION_MODE } from '../../../src/components/chat/settingsGroups'
import { DEEPSEEK_HARNESS_OPTION, DEEPSEEK_HARNESS_PERMISSION_PRESET } from '../../../src/generated/contracts/deepseek-harness-protocol'
import { AgentProvider, AgentStatus, WorkerAgentService } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { TabInsertion } from '../../../src/generated/proto/leapmux/v1/tab_creation_pb'
import { agentOpenOptions } from '../agentSettings'
import { getTestChannel } from './api'
import { restartDirectoryAgent, waitForDirectoryAgent } from './forkDirectory'
import { newNativeWorkingDir } from './nativeAgentOpen'
import { sendNativeAnswer } from './nativeConversation'
import { currentNativeAgent, nativeAgentById, nativeModelInstructionText, nativeOptionValue, nativeToolOutcome } from './nativeScenario'
import { runNativeToolSteps, runNativeToolTurn } from './nativeToolExecution'
import { readToolCall, writeToolCall } from './providerToolCalls'
import { deliberateWorkingDir } from './providerWorkingDir'
import { retryUntilPass } from './retryUntilPass'
import { uniqueMarker } from './shellArguments'
import { closeDraftTab, controlButton, openAgentLauncher, sendMessage, tabById, visibleOnly } from './ui'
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
  fork: true,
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
  [AgentProvider.MUSE_CODE]: directGrant,
  [AgentProvider.GITHUB_COPILOT]: directGrant,
  [AgentProvider.OPENCODE]: directGrant,
  [AgentProvider.COMMAND_CODE]: directGrant,
  [AgentProvider.OH_MY_PI]: directGrant,
  [AgentProvider.ZCODE]: directGrant,
  [AgentProvider.QODER]: directGrant,
  [AgentProvider.DEEPSEEK_HARNESS]: directGrant,
  [AgentProvider.CLAUDE_CODE]: directGrant,
  [AgentProvider.CODEX]: { ...checksGrantAtStartup, acceptsGrant: true, fork: true },
  [AgentProvider.DEVIN]: { ...checksGrantAtStartup, acceptsGrant: true, fork: true },
  [AgentProvider.GROK_BUILD]: checksGrantAtStartup,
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
    // Copilot Manual asks for every tool call, including reads inside the primary directory.
    permissions: context.provider === AgentProvider.GITHUB_COPILOT
      ? 'allow'
      : 'none',
  })
  const request = await context.modelScript.requestAt(start)
  // Some providers include roots in model instructions. Inspect the request
  // before any read can supply the new directory through a tool argument.
  if (context.provider === AgentProvider.CODEX) {
    const text = nativeModelInstructionText(request)
    const current = [
      ...text.matchAll(/<workspace_roots>(.*?)<\/workspace_roots>/gs),
    ].at(-1)?.[1]
    expect(current).toBe(allowed.map(root => `<root>${realpathSync(root)}</root>`).join(''))
  }
  else if (context.provider === AgentProvider.DEVIN) {
    const text = nativeModelInstructionText(request)
    const current = text.split(' (cwd)').at(-1)!.split('\n\nPlatform:')[0]!.trim()
    expect(current).toBe(allowed.slice(1).map(path => realpathSync(path)).join('\n  '))
  }
  else if (allowed[1] && [
    AgentProvider.GITHUB_COPILOT,
    AgentProvider.QODER,
    AgentProvider.ZCODE,
    AgentProvider.DEEPSEEK_HARNESS,
  ].includes(context.provider)) {
    expect(nativeModelInstructionText(request)).toContain(realpathSync(allowed[1]))
  }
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
  {
    restart = false,
    phase = 'all',
    verifyRemoved,
    verifyLaunch,
  }: {
    restart?: boolean
    phase?: 'all' | 'fresh-and-fork' | 'resume'
    verifyRemoved?: (path: string) => Promise<void>
    verifyLaunch?: (roots: string[]) => void
  } = {},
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
  function policyDirectory(label: string) {
    const path = test.info().outputPath(label)
    mkdirSync(path, { recursive: true })
    return realpathSync(path)
  }
  const dsh = provider === AgentProvider.DEEPSEEK_HARNESS
  const verifyWrites = [
    AgentProvider.DEEPSEEK_HARNESS,
    AgentProvider.MUSE_CODE,
    AgentProvider.QODER,
    AgentProvider.ANTIGRAVITY_CLI,
  ].includes(provider)
  const extra = verifyWrites
    ? policyDirectory('selected')
    : newNativeWorkingDir(context, 'directory-extra-')
  const claude = provider === AgentProvider.CLAUDE_CODE
  const omp = provider === AgentProvider.OH_MY_PI
  async function verifySavedDirectories(expectedRoots: string[]) {
    if (!omp)
      return
    const saved = await currentNativeAgent(context)
    await retryUntilPass(async () => {
      const header = readFileSync(saved.resumeHandle, 'utf8').split('\n', 2).map(line => JSON.parse(line)).find(row => row.type === 'session')
      expect(header).toBeDefined()
      expect(header.additionalDirectories ?? []).toEqual(expectedRoots.map(root => realpathSync(root)))
    })
  }
  const modes: Partial<Record<AgentProvider, string>> = {
    [AgentProvider.CLAUDE_CODE]: 'dontAsk',
    [AgentProvider.OH_MY_PI]: 'write',
    [AgentProvider.COMMAND_CODE]: 'default',
    [AgentProvider.MUSE_CODE]: 'onRequest',
    [AgentProvider.QODER]: 'acceptEdits',
    [AgentProvider.ANTIGRAVITY_CLI]: 'accept-edits',
  }
  const permissionMode = modes[provider] ?? nativeOptionValue(initial, OPTION_ID_PERMISSION_MODE)
  const settings = agentOpenOptions(provider, permissionMode
    ? {
        optionValues: { [OPTION_ID_PERMISSION_MODE]: permissionMode },
      }
    : {})

  if (provider === AgentProvider.DEEPSEEK_HARNESS)
    settings.optionValues[DEEPSEEK_HARNESS_OPTION.Permissions] = DEEPSEEK_HARNESS_PERMISSION_PRESET.WorkspaceWrite

  async function verifyWritableRoots(selected: string, outside: string) {
    const content = uniqueMarker('WRITE')
    const path = join(selected, `${content}.txt`)
    const { toolRequest } = await runNativeToolTurn(context, {
      prompt: 'Write the selected test file.',
      toolCalls: [
        writeToolCall(provider, uniqueMarker('write'), { path, content }),
      ],
      answer: uniqueMarker('DONE'),
      approval: {
        allow: controlButton(page, 'deny').first(),
      },
    })
    if (dsh) {
      const policy = nativeModelInstructionText(toolRequest).split('\n').findLast(line => line.startsWith('Current DSH file policy:'))
      expect(policy).toContain('Current DSH file policy: workspace-write')
      expect(policy).toContain(JSON.stringify(selected))
      expect(policy).not.toContain(JSON.stringify(outside))
    }
    expect(readFileSync(path, 'utf8').trim()).toBe(content)
    const refused = join(outside, `${content}.txt`)
    const callId = uniqueMarker('deny')
    const { resultRequest } = await runNativeToolTurn(context, {
      prompt: 'Try the same operation in the unselected directory.',
      toolCalls: [
        writeToolCall(provider, callId, { path: refused, content }),
      ],
      answer: uniqueMarker('DONE'),
      approval: {
        allow: controlButton(page, 'deny').first(),
      },
    })
    expect(existsSync(refused)).toBe(false)
    expect((await nativeToolOutcome(context, resultRequest, callId)).text).toMatch(/sandbox|permission|denied|outside|reject|declin|abort/i)
  }

  function requireActive(agent: AgentInfo) {
    expect(agent.status, agent.startupError).toBe(AgentStatus.ACTIVE)
    expect(nativeOptionValue(agent, OPTION_ID_PERMISSION_MODE)).toBe(permissionMode)
  }

  const resumeFrom = (value: string) => ({ case: 'resumeSessionId' as const, value })
  const forkFrom = (sourceAgentId: string) => ({
    case: 'forkSource' as const,
    value: { sourceAgentId },
  })
  async function open(path: ProviderWorkingDir | undefined, additionalDirs: string[], sessionSource?: ReturnType<typeof resumeFrom | typeof forkFrom>, tabId = randomUUID()) {
    const response = await channel.callWorker(workerId, WorkerAgentService.method.openAgent, {
      creation: {
        tabId,
        placement: {
          workspaceId,
          destination: { case: 'firstLeaf', value: {} },
          insertion: TabInsertion.LAST,
        },
      },
      launch: {
        agentProvider: provider,
        options: { ...settings.optionValues, [OPTION_ID_MODEL]: settings.model },
        workingDir: path ?? '',
        scratch: path === undefined,
        additionalDirs,
      },
      ...(sessionSource
        ? { sessionSource }
        : {}),
    })
    expect(response.publication?.tab?.tabId).toBe(tabId)
    expect(response.publication?.workspaceId).toBe(workspaceId)
    expect(response.agent?.id).toBe(tabId)
    const info = await waitForDirectoryAgent(context, tabId)
    verifyLaunch?.(additionalDirs)
    expect(info.additionalDirs).toEqual(additionalDirs.map(dir => realpathSync(dir)))
    if (path !== undefined)
      expect(info.workingDir).toBe(realpathSync(path))
    return info
  }
  async function closeAgent(id: string) {
    // A Worker close requires the Hub retirement that the tab action submits.
    const row = tabById(page, id)
    // A tab with a notification dot shows its close button only while the pointer is over the tab.
    await row.hover()
    await row.getByTestId('tab-close').click()
    const review = page.getByRole('dialog', { name: 'Close Last Tab' })
    await expect.poll(async () => !await row.count() || await review.isVisible()).toBe(true)
    if (await review.isVisible()) {
      await review.getByRole('button', { name: 'Close Anyway' }).click()
      await review.getByRole('button', { name: 'Confirm?' }).click()
    }
    await expect(row).toHaveCount(0)
    await waitForWorkerAgentsClosed(context, [id])
  }
  async function refuse(path: ProviderWorkingDir, sessionSource?: ReturnType<typeof resumeFrom | typeof forkFrom>) {
    const before = await context.modelScript.status()
    const tabId = randomUUID()
    const error: unknown = await open(path, [extra], sessionSource, tabId).then(() => undefined, (err: unknown) => err)
    expect(error).toBeInstanceOf(Error)
    expect(directoryRefusal((error as Error).message, false), String(error)).toBe(true)
    expect(await nativeAgentById(context, tabId)).toBeNull()
    const after = await context.modelScript.status()
    expect(after.nextStep).toBe(before.nextStep)
    expect(after.unexpectedRequests).toEqual(before.unexpectedRequests)
  }
  expect(initial.additionalDirs).toEqual([])
  expect(initial.scratchId).toBe('')
  const runFreshAndFork = !restart && phase !== 'resume'
  const runResume = !restart && phase !== 'fresh-and-fork'
  if (runFreshAndFork) {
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
    const addFolder = dialog.getByRole('button', { name: 'Add Folder' })
    if (!await addFolder.isVisible())
      await dialog.getByTestId('primary-directory').click()
    await expect(addFolder).toBeDisabled()
    await closeDraftTab(page)
    await refuse(primary)
    await refuse(primary, forkFrom(initial.id))
    const handle = initial.resumeHandle || initial.agentSessionId
    if (handle)
      await refuse(primary, resumeFrom(handle))
    return
  }
  if (restart) {
    expect(expected.acceptsGrant).toBe(true)
    await closeAgent(initial.id)
  }
  else if (runFreshAndFork && !expected.fork) {
    await refuse(primary, forkFrom(initial.id))
  }
  if (!expected.acceptsGrant) {
    async function expectNegotiationRefusal(path: ProviderWorkingDir, resume?: string) {
      const refused = await open(path, [extra], resume
        ? resumeFrom(resume)
        : undefined)
      expect(refused.status).toBe(AgentStatus.STARTUP_FAILED)
      expect(directoryRefusal(refused.startupError, true), refused.startupError).toBe(true)
    }
    await expectNegotiationRefusal(primary)
    const source = initial
    const handle = source.resumeHandle || source.agentSessionId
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
  expect((await currentNativeAgent(context)).id).toBe(agent.id)
  if (verifyWrites)
    await verifyWritableRoots(extra, policyDirectory('unselected'))
  if (restart) {
    await proveReads(context, [primary, extra])
    await verifySavedDirectories([extra])
    const beforeRestart = await currentNativeAgent(context)
    expect(beforeRestart.agentSessionId).not.toBe('')
    await context.waitForNativeCheckpoint?.(beforeRestart.agentSessionId)
    const restarted = await restartDirectoryAgent(context, agent.id)
    requireActive(restarted)
    if (verifyWrites)
      await verifyWritableRoots(extra, policyDirectory('unselected'))
    verifyLaunch?.([extra])
    expect(restarted.agentSessionId).toBe(beforeRestart.agentSessionId)
    expect(restarted.additionalDirs).toEqual(beforeRestart.additionalDirs)
    await tabById(page, agent.id).click()
    await proveReads(context, [primary, extra])
    await verifySavedDirectories([extra])
    return
  }
  if (runFreshAndFork) {
    await proveReads(context, [primary, extra])
    await verifySavedDirectories([extra])
    await sendMessage(page, '/clear')
    await expect(visibleOnly(page.getByText('Context cleared', { exact: true })).first()).toBeVisible()
    await proveReads(context, [primary, extra])
    await verifySavedDirectories([extra])
  }
  else {
    await proveReads(context, [primary, extra])
    await verifySavedDirectories([extra])
  }
  async function checkRemoval(removed: string) {
    await verifyRemoved?.(removed)
    if (provider === AgentProvider.GITHUB_COPILOT || provider === AgentProvider.ZCODE) {
      const request = await sendNativeAnswer(context, 'Confirm the current roots.', uniqueMarker('ROOTS'))
      const instructions = nativeModelInstructionText(request)
      if (provider === AgentProvider.ZCODE) {
        const update = instructions.split('# Environment update').at(-1)!
        expect(update).toContain(`Additional working directories removed:\n  - ${realpathSync(removed)}`)
      }
      else {
        expect(instructions).not.toContain(realpathSync(removed))
      }
    }
  }
  const stored = await currentNativeAgent(context)
  await context.waitForNativeCheckpoint?.(stored.agentSessionId)
  const handle = stored.resumeHandle || stored.agentSessionId
  if (provider === AgentProvider.QODER) {
    // The SDK can add roots to restored history but cannot revoke them.
    const next = policyDirectory('fork')
    const fork = await open(primary, [extra, next], forkFrom(agent.id))
    requireActive(fork)
    await tabById(page, fork.id).click()
    await verifyWritableRoots(next, policyDirectory('unselected'))
    await closeAgent(fork.id)
    async function expectRetainedRootRefusal(roots: string[], origin: ReturnType<typeof resumeFrom | typeof forkFrom>) {
      const refused = await open(primary, roots, origin)
      expect(refused.status, refused.startupError).toBe(AgentStatus.STARTUP_FAILED)
      expect(refused.startupError).toContain('Qoder session restored an unselected directory')
      expect(refused.startupError).toContain(extra)
      await closeAgent(refused.id)
    }
    await expectRetainedRootRefusal([next], forkFrom(agent.id))
    await closeAgent(agent.id)
    await expectRetainedRootRefusal([], resumeFrom(handle))
    await expectRetainedRootRefusal([
      policyDirectory('replacement'),
    ], resumeFrom(handle))
    return
  }
  if (runFreshAndFork && expected.fork) {
    const next = verifyWrites
      ? policyDirectory('fork')
      : newNativeWorkingDir(context, 'directory-fork-')
    const fork = await open(primary, [next], forkFrom(agent.id))
    requireActive(fork)
    expect(fork.agentSessionId).not.toBe(stored.agentSessionId)
    await tabById(page, fork.id).click()
    expect((await currentNativeAgent(context)).id).toBe(fork.id)
    await proveReads(context, [primary, next], claude ? extra : undefined)
    await verifySavedDirectories([next])
    await checkRemoval(extra)
    if (verifyWrites)
      await verifyWritableRoots(next, extra)
    await closeAgent(fork.id)
  }
  await closeAgent(agent.id)
  if (!runResume)
    return
  if (expected.resume) {
    const replacement = verifyWrites
      ? policyDirectory('replacement')
      : newNativeWorkingDir(context, 'directory-replacement-')
    const resumed = await open(primary, [replacement], resumeFrom(handle))
    requireActive(resumed)
    expect(resumed.agentSessionId).toBe(stored.agentSessionId)
    await tabById(page, resumed.id).click()
    await proveReads(context, [primary, replacement], claude ? extra : undefined)
    await verifySavedDirectories([replacement])
    await checkRemoval(extra)
    if (verifyWrites)
      await verifyWritableRoots(replacement, extra)
    const replaced = await currentNativeAgent(context)
    await context.waitForNativeCheckpoint?.(replaced.agentSessionId)
    await closeAgent(replaced.id)
    const cleared = await open(primary, [], resumeFrom(replaced.resumeHandle || replaced.agentSessionId))
    requireActive(cleared)
    expect(cleared.agentSessionId).toBe(stored.agentSessionId)
    await tabById(page, cleared.id).click()
    await proveReads(context, [primary], claude ? replacement : undefined)
    await verifySavedDirectories([])
    await checkRemoval(replacement)
    if (verifyWrites)
      await verifyWritableRoots(primary, replacement)
  }
  else {
    await refuse(primary, resumeFrom(handle))
  }
}
