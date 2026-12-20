import type { NativeStartupLaunch, NativeStartupWrapper } from '../helpers/nativeStartupWrapper'
import { realpathSync } from 'node:fs'
import { expect } from '@playwright/test'
import { permissionDecision } from '../../../src/components/chat/controls/controlDecision'
import { PermissionOptionKind } from '../../../src/generated/proto/leapmux/v1/agent_control_pb'
import { AgentInputQueuePauseReason, AgentStatus, ControlResponseState, WorkerAgentService } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { codexTest } from '../codex-fixtures'
import { getTestChannel } from '../helpers/api'
import { withCleanup } from '../helpers/cleanup'
import { mintCLITokenForAdmin, runCLI } from '../helpers/cli'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { readNativeInputQueue } from '../helpers/nativeInputQueueIdle'
import { readAllAgentMessages } from '../helpers/nativeMessages'
import { currentNativeAgent, expectSameNativeSession, nativeAgentById, nativeModelConversationTurns, nativeOptionValue, nativeScenarioModelContextText, nativeTextStep } from '../helpers/nativeScenario'
import { withNativeStartupWorker } from '../helpers/nativeStartupWorker'
import { createNativeStartupWrapper } from '../helpers/nativeStartupWrapper'
import { isAlive } from '../helpers/processTree'
import { codexEscalatedCommandToolCall } from '../helpers/providerToolCalls'
import { composerRestart, inspectRoot, observeRestartAttempts, restartDialog } from '../helpers/restart'
import { retryUntilPass } from '../helpers/retryUntilPass'
import { createTestDirectory } from '../helpers/runDirectory'
import { clearRecordedToasts, expectToastRecorded } from '../helpers/toast'
import { assistantBubbles, expectNoControlBanner, openWorkspace, queuePauseButton, sendMessage, tabById, visibleOnly, waitForAgentIdle, waitForControlBanner } from '../helpers/ui'
import { openProviderAgent } from '../helpers/workspace'
import { singleCodexPid } from './processIds'
import { CODEX_AGENT, nativeContext, nativeLaunch } from './scenarios'

async function withRestartLaunch(directory: string, launch: NativeStartupLaunch, failRuntime: boolean, use: (wrapper: NativeStartupWrapper) => Promise<void>) {
  const wrapper = await createNativeStartupWrapper(directory, launch, { failRuntime })
  await withCleanup(() => use(wrapper), () => wrapper.dispose())
}

