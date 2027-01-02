import type { Locator, Page } from '@playwright/test'
import type { ServerInfo } from './fixtures'
import { readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { DESKTOP, EXPORT_BUTTON_CENTER, writeComputerScene } from '../../scripts/site-media/computerDesktop'
import { capturePhase2 } from '../../scripts/site-media/phase2'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { escapeRegExp } from '../../src/lib/regexp'
import { test } from './fixtures'
import { openAgentViaAPI } from './helpers/api'
import { chooseInNewTabMenu, openBrowserPageViaUI, pickPageElement } from './helpers/browserTabs'
import { mintCLITokenForAdmin, mintInteractiveOAuthCLI, runCLI } from './helpers/cli'
import { bindComputerAgentViaUI, computerPane, openComputerTabViaUI, setWorkerComputerPolicy, startFakeComputerCompanion, waitForComputerFrame } from './helpers/computerTabs'
import { readToolCall } from './helpers/providerToolCalls'
import { createTestDirectory } from './helpers/runDirectory'
import { sendScriptedMarkdownTurn, sendScriptedTurn } from './helpers/scriptedTurn'
import { askSideChat, expectSideChatAnswers, floatingSideChat } from './helpers/sideChats'
import { typeInTerminal, waitForTerminalReady, waitForTerminalText } from './helpers/terminal'
import { pickPageUrl } from './helpers/testPages'
import { selectLines, selectText } from './helpers/textSelection'
import { assistantBubbles, composerEditor, tabById, visibleOnly } from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { commitFile, createGitRepo, git } from './helpers/worktree'

test.use({ deviceScaleFactor: 2 })

/** The card of a side chat on screen. One file can hold its card twice, in the plain and in the highlighted body. */
const card = (page: Page) => visibleOnly(page.getByTestId('side-chat-card'))

/** The field of the next question. */
const sideChatField = (host: Locator) => host.getByTestId('side-chat-editor').locator('[contenteditable="true"]')

/** Selects the word `text` of the active terminal by a double click, as a user does. */
async function selectTerminalWord(page: Page, text: string): Promise<void> {
  await waitForTerminalText(page, text)
  const point = await page.evaluate(word => (window as unknown as {
    __activeTerminalPointAt: (word: string) => { x: number, y: number } | null
  }).__activeTerminalPointAt(word), text)
  if (!point)
    throw new Error(`The terminal shows no ${text}.`)
  await page.mouse.dblclick(point.x, point.y)
  await expect(page.getByTestId('side-chat-selection-button')).toBeVisible()
}

/** Opens an agent, waits until it runs, and selects its tab. Returns its ID. */
async function openAgentTab(page: Page, server: ServerInfo, workspaceId: string, repo: string, title: string): Promise<string> {
  const agentId = await openAgentViaAPI(server, workspaceId, repo, { title })
  await waitForAgentStartupViaAPI(server.hubUrl, server.adminToken, server.workerId, workspaceId)
  await tabById(page, agentId).click()
  return agentId
}

async function openSideChatsTab(page: Page): Promise<Locator> {
  await chooseInNewTabMenu(page, 'menu-open-side-chats')
  const tab = visibleOnly(page.getByTestId('side-chats-tab'))
  await expect(tab).toBeVisible()
  return tab
}

test('keeps one conversation between the lines of a diff, in the tab, and after a reload', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
  const { dataDir } = leapmuxServer
  const { workspaceId } = authenticatedEmptyWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const repo = createGitRepo(dataDir, 'side-chat-diff')
  const before = 'package retry\n\nfunc delay(attempt int) int {\n\tdelay := base << min(attempt, 10)\n\treturn delay\n}\n'
  commitFile(repo, 'src/backoff.go', before, 'Add the backoff')
  git(repo, ['checkout', '-b', 'feat/retry-jitter'])
  commitFile(repo, 'src/backoff.go', before.replace('\tdelay := base << min(attempt, 10)\n\treturn delay\n', '\tceiling := min(base<<min(attempt, 10), limit)\n\treturn rand.N(ceiling + 1)\n'), 'Use full jitter')
  const agentId = await openAgentTab(page, leapmuxServer, workspaceId, repo, 'Retry jitter')
  await sendScriptedTurn(page, modelScript)
  const transcript = () => runCLI(cli, ['agent', 'messages', agentId, '--raw'])
  const transcriptBefore = await transcript()

  await page.getByTestId('files-filter-branch').click()
  await page.getByRole('radiogroup', { name: 'View Mode' }).getByRole('radio', { name: 'Flat List' }).click()
  await page.getByTestId('files-flat-list').getByText('src/backoff.go').click()
  const viewer = visibleOnly(page.getByTestId('file-viewer-content'))
  await expect(viewer.locator('diffs-container[data-pierre-highlighted="true"]')).toBeVisible()

  // 1. Ask about two added lines, and then a follow-up.
  await selectLines(page, 4, 5, 'new')
  await page.getByTestId('side-chat-selection-button').click()
  await expect(card(page)).toBeVisible()
  await expect(card(page).getByText('Read-only')).toHaveClass(/badge/)
  await expect(card(page).getByTestId('side-chat-open-tab')).toBeDisabled()
  await capturePhase2(card(page), 'side-chat-compose')
  // The recent messages of the agent carry the marker of this scenario, so the questions need none.
  await modelScript.queue({ text: 'No. `min(attempt, 10)` limits the shift.' })
  await askSideChat(card(page), 'Can this overflow for a large attempt?')
  await expectSideChatAnswers(card(page), ['No. min(attempt, 10) limits the shift.'])
  await modelScript.queue({ text: 'The function never sees a negative attempt.' })
  await askSideChat(card(page), 'And a negative attempt?')
  const twoAnswers = ['limits the shift.', 'never sees a negative attempt.']
  await expectSideChatAnswers(card(page), twoAnswers)
  await capturePhase2(viewer, 'side-chat-inline')
  expect(await transcript(), 'a side chat never reaches the transcript').toEqual(transcriptBefore)

  // On a phone, a card between the lines covers the line numbers also, and both halves of a split diff.
  const desktopSize = page.viewportSize()!
  const expectFullWidth = (host: Locator) => expect.poll(async () => {
    const box = await host.boundingBox()
    return box && box.x >= 0 && box.x + box.width <= 390 ? box.width : 0
  }).toBeGreaterThan(355)
  await page.setViewportSize({ width: 390, height: 844 })
  await expectFullWidth(card(page))
  await visibleOnly(page.getByTestId('diff-mode-split')).click()
  await expectFullWidth(card(page))
  await page.setViewportSize(desktopSize)
  await expect.poll(async () => (await card(page).boundingBox())?.x ?? 0, 'a wide diff keeps the card in its half').toBeGreaterThan(desktopSize.width / 2)
  await visibleOnly(page.getByTestId('diff-mode-unified')).click()

  // 2. The working file is a side of the diff and keeps the card. HEAD hides it, and Show brings it back.
  const modes = visibleOnly(page.getByTestId('diff-mode-toolbar'))
  await modes.getByRole('button', { name: 'Working', exact: true }).click()
  await expectSideChatAnswers(card(page), twoAnswers)
  await expect(visibleOnly(page.getByTestId('review-hidden-side-chats'))).toHaveCount(0)
  // Somebody adds a line above the quoted ones. The card stays and says that the text is not there, in both views.
  const file = join(repo, 'src/backoff.go')
  const quoted = readFileSync(file, 'utf8')
  const movedBadge = card(page).getByTestId('anchor-moved')
  const source = card(page).getByTestId('side-chat-source')
  await expect(movedBadge).toHaveCount(0)
  await expect(source).not.toContainText('return rand.N(ceiling + 1)')
  writeFileSync(file, quoted.replace('func delay', '// delay gives the time before the next attempt.\nfunc delay'))
  await expect(movedBadge).toHaveText('Anchor moved')
  await expect(source).toContainText('return rand.N(ceiling + 1)')
  await movedBadge.hover()
  await expect(page.getByRole('tooltip')).toHaveText('These lines no longer hold the text that you selected.')
  await modes.getByTestId('diff-mode-unified').click()
  await expect(movedBadge).toHaveText('Anchor moved')
  await modes.getByRole('button', { name: 'Working', exact: true }).click()
  writeFileSync(file, quoted)
  await expect(movedBadge).toHaveCount(0)
  await expect(source).not.toContainText('return rand.N(ceiling + 1)')
  await expectSideChatAnswers(card(page), twoAnswers)
  await modes.getByRole('button', { name: 'HEAD', exact: true }).click()
  await expect(card(page)).toHaveCount(0)
  const hidden = visibleOnly(page.getByTestId('review-hidden-side-chats'))
  await expect(hidden).toContainText('1 side chat in another version')
  // The cards of a source file have the same width on a phone, for a side chat and for a comment.
  await page.setViewportSize({ width: 390, height: 844 })
  for (const action of ['side-chat-selection-button', 'comment-selection-button']) {
    await selectLines(page, 4, 5, 'new')
    await page.getByTestId(action).click()
    const slot = visibleOnly(page.getByTestId('inline-comment-slot-group'))
    await expectFullWidth(slot)
    if (action === 'comment-selection-button') {
      // A change of the layout builds the viewer again, and the unsaved comment stays.
      const editor = slot.locator('[contenteditable="true"]')
      await editor.fill('Name this limit.')
      for (const size of [desktopSize, { width: 390, height: 844 }]) {
        await page.setViewportSize(size)
        await expect(editor).toHaveText('Name this limit.')
      }
      await slot.getByRole('button', { name: 'Cancel' }).click()
      await slot.getByTestId('draft-comment-discard').click()
    }
    else {
      await slot.getByRole('button', { name: 'Cancel' }).click()
    }
    await expect(slot).toHaveCount(0)
  }
  await page.setViewportSize(desktopSize)
  await hidden.getByRole('button').click()
  await expectSideChatAnswers(card(page), twoAnswers)
  await expect(card(page)).toBeInViewport()

  // 3. The tab keeps the chat over a reload, which closes the card.
  await page.reload()
  await expect(tabById(page, agentId)).toBeVisible()
  const tab = await openSideChatsTab(page)
  const row = tab.getByTestId('side-chats-row')
  await expect(row).toHaveCount(1)
  await expect(row).toContainText('Can this overflow for a large attempt?')
  await expect(row).toContainText('src/backoff.go, lines 4-5')
  await row.click()
  const detail = tab.getByTestId('side-chats-detail')
  await expectSideChatAnswers(detail, twoAnswers)
  await modelScript.queue({ text: 'The unit is milliseconds.' })
  await askSideChat(detail, 'What is the unit?')
  const threeAnswers = [...twoAnswers, 'The unit is milliseconds.']
  await expectSideChatAnswers(detail, threeAnswers)
  await expect(detail.getByText('The unit is milliseconds.'), 'the newest answer stays in view').toBeInViewport()
  await expect(sideChatField(detail), 'the user can type the next question at once').toBeFocused()
  await capturePhase2(tab, 'side-chats-tab')

  // 4. Back in the file, the same chat has all three turns.
  await detail.getByTestId('side-chats-show-source').click()
  await expectSideChatAnswers(card(page), threeAnswers)
  await expect(card(page)).toBeInViewport()

  // 5. A deletion in the tab also closes the card.
  await card(page).getByTestId('side-chat-open-tab').click()
  await expect(detail).toBeVisible()
  await detail.getByTestId('side-chats-delete').click()
  await page.getByTestId('side-chats-delete-confirm').click()
  await page.getByTestId('side-chats-delete-confirm').click()
  await expect(row).toHaveCount(0)
  await expect(tab.getByTestId('side-chats-empty')).toBeVisible()
  await expect(tab.getByTestId('side-chats-search'), 'the keyboard stays in the list after the deletion').toBeFocused()
  await visibleOnly(page.getByRole('tab', { name: /backoff\.go/ })).first().click()
  await expect(viewer).toBeVisible()
  await expect(card(page)).toHaveCount(0)
  expect(await transcript()).toEqual(transcriptBefore)
})

