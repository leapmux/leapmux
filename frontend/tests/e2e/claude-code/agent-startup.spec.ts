import type { LogLine, PhaseMark, TimingWorker } from '../helpers/timingFixture'
import process from 'node:process'
import { expect } from '@playwright/test'
import { procedureOf } from '~/lib/rpcProcedure'
import { AgentProvider, WorkerAgentService } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { claudeTest } from '../claude-fixtures'
import { openAgentViaAPI } from '../helpers/api'
import { exerciseProviderAgentButtons } from '../helpers/nativeAgentOpen'
import { exerciseAgentStartup } from '../helpers/nativeLifecycle'
import { AGENT_TAB_SELECTOR } from '../helpers/tabSelectors'
import { extractWorkerMarks, installRpcListeners, renderTimeline, withTimingWorker } from '../helpers/timingFixture'
import { agentTabs, ARITHMETIC_ANSWER_TEXT, ARITHMETIC_PROMPT, COMPOSER_EDITOR_SELECTOR, composerEditor, expectAgentTabCount, expectAssistantAnswer, expectSettingsChip, loginViaToken, openWorkspace, settingsBar } from '../helpers/ui'
import { waitForAgentStartupViaAPI } from '../helpers/workerTabs'
import { withTestWorkspace } from '../helpers/workspace'
import { nativeLaunch } from './scenarios'

/** Measure native startup on a traced private Worker against the suite Hub. */
const timingTest = claudeTest.extend<{ timingWorker: TimingWorker }>({
  timingWorker: async ({ leapmuxServer }, use) => withTimingWorker(leapmuxServer, {
    dataDirPrefix: 'leapmux-timing-e2e',
    env: { LEAPMUX_TRACE_AGENT_STARTUP: '1' },
  }, use),
})

claudeTest.describe('agent settings', () => {
  claudeTest('default settings on startup', async ({ authenticatedWorkspace, page }) => {
    void authenticatedWorkspace
    const trigger = settingsBar(page)
    await expect(trigger).toBeVisible()
    await expectSettingsChip(page, 'Sonnet')
    await expectSettingsChip(page, 'Default')
  })
})

function findNewAgentId(logLines: LogLine[], offset: number): string | null {
  for (let i = offset; i < logLines.length; i++) {
    const j = logLines[i]?.json
    if (j && j.marker === 'agent_startup_timing' && j.phase === 'handler_begin' && typeof j.agent_id === 'string')
      return j.agent_id
  }
  return null
}

