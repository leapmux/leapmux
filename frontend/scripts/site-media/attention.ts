import type { Browser } from '@playwright/test'
import type { AgentServer } from '../../tests/e2e/helpers/api'
import type { MockModelRule } from '../../tests/e2e/helpers/mockModelScript'
import type { FixtureRepos } from '../siteFixtures'
import type { ClipRect } from '../sitePageHelpers'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { agentOpenOptions } from '../../tests/e2e/agentSettings'
import { createWorkspaceViaAPI, deleteWorkspaceViaAPI, openAgentViaAPI } from '../../tests/e2e/helpers/api'
import { attentionEntry } from '../../tests/e2e/helpers/backgroundPrompt'
import { finishCleanup } from '../../tests/e2e/helpers/cleanup'
import { askUserQuestionToolCall, bashToolCall } from '../../tests/e2e/helpers/providerToolCalls'
import { deliberateWorkingDir } from '../../tests/e2e/helpers/providerWorkingDir'
import { openPreferencesDialog, openWorkspace, selectWorkspace, sidebarSectionHeader } from '../../tests/e2e/helpers/ui'
import { waitForAgentStartupViaAPI } from '../../tests/e2e/helpers/workerTabs'
import { dragPointer, openSiteMediaPage, padClip, requireSettledBox, snap, typeComposerAndSend, unionRects, waitForNoToast, waitForTheme } from '../sitePageHelpers'

const TEST_PROMPT = 'Run the tests for the refund retries.'
const RETENTION_PROMPT = 'Ask me how long to keep the traces.'
const provider = AgentProvider.CLAUDE_CODE

export const attentionRules: readonly MockModelRule[] = [
  {
    name: 'attention-refund-tests',
    priority: 'high',
    when: { user: TEST_PROMPT },
    respond: { toolCalls: [bashToolCall(provider, 'call_refund_tests', 'go test ./...')] },
  },
  {
    name: 'attention-retention',
    priority: 'high',
    when: { user: RETENTION_PROMPT },
    respond: {
      toolCalls: [askUserQuestionToolCall(provider, 'call_trace_retention', [{
        header: 'Retention',
        question: 'How long should we keep the traces?',
        options: [
          { label: '7 days', description: 'Keep one week of traces.' },
          { label: '30 days', description: 'Keep a month of traces.' },
        ],
      }])],
    },
  },
]

export async function captureAttention(browser: Browser, server: AgentServer, repos: FixtureRepos, recorded: Record<string, ClipRect>): Promise<void> {
  const { hubUrl, adminToken, workerId } = server
  const { ctx, page } = await openSiteMediaPage(browser, hubUrl, adminToken, { theme: 'light', viewport: { width: 1280, height: 960 } })
  const workspaces: string[] = []
  const create = async (workspace: string, dir: string, title: string) => {
    const id = await createWorkspaceViaAPI(hubUrl, adminToken, workspace)
    workspaces.push(id)
    const agent = await openAgentViaAPI(server, id, deliberateWorkingDir(dir, 'sidebar documentation'), {
      ...agentOpenOptions(provider, { optionValues: { permissionMode: 'default' } }),
      title,
    })
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, id)
    return { id, row: attentionEntry(page, agent) }
  }

  try {
    const tests = await create('Refunds', repos.paymentsMain, 'Check retries')
    const traces = await create('Telemetry', repos.telemetryRepo, 'Trace retention')
    await openWorkspace(page, tests.id)
    await typeComposerAndSend(page, TEST_PROMPT)
    await tests.row.getByTestId('needs-attention-allow').waitFor({ state: 'visible', timeout: 30_000 })
    await selectWorkspace(page, traces.id)
    await typeComposerAndSend(page, RETENTION_PROMPT)
    await traces.row.getByText('Needs answer').waitFor({ state: 'visible', timeout: 30_000 })
    // Make room for both the workspace and the branch in each subtitle.
    const handle = await requireSettledBox(page.getByTestId('resize-handle').first(), 'left sidebar handle')
    const x = handle.x + handle.width / 2
    const y = handle.y + handle.height / 2
    await dragPointer(page, x, y, x + 160, y)
    const section = sidebarSectionHeader(page, 'workspaces_in_progress')
    const bell = section.getByTestId('needs-attention-toggle')
    const snooze = traces.row.getByTestId('needs-attention-snooze-menu')
    await waitForNoToast(page)
    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(page, theme)
      await page.mouse.move(1200, 900)
      await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur())
      const header = await requireSettledBox(bell, 'Workspaces bell')
      const panel = await requireSettledBox(section.getByTestId('needs-attention-panel'), 'list of updates')
      await snap(page, 'attention-list', theme, padClip(unionRects(header, panel), 0, 4), recorded)

      await traces.row.getByRole('button', { name: 'Choose How Long' }).click()
      await snooze.waitFor({ state: 'visible' })
      await page.mouse.move(1200, 900)
      const entry = await requireSettledBox(traces.row, 'question')
      const menu = await requireSettledBox(snooze, 'snooze choices')
      await snap(page, 'attention-snooze', theme, padClip(unionRects(entry, menu), 5, 1), recorded)
      await page.keyboard.press('Escape')
      await snooze.waitFor({ state: 'hidden' })
    }

    await page.setViewportSize({ width: 920, height: 800 })
    await openPreferencesDialog(page, 'notifications')
    const sound = page.locator('[data-setting-id="notifications.turnEndSound"]')
    await sound.getByTestId('scope-chip-notifications.turnEndSound').click()
    const scope = page.getByRole('menuitemradio', { name: 'Override on This Device' })
    await scope.waitFor({ state: 'visible' })
    await page.mouse.move(10, 10)
    for (const theme of ['light', 'dark'] as const) {
      await waitForTheme(page, theme)
      const row = await requireSettledBox(sound, 'turn-end sound')
      const menu = await requireSettledBox(scope, 'device override')
      await snap(page, 'attention-sound', theme, padClip(unionRects(row, menu), 14), recorded)
    }
  }
  finally {
    await ctx.close()
    await finishCleanup(workspaces.map(id => deleteWorkspaceViaAPI(hubUrl, adminToken, id)))
  }
}