test('asks about a chat selection, an artifact, and a terminal, and sends a comment on terminal output', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
  const { workerId, dataDir } = leapmuxServer
  const { workspaceId } = authenticatedEmptyWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const repo = createGitRepo(dataDir, 'side-chat-surfaces')
  const agentId = await openAgentTab(page, leapmuxServer, workspaceId, repo, 'Retry jitter')
  const { id: terminalId } = await runCLI(cli, ['terminal', 'open', '--workspace', workspaceId, '--worker', workerId, '--dir', repo, '--title', 'Build Shell']) as { id: string }
  await tabById(page, agentId).click()
  await sendScriptedMarkdownTurn(page, modelScript, {
    prompt: 'Summarize the retry strategy.',
    answer: 'The worker retries three times with exponential backoff.\n\n```csv\nStage,Delay\nRetryAttempt,3000ms\n```',
  })
  const bubble = assistantBubbles(page).filter({ hasText: 'exponential backoff' }).first()

  /** Asks in the floating card about the present selection, and closes the card. */
  const askAbout = async (source: RegExp, excerpt: string, answer: string) => {
    await page.getByTestId('side-chat-selection-button').click()
    const chat = floatingSideChat(page)
    await expect(chat).toBeInViewport({ ratio: 1 })
    await expect(chat.getByTestId('side-chat-source')).toHaveText(source)
    await expect(chat.getByTestId('side-chat-source')).toContainText(excerpt)
    await modelScript.queue({ text: answer })
    await askSideChat(chat, modelScript.prompt(`Explain ${excerpt}.`))
    await expectSideChatAnswers(chat, [answer])
    return chat
  }

  await selectText(page, bubble, 'exponential backoff')
  const chat = await askAbout(/Retry jitter, message #\d+/, 'exponential backoff', 'Each delay doubles.')
  await capturePhase2(chat, 'side-chat-floating')
  // The answer made the card higher, and the whole message and the composer are still visible.
  const [cardBox, messageBox] = [(await chat.boundingBox())!, (await bubble.boundingBox())!]
  expect(cardBox.y + cardBox.height).toBeLessThanOrEqual(messageBox.y)
  expect(messageBox.y + messageBox.height).toBeLessThanOrEqual((await composerEditor(page).boundingBox())!.y)
  // An open card is no open menu: the composer still takes text, and the card moves by its title.
  const placed = (await chat.boundingBox())!
  const title = (await chat.getByText('Side Chat', { exact: true }).boundingBox())!
  await page.mouse.move(title.x + 5, title.y + 5)
  await page.mouse.down()
  await page.mouse.move(title.x - 55, title.y + 45, { steps: 5 })
  await page.mouse.up()
  await expect.poll(async () => {
    const moved = (await chat.boundingBox())!
    return [Math.round(moved.x - placed.x), Math.round(moved.y - placed.y)]
  }).toEqual([-60, 40])
  // The corner resizes it, and the question field stays at the bottom.
  const before = (await chat.boundingBox())!
  await page.mouse.move(before.x + before.width - 6, before.y + before.height - 6)
  await page.mouse.down()
  await page.mouse.move(before.x + before.width + 74, before.y + before.height + 24, { steps: 5 })
  await page.mouse.up()
  await expect.poll(async () => {
    const resized = (await chat.boundingBox())!
    const ask = (await chat.getByTestId('side-chat-ask').boundingBox())!
    return {
      moved: [Math.round(resized.x - before.x), Math.round(resized.y - before.y)],
      grown: [Math.round(resized.width - before.width), Math.round(resized.height - before.height)],
      askAtBottom: resized.y + resized.height - ask.y - ask.height < 24,
    }
  }).toEqual({ moved: [0, 0], grown: [80, 30], askAtBottom: true })
  // The wheel on the title makes it transparent, as for a floating window.
  await chat.getByText('Side Chat', { exact: true }).hover()
  await page.mouse.wheel(0, 100)
  await expect.poll(() => chat.evaluate(element => Number(getComputedStyle(element).opacity))).toBeCloseTo(0.95)
  // Paste into Chat puts the answer into the draft of the agent.
  await chat.getByTestId('side-chat-paste').click()
  await expect(composerEditor(page)).toContainText('Each delay doubles.')
  await composerEditor(page).fill('')
  await chat.getByTestId('side-chat-close').click()
  await expect(chat).toHaveCount(0)

  await bubble.getByRole('button', { name: 'Turn into Artifact' }).click()
  const artifact = visibleOnly(page.getByRole('region', { name: 'CSV table' }))
  await selectText(page, artifact.getByRole('cell', { name: 'RetryAttempt' }), 'RetryAttempt')
  await (await askAbout(/CSV table/, 'RetryAttempt', 'It is the first stage.')).getByTestId('side-chat-close').click()

  await tabById(page, terminalId).click()
  await waitForTerminalReady(page)
  await typeInTerminal(page, 'echo BACKOFF_\'\'FAILED_31')
  await selectTerminalWord(page, 'BACKOFF_FAILED_31')
  await (await askAbout(/Terminal Build Shell, 1 line/, 'BACKOFF_FAILED_31', 'The test needs a fixed seed.')).getByTestId('side-chat-close').click()

  // A comment on the same output reaches the agent with the selected text.
  await selectTerminalWord(page, 'BACKOFF_FAILED_31')
  await page.getByTestId('comment-selection-button').click()
  const popover = page.getByTestId('floating-comment-popover')
  await expect(popover).toContainText('Terminal Build Shell, 1 line')
  await expect(popover.locator('blockquote')).toHaveText('BACKOFF_FAILED_31')
  await capturePhase2(popover, 'terminal-comment')
  const comment = popover.locator('[contenteditable="true"]')
  await comment.click()
  await comment.fill(modelScript.prompt('Pass a fixed random source to this test.'))
  // The floating editor also keeps its text through a change of the layout.
  const wideSize = page.viewportSize()!
  for (const size of [{ width: 390, height: 844 }, wideSize]) {
    await page.setViewportSize(size)
    await expect(comment).toContainText('Pass a fixed random source to this test.')
  }
  await popover.getByTestId('draft-comment-submit').click()
  await expect(popover).toHaveCount(0)
  await page.getByTestId('titlebar-drafts-pill').click()
  const drawer = page.getByTestId('draft-comments-drawer')
  await expect(drawer.getByTestId('draft-comments-group')).toContainText('Build Shell')
  await capturePhase2(drawer, 'drafts-drawer')
  await modelScript.queue({ text: 'The test uses a fixed source now.' })
  await drawer.getByTestId('draft-drawer-send').click()
  await expect(drawer.getByTestId('draft-drawer-card')).toHaveCount(0)
  await tabById(page, agentId).click()
  await expect(assistantBubbles(page).filter({ hasText: 'The test uses a fixed source now.' })).toBeVisible()
  await expect(visibleOnly(page.locator('[data-chat-row-id]')).filter({ hasText: 'BACKOFF_FAILED_31' })).not.toHaveCount(0)
})

