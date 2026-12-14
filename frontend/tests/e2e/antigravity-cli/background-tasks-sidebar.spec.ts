import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'
import { expect } from '@playwright/test'
import { AgentInputState, BackgroundTaskKind, BackgroundTaskStatus } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { antigravityTest } from '../antigravity-fixtures'
import { withCleanup } from '../helpers/cleanup'
import { readNativeInputQueue } from '../helpers/nativeInputQueueIdle'
import { heldToolScript } from '../helpers/nativeLifecycle'
import { currentNativeAgent, nativeModelContextText } from '../helpers/nativeScenario'
import { readNativeSidebarSnapshot } from '../helpers/nativeSidebarSnapshot'
import { isAlive } from '../helpers/processTree'
import { backgroundBashToolCall } from '../helpers/providerToolCalls'
import { retryUntilPass } from '../helpers/retryUntilPass'
import { quotePosixShellArgument, uniqueMarker } from '../helpers/shellArguments'
import { backgroundTaskRows, expandBackgroundTasksSection } from '../helpers/subagentRegistry'
import { assistantBubbles, sendMessage, tabById, waitForAgentIdle } from '../helpers/ui'
import { finishAntigravityChildWithReload, openAntigravityRunningChild } from './childScenarios'
import { bypassToolRequests } from './scenarios'

antigravityTest('stores the actual native child row and its final state after reload', async ({ native }) => {
  const child = await openAntigravityRunningChild(native)
  await withCleanup(async () => {
    await expect(child.row).toHaveAttribute('data-child-agent-id', child.childId)
    await expect(child.row).toHaveAttribute('data-status', 'running')
    const running = (await readNativeSidebarSnapshot(native, child.parentId)).backgroundTasks.filter(task => task.childAgentId === child.childId)
    expect(running).toHaveLength(1)
    expect(running[0]).toMatchObject({
      id: child.nativeChildId,
      kind: BackgroundTaskKind.SUBAGENT,
      status: BackgroundTaskStatus.RUNNING,
      endedAt: '',
    })
    await finishAntigravityChildWithReload(native, child)
    const completed = (await readNativeSidebarSnapshot(native, child.parentId)).backgroundTasks.filter(task => task.childAgentId === child.childId)
    expect(completed).toHaveLength(1)
    expect(completed[0]).toMatchObject({ id: child.nativeChildId, kind: BackgroundTaskKind.SUBAGENT, status: BackgroundTaskStatus.SUCCEEDED })
    expect(completed[0]?.endedAt).not.toBe('')
    // The reload of the child proof restores the CHILD tab; the parent's task row
    // lives in the parent tab's background task list.
    await tabById(native.page, child.parentId).click()
    await expandBackgroundTasksSection(native.page)
    await expect(child.row).toHaveAttribute('data-status', 'succeeded')
  }, child.finish)
})

antigravityTest('holds a queued message across background shell completion and reactive wakeup', async ({ native, page, modelScript, leapmuxServer }) => {
  await bypassToolRequests(native)
  const agent = await currentNativeAgent(native)
  const marker = uniqueMarker()
  const startedFile = join(agent.workingDir, `bg-wakeup-started-${marker}`)
  const releaseFile = join(agent.workingDir, `bg-wakeup-release-${marker}`)
  const command = `${quotePosixShellArgument(process.execPath)} -e ${quotePosixShellArgument(heldToolScript({ startedFile, releaseFile }))}`
  const foregroundReply = `WAITINGBG${marker}`
  const wakeupReply = `WAKEUPDONE${marker}`
  const followUpPrompt = `QUEUEDFOLLOWUP${marker}`
  const followUpReply = `FOLLOWUPANSWER${marker}`
  let pid = 0

  await withCleanup(async () => {
    const start = await modelScript.queue(
      {
        toolCalls: [
          backgroundBashToolCall(native.provider, `bg-wakeup-${marker}`, command),
        ],
      },
      { text: foregroundReply },
      { text: wakeupReply },
      { text: followUpReply },
    )
    await sendMessage(page, modelScript.prompt('Start the held background shell and wait for its completion.'))
    await modelScript.waitForSteps(start + 2)
    await expect(assistantBubbles(page).filter({ hasText: foregroundReply }).first()).toBeVisible()
    await expect.poll(() => existsSync(startedFile)).toBe(true)
    pid = Number(readFileSync(startedFile, 'utf8'))
    expect(Number.isSafeInteger(pid) && pid > 0).toBe(true)

    const readQueue = () => readNativeInputQueue(leapmuxServer, agent.id)
    await retryUntilPass(async () => {
      const queue = await readQueue()
      expect(queue.activeTurn).toBe(false)
      const runningShells = (await readNativeSidebarSnapshot(native, agent.id)).backgroundTasks.filter(
        task => task.kind === BackgroundTaskKind.SHELL && task.status === BackgroundTaskStatus.RUNNING,
      )
      expect(runningShells).toHaveLength(1)
    })

    // Queue a user follow-up while the foreground turn is idle behind the running shell.
    await sendMessage(page, modelScript.prompt(followUpPrompt))
    await retryUntilPass(async () => {
      const queue = await readQueue()
      expect(queue.activeTurn).toBe(false)
      expect(queue.items.some(item => item.text.includes(followUpPrompt) && item.state === AgentInputState.QUEUED)).toBe(true)
    })

    // Release the background shell and verify the reactive wakeup runs BEFORE the queued message.
    writeFileSync(releaseFile, '')
    await modelScript.waitForSteps(start + 4)
    await waitForAgentIdle(page)

    const wakeupRequest = await modelScript.requestAt(start + 2)
    const followUpRequest = await modelScript.requestAt(start + 3)
    expect(nativeModelContextText(wakeupRequest)).not.toContain(followUpPrompt)
    expect(nativeModelContextText(followUpRequest)).toContain(followUpPrompt)

    await expect(assistantBubbles(page).filter({ hasText: wakeupReply }).first()).toBeVisible()
    await expect(assistantBubbles(page).filter({ hasText: followUpReply }).first()).toBeVisible()
    await expandBackgroundTasksSection(page)
    await expect(backgroundTaskRows(page, { kind: 'shell' }).first()).toHaveAttribute('data-status', 'succeeded')
  }, async () => {
    if (!existsSync(releaseFile))
      writeFileSync(releaseFile, '')
    if (pid === 0 && existsSync(startedFile)) {
      const parsed = Number(readFileSync(startedFile, 'utf8'))
      if (Number.isSafeInteger(parsed) && parsed > 0)
        pid = parsed
    }
    if (pid > 0)
      await expect.poll(() => isAlive(pid)).toBe(false)
  })
})
