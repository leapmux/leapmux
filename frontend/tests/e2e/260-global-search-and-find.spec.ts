import type { Locator, Page } from '@playwright/test'
import { execFileSync } from 'node:child_process'
import { mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { MESSAGE_PAGE_LIMIT } from '../../src/generated/contracts/chat-history'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { test } from './fixtures'
import { expectRowHeld, readRowSeqWithText, requireTopRow, waitForScrollRest } from './helpers/chatScrollStability'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { addMemoryEntryViaAPI, setMemoryViaAPI } from './helpers/memory'
import { openPreferencesAs } from './helpers/preferences'
import { bashToolCall, readToolCall } from './helpers/providerToolCalls'
import { createTestDirectory } from './helpers/runDirectory'
import { sendScriptedTurn } from './helpers/scriptedTurn'
import { focusActiveTerminal, typeInTerminal, waitForTerminalReady, waitForTerminalText } from './helpers/terminal'
import {
  assistantBubbles,
  chatScrollContainer,
  loginViaToken,
  openPaletteWithKeys,
  openWorkspace,
  PLATFORM_MOD,
  sendMessage,
  tabById,
  visibleOnly,
  waitForAgentIdle,
  waitForAgentStarted,
  waitForWorkspaceReady,
} from './helpers/ui'
import { showWorkspaceWithAgents, withTestWorkspace } from './helpers/workspace'
import { initGitRepo } from './helpers/worktree'

const MAX_HISTORY_SEED_TURNS = 40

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

function newestMountedSeq(page: Page): Promise<number> {
  return chatScrollContainer(page).evaluate(container =>
    Math.max(0, ...Array.from(container.querySelectorAll<HTMLElement>('[data-seq]')).map(row => Number(row.dataset.seq))))
}

test.describe('Global Search and Contextual Find', () => {
  test('keeps independent searches in two tabs and restores the tabs without the text', async ({ page, authenticatedEmptyWorkspace }) => {
    await openWorkspace(page, authenticatedEmptyWorkspace.workspaceId)
    const tabs = page.locator('[data-testid="tab"][data-tab-type="search"]:visible')
    const activeQuery = page.getByTestId('search-experience-tab').getByTestId('global-search-input')
    for (const query of ['first query', 'second query']) {
      const search = await openGlobalSearchDialog(page)
      await search.getByTestId('global-search-input').fill(query)
      await search.getByTestId('search-open-tab').click()
      await expect(search).toBeHidden()
      await expect(activeQuery).toHaveValue(query)
    }
    await expect(tabs).toHaveCount(2)
    await tabs.first().click()
    await expect(activeQuery).toHaveValue('first query')
    await activeQuery.fill('edited')
    await tabs.last().click()
    await expect(activeQuery).toHaveValue('second query')
    await page.reload()
    await expect(tabs).toHaveCount(2)
    await tabs.first().click()
    await expect(activeQuery).toHaveValue('')
  })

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
    const workspaceId = created.workspaceId
    const agentId = created.agentIds[0]!

    // Seed shared memory entry containing the cross-domain token.
    await setMemoryViaAPI(leapmuxServer, true)
    await addMemoryEntryViaAPI(
      leapmuxServer,
      'Retry delay horizon note',
      'Always keep retryDelayHorizon at 42 seconds during backoff.',
    )

    // Seed scripted agent turns with a collapsed tool output and publish Markdown v1 -> v2 + UTF-8 BINARY artifact.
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

    // Add a second turn mentioning retryDelayHorizon so in-chat Find has multiple matches to step across.
    await sendScriptedTurn(page, modelScript, {
      prompt: `Confirm retryDelayHorizon follow-up. ${'overflow padding words '.repeat(24).trim()}`,
      answer: 'Confirmed second retryDelayHorizon match in transcript.',
      entry: 'insert',
    })

    // 1. Command Palette handoff -> "Search Everything for “retryDelayHorizon”".
    await openPaletteWithKeys(page)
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

    // Switch to Files tab and verify tracked build/config.go is returned.
    await dialog.getByTestId('global-search-tab-code').click()
    await expect(dialog.getByTestId('search-result-row').filter({ hasText: 'config.go' }).first()).toBeVisible()

    // Switch to Memory tab and verify the memory hit is returned.
    await dialog.getByTestId('global-search-tab-memory').click()
    await expect(dialog.getByTestId('search-result-row').filter({ hasText: 'Retry delay horizon note' }).first()).toBeVisible()

    // Search historical artifact v1 using versions:all and open it to verify exact revision pinning + in-artifact Find (preview & source).
    await dialog.getByTestId('global-search-tab-all').click()
    await searchInput.fill('designSpecAlphaV1 versions:all')
    const v1Row = dialog.getByTestId('search-result-row').filter({ hasText: 'Design Spec' }).first()
    await expect(v1Row).toBeVisible()
    await v1Row.click()
    await page.keyboard.press('Enter')
    await expect(dialog).toBeHidden()
    await expect(page.getByText('designSpecAlphaV1')).toBeVisible()

    // In-artifact Find in Preview view, then switch to Source view and confirm matches remain highlighted.
    await page.keyboard.press(`${PLATFORM_MOD}+f`)
    const artifactFindBar = visibleOnly(page.getByTestId('artifact-find-bar'))
    await expect(artifactFindBar).toBeVisible()
    await artifactFindBar.getByTestId('artifact-find-input').fill('designSpecAlphaV1')
    await expect(artifactFindBar.getByTestId('artifact-find-count')).toContainText('1 / 1')

    const sourceModeBtn = visibleOnly(page.getByRole('radio', { name: 'Source' }))
    await expect(sourceModeBtn).toBeVisible()
    await sourceModeBtn.click()
    await expect(artifactFindBar.getByTestId('artifact-find-count')).toContainText('1 / 1')
    await page.keyboard.press('Escape')
    await expect(artifactFindBar).toBeHidden()

    // Search UTF-8 BINARY artifact and verify read-only text view renders.
    const binDialog = await openGlobalSearchDialog(page)
    await binDialog.getByTestId('global-search-input').fill('utf8BinaryPayloadToken')
    const binRow = binDialog.getByTestId('search-result-row').filter({ hasText: 'Raw UTF-8 Notes' }).first()
    await expect(binRow).toBeVisible()
    await binRow.click()
    await page.keyboard.press('Enter')
    await expect(binDialog).toBeHidden()
    await expect(page.getByText('utf8BinaryPayloadToken')).toBeVisible()

    // Split workspace into two panes (chat in tile 1, tracked build/config.go in tile 2) to verify
    // $mod+Enter docking and split-pane CSS.highlights preservation across open panes.
    const layoutBeforeSplit = await runCLI(cli, ['layout', 'get', workspaceId]) as { root_node_id: string }
    const splitResult = await runCLI(cli, [
      'tile',
      'split',
      layoutBeforeSplit.root_node_id,
      '--direction',
      'horizontal',
    ]) as { leaf_tile_with_empty_tabs_id: string }
    const openedCode = await runCLI(cli, [
      'file',
      'open',
      join(repoDir, 'build', 'config.go'),
      '--worker',
      workerId,
      '--workspace',
      workspaceId,
      '--dir',
      repoDir,
      '--tile',
      splitResult.leaf_tile_with_empty_tabs_id,
      '--view-mode',
      'working',
    ]) as OpenedTab
    await tabById(page, openedCode.id).click()
    await expect(visibleOnly(page.getByTestId('file-viewer-content'))).toBeVisible()

    // Open in-file Find on pane 2 so pane 2 registers its own CSS.highlights owner ranges.
    await page.keyboard.press(`${PLATFORM_MOD}+f`)
    const splitFileFindBar = visibleOnly(page.getByTestId('file-find-bar'))
    await expect(splitFileFindBar).toBeVisible()
    await splitFileFindBar.getByTestId('file-find-input').fill('retryDelayHorizon')
    await expect(splitFileFindBar.getByTestId('file-find-count')).toContainText('1 / 2')

    // Promote Global Search to window-local Docked Search panel via $mod+Enter (not only clicking Dock).
    const dockDialog = await openGlobalSearchDialog(page)
    await dockDialog.getByTestId('global-search-input').fill('연결 retryDelayHorizon')
    await expect(
      dockDialog.getByTestId('search-result-row').filter({ hasText: 'retryDelayHorizon' }).first(),
    ).toBeVisible()
    await page.keyboard.press(`${PLATFORM_MOD}+Enter`)
    await expect(dockDialog).toBeHidden()

    const docked = page.getByTestId('docked-search-panel')
    await expect(docked).toBeVisible()
    await expect(docked.getByTestId('search-result-row').first()).toBeVisible()
    await page.keyboard.press('F4')
    await expect(docked).toBeVisible()
    await docked.getByTestId('docked-search-close').click()
    await expect(docked).toBeHidden()

    // Verify in-chat Find bar + IME composition guard + Chat scroll-rail match ticks + Next/Previous stepping
    // while keeping pane 2's file highlights intact in the shared CSS.highlights registry.
    const agentTab = tabById(page, agentId)
    await agentTab.click()
    await page.keyboard.press(`${PLATFORM_MOD}+f`)
    const chatFindBar = visibleOnly(page.getByTestId('chat-find-bar'))
    await expect(chatFindBar).toBeVisible()
    const chatFindInput = chatFindBar.getByTestId('chat-find-input')

    // Simulate IME composition: must NOT report matches before compositionend.
    await chatFindInput.dispatchEvent('compositionstart')
    await chatFindInput.fill('retryDelayHorizon')
    await expect(chatFindBar.getByTestId('chat-find-count')).toHaveText('')
    await chatFindInput.dispatchEvent('compositionend')
    await expect(chatFindBar.getByTestId('chat-find-count')).toContainText(/^1 \/ [2-9]\d*$/u)

    // Verify split-pane highlight preservation: both panes remain active and CSS.highlights holds ranges across panes.
    await expect(splitFileFindBar.getByTestId('file-find-count')).toContainText(/^[12] \/ 2$/u)
    const hasCssHighlights = await page.evaluate(() => typeof CSS !== 'undefined' && 'highlights' in CSS)
    if (hasCssHighlights) {
      await expect.poll(async () => {
        return await page.evaluate(() => CSS.highlights.get('leapmux-search')?.size ?? 0)
      }, {
        message: 'shared CSS.highlights retains ranges from both split panes after rAF settles',
      }).toBeGreaterThanOrEqual(3)
    }

    // Step Next / Previous in Chat Find bar and assert counter updates cleanly.
    await chatFindBar.getByTestId('chat-find-next').click()
    await expect(chatFindBar.getByTestId('chat-find-count')).toContainText(/^2 \/ [2-9]\d*$/u)
    await chatFindBar.getByTestId('chat-find-prev').click()
    await expect(chatFindBar.getByTestId('chat-find-count')).toContainText(/^1 \/ [2-9]\d*$/u)

    // Shrink viewport vertically so the chat overflows and renders scroll-rail search match ticks.
    await page.setViewportSize({ width: 1280, height: 420 })
    await expect.poll(async () => {
      return await visibleOnly(page.getByTestId('chat-scroll-rail-search-tick')).count()
    }).toBeGreaterThanOrEqual(1)

    await chatFindBar.getByTestId('chat-find-search-everywhere').click()
    await expect(page.getByTestId('global-search-dialog')).toBeVisible()
    await expect(page.getByTestId('global-search-dialog').getByTestId('global-search-input')).toHaveValue('retryDelayHorizon')
    await page.keyboard.press('Escape')
    await expect(page.getByTestId('global-search-dialog')).toBeHidden()

    // Verify CLI parity with structured hits, segments, coverage/complete, and follow_up.
    const cliSearch = await runCLI(cli, ['search', '연결 retryDelayHorizon']) as SearchCLIOutput
    expect(cliSearch.complete).toBe(true)
    expect(cliSearch.coverage?.workers_failed).toBe(0)
    expect(cliSearch.hits?.length ?? 0).toBeGreaterThanOrEqual(1)
    expect(cliSearch.hits?.[0]?.segments?.length ?? 0).toBeGreaterThan(0)
    expect(cliSearch.hits?.[0]?.follow_up ?? '').toContain('leapmux ')

    const showLocator = cliSearch.hits?.find(h => typeof h.locator === 'string' && h.locator.length > 0)?.locator
    expect(showLocator).toBeTruthy()
    const shownHit = await runCLI(cli, ['search', 'show', showLocator!, '--worker', workerId]) as Record<string, unknown>
    expect(Object.keys(shownHit).length).toBeGreaterThan(0)

    const artifactSearch = await runCLI(cli, [
      'artifact',
      'search',
      'designSpecAlphaV1',
      '--versions',
      'all',
      '--worker',
      workerId,
    ]) as SearchCLIOutput
    expect(artifactSearch.hits?.some(h => h.title === 'Design Spec')).toBe(true)

    const memorySearch = await runCLI(cli, [
      'memory',
      'search',
      'retryDelayHorizon',
      '--worker',
      workerId,
    ]) as SearchCLIOutput
    expect(memorySearch.hits?.some(h => h.title === 'Retry delay horizon note')).toBe(true)

    const searchStatus = await runCLI(cli, ['search', 'status', '--worker', workerId]) as {
      stores?: Array<{ worker_id?: string, store?: string }>
      domains?: Array<{ worker_id?: string, domain?: string }>
    }
    expect(searchStatus.stores?.some(s => s.worker_id === workerId && s.store === 'doc')).toBe(true)
    expect(searchStatus.domains?.length ?? 0).toBeGreaterThan(0)

    const searchRebuild = await runCLI(cli, [
      'search',
      'rebuild',
      '--worker',
      workerId,
      '--domain',
      'code',
      '--action',
      'rebuild',
    ]) as {
      stores?: Array<{ worker_id?: string, store?: string }>
    }
    expect(searchRebuild.stores?.some(s => s.worker_id === workerId && s.store === 'code')).toBe(true)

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
      await expect(termFindBar.getByTestId('terminal-find-count')).toContainText(/^[1-9]\d* \/ [1-9]\d*$/u)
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

  test('navigates long virtualized chat jump to unloaded collapsed tool output, holds scroll on live messages, and returns with Go Back', async ({
    page,
    leapmuxServer,
    modelScript,
  }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const dir = createTestDirectory('e2e-long-chat-search-')
    const historyFiles = Array.from({ length: Math.floor(MESSAGE_PAGE_LIMIT / 3) }, (_, index) => {
      const name = `history-entry-${index}.txt`
      writeFileSync(join(dir, name), `History file ${index}\n`)
      return name
    })

    const created = await showWorkspaceWithAgents(page, leapmuxServer, 'Long Chat Jump', {
      workingDir: dir,
      agentCount: 1,
    })
    const agentId = created.agentIds[0]!
    await page.setViewportSize({ width: 960, height: 480 })
    await waitForAgentStarted(page)

    // 1. Seed an early turn whose collapsed Bash tool output contains Korean + English text.
    const toolStep = await modelScript.queue(
      {
        toolCalls: [
          bashToolCall(
            AgentProvider.CLAUDE_CODE,
            'early-collapsed-tool',
            'for i in $(seq 1 14); do echo "tool padding line $i"; done && echo "연결 오류: retryDelay"',
          ),
        ],
      },
      { text: 'Finished inspecting the early transport logs.' },
    )
    await sendMessage(page, modelScript.prompt('Inspect early transport logs.'), 'insert')
    await modelScript.waitForSteps(toolStep + 2)
    await expect(assistantBubbles(page).filter({ hasText: 'Finished inspecting the early transport logs.' })).toHaveCount(1)
    await waitForAgentIdle(page)

    const earlyEndSeq = await newestMountedSeq(page)

    // 2. Push transcript strictly beyond MESSAGE_PAGE_LIMIT so the early tool row leaves the newest page.
    const readStep = await modelScript.queue(
      {
        toolCalls: historyFiles.map((file, index) => readToolCall(AgentProvider.CLAUDE_CODE, `pad-read-${index}`, join(dir, file))),
      },
      { text: 'Read all history padding files.' },
    )
    await sendMessage(page, modelScript.prompt('Read all history padding files.'), 'insert')
    await modelScript.waitForSteps(readStep + 2)
    await expect(assistantBubbles(page).filter({ hasText: 'Read all history padding files.' })).toHaveCount(1)
    await waitForAgentIdle(page)

    let turn = 0
    while (await newestMountedSeq(page) <= earlyEndSeq + MESSAGE_PAGE_LIMIT + 1) {
      turn++
      expect(turn, 'history grows past MESSAGE_PAGE_LIMIT within expected turns').toBeLessThanOrEqual(MAX_HISTORY_SEED_TURNS)
      await sendScriptedTurn(page, modelScript, {
        prompt: `Filler turn ${turn}: reply with its number.`,
        answer: `Filler answer ${turn}.`,
        reasoning: `Checking filler turn ${turn}.`,
        entry: 'insert',
      })
    }

    // 3. Reload so the browser loads ONLY the newest page (MESSAGE_PAGE_LIMIT rows) and the early tool row is unloaded.
    await page.reload()
    await waitForWorkspaceReady(page)
    await waitForAgentStarted(page)
    await expect.poll(() => newestMountedSeq(page), {
      message: 'reloaded chat mounts the newest page past MESSAGE_PAGE_LIMIT',
    }).toBeGreaterThan(earlyEndSeq + MESSAGE_PAGE_LIMIT)
    await waitForScrollRest(page)

    const originalBottomSeq = await newestMountedSeq(page)
    expect(originalBottomSeq).toBeGreaterThan(earlyEndSeq + MESSAGE_PAGE_LIMIT)
    expect(await readRowSeqWithText(page, '연결 오류: retryDelay')).toBeNull()

    // 4. Open Global Search ($mod+Shift+F), jump to the unloaded early collapsed tool output, and verify auto-expansion.
    const dialog = await openGlobalSearchDialog(page)
    await dialog.getByTestId('global-search-input').fill('연결 retryDelay')
    const hitRow = dialog.getByTestId('search-result-row').first()
    await expect(hitRow).toBeVisible()
    await hitRow.click()
    await page.keyboard.press('Enter')
    await expect(dialog).toBeHidden()

    const scroller = chatScrollContainer(page)
    await expect(scroller.getByText('연결 오류: retryDelay')).toBeVisible()
    await waitForScrollRest(page)

    // 5. Deliver a new live message via CLI while reading the jumped historical window and verify scroll stays anchored.
    const anchoredTop = await requireTopRow(page)
    const liveStep = await modelScript.queue({ text: 'Live background reply while reading history.' })
    await runCLI(cli, ['agent', 'send', agentId, modelScript.prompt('Send live tail update.'), '--wait'])
    await modelScript.waitForSteps(liveStep + 1)
    await waitForScrollRest(page)
    await expectRowHeld(page, anchoredTop, 'new live message arrives while reading jumped history')

    // 6. Press Go Back ($mod+Alt+B) and assert the chat returns to the original reading position near the tail.
    await page.keyboard.press(`${PLATFORM_MOD}+Alt+b`)
    await waitForScrollRest(page)
    await expect.poll(() => newestMountedSeq(page), {
      message: 'Go Back restores the original tail window',
    }).toBeGreaterThanOrEqual(originalBottomSeq)
  })
})