test('moves a floating card into the tab with its unsent text', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
  const { dataDir } = leapmuxServer
  const { workspaceId } = authenticatedEmptyWorkspace
  const agentId = await openAgentTab(page, leapmuxServer, workspaceId, createGitRepo(dataDir, 'side-chat-to-tab'), 'Retry jitter')
  await sendScriptedTurn(page, modelScript, { prompt: 'Name the retry policy.', answer: 'The retry policy is full jitter.' })
  await selectText(page, assistantBubbles(page).filter({ hasText: 'full jitter' }).first(), 'full jitter')
  await page.getByTestId('side-chat-selection-button').click()
  const chat = floatingSideChat(page)
  await modelScript.queue({ text: 'It spreads the load of the clients.' })
  await askSideChat(chat, modelScript.prompt('Why full jitter?'))
  await expectSideChatAnswers(chat, ['It spreads the load of the clients.'])
  await sideChatField(chat).fill('And with two clients?')
  await chat.getByTestId('side-chat-open-tab').click()
  const detail = visibleOnly(page.getByTestId('side-chats-tab')).getByTestId('side-chats-detail')
  await expect(chat).toHaveCount(0)
  await expectSideChatAnswers(detail, ['It spreads the load of the clients.'])
  await expect(sideChatField(detail)).toHaveText('And with two clients?')
  // The card does not come back with the tab of the agent.
  await tabById(page, agentId).click()
  await expect(assistantBubbles(page).filter({ hasText: 'full jitter' }).first()).toBeVisible()
  await expect(chat).toHaveCount(0)
})

