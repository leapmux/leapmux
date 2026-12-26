import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import process from 'node:process'
import { expect } from '@playwright/test'
import { WS_CHANNEL_ROUTE } from '../../../src/generated/contracts/wire'
import { AgentProvider, BackgroundTaskKind, BackgroundTaskStatus } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { claudeTest } from '../claude-fixtures'
import { finishCleanup, withCleanup } from '../helpers/cleanup'
import { heldToolScript } from '../helpers/nativeLifecycle'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { readNativeSidebarSnapshot } from '../helpers/nativeSidebarSnapshot'
import { isAlive } from '../helpers/processTree'
import { backgroundBashToolCall } from '../helpers/providerToolCalls'
import { quotePosixShellArgument, uniqueMarker } from '../helpers/shellArguments'
import { backgroundTaskRowsIncludingHidden, backgroundTasksSection, expectNoRegistryRows, HELD_CHILD_TASK, openHeldChildTab, requireRegistryRow } from '../helpers/subagentRegistry'
import { expectClipsLongText, expectClipsToOneLine, sendMessage, tabById, waitForAgentIdle } from '../helpers/ui'
import { closeAgentViaAPI } from '../helpers/workerTabs'
import { registerClaudeChildReportRules } from './childReportRule'

/** Test native task rows, title clipping, and registry hydration. */
claudeTest.describe('Claude subagent background tasks', () => {
  claudeTest('background shell appears as a non-clickable shell row', async ({ native, page, modelScript }) => {
    const agent = await currentNativeAgent(native)
    const marker = uniqueMarker()
    const startedFile = join(agent.workingDir, `bg-shell-started-${marker}`)
    const releaseFile = join(agent.workingDir, `bg-shell-release-${marker}`)
    const command = `${quotePosixShellArgument(process.execPath)} -e ${quotePosixShellArgument(heldToolScript({ startedFile, releaseFile }))}`
    let pid = 0

    await withCleanup(async () => {
      const start = await modelScript.queue(
        {
          toolCalls: [
            backgroundBashToolCall(AgentProvider.CLAUDE_CODE, 'bg-shell', command),
          ],
        },
        { text: 'The command runs in the background.' },
        { text: 'The background command completed.' },
      )
      await sendMessage(page, modelScript.prompt('Start the background shell probe.'))
      await modelScript.waitForSteps(start + 2)
      await expect.poll(() => existsSync(startedFile)).toBe(true)
      pid = Number(readFileSync(startedFile, 'utf8'))
      expect(Number.isSafeInteger(pid) && pid > 0).toBe(true)

      // A running background task keeps the agent busy. Wait for its row instead of idle.
      const shellRow = await requireRegistryRow(page, 'shell')

      await expect(backgroundTasksSection(page)).toBeVisible()
      await expect(shellRow).toHaveAttribute('data-child-agent-id', '')
      // Static shell rows use the same font weight as clickable subagent rows.
      await expect(shellRow).toHaveCSS('font-weight', '400')

      // The native command must stay on one line and clip inside the section.
      // Browser measurements verify the composed styles and the actual overflow.
      const title = shellRow.locator('[class*="taskTitle"]').first()
      await expectClipsToOneLine(title)
      await expectClipsLongText(title)

      writeFileSync(releaseFile, '')
      await modelScript.waitForSteps(start + 3)
      await waitForAgentIdle(page)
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
})

/** The Worker registry must govern an empty-state assertion before browser hydration. */
claudeTest('refuses an early empty DOM while an actual native task remains in the Worker registry', async ({ page, modelScript, leapmuxServer, native: context }) => {
  const child = await openHeldChildTab(context, {
    childTurn: { user: HELD_CHILD_TASK },
    rootTurnsAfterSpawn: [
      { text: 'The real child completed after registry hydration.' },
    ],
  })
  const forwards: Array<() => void> = []
  let held = true
  let sockets = 0
  await withCleanup(async () => {
    await registerClaudeChildReportRules(modelScript, {
      spawnCallId: 'spawn-held-child',
      report: 'One, two, three.',
      reply: 'The real child report arrived after registry hydration.',
    })
    const before = await readNativeSidebarSnapshot(context, child.parentId)
    expect(before.backgroundTasks).toHaveLength(1)
    expect(before.backgroundTasks[0]).toMatchObject({ kind: BackgroundTaskKind.SUBAGENT, status: BackgroundTaskStatus.RUNNING, childAgentId: child.childId })
    await tabById(page, child.parentId).click()
    await page.routeWebSocket(url => url.pathname === WS_CHANNEL_ROUTE, (browser) => {
      sockets += 1
      const server = browser.connectToServer()
      server.onMessage((message) => {
        const forward = () => browser.send(message)
        if (held)
          forwards.push(forward)
        else
          forward()
      })
    })
    await page.reload()
    await expect.poll(() => sockets).toBeGreaterThan(0)
    await expect.poll(() => forwards.length).toBeGreaterThan(0)
    await expect(backgroundTaskRowsIncludingHidden(page)).toHaveCount(0)
    const actual = await readNativeSidebarSnapshot(context, child.parentId)
    expect(actual.backgroundTasks).toHaveLength(1)
    expect(actual.backgroundTasks[0]?.status).toBe(BackgroundTaskStatus.RUNNING)
    await expect(expectNoRegistryRows(page, leapmuxServer)).rejects.toThrow(/registry|task|rows/i)
  }, async () => {
    try {
      await finishCleanup([
        child.release(),
        closeAgentViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, leapmuxServer.workerId, child.parentId),
      ])
    }
    finally {
      held = false
      for (const forward of forwards.splice(0))
        forward()
    }
  })
})