timingTest.describe('agent open timing for Claude Code', () => {
  timingTest.describe.configure({ retries: 0 })
  const ITERATIONS = 3

  timingTest('produces a phase-by-phase breakdown', async ({ page, timingWorker }, testInfo) => {
    const srv = { ...timingWorker.server, logLines: timingWorker.logLines }

    // Start one Claude agent before the measured opens to populate the Worker's filesystem cache.
    // Each measured open still starts a new native process and performs its handshake.
    await withTestWorkspace(srv, 'timing', async ({ workspaceId }) => {
      await openAgentViaAPI(srv, workspaceId)
      await waitForAgentStartupViaAPI(srv.hubUrl, srv.adminToken, srv.workerId, workspaceId)
      await loginViaToken(page, srv.adminToken)
      await openWorkspace(page, workspaceId)
      await expectAgentTabCount(page, 1)
      await expect(composerEditor(page)).toBeVisible()

      await installRpcListeners(page)

      const runs: PhaseMark[][] = []
      /** Measure the time from the click to tab creation. Assert the median below. */
      const clickToTabMs: number[] = []

      for (let iter = 0; iter < ITERATIONS; iter++) {
        // Reset the marks before each iteration. Observe tab and editor creation without the delay of Playwright polling.
        await page.evaluate(({ agentTabSelector, composerEditorSelector }) => {
          const w: Window & {
            __rpcMarks?: Array<unknown>
            __tabAppearedAt?: number | null
            __editorAppearedAt?: number | null
            __startupOverlayGoneAt?: number | null
            __tabObserver?: MutationObserver
            __tabBaseline?: number
          } = window
          w.__rpcMarks = []
          w.__tabAppearedAt = null
          w.__editorAppearedAt = null
          w.__startupOverlayGoneAt = null
          w.__tabBaseline = document.querySelectorAll(agentTabSelector).length
          const priorEditor = document.querySelector(composerEditorSelector)
          w.__tabObserver?.disconnect()
          let startupOverlaySeen = false
          w.__tabObserver = new MutationObserver(() => {
            if (w.__tabAppearedAt == null) {
              const tabs = document.querySelectorAll(agentTabSelector)
              if (tabs.length > (w.__tabBaseline ?? 0))
                w.__tabAppearedAt = performance.now()
            }
            if (w.__editorAppearedAt == null) {
              const ed = document.querySelector(composerEditorSelector)
              // Require the new tab's editor node to differ from the editor before the click.
              if (ed && ed !== priorEditor)
                w.__editorAppearedAt = performance.now()
            }
            // Initial absence precedes mounting. Only an observed overlay's
            // disappearance supplies a readiness timestamp.
            const overlay = document.querySelector('[data-testid="agent-startup-overlay"]')
            if (overlay)
              startupOverlaySeen = true
            if (startupOverlaySeen && !overlay && w.__startupOverlayGoneAt == null && w.__tabAppearedAt != null)
              w.__startupOverlayGoneAt = performance.now()
          })
          w.__tabObserver.observe(document.body, { childList: true, subtree: true })
        }, { agentTabSelector: AGENT_TAB_SELECTOR, composerEditorSelector: COMPOSER_EDITOR_SELECTOR })
        const logsBefore = srv.logLines.length
        const tabsBefore = await agentTabs(page).count()

        await page.locator('[data-testid="tab-more-menu"]:visible, [data-testid="collapsed-new-tab-button"]:visible').first().click()
        const menuProvider = page.locator(`menu[popover]:visible [data-testid="menu-new-agent-${AgentProvider.CLAUDE_CODE}"]`)
        await expect(menuProvider).toBeVisible()

        const clockAnchor = await page.evaluate(() => ({
          perf: performance.now(),
          wall: Date.now(),
        }))
        const tClickMs = clockAnchor.perf
        const clockAnchorWallMs = clockAnchor.wall
        await menuProvider.click()

        await expectAgentTabCount(page, tabsBefore + 1)
        await expect(composerEditor(page)).toBeVisible()
        // OpenAgent returns STARTING before native startup finishes. Match this iteration's agent ID and wait for its actual startup log.
        await expect.poll(() => findNewAgentId(srv.logLines, logsBefore) !== null).toBeTruthy()
        const iterAgentId = findNewAgentId(srv.logLines, logsBefore)!
        await expect.poll(() => srv.logLines.slice(logsBefore).some(l => l.json?.msg === 'agent started' && l.json?.agent_id === iterAgentId)).toBeTruthy()
        // The observer records the tab and editor timestamps directly.
        // Also require removal of the startup overlay before reading the completed marks.
        await page.locator('[data-testid="agent-startup-overlay"]').waitFor({ state: 'detached' })
        const { tTabDomMs, tEditorReadyMs, tOverlayGoneMs } = await page.evaluate(() => {
          const w: Window & {
            __tabAppearedAt?: number | null
            __editorAppearedAt?: number | null
            __startupOverlayGoneAt?: number | null
          } = window
          return {
            tTabDomMs: w.__tabAppearedAt ?? performance.now(),
            tEditorReadyMs: w.__editorAppearedAt ?? performance.now(),
            tOverlayGoneMs: w.__startupOverlayGoneAt ?? null,
          }
        })

        const rpcMarks = await page.evaluate(() => {
          const w: Window & { __rpcMarks?: Array<{ type: string, method: string, at: number }> } = window
          return w.__rpcMarks ?? []
        })
        const openProcedure = procedureOf(WorkerAgentService.method.openAgent)
        const openSend = rpcMarks.find(m => m.type === 'rpc-send' && m.method === openProcedure)
        const openRecv = rpcMarks.find(m => m.type === 'rpc-recv' && m.method === openProcedure)

        const backendMarks = extractWorkerMarks(
          srv.logLines,
          logsBefore,
          { perf: tClickMs, wall: clockAnchorWallMs },
          {
            marker: 'agent_startup_timing',
            idField: 'agent_id',
            idValue: iterAgentId,
            name: row => `worker:${String(row.phase)}`,
          },
        )

        const marks: PhaseMark[] = []
        marks.push({ name: 'ui:click', tMs: tClickMs })
        if (openSend)
          marks.push({ name: 'ui:rpc-send', tMs: openSend.at })
        marks.push(...backendMarks)
        if (openRecv)
          marks.push({ name: 'ui:rpc-recv', tMs: openRecv.at })
        marks.push({ name: 'ui:tab-dom-visible', tMs: tTabDomMs })
        marks.push({ name: 'ui:editor-ready', tMs: tEditorReadyMs })
        // A fast startup can finish before the overlay mounts. Report only an observed transition.
        if (tOverlayGoneMs !== null)
          marks.push({ name: 'ui:startup-overlay-hidden', tMs: tOverlayGoneMs })
        marks.sort((a, b) => a.tMs - b.tMs)
        runs.push(marks)

        clickToTabMs.push(tTabDomMs - tClickMs)

        // OpenAgent responds before asynchronous native startup finishes.
        expect(openSend).toBeDefined()
        expect(openRecv).toBeDefined()
        expect(openRecv!.at).toBeGreaterThanOrEqual(openSend!.at)

        // Require every current backend startup phase in the first iteration.
        if (iter === 0) {
          const seen = new Set(backendMarks.map(m => m.name.replace(/^worker:/, '')))
          for (const expected of [
            'handler_begin',
            'gitmode_validated',
            'before_start_agent',
            'claude_begin',
            'before_exec_start',
            'after_exec_start',
            'before_initialize',
            'control_stdin_write',
            'preamble_delimiter_seen',
            'first_agent_line',
            'after_initialize',
            'before_permission_mode',
            'after_permission_mode',
            'after_start_agent',
          ]) {
            expect(seen, `missing backend phase ${expected}`).toContain(expected)
          }
        }
      }

      // Require the median tab creation time to stay below one second.
      // OpenAgent validates and inserts the row before asynchronous native startup.
      // A delayed scheduler can affect one sample, so use the median of all three iterations.
      const sortedClickToTab = [...clickToTabMs].sort((a, b) => a - b)
      const medianClickToTab = sortedClickToTab[Math.floor(sortedClickToTab.length / 2)]!
      expect(medianClickToTab, `click→tab-DOM samples: ${clickToTabMs.map(v => v.toFixed(0)).join(', ')}ms`)
        .toBeLessThan(1000)

      // Render each iteration and the median time difference for each phase.
      const parts: string[] = []
      for (let i = 0; i < runs.length; i++) {
        parts.push(`=== iteration ${i + 1} ===`)
        parts.push(renderTimeline(runs[i]!))
        parts.push('')
      }
      parts.push('=== median Δ (ms) across iterations ===')
      parts.push(renderMedianDeltas(runs))

      const report = parts.join('\n')
      process.stdout.write(`\n──── Claude Code agent open timing ────\n${report}\n───────────────────────────────────────\n`)
      await testInfo.attach('agent-open-timeline', { body: report, contentType: 'text/plain' })
    })
  })
})