test('asks about a desktop element and the text of a selected region', async ({ page, browser, authenticatedWorkspace, leapmuxServer, modelScript }) => {
  const cli = await mintInteractiveOAuthCLI(leapmuxServer)
  const scene = createTestDirectory('side-chat-screen-')
  await writeComputerScene(browser, scene, 'light')
  await setWorkerComputerPolicy(leapmuxServer, 'control')
  try {
    const companion = await startFakeComputerCompanion(leapmuxServer, cli, { scene })
    try {
      const id = await openComputerTabViaUI(page)
      const pane = computerPane(page, id)
      await waitForComputerFrame(page, id)
      await bindComputerAgentViaUI(page, id, authenticatedWorkspace.agentId)
      await pane.getByTestId('computer-take-control').click()
      const pick = pane.getByTestId('computer-pick-button')
      const popover = pane.getByTestId('computer-pick-popover')
      await pick.click()
      await expect(pick).toHaveAttribute('aria-pressed', 'true')
      const area = (await pane.getByTestId('computer-canvas').boundingBox())!
      const x = (px: number) => area.x + area.width * px / DESKTOP.width
      const y = (px: number) => area.y + area.height * px / DESKTOP.height
      await page.mouse.click(x(EXPORT_BUTTON_CENTER.x), y(EXPORT_BUTTON_CENTER.y))
      const note = modelScript.prompt('What does this button export?')
      await popover.getByTestId('computer-pick-note').fill(note)
      await popover.getByTestId('computer-pick-side-chat').click()
      const chat = floatingSideChat(page)
      await expect(chat.getByTestId('side-chat-source')).toContainText('button "Export CSV" in Billing on')
      await expect(sideChatField(chat)).toContainText(note, { useInnerText: true })
      await modelScript.queue({ text: 'A CSV file.' })
      await chat.getByTestId('side-chat-ask').click()
      await expectSideChatAnswers(chat, ['A CSV file.'])
      await chat.getByTestId('side-chat-close').click()
      await pick.click()
      await expect(pick).toHaveAttribute('aria-pressed', 'true')
      // The heading of the invoice list lies above the Export button.
      await page.mouse.move(x(256), y(112))
      await page.mouse.down()
      await page.mouse.move(x(664), y(164), { steps: 6 })
      await page.mouse.up()
      await expect(popover.getByTestId('computer-pick-ocr')).toContainText('Invoices')
      await popover.getByTestId('computer-pick-side-chat').click()
      await expect(chat.getByTestId('side-chat-source')).toContainText('Invoices')
      await expect(chat.getByTestId('side-chat-source').locator('img')).toHaveCount(0)
      await modelScript.queue({ text: 'December.' })
      await askSideChat(chat, modelScript.prompt('Which month?'))
      await expectSideChatAnswers(chat, ['December.'])
      await chat.getByTestId('side-chat-open-tab').click()
      const tab = visibleOnly(page.getByTestId('side-chats-tab'))
      await expect(tab.getByTestId('side-chats-row')).toHaveCount(2)
      await expect(tab.getByTestId('side-chats-row').first()).toContainText('Region')
      await expect(tab.getByTestId('side-chats-row').last()).toContainText('Export CSV')
    }
    finally {
      await companion.stop()
    }
  }
  finally {
    await setWorkerComputerPolicy(leapmuxServer, 'off')
  }
})

