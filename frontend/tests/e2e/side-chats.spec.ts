import type { Locator, Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { capturePhase2, captureSideChatInlineMedia, captureSideChatsTabMedia } from '../../scripts/site-media/phase2'
import { codexTest } from './codex-fixtures'
import { test } from './fixtures'
import { openAgentViaAPI } from './helpers/api'
import { chooseInNewTabMenu, openBrowserPageViaUI, pickPageElement } from './helpers/browserTabs'
import { mintCLITokenForAdmin, runCLI } from './helpers/cli'
import { clearGoal, expandGoalsAndTodosSection, expectGoalStatus, openGoalMenu, submitGoal } from './helpers/goalsAndTodos'
import { sendNativeAnswer } from './helpers/nativeConversation'
import { sendScriptedMarkdownTurn, sendScriptedTurn } from './helpers/scriptedTurn'
import { typeInTerminal, waitForTerminalReady, waitForTerminalText } from './helpers/terminal'
import { pickPageUrl } from './helpers/testPages'
import { selectLines, selectText } from './helpers/textSelection'
import { assistantBubbles, composerEditor, tabById, visibleOnly } from './helpers/ui'
import { waitForAgentStartupViaAPI } from './helpers/workerTabs'
import { commitFile, createGitRepo, git } from './helpers/worktree'

test.use({ deviceScaleFactor: 2 })

/** The card of a side chat on screen. One file can hold its card twice, in the plain and in the highlighted body. */
const card = (page: Page) => visibleOnly(page.getByTestId('side-chat-card'))
const goalMenuItem = (page: Page) => visibleOnly(page.getByTestId('goal-reference-side-chat'))
const floatingCard = (page: Page) => page.getByTestId('side-chat-floating')

/** Types a question into the editor of a side chat and asks it. */
async function ask(chat: Locator, question: string): Promise<void> {
  const editor = visibleOnly(chat.getByTestId('side-chat-editor')).locator('[contenteditable="true"]')
  await expect(editor).toBeVisible()
  await editor.click()
  await editor.fill(question)
  await chat.getByTestId('side-chat-ask').click()
}

async function expectAnswers(chat: Locator, answers: readonly string[]): Promise<void> {
  const shown = visibleOnly(chat.getByTestId('side-chat-answer'))
  await expect(shown).toHaveCount(answers.length)
  for (const [index, answer] of answers.entries())
    await expect(shown.nth(index)).toContainText(answer)
  await expect(visibleOnly(chat.getByTestId('side-chat-turn-meta'))).toHaveCount(answers.length)
}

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

async function openSideChatsTab(page: Page): Promise<Locator> {
  await chooseInNewTabMenu(page, 'menu-open-side-chats')
  const tab = visibleOnly(page.getByTestId('side-chats-tab'))
  await expect(tab).toBeVisible()
  return tab
}

test('keeps one conversation between the lines of a diff, in the tab, and after a reload', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
  const { workspaceId } = authenticatedEmptyWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const repo = createGitRepo(dataDir, 'side-chat-diff')
  const before = 'package retry\n\nfunc delay(attempt int) int {\n\tdelay := base << min(attempt, 10)\n\treturn delay\n}\n'
  commitFile(repo, 'src/backoff.go', before, 'Add the backoff')
  git(repo, ['checkout', '-b', 'feat/retry-jitter'])
  commitFile(repo, 'src/backoff.go', before.replace('\tdelay := base << min(attempt, 10)\n\treturn delay\n', '\tceiling := min(base<<min(attempt, 10), limit)\n\treturn rand.N(ceiling + 1)\n'), 'Use full jitter')
  const agentId = await openAgentViaAPI(leapmuxServer, workspaceId, repo, { title: 'Retry jitter' })
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
  await tabById(page, agentId).click()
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
  await ask(card(page), 'Can this overflow for a large attempt?')
  await expectAnswers(card(page), ['No. min(attempt, 10) limits the shift.'])
  await modelScript.queue({ text: 'The function never sees a negative attempt.' })
  await ask(card(page), 'And a negative attempt?')
  const twoAnswers = ['limits the shift.', 'never sees a negative attempt.']
  await expectAnswers(card(page), twoAnswers)
  await captureSideChatInlineMedia(page, visibleOnly(page.getByTestId('file-viewer-content')))
  await capturePhase2(viewer, 'side-chat-inline')
  expect(await transcript(), 'a side chat never reaches the transcript').toEqual(transcriptBefore)

  // 2. Another version hides the card, and Show brings it back.
  await visibleOnly(page.getByTestId('diff-mode-toolbar')).getByRole('button', { name: 'Working', exact: true }).click()
  await expect(card(page)).toHaveCount(0)
  const hidden = visibleOnly(page.getByTestId('review-hidden-side-chats'))
  await expect(hidden).toContainText('1 side chat in another version')
  await hidden.getByRole('button').click()
  await expectAnswers(card(page), twoAnswers)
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
  await expectAnswers(detail, twoAnswers)
  await modelScript.queue({ text: 'The unit is milliseconds.' })
  await ask(detail, 'What is the unit?')
  const threeAnswers = [...twoAnswers, 'The unit is milliseconds.']
  await expectAnswers(detail, threeAnswers)
  await expect(detail.getByText('The unit is milliseconds.'), 'the newest answer stays in view').toBeInViewport()
  await captureSideChatsTabMedia(page, tab)
  await capturePhase2(tab, 'side-chats-tab')

  // 4. Back in the file, the same chat has all three turns.
  await detail.getByTestId('side-chats-show-source').click()
  await expectAnswers(card(page), threeAnswers)
  await expect(card(page)).toBeInViewport()

  // 5. A deletion in the tab also closes the card.
  await card(page).getByTestId('side-chat-open-tab').click()
  await expect(detail).toBeVisible()
  await detail.getByTestId('side-chats-delete').click()
  await page.getByTestId('side-chats-delete-confirm').click()
  await page.getByTestId('side-chats-delete-confirm').click()
  await expect(row).toHaveCount(0)
  await expect(tab.getByTestId('side-chats-empty')).toBeVisible()
  await visibleOnly(page.getByRole('tab', { name: /backoff\.go/ })).first().click()
  await expect(viewer).toBeVisible()
  await expect(card(page)).toHaveCount(0)
  expect(await transcript()).toEqual(transcriptBefore)
})

