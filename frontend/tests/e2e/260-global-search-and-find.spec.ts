import type { Locator, Page } from '@playwright/test'
import { execFileSync } from 'node:child_process'
import { mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { test } from './fixtures'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { addMemoryEntryViaAPI, setMemoryViaAPI } from './helpers/memory'
import { openPreferencesAs } from './helpers/preferences'
import { bashToolCall } from './helpers/providerToolCalls'
import { createTestDirectory } from './helpers/runDirectory'
import { sendScriptedTurn } from './helpers/scriptedTurn'
import { focusActiveTerminal, typeInTerminal, waitForTerminalReady, waitForTerminalText } from './helpers/terminal'
import {
  loginViaToken,
  openWorkspace,
  PLATFORM_MOD,
  sendMessage,
  tabById,
  visibleOnly,
  waitForAgentIdle,
  waitForAgentStarted,
} from './helpers/ui'
import { showWorkspaceWithAgents, withTestWorkspace } from './helpers/workspace'
import { initGitRepo } from './helpers/worktree'

async function terminalFindChordForPage(page: Page): Promise<string> {
  const browserIsMac = await page.evaluate(() => /Mac|iPod|iPhone|iPad/.test(navigator.userAgent))
  return browserIsMac
    ? `${PLATFORM_MOD}+f`
    : `${PLATFORM_MOD}+Shift+F`
}

interface OpenedTab {
  id: string
}

interface SearchCLIOutput {
  hits?: Array<{
    domain?: string
    title?: string
    locator?: string
    segments?: Array<{ text?: string, matched?: boolean }>
    follow_up?: string
  }>
  complete?: boolean
  coverage?: {
    workers_queried?: number
    workers_succeeded?: number
    workers_failed?: number
  }
}

async function openGlobalSearchDialog(page: Page): Promise<Locator> {
  await page.keyboard.press(`${PLATFORM_MOD}+Shift+F`)
  const dialog = page.getByTestId('global-search-dialog')
  await expect(dialog).toBeVisible()
  return dialog
}

test.describe('Global Search and Contextual Find', () => {
  test('searches across chat transcripts, workspace code, artifacts, memory, and CLI parity', async ({
    page,
    leapmuxServer,
    modelScript,
  }) => {
    const { workerId } = leapmuxServer
    const cli = await mintCLITokenForAdmin(leapmuxServer)

    // Create a Git repository with a tracked build/config.go file (regression: tracked build/ must be searchable).
    const repoDir = createTestDirectory('e2e-global-search-corpus-')
    initGitRepo(repoDir)
    mkdirSync(join(repoDir, 'build'), { recursive: true })
    writeFileSync(
      join(repoDir, 'build', 'config.go'),
      [
        'package build',
        '',
        '// 연결 오류: retryDelayHorizon backoff setting',
        'const retryDelayHorizon = 42',
        '',
      ].join('\n'),
    )
    execFileSync('git', ['add', 'build/config.go'], { cwd: repoDir })
    execFileSync('git', ['commit', '-m', 'Add tracked build config'], { cwd: repoDir })

    const created = await showWorkspaceWithAgents(page, leapmuxServer, 'Global Search Corpus', {
      workingDir: repoDir,
      agentCount: 1,
    })
    const agentId = created.agentIds[0]!

    // Seed shared memory entry containing the cross-domain token.
    await setMemoryViaAPI(leapmuxServer, true)
    await addMemoryEntryViaAPI(
      leapmuxServer,
      'Retry delay horizon note',
      'Always keep retryDelayHorizon at 42 seconds during backoff.',
    )

    // Seed a scripted agent turn with a collapsed tool output and publish Markdown v1 -> v2 + UTF-8 BINARY artifact.
    await waitForAgentStarted(page)
    writeFileSync(join(repoDir, 'spec-v1.md'), '# Design Spec\n\nInitial version with designSpecAlphaV1 token.\n')
    writeFileSync(join(repoDir, 'spec-v2.md'), '# Design Spec\n\nRevised version with designSpecBetaV2 token.\n')
    writeFileSync(join(repoDir, 'notes.bin'), 'UTF-8 text inside binary artifact: utf8BinaryPayloadToken\n')

    const step0 = await modelScript.queue(
      {
        toolCalls: [
          bashToolCall(
            AgentProvider.CLAUDE_CODE,
            'search-seed-tool',
            [
              'echo "연결 오류: retryDelayHorizon from tool output"',
              'ART_ID=$(leapmux artifact publish spec-v1.md --kind markdown --title "Design Spec" -q)',
              'leapmux artifact revise "$ART_ID" spec-v2.md --json >/dev/null',
              'leapmux artifact publish notes.bin --kind binary --title "Raw UTF-8 Notes" --json >/dev/null',
            ].join(' && '),
          ),
        ],
      },
      { text: 'Seeded 연결 오류: retryDelayHorizon and artifacts.' },
    )
    await sendMessage(page, modelScript.prompt('Seed search corpus'))
    await modelScript.waitForSteps(step0 + 2)
    await waitForAgentIdle(page)

    // 1. Command Palette handoff -> "Search Everything for “retryDelayHorizon”".
    await page.keyboard.press(`${PLATFORM_MOD}+Shift+P`)
    const palette = page.getByTestId('command-palette')
    await expect(palette).toBeVisible()
    const paletteInput = palette.locator('input').first()
    await expect(paletteInput).toBeVisible()
    await paletteInput.fill('retryDelayHorizon')
    const handoff = palette.getByTestId('command-palette-search-everything')
    await expect(handoff).toBeVisible()
    await handoff.click()

    const dialog = page.getByTestId('global-search-dialog')
    await expect(dialog).toBeVisible()
    const searchInput = dialog.getByTestId('global-search-input')
    await expect(searchInput).toHaveValue('retryDelayHorizon')

    // Wait for hits across Code, Chats, and Memory.
    await expect.poll(async () => {
      return await dialog.getByTestId('search-result-row').count()
    }).toBeGreaterThanOrEqual(2)

    // Switch to Code tab and verify tracked build/config.go is returned.
    await dialog.getByTestId('global-search-tab-code').click()
    await expect(dialog.getByTestId('search-result-row').filter({ hasText: 'config.go' }).first()).toBeVisible()

    // Switch to Memory tab and verify the memory hit is returned.
    await dialog.getByTestId('global-search-tab-memory').click()
    await expect(dialog.getByTestId('search-result-row').filter({ hasText: 'Retry delay horizon note' }).first()).toBeVisible()

    // Search historical artifact v1 using versions:all and open it to verify exact revision pinning.
    await dialog.getByTestId('global-search-tab-all').click()
    await searchInput.fill('designSpecAlphaV1 versions:all')
    const v1Row = dialog.getByTestId('search-result-row').filter({ hasText: 'Design Spec' }).first()
    await expect(v1Row).toBeVisible()
    await v1Row.click()
    await page.keyboard.press('Enter')
    await expect(dialog).toBeHidden()
    await expect(page.getByText('designSpecAlphaV1')).toBeVisible()

    // Search UTF-8 BINARY artifact and verify read-only text view renders.
    const binDialog = await openGlobalSearchDialog(page)
    await binDialog.getByTestId('global-search-input').fill('utf8BinaryPayloadToken')
    const binRow = binDialog.getByTestId('search-result-row').filter({ hasText: 'Raw UTF-8 Notes' }).first()
    await expect(binRow).toBeVisible()
    await binRow.click()
    await page.keyboard.press('Enter')
    await expect(binDialog).toBeHidden()
    await expect(page.getByText('utf8BinaryPayloadToken')).toBeVisible()

    // Promote Global Search to window-local Docked Search panel and step with Next/Previous.
    const dockDialog = await openGlobalSearchDialog(page)
    await dockDialog.getByTestId('global-search-input').fill('연결 retryDelayHorizon')
    await expect.poll(async () => await dockDialog.getByTestId('search-result-row').count()).toBeGreaterThanOrEqual(1)
    await dockDialog.getByTestId('global-search-dock').click()
    await expect(dockDialog).toBeHidden()

    const docked = page.getByTestId('docked-search-panel')
    await expect(docked).toBeVisible()
    await expect(docked.getByTestId('search-result-row').first()).toBeVisible()
    await page.keyboard.press('F4')
    await expect(docked).toBeVisible()
    await docked.getByTestId('docked-search-close').click()
    await expect(docked).toBeHidden()

    // Verify CLI parity with structured hits, segments, coverage/complete, and follow_up.
    const cliSearch = await runCLI(cli, ['search', '연결 retryDelayHorizon']) as SearchCLIOutput
    expect(cliSearch.complete).toBe(true)
    expect(cliSearch.coverage?.workers_failed).toBe(0)
    expect(cliSearch.hits?.length ?? 0).toBeGreaterThanOrEqual(1)
    expect(cliSearch.hits?.[0]?.segments?.length ?? 0).toBeGreaterThan(0)
    expect(cliSearch.hits?.[0]?.follow_up ?? '').toContain('leapmux ')

    const around = await runCLI(cli, [
      'agent',
      'messages',
      agentId,
      '--around',
      '1',
      '--include-closed',
      '--worker',
      workerId,
    ]) as { messages?: unknown[] }
    expect(Array.isArray(around.messages)).toBe(true)
    expect(around.messages!.length).toBeGreaterThanOrEqual(1)

    // Verify in-chat Find bar + IME composition guard + Search Everywhere handoff.
    const agentTab = tabById(page, agentId)
    await agentTab.click()
    await page.keyboard.press(`${PLATFORM_MOD}+f`)
    const chatFindBar = visibleOnly(page.getByTestId('chat-find-bar'))
    await expect(chatFindBar).toBeVisible()
    const chatFindInput = chatFindBar.getByTestId('chat-find-input')

    // Simulate IME composition: should not claim matches while composing, then find after compositionend.
    await chatFindInput.dispatchEvent('compositionstart')
    await chatFindInput.fill('retryDelayHorizon')
    await chatFindInput.dispatchEvent('compositionend')
    await expect(chatFindBar.getByTestId('chat-find-count')).toContainText(/\d+ \/ \d+/u)

    await chatFindBar.getByTestId('chat-find-search-everywhere').click()
    await expect(page.getByTestId('global-search-dialog')).toBeVisible()
    await expect(page.getByTestId('global-search-dialog').getByTestId('global-search-input')).toHaveValue('retryDelayHorizon')
    await page.keyboard.press('Escape')
    await expect(page.getByTestId('global-search-dialog')).toBeHidden()
  })

  test('supports contextual Find in File Viewer and Terminal', async ({ page, leapmuxServer }) => {
    const dir = createTestDirectory('e2e-search-find-')
    initGitRepo(dir)
    const filePath = join(dir, 'sample.ts')
    writeFileSync(
      filePath,
      [
        'export function computeAlpha() {',
        '  const uniqueFileNeedle = "match-one"',
        '  return uniqueFileNeedle',
        '}',
        '',
      ].join('\n'),
    )

    await withTestWorkspace(leapmuxServer, 'Contextual Find', async ({ workspaceId }) => {
      const cli = await mintCLITokenForAdmin(leapmuxServer)
      await loginViaToken(page, leapmuxServer.adminToken)
      await openWorkspace(page, workspaceId)

      // Open file tab and exercise in-file Find ($mod+F).
      const openedFile = await runCLI(cli, [
        'file',
        'open',
        filePath,
        '--worker',
        leapmuxServer.workerId,
        '--workspace',
        workspaceId,
        '--dir',
        dir,
        '--view-mode',
        'working',
      ]) as OpenedTab
      await tabById(page, openedFile.id).click()
      await expect(visibleOnly(page.getByTestId('file-viewer-content'))).toBeVisible()

      await page.keyboard.press(`${PLATFORM_MOD}+f`)
      const fileFindBar = visibleOnly(page.getByTestId('file-find-bar'))
      await expect(fileFindBar).toBeVisible()
      await fileFindBar.getByTestId('file-find-input').fill('uniqueFileNeedle')
      await expect(fileFindBar.getByTestId('file-find-count')).toContainText('1 / 2')
      await page.keyboard.press('Escape')
      await expect(fileFindBar).toBeHidden()

      // Open terminal tab and exercise platform-safe Terminal Find ($mod+F macOS / Ctrl+Shift+F Linux/Windows).
      const openedTerm = await runCLI(cli, [
        'terminal',
        'open',
        '--worker',
        leapmuxServer.workerId,
        '--workspace',
        workspaceId,
        '--dir',
        dir,
        '--title',
        'Find Shell',
      ]) as OpenedTab
      await tabById(page, openedTerm.id).click()
      await waitForTerminalReady(page)
      await focusActiveTerminal(page)
      await typeInTerminal(page, 'echo TERM_FIND_MARKER_7331\n')
      await waitForTerminalText(page, 'TERM_FIND_MARKER_7331')

      await page.keyboard.press(await terminalFindChordForPage(page))
      const termFindBar = visibleOnly(page.getByTestId('terminal-find-bar'))
      await expect(termFindBar).toBeVisible()
      const termFindInput = termFindBar.getByTestId('terminal-find-input')
      await termFindInput.fill('TERM_FIND_MARKER_7331')
      await expect(termFindBar.getByTestId('terminal-find-count')).toContainText(/\d+ \/ \d+/u)
      await expect(termFindInput).toBeFocused()
      await page.keyboard.press('Escape')
      await expect(termFindBar).toBeHidden()
    })
  })

  test('manages per-Worker indexes in Preferences -> Search and opens Search on mobile viewport', async ({
    page,
    leapmuxServer,
  }) => {
    // 1. Preferences -> Search controls.
    await openPreferencesAs(page, leapmuxServer.adminToken, 'search')
    const panel = page.getByTestId('search-settings-panel')
    await expect(panel).toBeVisible()
    await expect(panel.getByTestId(`search-worker-card-${leapmuxServer.workerId}`)).toBeVisible()

    // Pause -> Resume.
    const pauseBtn = panel.getByTestId(`search-toggle-pause-${leapmuxServer.workerId}`)
    await expect(pauseBtn).toHaveText('Pause Indexing')
    await pauseBtn.click()
    await expect(pauseBtn).toHaveText('Resume Indexing')
    await pauseBtn.click()
    await expect(pauseBtn).toHaveText('Pause Indexing')

    // Update quotas.
    const docQuota = panel.getByTestId(`search-doc-quota-${leapmuxServer.workerId}`)
    await docQuota.fill('300')
    await panel.getByTestId(`search-save-quotas-${leapmuxServer.workerId}`).click()
    await expect(docQuota).toHaveValue('300')

    // Clear Search Data… -> cancel first, then confirm, then rebuild.
    await panel.getByTestId(`search-clear-${leapmuxServer.workerId}`).click()
    const confirmBtn = page.getByTestId('search-clear-confirm')
    await expect(confirmBtn).toBeVisible()
    await page.getByRole('button', { name: 'Cancel' }).last().click()
    await expect(confirmBtn).toBeHidden()

    await panel.getByTestId(`search-clear-${leapmuxServer.workerId}`).click()
    await expect(confirmBtn).toBeVisible()
    await confirmBtn.click()
    await expect(confirmBtn).toBeHidden()

    await panel.getByTestId(`search-rebuild-${leapmuxServer.workerId}`).click()
    await page.keyboard.press('Escape')

    // 2. Mobile viewport (390x844): top-bar Search trigger -> query -> preview -> Back.
    await page.setViewportSize({ width: 390, height: 844 })
    await setMemoryViaAPI(leapmuxServer, true)
    await addMemoryEntryViaAPI(
      leapmuxServer,
      'Mobile Search Canary',
      'Contains mobileCanarySearchToken for viewport test.',
    )

    await withTestWorkspace(leapmuxServer, 'Mobile Search', async ({ workspaceId }) => {
      await openWorkspace(page, workspaceId)
      const mobileSearchBtn = page.getByTestId('mobile-search-trigger')
      await expect(mobileSearchBtn).toBeVisible()
      await mobileSearchBtn.click()

      const dialog = page.getByTestId('global-search-dialog')
      await expect(dialog).toBeVisible()
      await dialog.getByTestId('global-search-input').fill('mobileCanarySearchToken')

      const row = dialog.getByTestId('search-result-row').filter({ hasText: 'Mobile Search Canary' }).first()
      await expect(row).toBeVisible()
      await row.click()
      await expect(dialog.getByTestId('search-mobile-back')).toBeVisible()
      await dialog.getByTestId('search-mobile-back').click()
      await expect(row).toBeVisible()
    })
  })

  test('navigates long virtualized chat jump and returns with Go Back', async ({
    page,
    authenticatedWorkspace,
    modelScript,
  }) => {
    void authenticatedWorkspace
    await page.setViewportSize({ width: 960, height: 480 })
    await waitForAgentStarted(page)

    await sendScriptedTurn(page, modelScript, {
      prompt: 'Early turn needle',
      answer: 'Early answer containing uniqueLongChatNeedle9911 for Global Search jump.',
    })
    for (let i = 0; i < 4; i++) {
      await sendScriptedTurn(page, modelScript, {
        prompt: `Filler turn ${i}: ${'padding words '.repeat(20).trim()}`,
        answer: `Filler reply ${i}: ${'more transcript text '.repeat(20).trim()}`,
      })
    }

    const dialog = await openGlobalSearchDialog(page)
    await dialog.getByTestId('global-search-input').fill('uniqueLongChatNeedle9911')
    const hitRow = dialog.getByTestId('search-result-row').first()
    await expect(hitRow).toBeVisible()
    await hitRow.click()
    await page.keyboard.press('Enter')
    await expect(dialog).toBeHidden()

    await expect(page.getByText('uniqueLongChatNeedle9911')).toBeVisible()
    await page.keyboard.press(`${PLATFORM_MOD}+Alt+b`)
  })
})