test('asks from the message menu, a picked Browser element, and the Quake terminal', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript, testPages }) => {
  const { dataDir } = leapmuxServer
  const { workspaceId } = authenticatedEmptyWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const repo = createGitRepo(dataDir, 'side-chat-menus')
  await openAgentTab(page, leapmuxServer, workspaceId, repo, 'Planner')
  await sendScriptedTurn(page, modelScript, { prompt: 'Name the retry policy.', answer: 'The retry policy is full jitter.' })
  const chat = floatingSideChat(page)
  const askAndClose = async (question: string, answer: string) => {
    await modelScript.queue({ text: answer })
    await askSideChat(chat, modelScript.prompt(question))
    await expectSideChatAnswers(chat, [answer])
    await chat.getByTestId('side-chat-close').click()
    await expect(chat).toHaveCount(0)
  }

  await assistantBubbles(page).filter({ hasText: 'full jitter' }).first().click({ button: 'right' })
  const menu = page.locator('[data-testid="message-context-menu"]:popover-open')
  await capturePhase2(menu, 'message-menu')
  await menu.getByTestId('message-menu-side-chat').click()
  await expect(chat.getByTestId('side-chat-source')).toHaveText(/Planner, message #\d+/)
  await expect(chat.getByTestId('side-chat-source')).toContainText('The retry policy is full jitter.')
  await askAndClose('Why full jitter?', 'It spreads the load.')

  // The shell of the folder slides over the tab.
  await page.keyboard.press('Control+Backquote')
  await expect(page.getByTestId('quake-panel')).toBeInViewport()
  await waitForTerminalReady(page)
  await typeInTerminal(page, 'echo QUAKE_\'\'OUTPUT_7')
  await selectTerminalWord(page, 'QUAKE_OUTPUT_7')
  await page.getByTestId('side-chat-selection-button').click()
  await expect(chat.getByTestId('side-chat-source')).toContainText('QUAKE_OUTPUT_7')
  await askAndClose('What printed this?', 'The echo command.')
  await page.getByRole('button', { name: 'Hide the Quake Terminal' }).click()

  const browserTabId = await openBrowserPageViaUI(page, pickPageUrl(testPages, 'plain.html'))
  const popover = await pickPageElement(page, cli, browserTabId, 'css=#plain')
  await capturePhase2(popover, 'browser-pick')
  await popover.getByTestId('browser-pick-side-chat').click()
  await expect(popover).toHaveCount(0)
  await expect(chat.getByTestId('side-chat-source')).toContainText('button "Plain button" on')
  await askAndClose('Is this button enabled?', 'Yes, it is enabled.')

  const tab = await openSideChatsTab(page)
  await expect(tab.getByTestId('side-chats-row')).toHaveCount(3)
  await expect(tab.getByTestId('side-chats-row').nth(0)).toContainText('button "Plain button" on')
  await expect(tab.getByTestId('side-chats-row').nth(1)).toContainText('Terminal')
  await expect(tab.getByTestId('side-chats-row').nth(2)).toContainText('Planner, message #')
})