codexTest('keeps the thread through a failed replacement and banner retry', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  const { workspaceId } = authenticatedEmptyWorkspace
  const initial = await nativeContext({
    page,
    modelScript,
    leapmuxServer,
    workspaceId,
  })
  const launch = nativeLaunch(initial)
  await withNativeStartupWorker(initial, launch, {}, async (workerId, first, worker) => {
    const server = { ...leapmuxServer, workerId }
    const context = await nativeContext({
      page,
      modelScript,
      leapmuxServer: server,
      workspaceId,
    })
    const additional = realpathSync(createTestDirectory('codex-restart-additional-'))
    const { agentId, workingDir } = await openProviderAgent(server, workspaceId, CODEX_AGENT, {
      additionalDirs: [additional],
      optionValues: { effort: 'high' },
    })
    await openWorkspace(page, workspaceId)
    await tabById(page, agentId).click()
    await first.entry
    await first.release()
    const prior = 'Retain the copper thread.'
    const answer = 'The copper thread is saved.'
    await sendNativeAnswer(context, prior, answer)
    const before = await currentNativeAgent(context)
    expect(before.agentSessionId).toBeTruthy()
    const directories = {
      workingDir: realpathSync(workingDir),
      additionalDirs: [additional],
    }
    expect(before).toMatchObject(directories)
    expect(first.launchAttempts()).toBe(1)
    const pid = singleCodexPid(worker.dataDir, first.directory)
    const history = async () => (await readAllAgentMessages(context, agentId)).map(message => message.id)
    const original = await history()
    await queuePauseButton(page).click()
    await expect(queuePauseButton(page)).toHaveAttribute('aria-label', 'Resume Queue')
    const queued = 'Use the copper thread.'
    await sendMessage(page, modelScript.prompt(queued))
    const queue = () => readNativeInputQueue(server, agentId)
    const retained = await retryUntilPass(async () => {
      const { items } = await queue()
      expect(items).toHaveLength(1)
      return items[0]!.id
    })
    const failure = visibleOnly(page.getByTestId('agent-startup-error'))
    await withRestartLaunch(first.directory, launch, true, async (second) => {
      const dialog = await composerRestart(page)
      expect(isAlive(pid)).toBe(true)
      expect(second.launchAttempts()).toBe(0)
      await dialog.getByRole('button', { name: 'Restart Tab' }).click()
      const entry = await second.entry
      expect(entry.pid).not.toBe((await first.entry).pid)
      expect(isAlive(pid)).toBe(false)
      await second.release()
      await retryUntilPass(async () => {
        expect(await nativeAgentById(context, agentId)).toMatchObject({ ...directories, status: AgentStatus.STARTUP_FAILED })
      })
      await expect(failure).toBeVisible()
      expect(second.launchAttempts()).toBe(1)
    })
    await page.reload()
    await openWorkspace(page, workspaceId)
    await expect(failure).toBeVisible()
    expect(await history()).toEqual(original)
    expect((await queue()).items.map(item => item.id)).toEqual([retained])
    await withRestartLaunch(first.directory, launch, false, async (third) => {
      await failure.getByRole('button', { name: 'Restart Agent…' }).click()
      const review = await restartDialog(page)
      expect(third.launchAttempts()).toBe(0)
      await review.getByRole('button', { name: 'Restart Tab' }).click()
      await third.entry
      await expect(visibleOnly(page.getByTestId('agent-startup-overlay'))).toContainText('Restarting')
      await page.reload()
      await openWorkspace(page, workspaceId)
      await expect(visibleOnly(page.getByTestId('agent-startup-overlay'))).toBeVisible()
      await tabById(page, agentId).click({ button: 'right' })
      await expect(page.getByRole('menuitem', { name: 'Restart Agent…' })).toBeDisabled()
      await page.keyboard.press('Escape')
      await third.release()
      const after = await currentNativeAgent(context)
      expectSameNativeSession(before, after, 'startup retry')
      expect(after.workerId).toBe(before.workerId)
      expect(after.title).toBe(before.title)
      expect(after).toMatchObject(directories)
      expect(singleCodexPid(worker.dataDir, first.directory)).not.toBe(pid)
      for (const axis of ['model', 'permissionMode', 'effort'])
        expect(nativeOptionValue(after, axis)).toBe(nativeOptionValue(before, axis))
      expect(await history()).toEqual(original)
      expect((await queue()).pauseReason).toBe(AgentInputQueuePauseReason.MANUAL)
      const index = await modelScript.queue(nativeTextStep(context, 'Used the copper thread.'))
      await queuePauseButton(page).click()
      await modelScript.waitForSteps(index + 1)
      await waitForAgentIdle(page)
      const request = await modelScript.requestAt(index)
      expect(nativeScenarioModelContextText(context, request)).toContain(prior)
      expect(nativeScenarioModelContextText(context, request)).toContain(answer)
      expect(nativeModelConversationTurns(request).filter(turn => turn.role === 'user' && turn.text.includes(queued))).toHaveLength(1)
      await page.reload()
      await openWorkspace(page, workspaceId)
      const later = await sendNativeAnswer(context, 'Read the thread again.', 'Thread read.')
      expect(nativeScenarioModelContextText(context, later)).toContain(queued)
      expect(third.launchAttempts()).toBe(1)
    })
  })
})