test('asks about a chat selection, an artifact, and a terminal, and sends a comment on terminal output', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
  const { workspaceId } = authenticatedEmptyWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const repo = createGitRepo(dataDir, 'side-chat-surfaces')
  const agentId = await openAgentViaAPI(leapmuxServer, workspaceId, repo, { title: 'Retry jitter' })
  const { id: terminalId } = await runCLI(cli, ['terminal', 'open', '--workspace', workspaceId, '--worker', workerId, '--dir', repo, '--title', 'Build Shell']) as { id: string }
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
  await tabById(page, agentId).click()
  await sendScriptedMarkdownTurn(page, modelScript, {
    prompt: 'Summarize the retry strategy.',
    answer: 'The worker retries three times with exponential backoff.\n\n```csv\nStage,Delay\nRetryAttempt,3000ms\n```',
  })
  const bubble = assistantBubbles(page).filter({ hasText: 'exponential backoff' }).first()

  /** Asks in the floating card about the present selection, and closes the card. */
  const askAbout = async (source: RegExp, excerpt: string, answer: string) => {
    await page.getByTestId('side-chat-selection-button').click()
    const chat = floatingCard(page)
    await expect(chat).toBeInViewport({ ratio: 1 })
    await expect(chat.getByTestId('side-chat-source')).toHaveText(source)
    await expect(chat.getByTestId('side-chat-source')).toContainText(excerpt)
    await modelScript.queue({ text: answer })
    await ask(chat, modelScript.prompt(`Explain ${excerpt}.`))
    await expectAnswers(chat, [answer])
    return chat
  }

  await selectText(page, bubble, 'exponential backoff')
  const chat = await askAbout(/Retry jitter, message #\d+/, 'exponential backoff', 'Each delay doubles.')
  await capturePhase2(chat, 'side-chat-floating')
  // An open card is no open menu: the composer still takes text, and the card moves by its title.
  const placed = (await chat.boundingBox())!
  const title = (await chat.getByText('Side Chat', { exact: true }).boundingBox())!
  await page.mouse.move(title.x + 5, title.y + 5)
  await page.mouse.down()
  await page.mouse.move(title.x - 55, title.y - 35, { steps: 5 })
  await page.mouse.up()
  await expect.poll(async () => {
    const moved = (await chat.boundingBox())!
    return [Math.round(moved.x - placed.x), Math.round(moved.y - placed.y)]
  }).toEqual([-60, -40])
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

test('asks from the message menu, a picked Browser element, and the Quake terminal', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript, testPages }) => {
  const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
  const { workspaceId } = authenticatedEmptyWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const repo = createGitRepo(dataDir, 'side-chat-menus')
  const agentId = await openAgentViaAPI(leapmuxServer, workspaceId, repo, { title: 'Planner' })
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
  await tabById(page, agentId).click()
  await sendScriptedTurn(page, modelScript, { prompt: 'Name the retry policy.', answer: 'The retry policy is full jitter.' })
  const chat = floatingCard(page)
  const askAndClose = async (question: string, answer: string) => {
    await modelScript.queue({ text: answer })
    await ask(chat, modelScript.prompt(question))
    await expectAnswers(chat, [answer])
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

codexTest('asks from the menu of a session goal', async ({ native }) => {
  const { page, modelScript } = native
  await sendNativeAnswer(native, 'Reply with the single word: ready', 'ready')
  // Codex starts turns of its own for a goal, so the gate holds the first one until the side chat has its answer.
  const gate = 'side-chat-goal'
  await modelScript.fallback({ text: 'The build is green.', gate })
  try {
    await expandGoalsAndTodosSection(page)
    await submitGoal(page, modelScript.prompt('Keep the build green.'))
    await expectGoalStatus(page, 'active')
    await modelScript.waitForGate(gate)

    await openGoalMenu(page)
    await goalMenuItem(page).click()
    const chat = floatingCard(page)
    await expect(chat.getByTestId('side-chat-source')).toContainText('Goal of ')
    await expect(chat.getByTestId('side-chat-source')).toContainText('Keep the build green.')
    await modelScript.queue({ text: 'The build decides whether the goal is done.' })
    await ask(chat, modelScript.prompt('What ends this goal?'))
    await expectAnswers(chat, ['The build decides whether the goal is done.'])
    await clearGoal(page)
  }
  finally {
    await modelScript.releaseGateIfHeld(gate)
  }
})

test('shows a sheet and one pane at a time on a phone', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
  const { hubUrl, adminToken, workerId, dataDir } = leapmuxServer
  const { workspaceId } = authenticatedEmptyWorkspace
  const agentId = await openAgentViaAPI(leapmuxServer, workspaceId, createGitRepo(dataDir, 'side-chat-phone'), { title: 'Retry jitter' })
  await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId)
  await tabById(page, agentId).click()
  await sendScriptedTurn(page, modelScript, { prompt: 'Name the retry policy.', answer: 'The retry policy is full jitter.' })
  await selectText(page, assistantBubbles(page).filter({ hasText: 'full jitter' }).first(), 'full jitter')
  await page.getByTestId('side-chat-selection-button').click()
  const chat = floatingCard(page)
  await expect(chat).toBeVisible()

  await page.setViewportSize({ width: 390, height: 844 })
  await expect.poll(async () => {
    const box = await chat.boundingBox()
    return box && { left: Math.round(box.x), width: Math.round(box.width), bottom: Math.round(box.y + box.height), low: box.height <= 844 * 0.7 }
  }).toEqual({ left: 0, width: 390, bottom: 844, low: true })
  await modelScript.queue({ text: 'It spreads the load of the clients.' })
  await ask(chat, modelScript.prompt('Why full jitter?'))
  await expectAnswers(chat, ['It spreads the load of the clients.'])
  await capturePhase2(page.locator('body'), 'side-chat-phone-sheet')

  await chat.getByTestId('side-chat-open-tab').click()
  const tab = visibleOnly(page.getByTestId('side-chats-tab'))
  await chat.getByTestId('side-chat-close').click()
  await expect(chat).toHaveCount(0)
  await expectAnswers(tab.getByTestId('side-chats-detail'), ['It spreads the load of the clients.'])
  await expect(tab.getByTestId('side-chats-list')).toHaveCSS('visibility', 'hidden')
  await capturePhase2(page.locator('body'), 'side-chats-tab-phone-detail')
  await tab.getByTestId('side-chats-back').click()
  await expect(tab.getByTestId('side-chats-detail')).toHaveCSS('visibility', 'hidden')
  await expect(tab.getByTestId('side-chats-row')).toBeVisible()
  await capturePhase2(page.locator('body'), 'side-chats-tab-phone-list')
})