test('shows the steps behind an answer, and answers with another provider, model, and effort', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
  const { dataDir } = leapmuxServer
  const { workspaceId } = authenticatedEmptyWorkspace
  const repo = createGitRepo(dataDir, 'side-chat-steps')
  commitFile(repo, 'src/backoff.go', 'package retry\n\nconst limit = 10\n', 'Add the limit')
  const agentId = await openAgentTab(page, leapmuxServer, workspaceId, repo, 'Retry jitter')
  await sendScriptedTurn(page, modelScript, { prompt: 'Name the retry policy.', answer: 'The retry policy is full jitter.' })
  await selectText(page, assistantBubbles(page).filter({ hasText: 'full jitter' }).first(), 'full jitter')
  await page.getByTestId('side-chat-selection-button').click()
  const chat = floatingSideChat(page)
  await expect(chat.getByTestId('side-chat-agent-trigger')).toContainText('About:')

  // 1. A remark and a file read come before the answer.
  const gate = 'side-chat-steps'
  await modelScript.queue(
    { text: 'Let me check the code.', toolCalls: [readToolCall(AgentProvider.CLAUDE_CODE, 'read-limit', join(repo, 'src/backoff.go'))] },
    { text: 'The limit is 10.', gate },
  )
  await askSideChat(chat, 'What is the limit?')
  await modelScript.waitForGate(gate)
  await expect(chat.getByTestId('side-chat-activity')).toContainText('src/backoff.go')
  await expect(chat.getByTestId('side-chat-answer')).toHaveText('')
  await expect(chat.getByTestId('side-chat-steps-toggle')).toHaveText('2 steps')
  await modelScript.releaseGate(gate)
  await expectSideChatAnswers(chat, ['The limit is 10.'])
  await expect(chat.getByTestId('side-chat-answer')).not.toContainText('Let me check')
  await expect(chat.getByTestId('side-chat-activity')).toHaveCount(0)
  const expectSteps = async (host: Locator) => {
    const toggle = host.getByTestId('side-chat-steps-toggle').first()
    await expect(toggle).toHaveText('2 steps')
    await toggle.click()
    const steps = host.getByTestId('side-chat-step-list').first()
    await expect(steps).toContainText('Let me check the code.')
    await expect(steps).toContainText('src/backoff.go')
    await expect(steps).toContainText('const limit = 10')
    await expect(steps).not.toContainText('The limit is 10.')
  }
  await expectSteps(chat)

  // 2. Another provider answers the follow-up, and the next one keeps it.
  await chat.getByTestId('launcher-model-picker-trigger').click()
  const menu = page.locator('[data-testid="launcher-model-picker-menu"]:popover-open')
  const modelName = 'GPT-5.6-Sol'
  // The list shows only some models of a provider, and the installed CLI decides which ones.
  await menu.getByPlaceholder('Search agent or model…').fill(modelName)
  await menu.getByRole('menuitemradio', { name: modelName }).click()
  await expect(chat.getByTestId('launcher-model-picker-trigger')).toContainText(modelName)
  await chat.getByTestId('side-chat-effort-trigger').click()
  await page.locator('[data-testid="side-chat-effort-popover"]:popover-open').getByTestId('side-chat-effort-low').click()
  await modelScript.queue({ text: 'Ten attempts.' })
  await askSideChat(chat, 'How many attempts?')
  await expectSideChatAnswers(chat, ['The limit is 10.', 'Ten attempts.'])
  const meta = (host: Locator) => host.getByTestId('side-chat-turn-meta')
  await expect(meta(chat).nth(1)).toHaveText(new RegExp(`^${escapeRegExp(modelName)} · Low · `))
  await expect(chat.getByTestId('side-chat-turn-provider')).toHaveCount(1)
  await modelScript.queue({ text: 'In milliseconds.' })
  await askSideChat(chat, 'What is the unit?')
  await expect(meta(chat)).toHaveCount(3)
  await expect(meta(chat).nth(2)).toContainText(`${modelName} · Low · `)
  await expect(visibleOnly(page.getByTestId('composer-model-trigger')), 'the agent keeps its own model').not.toContainText(modelName)

  // 3. Everything is still there after a reload.
  await page.reload()
  await expect(tabById(page, agentId)).toBeVisible()
  const tab = await openSideChatsTab(page)
  await tab.getByTestId('side-chats-row').click()
  const detail = tab.getByTestId('side-chats-detail')
  await expectSideChatAnswers(detail, ['The limit is 10.', 'Ten attempts.', 'In milliseconds.'])
  await expect(meta(detail).nth(1)).toContainText(`${modelName} · Low · `)
  await expect(detail.getByTestId('launcher-model-picker-trigger')).toContainText(modelName)
  await expectSteps(detail)
})