function renderMedianDeltas(runs: PhaseMark[][]): string {
  if (runs.length === 0)
    return '(no runs)'
  // Use the first run's phase order as the canonical order.
  const canonical = runs[0]!.map(m => m.name)
  const nameWidth = Math.max(...canonical.map(n => n.length))
  const lines: string[] = []
  lines.push(`${'phase'.padEnd(nameWidth)}  median Δ (ms)`)
  lines.push(`${'-'.repeat(nameWidth)}  -------------`)
  for (let i = 0; i < canonical.length; i++) {
    const name = canonical[i]!
    const deltas: number[] = []
    for (const r of runs) {
      const idx = r.findIndex(m => m.name === name)
      if (idx <= 0)
        continue
      deltas.push(r[idx]!.tMs - r[idx - 1]!.tMs)
    }
    if (deltas.length === 0)
      continue
    deltas.sort((a, b) => a - b)
    const median = deltas[Math.floor(deltas.length / 2)]!
    lines.push(`${name.padEnd(nameWidth)}  ${median.toFixed(1).padStart(10)}`)
  }
  return lines.join('\n')
}

claudeTest.describe('agent startup queue for Claude Code', () => {
  claudeTest('queues a typed-during-startup message and delivers it on ACTIVE', async ({ native, page }) => {
    await exerciseAgentStartup(native, {
      launch: nativeLaunch(native),
      prompt: ARITHMETIC_PROMPT,
      answer: ARITHMETIC_ANSWER_TEXT,
    })
    await expectAssistantAnswer(page)
  })
})

claudeTest('opens another provider agent from the menu and button', async ({ native }) => {
  await exerciseProviderAgentButtons(native)
})

claudeTest('retains queued input after the actual native startup fails', async ({ native }) => {
  await exerciseAgentStartup(native, {
    launch: nativeLaunch(native),
    failed: true,
  })
})
