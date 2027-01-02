import type { Locator, Page } from '@playwright/test'
import { rmSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { frontendRoot } from '~/test-support/sourceTree'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { test } from './fixtures'
import { createWorkspaceViaAPI, openAgentViaAPI } from './helpers/api'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { captureClipboardText } from './helpers/clipboardCapture'
import { selectedAgentTab } from './helpers/nativeScenario'
import { editToolCall } from './helpers/providerToolCalls'
import { createTestDirectory } from './helpers/runDirectory'
import { QUICK_BROWN_FOX, sayExactly, sendScriptedMarkdownTurn, sendScriptedTurn } from './helpers/scriptedTurn'
import { selectedText } from './helpers/selection'
import { waitTimeoutBeforeTestDeadline } from './helpers/testDeadline'
import { expectToastRecorded } from './helpers/toast'
import { agentTabs, ASSISTANT_BUBBLE_SELECTOR, clickTreeContextItem, composerEditor, firstAssistantMessageRow, loginViaToken, messageBubbles, openFileInDiffMode, openTreeContextMenu, openWorkspace, readAttached, sendMessage, stableBox, tabById, treeMenuItem, treeRow, waitForAgentIdle } from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { showWorkspaceWithAgents } from './helpers/workspace'
import { commitFile, initGitRepo } from './helpers/worktree'

/** The chips of the mentioned files in a composer. */
const fileMentions = (editor: Locator) => editor.locator('[data-leapmux-mention="file"]')

test.describe('Quote and Mention', () => {
  // The mention tests reach files of the frontend directory through the file tree.
  test.use({ agentWorkingDir: frontendRoot })

  test('reply button on assistant message inserts quoted text into editor', async ({ page, authenticatedWorkspace, modelScript }) => {
    const editor = composerEditor(page)

    // Send a message and wait for the assistant to reply
    await sendScriptedTurn(page, modelScript, sayExactly('Hello world'))

    // Find the assistant MESSAGE row -- not merely the first agent bubble, which
    // can be a notice or turn-end divider with no reply button on it.
    const messageRow = firstAssistantMessageRow(page)
    await expect(messageRow).toBeVisible()

    // Hover the row to reveal the reply button (it's hidden by default via opacity: 0)
    await messageRow.hover()

    // The reply button should become visible
    const replyButton = messageRow.locator('[data-testid="message-quote"]')
    await expect(replyButton).toBeVisible()

    // Click the reply button
    await replyButton.click()

    // Verify the editor now contains a blockquote (Milkdown renders > text as <blockquote>)
    await expect(editor.locator('blockquote')).toBeVisible()
  })

  test('cursor lands outside blockquote after quoting', async ({ page, authenticatedWorkspace, modelScript }) => {
    const editor = composerEditor(page)

    // Send a message and wait for the assistant to reply
    await sendScriptedTurn(page, modelScript, sayExactly('Hello world'))

    // Find an assistant bubble and click the quote button
    const messageRow = firstAssistantMessageRow(page)
    await expect(messageRow).toBeVisible()
    await messageRow.hover()
    const quoteButton = messageRow.locator('[data-testid="message-quote"]')
    await expect(quoteButton).toBeVisible()
    await quoteButton.click()

    // Verify the blockquote was inserted
    await expect(editor.locator('blockquote')).toBeVisible()

    // Type some text — it should appear OUTSIDE the blockquote (in a new paragraph)
    await page.keyboard.type('my follow-up')

    // The typed text should not be inside the blockquote
    const blockquoteText = await editor.locator('blockquote').textContent()
    const editorText = await editor.textContent()
    expect(editorText).toContain('my follow-up')
    expect(blockquoteText).not.toContain('my follow-up')
  })

  test('pastes a whole assistant message into the draft', async ({ page, authenticatedWorkspace, modelScript }) => {
    await sendScriptedTurn(page, modelScript, sayExactly(QUICK_BROWN_FOX))
    const message = firstAssistantMessageRow(page)
    await message.hover()
    await message.getByTestId('message-paste').click()

    const editor = composerEditor(page)
    await expect(editor).toBeFocused()
    await expect(editor).toContainText(QUICK_BROWN_FOX)
    await expect(editor.locator('blockquote')).toHaveCount(0)
  })

  test('pastes literal Markdown punctuation as prose', async ({ page, authenticatedWorkspace, modelScript }) => {
    await sendScriptedMarkdownTurn(page, modelScript, {
      prompt: 'Show literal Markdown punctuation.',
      answer: '\\# Heading with \\*literal stars\\*',
    })
    const paragraph = firstAssistantMessageRow(page).locator('[data-testid="message-content"] p')
    await expect(paragraph).toHaveText('# Heading with *literal stars*')
    await readAttached(paragraph, 'the literal Markdown selection', (matches) => {
      const element = matches.find(match => match.isConnected)
      const node = element?.firstChild
      if (!element || !node)
        return null
      const selection = window.getSelection()!
      selection.setBaseAndExtent(node, 0, node, node.textContent!.length)
      element.dispatchEvent(new MouseEvent('mouseup', { bubbles: true }))
      return selection.toString() || null
    })
    await page.getByTestId('paste-selection-button').click()

    const editor = composerEditor(page)
    await expect(editor.locator('p')).toHaveText('# Heading with *literal stars*')
    await expect(editor.locator('h1, em')).toHaveCount(0)
  })

  test('text selection copy button copies to clipboard', async ({ page, authenticatedWorkspace, modelScript }) => {
    // Send a message and wait for the assistant to reply
    await sendScriptedTurn(page, modelScript, sayExactly(QUICK_BROWN_FOX))

    // Find the assistant message content
    const assistantBubble = firstAssistantMessageRow(page).locator(ASSISTANT_BUBBLE_SELECTOR)
    await expect(assistantBubble).toBeVisible()

    const messageContent = assistantBubble.locator('[data-testid="message-content"]')

    // Triple-click to select the message block and show its Copy control.
    await messageContent.click({ clickCount: 3 })

    // The copy button should appear
    const copyButton = page.locator('[data-testid="copy-selection-button"]')
    await expect(copyButton).toBeVisible()

    // Click the copy button
    const clipboardText = await captureClipboardText(page, () => copyButton.click())

    // Clipboard should contain the selected text
    // Chromium can include the adjacent duration in a block selection.
    expect(clipboardText).toContain(QUICK_BROWN_FOX)
  })

  // A non-secure origin -- plain http:// on a LAN, which is how the app is read
  // on a phone -- exposes no `navigator.clipboard` at all. The harness serves on
  // localhost, which is always secure, so the property is taken away here
  // instead. `~/lib/clipboard` then falls back to `execCommand`, which is the
  // only path that copies anything there.
  test('text selection copy button copies with no Clipboard API', async ({ page, authenticatedWorkspace, modelScript }) => {
    await sendScriptedTurn(page, modelScript, sayExactly(QUICK_BROWN_FOX))

    const assistantBubble = firstAssistantMessageRow(page).locator(ASSISTANT_BUBBLE_SELECTOR)
    await expect(assistantBubble).toBeVisible()
    const messageContent = assistantBubble.locator('[data-testid="message-content"]')

    // Hide the API so the application must use its native legacy copy path.
    await page.evaluate(() => {
      Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined })
    })

    await messageContent.click({ clickCount: 3 })
    const copyButton = page.locator('[data-testid="copy-selection-button"]')
    await expect(copyButton).toBeVisible()
    const clipboardText = await captureClipboardText(page, () => copyButton.click())

    // The popover closes only on a write that landed, so its absence is the
    // app agreeing that something was copied.
    await expect(copyButton).toBeHidden()

    expect(clipboardText).toContain(QUICK_BROWN_FOX)
  })

  // Both paths gone. Clearing the highlight and closing the popover is what the
  // app uses to say "copied", so a failed write must do neither -- and must say
  // why, because a Copy button that silently does nothing reads as a dead button.
  test('text selection copy button keeps the selection and says why when nothing can copy', async ({ page, authenticatedWorkspace, modelScript }) => {
    await sendScriptedTurn(page, modelScript, sayExactly(QUICK_BROWN_FOX))

    const assistantBubble = firstAssistantMessageRow(page).locator(ASSISTANT_BUBBLE_SELECTOR)
    await expect(assistantBubble).toBeVisible()
    const messageContent = assistantBubble.locator('[data-testid="message-content"]')

    await page.evaluate(() => {
      Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined })
      document.execCommand = () => false
    })

    await messageContent.click({ clickCount: 3 })
    const copyButton = page.locator('[data-testid="copy-selection-button"]')
    await expect(copyButton).toBeVisible()
    await copyButton.click()

    await expectToastRecorded(page, 'Could not copy')
    // The popover stays up, so the button is still there to try again...
    await expect(copyButton).toBeVisible()
    // ...and so is the text it acts on.
    const selected = await selectedText(page)
    expect(selected).toContain('quick brown fox')
  })

  test('text selection in chat message shows quote popover', async ({ page, authenticatedWorkspace, modelScript }) => {
    const editor = composerEditor(page)

    // Send a message and wait for the assistant to reply
    await sendScriptedTurn(page, modelScript, sayExactly(QUICK_BROWN_FOX))

    // Find the assistant message content
    const assistantBubble = firstAssistantMessageRow(page).locator(ASSISTANT_BUBBLE_SELECTOR)
    await expect(assistantBubble).toBeVisible()

    const messageContent = assistantBubble.locator('[data-testid="message-content"]')

    // Triple-click to select all text in the message (triggers mouseup → popover)
    await messageContent.click({ clickCount: 3 })

    // The quote popover should appear
    const quoteButton = page.locator('[data-testid="quote-selection-button"]')
    await expect(quoteButton).toBeVisible()

    // Click the quote button
    await quoteButton.click()

    // Verify the editor now contains a blockquote (Milkdown renders > text as <blockquote>)
    await expect(editor.locator('blockquote')).toBeVisible()
    await expect(editor).toBeFocused()
    await page.keyboard.type('My question about the selection')
    await expect(editor.locator(':scope > p').last()).toHaveText('My question about the selection')
  })

  test('AtSign mention button in DirectoryTree context menu', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    // Ensure an agent tab exists and the editor is ready
    const editor = composerEditor(page)
    await expect(editor).toBeVisible()

    // Wait for the file tree to load — package.json should be visible
    const row = treeRow(page, 'package.json')
    await expect(row).toBeVisible()

    // Open the menu and click "Mention in chat" as one retried unit: the
    // sidebar element is rebuilt when the active tab context changes, which
    // unmounts an already-open menu.
    await clickTreeContextItem(row, 'tree-mention-button')

    // A mention is a chip with the path relative to the working directory.
    await expect(fileMentions(editor)).toHaveText('package.json')
  })

  test('keeps Mention and path copying in file and directory menus', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    await expect(composerEditor(page)).toBeEditable()

    for (const [name, subject] of [
      ['package.json', 'file'],
      ['src', 'directory'],
    ]) {
      const row = treeRow(page, name!)
      await openTreeContextMenu(row, 'tree-mention-button')
      await expect(treeMenuItem(row, 'tree-mention-button')).toBeEnabled()
      await expect(treeMenuItem(row, 'tree-copy-path-button')).toBeEnabled()
      await expect(treeMenuItem(row, 'tree-copy-relative-path-button')).toBeEnabled()
      for (const action of ['Quote', 'Copy', 'Paste']) {
        await expect(row.getByRole('menuitem', { name: `${action} ${subject} reference`, exact: true })).toHaveCount(0)
      }
      await page.keyboard.press('Escape')
    }
  })

  test('shows and uses the visible agent on the source checkout', async ({ page, leapmuxServer }) => {
    const checkout = createTestDirectory('leapmux-selection-checkout-')
    const other = createTestDirectory('leapmux-selection-other-')
    try {
      const excerpt = 'export const checkoutExcerpt = 42'
      initGitRepo(checkout)
      commitFile(checkout, 'example.ts', `${excerpt}\n`, 'initial')
      initGitRepo(other)
      commitFile(other, 'other.ts', 'export const other = 0\n', 'initial')
      const workspaceId = await createWorkspaceViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, 'Selection destination')
      const cli = await mintCLITokenForAdmin(leapmuxServer)
      const initial = await runCLI(cli, ['layout', 'get', workspaceId]) as { root_node_id: string }
      await runCLI(cli, [
        'tile',
        'split',
        initial.root_node_id,
        '--direction',
        'horizontal',
      ])
      const layout = await runCLI(cli, ['layout', 'get', workspaceId]) as { tree: { children: { node_id: string }[] } }
      const [sourceTile, matchingTile] = layout.tree.children
      const matching = await openAgentViaAPI(leapmuxServer, workspaceId, checkout, {
        tileId: matchingTile!.node_id,
        title: 'Matching checkout',
      })
      const recent = await openAgentViaAPI(leapmuxServer, workspaceId, other, {
        tileId: sourceTile!.node_id,
        title: 'Recent agent',
      })
      await waitForAgentStartupViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, leapmuxServer.workerId, workspaceId)
      await loginViaToken(page, leapmuxServer.adminToken)
      await openWorkspace(page, workspaceId)
      await tabById(page, matching).click()
      await tabById(page, recent).click()
      await runCLI(cli, [
        'file',
        'open',
        join(checkout, 'example.ts'),
        '--workspace',
        workspaceId,
        '--tile',
        sourceTile!.node_id,
        '--no-focus',
      ])

      // A CLI reveal can reach the browser before the tab placement.
      // Select the file after the tab appears so the quote has a visible source.
      const fileTab = page.getByRole('tab', { name: 'example.ts', exact: true })
      await fileTab.click()
      const viewer = page.locator('[data-testid="file-viewer-content"]:visible')
      await expect(viewer.locator('diffs-container [data-line-num="1"]', { hasText: excerpt })).toBeVisible()
      await viewer.evaluate((element) => {
        const line = element.querySelector('diffs-container')?.shadowRoot?.querySelector('[data-line-num="1"]')
        if (!line)
          throw new Error('The highlighted file line is unavailable.')
        const range = document.createRange()
        range.selectNodeContents(line)
        const selection = window.getSelection()!
        selection.removeAllRanges()
        selection.addRange(range)
        document.dispatchEvent(new Event('selectionchange'))
        line.dispatchEvent(new MouseEvent('mouseup', { bubbles: true, composed: true }))
      })
      const quote = page.getByTestId('quote-selection-button')
      await expect(quote).toHaveAccessibleName('Quote → Matching checkout')
      await quote.hover()
      await expect(page.getByRole('tooltip').filter({ hasText: 'Quote → Matching checkout' })).toBeVisible()
      await quote.click()
      const editor = composerEditor(page)
      await expect(editor).toBeFocused()
      await expect(editor).toContainText('From @example.ts (Line 1)')
      await expect(editor).toContainText(excerpt)

      await editor.fill('Review this file')
      await tabById(page, recent).click()
      await expect(editor).toBeEditable()
      await editor.fill('Draft on the other checkout')
      await fileTab.click()
      await page.getByTestId('file-actions-trigger').click()
      const mention = page.getByTestId('file-actions-mention-button')
      await mention.hover()
      await expect(page.getByRole('tooltip').filter({ hasText: 'Mention in Chat → Matching checkout' })).toBeVisible()
      await mention.click()
      await expect(editor).toBeFocused()
      await expect(editor.locator(':scope > p')).toHaveText('Review this file example.ts')
      await expect(fileMentions(editor)).toHaveText(['example.ts'])

      await tabById(page, recent).click()
      await expect(editor.locator(':scope > p')).toHaveText('Draft on the other checkout')
      await fileTab.click()
      await clickTreeContextItem(treeRow(page, 'example.ts'), 'tree-mention-button')
      await expect(editor).toBeFocused()
      await expect(editor.locator(':scope > p')).toHaveText('Review this file example.ts example.ts')
      await expect(fileMentions(editor)).toHaveText(['example.ts', 'example.ts'])

      await tabById(page, recent).click()
      await expect(editor.locator(':scope > p')).toHaveText('Draft on the other checkout')
    }
    finally {
      rmSync(checkout, { recursive: true, force: true })
      rmSync(other, { recursive: true, force: true })
    }
  })

  /**
   * Drag down the line numbers from `fromLine` to `toLine` inside `viewer`, and return the center of
   * the line number where the drag ended.
   */
  async function dragLineNumbers(page: Page, viewer: Locator, fromLine: number, toLine: number): Promise<{ x: number, y: number }> {
    const lineNumber = (line: number) => viewer.locator(`[data-column-number="${line}"]`).filter({ visible: true }).first()
    // The viewer can replace its lines right after the first render. One read of the box can then
    // return null, because the element that it found is gone.
    const from = await stableBox(lineNumber(fromLine))
    const to = await stableBox(lineNumber(toLine))
    const end = { x: to.x + to.width / 2, y: to.y + to.height / 2 }
    await page.mouse.move(from.x + from.width / 2, from.y + from.height / 2)
    await page.mouse.down()
    await page.mouse.move(end.x, end.y, { steps: 10 })
    await page.mouse.up()
    return end
  }

  /** Expect the selection toolbar right of `end` and just above its line, not at the right edge of the view. */
  async function expectToolbarAt(page: Page, end: { x: number, y: number }): Promise<void> {
    const toolbar = page.getByTestId('quote-selection-popover')
    await expect(toolbar).toBeVisible()
    const box = await toolbar.boundingBox()
    expect(box).not.toBeNull()
    expect(box!.x).toBeGreaterThan(end.x - 4)
    expect(box!.x - end.x).toBeLessThan(40)
    expect(box!.y + box!.height).toBeLessThanOrEqual(end.y)
    expect(end.y - (box!.y + box!.height)).toBeLessThan(40)
  }

  test('selects lines of a diff by a drag down the line numbers, shows the toolbar where the drag ended, and quotes the lines', async ({ page, leapmuxServer }) => {
    const dir = createTestDirectory('leapmux-e2e-diff-gutter-')
    try {
      initGitRepo(dir)
      commitFile(dir, 'sign.go', 'package sign\n', 'initial')
      writeFileSync(join(dir, 'sign.go'), [
        'package sign',
        '',
        'func verify(secret, payload []byte, header string) bool {',
        '\tmac := hmac.New(sha256.New, secret)',
        '\tmac.Write(payload)',
        '\treturn header == hex.EncodeToString(mac.Sum(nil))',
        '}',
        '',
      ].join('\n'))
      await showWorkspaceWithAgents(page, leapmuxServer, 'Diff Gutter', { workingDir: dir })
      await openFileInDiffMode(page, 'changed', 'sign.go')

      const viewer = page.locator('[data-testid="file-viewer-content"]:visible')
      const end = await dragLineNumbers(page, viewer, 4, 6)
      await expectToolbarAt(page, end)

      await page.getByTestId('quote-selection-button').click()
      const editor = composerEditor(page)
      await expect(editor).toContainText('From @sign.go (Line 4-6)')
      await expect(editor).toContainText('hmac.New(sha256.New, secret)')
      await expect(editor).toContainText('mac.Write(payload)')
      await expect(editor).toContainText('return header == hex.EncodeToString(mac.Sum(nil))')
      await expect(editor).not.toContainText('func verify')
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  test('shows the toolbar of a line selection in the file view where the drag ended', async ({ page, leapmuxServer }) => {
    const dir = createTestDirectory('leapmux-e2e-file-gutter-')
    try {
      initGitRepo(dir)
      commitFile(dir, 'notes.txt', [
        'first line',
        'second line',
        'third line',
        'fourth line',
        '',
      ].join('\n'), 'initial')
      await showWorkspaceWithAgents(page, leapmuxServer, 'File Gutter', { workingDir: dir })
      await treeRow(page, 'notes.txt').click()

      const viewer = page.locator('[data-testid="file-viewer-content"]:visible')
      const end = await dragLineNumbers(page, viewer, 1, 3)
      await expectToolbarAt(page, end)

      await page.getByTestId('quote-selection-button').click()
      const editor = composerEditor(page)
      await expect(editor).toContainText('From @notes.txt (Line 1-3)')
      await expect(editor).toContainText('third line')
      await expect(editor).not.toContainText('fourth line')
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })

  test('AtSign mention button in file view toolbar', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    // Ensure an agent tab exists and click it to populate MRU
    const agentTab = agentTabs(page)
    await expect(agentTab).toBeVisible()
    await agentTab.click()

    const editor = composerEditor(page)
    await expect(editor).toBeVisible()

    // Wait for the file tree to load
    await expect(treeRow(page, 'package.json')).toBeVisible()

    // Click on package.json to open it as a file tab
    await treeRow(page, 'package.json').click()

    // Wait for the file tab to appear and become active
    const fileTab = page.locator('[data-testid="tab"][data-tab-type="file"]')
    await expect(fileTab).toBeVisible()

    // Wait for the file content to load: its numbered lines render with it.
    await expect(page.locator('[data-line-num]:visible').first()).toBeVisible()

    // The mention action lives in the file viewer's actions dropdown, so
    // open that first. (This spec was still looking for a floating-toolbar
    // `file-mention-button`, a testid that no longer exists anywhere in src;
    // 014-workspace-archive has the current shape.)
    await page.locator('[data-testid="file-actions-trigger"]').click()
    const mentionButton = page.locator('[data-testid="file-actions-mention-button"]')
    await expect(mentionButton).toBeVisible()

    // Click the mention button
    await mentionButton.click()

    // Wait for the agent tab to become active (tab switch + component mount)
    await expect(selectedAgentTab(page)).toBeVisible()

    // The draft holds a chip for the file.
    await expect(fileMentions(editor)).toHaveText('package.json')
  })

  test('file view mention preserves existing editor draft', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    // Ensure an agent tab exists and click it to populate MRU
    const agentTab = agentTabs(page)
    await expect(agentTab).toBeVisible()
    await agentTab.click()

    const editor = composerEditor(page)
    await expect(editor).toBeVisible()

    // Type some draft text into the editor
    await editor.click()
    await editor.pressSequentially('my draft text')

    // Wait for the file tree to load
    await expect(treeRow(page, 'package.json')).toBeVisible()

    // Click on package.json to open it as a file tab
    await treeRow(page, 'package.json').click()

    const fileTab = page.locator('[data-testid="tab"][data-tab-type="file"]')
    await expect(fileTab).toBeVisible()
    await expect(page.locator('[data-line-num]:visible').first()).toBeVisible()

    // Mention lives in the file viewer's actions dropdown — see the note on
    // the previous test for why this is not the toolbar button it once was.
    await page.locator('[data-testid="file-actions-trigger"]').click()
    const mentionButton = page.locator('[data-testid="file-actions-mention-button"]')
    await expect(mentionButton).toBeVisible()
    await mentionButton.click()

    // Wait for the agent tab to become active
    await expect(selectedAgentTab(page)).toBeVisible()

    // Verify the editor still contains the draft text AND the mention
    await expect(editor.locator(':scope > p')).toHaveText('my draft text package.json')
    await expect(fileMentions(editor)).toHaveText(['package.json'])
  })

  test('multiple tree mentions are space-separated', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    // Ensure an agent tab exists and the editor is ready
    const editor = composerEditor(page)
    await expect(editor).toBeVisible()

    // Wait for the file tree to load — package.json should be visible
    const row1 = treeRow(page, 'package.json')
    await expect(row1).toBeVisible()

    // First mention: open the context menu and click mention for package.json
    await clickTreeContextItem(row1, 'tree-mention-button')
    await expect(fileMentions(editor)).toHaveText('package.json')

    // Wait for the first context menu to fully close before interacting with the next node
    await expect(page.locator('[data-testid="tree-mention-button"]:visible')).toHaveCount(0)

    // Second mention: open the context menu and click mention for tsconfig.json
    await clickTreeContextItem(treeRow(page, 'tsconfig.json'), 'tree-mention-button')

    // Both mentions should be present and space-separated (not double-newline separated)
    await expect(editor.locator(':scope > p')).toHaveText('package.json tsconfig.json')
    await expect(fileMentions(editor)).toHaveText(['package.json', 'tsconfig.json'])
  })

  test('text selection quote in file view inserts with file path and line numbers', async ({ page, authenticatedWorkspace }) => {
    void authenticatedWorkspace
    // Ensure an agent tab exists and click it to populate MRU
    const agentTab = agentTabs(page)
    await expect(agentTab).toBeVisible()
    await agentTab.click()

    const editor = composerEditor(page)
    await expect(editor).toBeVisible()

    // Wait for the file tree to load
    const row = treeRow(page, 'package.json')
    await expect(row).toBeVisible()

    // Click on package.json to open it as a file tab
    await row.click()

    // Wait for the file tab and content to load
    const fileTab = page.locator('[data-testid="tab"][data-tab-type="file"]')
    await expect(fileTab).toBeVisible()

    // Wait for line-numbered content to appear inside Pierre's open Shadow DOM.
    const lineElements = page.locator('diffs-container [data-line][data-line-num]:visible')
    await expect(lineElements.first()).toBeVisible()
    const targetLine = lineElements.nth(2)
    const expectedLineText = ((await targetLine.textContent()) ?? '').trim()
    expect(expectedLineText.length).toBeGreaterThan(0)

    // Triple-click a line to select text, retried as ONE unit with the popover
    // it is supposed to raise. The viewer re-renders as syntax highlighting
    // and the diff toolbar settle, and a click that lands mid-render selects
    // nothing -- leaving the quote button to time out with no clue that the
    // selection never happened.
    // nth(2) avoids the floating DiffModeToolbar at the top.
    //
    // Each attempt reads the button at once and clicks only while it is
    // hidden. The popover shows a frame after the release, so the attempt that
    // clicks fails its read, and the next attempt finds the button and does not
    // click again: a click on a shown popover would clear the selection that
    // raised it. The loop ends before the test deadline with its own message.
    const quoteButton = page.locator('[data-testid="quote-selection-button"]')
    await expect(async () => {
      if (!await quoteButton.isVisible())
        await targetLine.click({ clickCount: 3 })
      expect(await quoteButton.isVisible(), 'the triple click raises the quote button').toBe(true)
    }).toPass({
      intervals: [250, 500],
      timeout: waitTimeoutBeforeTestDeadline(),
    })

    // Click the quote button
    await quoteButton.click()

    // Wait for the agent tab to become active (tab switch + component mount)
    await expect(selectedAgentTab(page)).toBeVisible()

    // Verify the editor contains the expected format with "From @package.json (Line ...)" and the quoted text
    await expect(editor).toContainText('From @package.json (Line ')
    await expect(editor).toContainText(expectedLineText)
    await expect(editor).toBeFocused()
    await page.keyboard.type('Review this selection')
    await expect(editor.locator(':scope > p').last()).toHaveText('Review this selection')
  })

  test('quotes a text selection from a chat diff view into the composer editor', async ({ page, leapmuxServer, modelScript }) => {
    const dir = createTestDirectory('leapmux-e2e-diff-quote-')
    try {
      const samplePath = join(dir, 'sample.ts')
      writeFileSync(samplePath, 'const oldQuoteValue = 1\nconst keptQuoteValue = 2\n')

      const workspaceId = await createWorkspaceViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, 'Diff Quote')
      await openAgentViaAPI(leapmuxServer, workspaceId, dir, {
        optionValues: { permissionMode: 'bypassPermissions' },
      })
      await waitForAgentStartupViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, leapmuxServer.workerId, workspaceId)
      await loginViaToken(page, leapmuxServer.adminToken)
      await openWorkspace(page, workspaceId)

      const editor = composerEditor(page)
      await expect(editor).toBeVisible()

      await modelScript.queue({
        toolCalls: [
          editToolCall(AgentProvider.CLAUDE_CODE, 'quote-diff-edit', {
            path: samplePath,
            before: 'const oldQuoteValue = 1',
            after: 'const newQuoteValue = 42',
          }),
        ],
      })
      const done = await modelScript.queue({ text: 'Updated sample.ts.' })
      await sendMessage(page, modelScript.prompt('Update sample.ts.'))
      await modelScript.waitForSteps(done + 1)
      await waitForAgentIdle(page)

      const diff = messageBubbles(page).locator('[data-file-diff]:visible').first()
      await expect(diff).toBeVisible()
      const diffLine = diff.locator('[data-line]:visible', { hasText: 'newQuoteValue' }).first()
      await expect(diffLine).toBeVisible()

      const quoteButton = page.locator('[data-testid="quote-selection-button"]')
      await expect(async () => {
        if (!await quoteButton.isVisible())
          await diffLine.click({ clickCount: 3 })
        expect(await quoteButton.isVisible(), 'the triple click inside DiffView Shadow DOM raises the quote button').toBe(true)
      }).toPass({
        intervals: [250, 500],
        timeout: waitTimeoutBeforeTestDeadline(),
      })

      await quoteButton.click()

      const blockquote = editor.locator('blockquote')
      await expect(blockquote).toBeVisible()
      await expect(blockquote.locator('pre code')).toContainText('const newQuoteValue = 42')
      await expect(editor).toContainText('From @sample.ts (Line 1)')
    }
    finally {
      rmSync(dir, { recursive: true, force: true })
    }
  })
})