test('shows a sheet and one pane at a time on a phone', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
  const { dataDir } = leapmuxServer
  const { workspaceId } = authenticatedEmptyWorkspace
  await openAgentTab(page, leapmuxServer, workspaceId, createGitRepo(dataDir, 'side-chat-phone'), 'Retry jitter')
  await sendScriptedTurn(page, modelScript, { prompt: 'Name the retry policy.', answer: 'The retry policy is full jitter.' })
  await selectText(page, assistantBubbles(page).filter({ hasText: 'full jitter' }).first(), 'full jitter')
  await page.getByTestId('side-chat-selection-button').click()
  const chat = floatingSideChat(page)
  await expect(chat).toBeVisible()

  await page.setViewportSize({ width: 390, height: 844 })
  await expect.poll(async () => {
    const box = await chat.boundingBox()
    return box && { left: Math.round(box.x), width: Math.round(box.width), bottom: Math.round(box.y + box.height), low: box.height <= 844 * 0.7 }
  }).toEqual({ left: 0, width: 390, bottom: 844, low: true })
  await modelScript.queue({ text: 'It spreads the load of the clients.' })
  await askSideChat(chat, modelScript.prompt('Why full jitter?'))
  await expectSideChatAnswers(chat, ['It spreads the load of the clients.'])
  await capturePhase2(page.locator('body'), 'side-chat-phone-sheet')

  // The sheet would cover the tab, so it goes away, and the tab shows the unsent text.
  await sideChatField(chat).fill('And with two clients?')
  await chat.getByTestId('side-chat-open-tab').click()
  const tab = visibleOnly(page.getByTestId('side-chats-tab'))
  await expect(chat).toHaveCount(0)
  await expectSideChatAnswers(tab.getByTestId('side-chats-detail'), ['It spreads the load of the clients.'])
  await expect(sideChatField(tab)).toHaveText('And with two clients?')
  await sideChatField(tab).fill('')
  await expect(tab.getByTestId('side-chats-list')).toHaveCSS('visibility', 'hidden')
  await capturePhase2(page.locator('body'), 'side-chats-tab-phone-detail')
  await tab.getByTestId('side-chats-back').click()
  await expect(tab.getByTestId('side-chats-detail')).toHaveCSS('visibility', 'hidden')
  await expect(tab.getByTestId('side-chats-row')).toBeVisible()
  await capturePhase2(page.locator('body'), 'side-chats-tab-phone-list')
})