codexTest('cancels and confirms a busy restart', async ({ native }) => {
  const { page, modelScript, leapmuxServer } = native
  const agent = await currentNativeAgent(native)
  const id = agent.id
  await sendNativeAnswer(native, 'Keep this context.', 'Context saved.')
  const original = await currentNativeAgent(native)
  const gate = 'busy-restart'
  modelScript.allowUnconsumed('The restart interrupts the held response.')
  await modelScript.queue({ text: 'Do not repeat this response.', gate })
  await withCleanup(async () => {
    await sendMessage(page, modelScript.prompt('Hold the current turn.'))
    await modelScript.waitForGate(gate)
    const before = await inspectRoot(leapmuxServer, id)
    const review = await composerRestart(page)
    await expect(review).toContainText('active work')
    await page.keyboard.press('Escape')
    await expect(review).toBeHidden()
    await expect(page.getByTestId('composer-plus-trigger')).toBeFocused()
    expect((await inspectRoot(leapmuxServer, id)).processInstanceId).toBe(before.processInstanceId)
    await composerRestart(page)
    await review.getByRole('button', { name: 'Stop Work and Restart' }).click()
    await expectToastRecorded(page, /Restarted /)
    expect((await inspectRoot(leapmuxServer, id)).processInstanceId).not.toBe(before.processInstanceId)
  }, async () => { await modelScript.releaseGateIfHeld(gate) })
  await sendNativeAnswer(native, 'Continue after the restart.', 'Continued.')
  await expect(assistantBubbles(page).filter({ hasText: 'Do not repeat this response.' })).toHaveCount(0)
  await modelScript.queue({
    toolCalls: [
      codexEscalatedCommandToolCall('restart-permission', 'printf restart'),
    ],
  })
  await sendMessage(page, modelScript.prompt('Request permission.'))
  const banner = await waitForControlBanner(page)
  const channel = await getTestChannel(leapmuxServer.hubUrl, leapmuxServer.adminToken)
  const listRequests = async () => (await channel.callWorker(leapmuxServer.workerId, WorkerAgentService.method.listControlRequests, { agentId: id })).requests
  const requests = await listRequests()
  expect(requests).toHaveLength(1)
  const { requestId, claimToken, prompt } = requests[0]!
  expect(requestId).toBeTruthy()
  expect(claimToken).toBeTruthy()
  expect(prompt?.kind.case).toBe('permission')
  const allowOnce = prompt?.kind.case === 'permission'
    ? prompt.kind.value.options.find(option => option.kind === PermissionOptionKind.ALLOW_ONCE)
    : undefined
  expect(allowOnce?.optionId).toBeTruthy()
  const beforePromptRestart = await inspectRoot(leapmuxServer, id)
  const attempts = await observeRestartAttempts(page)
  const tab = tabById(page, id).getByRole('tab')
  const openReview = async () => {
    await tab.press('Shift+F10')
    await page.getByRole('menuitem', { name: 'Restart Agent…', exact: true }).click()
    const dialog = await restartDialog(page)
    await expect(dialog).toContainText('Waiting for an answer')
    return dialog
  }
  const dialog = await openReview()
  await page.keyboard.press('Escape')
  await expect(dialog).toBeHidden()
  await expect(tab).toBeFocused()
  await expect(banner).toBeVisible()
  expect(await listRequests()).toEqual(requests)
  expect((await inspectRoot(leapmuxServer, id)).processInstanceId).toBe(beforePromptRestart.processInstanceId)
  expect(await attempts()).toBe(0)

  await clearRecordedToasts(page)
  await openReview()
  await dialog.getByRole('button', { name: 'Stop Work and Restart' }).click()
  await expectToastRecorded(page, /Restarted /)
  const replacement = await inspectRoot(leapmuxServer, id)
  expect(replacement.processInstanceId).toBeTruthy()
  expect(replacement.processInstanceId).not.toBe(beforePromptRestart.processInstanceId)
  expect(await attempts()).toBe(1)
  await expectNoControlBanner(page)
  const staleAnswer = await channel.callWorker(leapmuxServer.workerId, WorkerAgentService.method.answerControl, {
    agentId: id,
    requestId,
    claimToken,
    decision: permissionDecision(allowOnce!.optionId),
  })
  expect(staleAnswer.state).toBe(ControlResponseState.CANCELED)
  expect(staleAnswer.error).toBe('')
  await sendNativeAnswer(native, 'After the old permission.', 'No earlier prompt.')
  expectSameNativeSession(original, await currentNativeAgent(native), 'interrupting a prompt')
})

codexTest('restarts the specified agent through the CLI', async ({ authenticatedEmptyWorkspace, page, modelScript, leapmuxServer }) => {
  const { workspaceId } = authenticatedEmptyWorkspace
  const initial = await nativeContext({
    page,
    modelScript,
    workspaceId,
    leapmuxServer,
  })
  const launch = {
    ...nativeLaunch(initial),
    holdWhen: ['unused'],
    passThroughWhen: ['app-server'],
  }
  await withNativeStartupWorker(initial, launch, {}, async (workerId, wrapper, worker) => {
    const server = { ...leapmuxServer, workerId }
    const context = await nativeContext({
      page,
      modelScript,
      workspaceId,
      leapmuxServer: server,
    })
    const { agentId } = await openProviderAgent(server, workspaceId, CODEX_AGENT)
    await openWorkspace(page, workspaceId)
    await tabById(page, agentId).click()
    await sendNativeAnswer(context, 'CLI history question.', 'CLI history answer.')
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const get = async () => await runCLI(cli, ['agent', 'get', agentId, '--options']) as { id: string, session_id: string, options: unknown[] }
    const before = await get()
    expect(before.id).toBe(agentId)
    expect(before.session_id).toBeTruthy()
    expect(before.options.length).toBeGreaterThan(0)
    const pid = () => singleCodexPid(worker.dataDir, wrapper.directory)
    const old = pid()
    await runCLI(cli, ['agent', 'restart', agentId])
    const next = pid()
    expect(next).not.toBe(old)
    expect(isAlive(old)).toBe(false)
    expect(await get()).toMatchObject({ id: agentId, session_id: before.session_id, options: before.options })
    const gate = 'cli-held'
    modelScript.allowUnconsumed('An explicit busy restart cancels the active turn.')
    await modelScript.queue({ text: 'Held CLI answer.', gate })
    await withCleanup(async () => {
      await sendMessage(page, modelScript.prompt('Hold the CLI turn.'))
      await modelScript.waitForGate(gate)
      await expect(runCLI(cli, ['agent', 'restart', agentId])).rejects.toThrow(/busy|allow-busy|active/i)
      expect(pid()).toBe(next)
      await runCLI(cli, [
        'agent',
        'restart',
        agentId,
        '--allow-busy',
      ])
      expect(isAlive(next)).toBe(false)
    }, async () => { await modelScript.releaseGateIfHeld(gate) })
    const request = await sendNativeAnswer(context, 'What history remains?', 'CLI retained history.')
    expect(nativeScenarioModelContextText(context, request)).toContain('CLI history answer.')
  })
})
