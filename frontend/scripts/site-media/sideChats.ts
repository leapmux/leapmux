import type { Browser, Locator, Page } from '@playwright/test'
import type { AgentServer } from '../../tests/e2e/helpers/api'
import type { MockModelRule } from '../../tests/e2e/helpers/mockModelScript'
import type { ClipRect } from '../sitePageHelpers'
import { execFileSync } from 'node:child_process'
import { randomUUID } from 'node:crypto'
import { mkdirSync, writeFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { TabInsertion } from '../../src/generated/proto/leapmux/v1/tab_creation_pb'
import { WorkerTerminalService } from '../../src/generated/proto/leapmux/v1/terminal_pb'
import { agentOpenOptions } from '../../tests/e2e/agentSettings'
import { createWorkspaceViaAPI, deleteWorkspaceViaAPI, getTestChannel, openAgentViaAPI } from '../../tests/e2e/helpers/api'
import { chooseInNewTabMenu } from '../../tests/e2e/helpers/browserTabs'
import { finishCleanup } from '../../tests/e2e/helpers/cleanup'
import { readToolCall } from '../../tests/e2e/helpers/providerToolCalls'
import { deliberateWorkingDir } from '../../tests/e2e/helpers/providerWorkingDir'
import { askSideChat, expectSideChatAnswers, floatingSideChat } from '../../tests/e2e/helpers/sideChats'
import { selectLines, selectText } from '../../tests/e2e/helpers/textSelection'
import { assistantBubbles, interruptButton, openWorkspace, tabById, visibleOnly, waitForAgentIdle } from '../../tests/e2e/helpers/ui'
import { waitForAgentStartupViaAPI } from '../../tests/e2e/helpers/workerTabs'
import { fixtureGit } from '../fixtureGit'
import { BACKOFF_AFTER, createPaymentsRepo } from '../siteFixtures'
import {
  demoPromptCommand,
  getActiveTerminalText,
  openSiteMediaPage,
  padClip,
  requireBox,
  requireSettledBox,
  requireSyntaxColors,
  requireTileId,
  sendTerminalLine,
  snap,
  typeComposerAndSend,
  unionRects,
  waitFor,
  waitForNoToast,
  waitForTheme,
} from '../sitePageHelpers'

// The tile is then as wide as a page of the docs, so its text keeps its size there.
const VIEWPORT = { width: 1280, height: 1000 }
const THEMES = ['light', 'dark'] as const
const provider = AgentProvider.CLAUDE_CODE

// The prompt is short, so the toolbar and the card beside the answer do not cover it.
const SUMMARY_PROMPT = 'Summarize the retries.'
const SUMMARY_QUOTE = 'The limit of ten on the shift stays'
const WORK_PROMPT = 'Run the integration tests, and report each failure.'

/** Each side chat of the scene: its questions with their answers, its age in minutes, and the seconds of each answer. */
const CHATS = {
  message: { questions: ['Why does the shift need a limit?'], minutesAgo: 14, seconds: [6.8] },
  terminal: { questions: ['Is the test wrong, or the code?'], minutesAgo: 47, seconds: [9.4] },
  btw: { questions: ['Which tests cover the retry delay?'], minutesAgo: 125, seconds: [4.3] },
  file: { questions: ['Can this overflow for a large attempt?', 'And a negative attempt?'], minutesAgo: 2, seconds: [6.2, 5.1] },
} as const

const TERMINAL_ERROR = 'backoff_test.go:18: attempt 12: got 37s, want at most 30s'

export function sideChatRules(runDir: string): MockModelRule[] {
  const answer = (question: string, text: string, delayMs = 0): MockModelRule =>
    ({ name: `side-chat-${question}`, priority: 'high', when: { userHistory: question }, respond: { text, delayMs } })
  const [overflow, negative] = CHATS.file.questions
  return [
    {
      // The first request of this question gets the steps, and the request with the file gets the answer.
      name: 'side-chat-steps',
      priority: 'high',
      once: true,
      when: { user: CHATS.message.questions[0] },
      respond: {
        reasoning: 'I need the constants and the order of the two limits.',
        text: 'I look at the backoff helper first.',
        toolCalls: [readToolCall(provider, 'call_side_chat_read', join(repositoryOf(runDir), 'internal/retry/backoff.go'))],
        delayMs: 2_500,
      },
    },
    answer(CHATS.message.questions[0], 'Without it, attempt 40 shifts the delay past the range of `time.Duration`, and the result can be negative.', 3_500),
    answer(CHATS.terminal.questions[0], 'The code. The test expects at most `maxBackoff`, which is 30 s.'),
    // The composer shows this card at once, so its time is real.
    answer(CHATS.btw.questions[0], '`TestCalculateBackoffRespectsCap` covers the limit, and `TestCalculateBackoffSpreadsAttempts` covers the jitter.', 4_000),
    // The prompt of a follow-up holds the earlier question also, so its rule comes first.
    answer(negative, '`attempt <= 0` returns `baseBackoff` first, so the shift never sees a negative value.'),
    answer(overflow, 'No. `min(attempt, 10)` limits the shift, so the largest value is 150 ms × 1024, about 154 s. `maxBackoff` then reduces it to 30 s.'),
    {
      name: 'side-chat-main-summary',
      priority: 'high',
      when: { user: SUMMARY_PROMPT },
      respond: {
        text: [
          `${SUMMARY_QUOTE}, and each retry now waits a random time.`,
          '',
          '- The delay grows with each attempt, up to 30 seconds.',
          '- Two workers that fail together no longer retry together.',
        ].join('\n'),
        delayMs: 3_000,
        usage: { inputTokens: 18_400, outputTokens: 210 },
      },
    },
    // The agent works until the scene ends. The mock drops the answer when the workspace goes away.
    { name: 'side-chat-main-work', priority: 'high', when: { user: WORK_PROMPT }, respond: { text: 'All integration tests pass.', delayMs: 120_000 } },
  ]
}

function repositoryOf(runDir: string): string {
  return join(runDir, 'side-chats', 'payments-api')
}

/** Gives the saved side chats the ages and the times of CHATS. A scripted answer ends at once, which no model does. */
function setSideChatTimes(dataDir: string): void {
  const text = (value: string) => `'${value.replaceAll('\'', '\'\'')}'`
  const statements = Object.values(CHATS).flatMap(({ questions, minutesAgo, seconds }) => {
    const askedAt = text(new Date(Date.now() - minutesAgo * 60_000).toISOString())
    const chat = `(SELECT chat_id FROM side_chat_turns WHERE question = ${text(questions[0])})`
    return [
      `UPDATE side_chats SET created_at = ${askedAt}, last_asked_at = ${askedAt} WHERE id = ${chat};`,
      ...questions.map((question, index) =>
        `UPDATE side_chat_turns SET asked_at = ${askedAt}, duration_ms = ${seconds[index]! * 1000} WHERE chat_id = ${chat} AND question = ${text(question)};`),
    ]
  })
  execFileSync('sqlite3', ['-cmd', '.timeout 5000', join(dataDir, 'worker', 'worker.db')], {
    input: ['BEGIN IMMEDIATE;', ...statements, 'COMMIT;'].join('\n'),
    encoding: 'utf8',
  })
}

/** Selects one row of the active terminal from the first to the last character of `text`, as a drag of the mouse does. */
async function dragOverTerminalText(page: Page, text: string): Promise<void> {
  const centerOf = async (part: string) => {
    const point = await page.evaluate(word => (window as unknown as {
      __activeTerminalPointAt: (word: string) => { x: number, y: number } | null
    }).__activeTerminalPointAt(word), part)
    if (!point)
      throw new Error(`The terminal shows no ${part}.`)
    return point
  }
  const prefix = text.slice(0, 10)
  const [whole, start] = [await centerOf(text), await centerOf(prefix)]
  const cell = 2 * (whole.x - start.x) / (text.length - prefix.length)
  const left = whole.x - text.length * cell / 2
  await page.mouse.move(left + cell * 0.2, whole.y)
  await page.mouse.down()
  await page.mouse.move(left + cell * (text.length - 0.2), whole.y, { steps: 12 })
  await page.mouse.up()
}

/** Lets the page show its tooltips, which every media page hides. */
async function showTooltips(page: Page): Promise<void> {
  await page.evaluate(() => {
    for (const style of document.querySelectorAll('style')) {
      if (style.textContent?.includes('[role="tooltip"]') && style.textContent.includes('display: none !important'))
        style.remove()
    }
  })
}

/** Waits for complete answers, also for one that the model delays. */
async function waitForAnswers(chat: Locator, answers: readonly string[]): Promise<void> {
  await chat.getByTestId('side-chat-turn-meta').nth(answers.length - 1).waitFor({ state: 'visible', timeout: 30_000 })
  await expectSideChatAnswers(chat, answers)
}

/** Shortens the scrolled list of a menu, so that its last visible row is not cut. */
async function endListAtWholeRow(menu: Locator): Promise<void> {
  await menu.evaluate((root) => {
    const list = [...root.querySelectorAll<HTMLElement>('*')].find(element => element.scrollHeight > element.clientHeight + 1 && getComputedStyle(element).overflowY !== 'visible')
    if (!list)
      return
    const end = list.getBoundingClientRect().bottom
    const cut = [...list.querySelectorAll('[role^="menuitem"], button')].map(row => row.getBoundingClientRect()).filter(row => row.top < end && row.bottom > end)
    if (cut.length > 0)
      list.style.maxHeight = `${list.clientHeight - (end - Math.min(...cut.map(row => row.top)))}px`
  })
}

async function forBothThemes(page: Page, capture: (theme: 'light' | 'dark') => Promise<void>): Promise<void> {
  for (const theme of THEMES) {
    await waitForTheme(page, theme)
    await waitForNoToast(page)
    await capture(theme)
  }
  await waitForTheme(page, 'light')
}

/** Capture every picture of the side chats, and the toolbar of a terminal selection, in light and dark themes. */
export async function captureSideChats(
  browser: Browser,
  server: AgentServer & { dataDir: string },
  runDir: string,
  recorded: Record<string, ClipRect>,
): Promise<void> {
  const { hubUrl, adminToken, workerId, dataDir } = server
  const repo = repositoryOf(runDir)
  createPaymentsRepo(repo)
  fixtureGit(repo, 'checkout', '-b', 'feat/retry-jitter')
  const backoff = join(repo, 'internal/retry/backoff.go')
  mkdirSync(dirname(backoff), { recursive: true })
  writeFileSync(backoff, BACKOFF_AFTER, 'utf8')
  fixtureGit(repo, 'commit', '-am', 'feat(retry): add full-jitter backoff')

  const { ctx, page } = await openSiteMediaPage(browser, hubUrl, adminToken, { theme: 'light', viewport: VIEWPORT })
  let workspaceId: string | undefined
  try {
    workspaceId = await createWorkspaceViaAPI(hubUrl, adminToken, 'Payments')
    const agentId = await openAgentViaAPI(server, workspaceId, deliberateWorkingDir(repo, 'documentation pictures of side chats'), {
      ...agentOpenOptions(provider, { optionValues: { permissionMode: 'default' } }),
      title: 'Retry jitter',
    })
    await waitForAgentStartupViaAPI(hubUrl, adminToken, workerId, workspaceId, 1, 45_000)
    await openWorkspace(page, workspaceId)
    const agentTab = tabById(page, agentId)
    await agentTab.click()
    await typeComposerAndSend(page, SUMMARY_PROMPT)
    const message = assistantBubbles(page).filter({ hasText: SUMMARY_QUOTE }).first()
    await message.waitFor({ state: 'visible', timeout: 30_000 })
    // The end of a turn moves the messages.
    await waitForAgentIdle(page)
    const tile = page.locator('[data-testid="tile"]').first()

    // 1. The toolbar of a selection. The tooltip tells which button asks.
    await showTooltips(page)
    await selectText(page, message, SUMMARY_QUOTE)
    const toolbar = page.getByTestId('quote-selection-popover')
    const ask = page.getByTestId('side-chat-selection-button')
    await forBothThemes(page, async (theme) => {
      await ask.hover()
      const tooltip = page.getByRole('tooltip').filter({ hasText: 'Ask in Side Chat' })
      await tooltip.waitFor({ state: 'visible', timeout: 5_000 })
      const { x, width } = await requireBox(tile, 'the tile of the agent')
      const { y, height } = padClip([
        await requireBox(message, 'the quoted message'),
        await requireSettledBox(toolbar, 'the selection toolbar'),
        await requireSettledBox(tooltip, 'the tooltip of the button'),
      ].reduce(unionRects), 0, 16)
      await snap(page, 'side-chat-selection', theme, { x, y, width, height }, recorded)
    })

    // 2. The floating card with its steps, between the message and the composer or above the message.
    await ask.click()
    const card = floatingSideChat(page)
    await askSideChat(card, CHATS.message.questions[0])
    await waitForAnswers(card, ['Without it, attempt 40'])
    await card.getByTestId('side-chat-steps-toggle').click()
    await card.getByTestId('side-chat-step-list').getByText('backoff.go').first().waitFor({ state: 'visible', timeout: 15_000 })
    await forBothThemes(page, async (theme) => {
      await page.mouse.move(8, VIEWPORT.height - 8)
      await requireSettledBox(card, 'the floating side chat')
      const composer = await requireBox(visibleOnly(page.getByTestId('agent-editor-panel')), 'the composer')
      const { x, width } = await requireBox(tile, 'the tile of the agent')
      const { y } = padClip(await requireBox(card, 'the floating side chat'), 0, 16)
      await snap(page, 'side-chat-steps', theme, { x, y, width, height: composer.y + composer.height - y }, recorded)
    })

    // 3. The models of each coding agent, in the same card without its steps.
    await card.getByTestId('side-chat-steps-toggle').click()
    await card.getByTestId('launcher-model-picker-trigger').click()
    const menu = visibleOnly(page.getByTestId('launcher-model-picker-menu'))
    await requireSettledBox(menu, 'the menu of the models')
    await endListAtWholeRow(menu)
    await forBothThemes(page, async (theme) => {
      await page.mouse.move(8, VIEWPORT.height - 8)
      await snap(page, 'side-chat-models', theme, async () => padClip(unionRects(
        await requireSettledBox(card, 'the floating side chat'),
        await requireSettledBox(menu, 'the menu of the models'),
      ), 8), recorded)
    })
    await page.keyboard.press('Escape')
    await card.getByTestId('side-chat-close').click()

    // 4. The toolbar of a terminal.
    const terminalId = randomUUID()
    const channel = await getTestChannel(hubUrl, adminToken)
    await channel.callWorker(workerId, WorkerTerminalService.method.openTerminal, {
      workingDir: repo,
      title: 'Test shell',
      target: {
        case: 'creation',
        value: {
          tabId: terminalId,
          placement: {
            workspaceId,
            destination: { case: 'tileId', value: await requireTileId(tile, 'side chat tile') },
            insertion: TabInsertion.LAST,
          },
        },
      },
    })
    await tabById(page, terminalId).click()
    await waitFor('the shell is ready', async () => {
      await sendTerminalLine(page, tile, 'echo LM_SIDE_CHAT_READY')
      return (await getActiveTerminalText(page)).includes('LM_SIDE_CHAT_READY')
    }, 20_000, 400)
    await sendTerminalLine(page, tile, [
      demoPromptCommand(),
      'clear',
      `printf '\\e[36mpayments-api\\e[0m \\e[32m❯\\e[0m go test ./...\\nok      acme.dev/payments/internal/auth\\t0.208s\\nok      acme.dev/payments/internal/handler\\t0.315s\\n--- FAIL: TestCalculateBackoffRespectsCap (0.00s)\\n    ${TERMINAL_ERROR}\\nFAIL\\nFAIL\\tacme.dev/payments/internal/retry\\t0.412s\\n'`,
    ].join(' && '))
    await waitFor('the test output in the terminal', async () => {
      const text = await getActiveTerminalText(page)
      // The typed command holds the output also, until `clear` removes it.
      return text.includes('0.412s') && !text.includes('printf')
    }, 20_000)
    await dragOverTerminalText(page, TERMINAL_ERROR)
    await forBothThemes(page, async (theme) => {
      await page.mouse.move(8, VIEWPORT.height - 8)
      const box = await requireBox(tile, 'the tile of the terminal')
      await requireSettledBox(toolbar, 'the selection toolbar')
      await snap(page, 'terminal-selection', theme, { ...box, height: 200 }, recorded)
    })
    await ask.click()
    await askSideChat(card, CHATS.terminal.questions[0])
    await waitForAnswers(card, ['The code.'])
    await card.getByTestId('side-chat-close').click()

    // 5. A question above the composer while the agent works.
    await agentTab.click()
    await typeComposerAndSend(page, WORK_PROMPT)
    await interruptButton(page).waitFor({ state: 'visible', timeout: 15_000 })
    await typeComposerAndSend(page, `/btw ${CHATS.btw.questions[0]}`)
    const panel = visibleOnly(page.getByTestId('agent-editor-panel'))
    const composerCard = panel.getByTestId('side-chat-card')
    await waitForAnswers(composerCard, ['covers the limit'])
    await forBothThemes(page, async (theme) => {
      await page.mouse.move(8, VIEWPORT.height - 8)
      await snap(page, 'side-chat', theme, () => requireBox(panel, 'the composer with its side chat'), recorded)
    })
    await composerCard.getByTestId('side-chat-close').click()

    // 6. Two questions about lines of the diff. The card closes, so that the tab reads the chat with its new times.
    await page.getByTestId('files-filter-branch').click()
    await page.getByRole('radiogroup', { name: 'View Mode' }).getByRole('radio', { name: 'Flat List' }).click()
    await page.getByTestId('files-flat-list').getByText('internal/retry/backoff.go').click()
    const viewer = visibleOnly(page.getByTestId('file-viewer-content'))
    await viewer.locator('diffs-container[data-pierre-highlighted="true"]').waitFor({ state: 'visible', timeout: 20_000 })
    await selectLines(page, 18, 19, 'new')
    await ask.click()
    const inlineCard: Locator = visibleOnly(page.getByTestId('side-chat-card'))
    await askSideChat(inlineCard, CHATS.file.questions[0])
    await waitForAnswers(inlineCard, ['limits the shift'])
    await askSideChat(inlineCard, CHATS.file.questions[1])
    const fileAnswers = ['limits the shift', 'never sees a negative value']
    await waitForAnswers(inlineCard, fileAnswers)
    await inlineCard.getByTestId('side-chat-close').click()
    setSideChatTimes(dataDir)

    // 7. The tab with every chat of the scene.
    await chooseInNewTabMenu(page, 'menu-open-side-chats')
    const sideChats = visibleOnly(page.getByTestId('side-chats-tab'))
    await sideChats.getByTestId('side-chats-row').filter({ hasText: CHATS.file.questions[0] }).click()
    await waitForAnswers(sideChats.getByTestId('side-chats-detail'), fileAnswers)
    await waitFor('the list shows every side chat', async () =>
      (await sideChats.getByTestId('side-chats-row').count()) === Object.keys(CHATS).length, 10_000)
    await forBothThemes(page, async (theme) => {
      await page.mouse.move(8, VIEWPORT.height - 8)
      const box = await requireBox(sideChats, 'the Side Chats tab')
      const askButton = await requireBox(sideChats.getByTestId('side-chat-ask'), 'the last row of the detail')
      await snap(page, 'side-chats-tab', theme, { ...box, height: askButton.y + askButton.height + 20 - box.y }, recorded)
    })

    // 8. The same chat between the lines of the diff.
    await sideChats.getByTestId('side-chats-show-source').click()
    await waitForAnswers(inlineCard, fileAnswers)
    await requireSyntaxColors(page, 'side-chat-inline')
    await forBothThemes(page, async (theme) => {
      await page.mouse.move(8, VIEWPORT.height - 8)
      await requireSettledBox(inlineCard, 'the side chat between the lines')
      const box = await requireBox(viewer, 'the diff with its side chat')
      const { y } = await requireBox(viewer.locator('[data-column-number="13"]').filter({ visible: true }).last(), 'the first row of the picture')
      await snap(page, 'side-chat-inline', theme, { ...box, y, height: box.y + box.height - y }, recorded)
    })
  }
  finally {
    await ctx.close()
    await finishCleanup([
      workspaceId ? deleteWorkspaceViaAPI(hubUrl, adminToken, workspaceId) : Promise.resolve(),
    ])
  }
}
