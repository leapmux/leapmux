import type { CLIConfigDir } from './helpers/cli'
import type { AgentWorkspace } from './helpers/workspace'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { captureFailoverMedia, captureOverviewMedia, capturePhase2 } from '../../scripts/site-media/phase2'
import { AgentProvider } from '../../src/generated/proto/leapmux/v1/agent_pb'
import { test } from './fixtures'
import { chooseInNewTabMenu } from './helpers/browserTabs'
import { mintCLITokenForAdmin, runCLI, spawnCLILive } from './helpers/cli'
import { currentNativeAgent } from './helpers/nativeScenario'
import { bashToolCall } from './helpers/providerToolCalls'
import { gitRepositoryWorkingDir } from './helpers/providerWorkingDir'
import { sendScriptedMarkdownTurn, sendScriptedTurn } from './helpers/scriptedTurn'
import { quotePosixShellArgument } from './helpers/shellArguments'
import { askSideChat, expectSideChatAnswers, floatingSideChat } from './helpers/sideChats'
import { selectText } from './helpers/textSelection'
import { activeWorkspaceId, answerControl, assistantBubbles, chooseSettingsOption, composerEditor, controlButton, PLATFORM_MOD, sendMessage, tabById, userBubbles, visibleOnly, waitForAgentIdle, waitForControlBanner, waitForSettingsIdle } from './helpers/ui'
import { authenticatedAgentWorkspace } from './helpers/workspace'

test.use({ deviceScaleFactor: 2 })

const sideChatTest = test.extend<{ sideChatWorkspace: AgentWorkspace }>({
  sideChatWorkspace: authenticatedAgentWorkspace({ provider: AgentProvider.CLAUDE_CODE, prefix: 'side-chat' }),
})

const failoverTest = test.extend<{ failoverWorkspace: AgentWorkspace }>({
  failoverWorkspace: authenticatedAgentWorkspace({ provider: AgentProvider.CODEX, prefix: 'failover', workingDir: gitRepositoryWorkingDir }),
})

interface QueueSnapshot {
  paused: boolean
  items: Array<{ text: string, state: string }>
}

async function transcript(cli: CLIConfigDir, agentId: string) {
  const response = await runCLI(cli, ['agent', 'messages', agentId, '--raw']) as { messages: { seq: number }[] }
  return response.messages
}

sideChatTest('answers /btw without changing the live transcript or waiting for the running turn', async ({ page, modelScript, sideChatWorkspace, leapmuxServer }) => {
  const { id } = await currentNativeAgent({ page, leapmuxServer })
  expect(await activeWorkspaceId(page)).toBe(sideChatWorkspace.workspaceId)
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const gate = 'phase2-hold-main-turn'
  const cliGate = 'phase2-hold-side-chat-completion'
  const firstText = 'The live agent owns the queue.'
  const mainPrompt = modelScript.prompt('Continue the existing turn when released.')
  const uiQuestion = 'What does the invoice retry test cover?'
  const cliQuestion = modelScript.prompt('Which queue owns the input?')
  await modelScript.queue(
    { text: 'The main turn finished.', gate },
    { text: 'It covers a concurrent call to `retryInvoice()`.\n\nThe invoice ID stays the same.' },
    {
      text: `${firstText} The side process only reads it.`,
      stream: { chunkChars: firstText.length, delayMs: 0, gates: [{ afterChunk: 1, name: cliGate }] },
    },
  )

  await sendMessage(page, mainPrompt)
  await modelScript.waitForGate(gate)
  try {
    const before = await transcript(cli, id)
    expect(before.length).toBeGreaterThan(0)
    await sendMessage(page, `/btw ${uiQuestion}`)
    const card = page.getByTestId('side-chat-card')
    const answer = card.getByTestId('side-chat-answer')
    await expect(answer.locator('p')).toHaveText(['It covers a concurrent call to retryInvoice().', 'The invoice ID stays the same.'])
    await expect(answer.locator('code')).toHaveText('retryInvoice()')
    await expect(card.getByTestId('side-chat-question')).toHaveText(uiQuestion)
    await expect(card.getByTestId('side-chat-turn-meta')).toHaveText(/ · \d+(?:\.\d+)?m?s$/)
    await expect(card.getByTestId('side-chat-copy')).toBeVisible()
    expect(await transcript(cli, id)).toEqual(before)
    const panel = page.getByTestId('agent-editor-panel')
    await capturePhase2(panel, 'composer-and-side-chat')
    await card.getByTestId('side-chat-close').click()
    await expect(card).toHaveCount(0)

    const command = spawnCLILive(cli, ['agent', 'btw', id, cliQuestion])
    try {
      await modelScript.waitForGate(cliGate)
      // The text can still turn out to be a remark before a tool call, so stdout waits for the whole answer.
      expect(command.stdout()).toBe('')
      expect(command.child.exitCode).toBeNull()
      expect(command.child.signalCode).toBeNull()
      await modelScript.releaseGate(cliGate)
      const finished = await command.finished
      expect(finished.code, command.diagnostic()).toBe(0)
      expect(command.stdout()).toBe(`${firstText} The side process only reads it.\n`)
      expect(await transcript(cli, id)).toEqual(before)
    }
    finally {
      await modelScript.releaseGateIfHeld(cliGate)
      await command.stop()
    }
  }
  finally {
    await modelScript.releaseGateIfHeld(gate)
  }
  await expect(assistantBubbles(page).filter({ hasText: 'The main turn finished.' })).toHaveCount(1)
})

sideChatTest('keeps the answer of /btw after a switch to another tab and back', async ({ page, modelScript, sideChatWorkspace, leapmuxServer }) => {
  const { id } = await currentNativeAgent({ page, leapmuxServer })
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const other = await runCLI(cli, ['agent', 'open', '--workspace', sideChatWorkspace.workspaceId, '--provider', 'claude', '--dir', sideChatWorkspace.workingDir, '--title', 'Other agent']) as { id: string }
  await expect(tabById(page, other.id)).toBeVisible()
  await tabById(page, id).click()
  const gate = 'side-chat-answer'
  await modelScript.queue({ text: 'The retry keeps the invoice ID.', gate })
  await sendMessage(page, `/btw ${modelScript.prompt('What does the retry keep?')}`)
  await modelScript.waitForGate(gate)
  try {
    await tabById(page, other.id).click()
    await tabById(page, id).click()
  }
  finally {
    await modelScript.releaseGateIfHeld(gate)
  }
  await expect(page.getByTestId('side-chat-answer')).toContainText('The retry keeps the invoice ID.')

  // Everything in the status bar below the composer is on one line.
  const desktopSize = page.viewportSize()!
  const bar = visibleOnly(page.getByTestId('composer-status-bar'))
  for (const size of [desktopSize, { width: 390, height: 844 }]) {
    await page.setViewportSize(size)
    await expect(bar.getByTestId('composer-model-trigger')).toBeVisible()
    const centers = () => bar.evaluate((element) => {
      const items = element.querySelectorAll('[data-testid="composer-btw"], [data-testid="agent-info-trigger"] svg, [data-testid^="composer-"][data-testid$="-trigger"]')
      return [...items].map(item => item.getBoundingClientRect()).filter(box => box.height > 0).map(box => box.top + box.height / 2)
    })
    // A phone hides the effort and the mode.
    await expect.poll(async () => (await centers()).length).toBeGreaterThanOrEqual(size === desktopSize ? 5 : 3)
    const found = await centers()
    expect(Math.max(...found) - Math.min(...found), `the centers ${found.join(', ')}`).toBeLessThanOrEqual(0.5)
  }
  await page.setViewportSize(desktopSize)
})

sideChatTest('closes Overview with Escape while an empty composer has a permission prompt', async ({ page, modelScript, sideChatWorkspace }) => {
  expect(await activeWorkspaceId(page)).toBe(sideChatWorkspace.workspaceId)
  await chooseSettingsOption(page, 'permissionMode-default')
  await waitForSettingsIdle(page)
  const probe = quotePosixShellArgument(join(sideChatWorkspace.workingDir, 'overview-probe.txt'))
  await modelScript.queue({ toolCalls: [bashToolCall(AgentProvider.CLAUDE_CODE, 'phase2-overview-permission', `printf OVERVIEW_PERMISSION > ${probe}`)] }, {
    text: 'The permission probe ended.',
  })
  await sendMessage(page, modelScript.prompt('Ask for permission to run the Overview probe.'))
  const banner = await waitForControlBanner(page)
  const composer = composerEditor(page)
  await expect(composer).toHaveText('')
  await composer.focus()
  await page.keyboard.press(`${PLATFORM_MOD}+Shift+m`)
  const overview = page.getByTestId('overview-overlay')
  await expect(overview.getByRole('button', { name: 'Close Overview' })).toBeFocused()
  await expect(composer.locator('xpath=ancestor::*[@inert][1]')).toHaveCount(1)
  await expect(overview.getByRole('button', { name: 'Jump to Tab' })).toBeVisible()
  await capturePhase2(overview, 'overview-permission')
  await page.keyboard.press('Escape')
  await expect(overview).toHaveCount(0)
  await expect(composer).toBeFocused()
  await page.keyboard.press('Enter')
  await expect(banner).toBeVisible()
  await expect(controlButton(page, 'allow')).toBeVisible()
  await expect(composer).toHaveText('')
  await answerControl(page, 'deny')
  await waitForAgentIdle(page)
})

failoverTest('opens Overview and the filtered Digest with the work of two workspaces', async ({ page, modelScript, failoverWorkspace, leapmuxServer }) => {
  const { id: source } = await currentNativeAgent({ page, leapmuxServer })
  const { workspaceId, workingDir } = failoverWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const workspaceTitle = 'Billing API'
  const tabTitle = 'Review the invoice retry'
  const digestTitle = `${workspaceTitle} · ${tabTitle}`
  await runCLI(cli, ['workspace', 'rename', workspaceId, workspaceTitle])
  await runCLI(cli, ['tab', 'rename', source, tabTitle])
  await sendScriptedTurn(page, modelScript)
  const desktopViewport = page.viewportSize()

  await waitForAgentIdle(page)
  const otherWorkspaceTitle = 'Developer docs'
  const otherTabTitle = 'Check the release notes'
  const otherWorkingTitle = `${otherWorkspaceTitle} · ${otherTabTitle}`
  const other = await runCLI(cli, ['workspace', 'create', otherWorkspaceTitle]) as { id: string }
  expect(other.id).toBeTruthy()
  const otherAgent = await runCLI(cli, ['agent', 'open', '--workspace', other.id, '--provider', 'codex', '--dir', workingDir, '--title', otherTabTitle]) as { id: string }
  const gate = 'phase2-overview-working'
  await modelScript.queue({ text: 'The other workspace finished.', gate })
  await runCLI(cli, ['agent', 'send', otherAgent.id, modelScript.prompt('Summarize the separate workspace.')])
  await modelScript.waitForGate(gate)
  const overview = page.getByTestId('overview-overlay')
  try {
    const sectionMenu = page.getByTestId('sidebar-section-menu-workspaces_in_progress-popover').filter({ visible: true })
    await page.getByTestId('sidebar-section-menu-workspaces_in_progress').filter({ visible: true }).click()
    const overviewAction = sectionMenu.getByRole('menuitem', { name: 'Overview' })
    await expect(overviewAction).toBeVisible()
    await capturePhase2(sectionMenu, 'workspace-section-menu')
    await overviewAction.click()
    await expect(overview.getByText('Since you were away (digest)')).toBeVisible()
    await expect(overview.getByText('Turns finished', { exact: true })).toBeVisible()
    const sourceDigestEntry = overview.getByRole('region', { name: 'Since you were away' }).getByText(digestTitle, { exact: true })
    await expect(sourceDigestEntry).toBeVisible()
    await overview.getByRole('radio', { name: 'All Workspaces' }).click()
    if (desktopViewport)
      await page.setViewportSize({ ...desktopViewport, height: Math.max(desktopViewport.height, 1000) })
    const otherWorkingEntry = overview.getByRole('region', { name: 'Active & working' }).getByText(otherWorkingTitle, { exact: true })
    await expect(otherWorkingEntry).toBeInViewport({ ratio: 1 })
    await expect(sourceDigestEntry).toBeInViewport({ ratio: 1 })
    await capturePhase2(overview, 'overview-overlay')
    await captureOverviewMedia(page, overview)
    if (desktopViewport) {
      await page.setViewportSize({ width: 390, height: 844 })
      await expect(overview).toBeInViewport()
      await expect(overview.getByRole('radio', { name: 'All Workspaces' })).toHaveAttribute('aria-checked', 'true')
      await expect(overview.getByText(otherWorkingTitle, { exact: true })).toBeVisible()
      await capturePhase2(overview, 'overview-overlay-mobile')
      await page.setViewportSize(desktopViewport)
    }
    await overview.getByTestId('overview-open-tab').click()
    await expect(overview).toHaveCount(0)
    const pinned = page.getByTestId('overview-tab')
    await expect(pinned.getByRole('radio', { name: 'All Workspaces' })).toHaveAttribute('aria-checked', 'true')
    await expect(pinned.getByText(otherWorkingTitle, { exact: true })).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(pinned).toBeVisible()
  }
  finally {
    await modelScript.releaseGateIfHeld(gate)
  }

  const fleet = await runCLI(cli, ['digest']) as { agents: { workspace_id: string }[] }
  expect(fleet.agents.some(agent => agent.workspace_id === other.id)).toBe(true)
  const digest = await runCLI(cli, ['digest', '--workspace', workspaceId]) as { agents: { workspace_id: string }[] }
  expect(digest.agents.length).toBeGreaterThan(0)
  expect(digest.agents.every(agent => agent.workspace_id === workspaceId)).toBe(true)
})

failoverTest('replaces a failed agent in its tile, and shows the earlier attempt', async ({ page, modelScript, failoverWorkspace, leapmuxServer }) => {
  const { id: source } = await currentNativeAgent({ page, leapmuxServer })
  const { workspaceId } = failoverWorkspace
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  const workspaceTitle = 'Billing API'
  const tabTitle = 'Review the invoice retry'
  const failure = modelScript.prompt('Exercise the provider failure path.')
  const handoff = modelScript.prompt('Continue the review with the replacement.')
  await runCLI(cli, ['workspace', 'rename', workspaceId, workspaceTitle])
  await runCLI(cli, ['tab', 'rename', source, tabTitle])
  const before = await runCLI(cli, ['tab', 'get', source]) as { tile_id: string }
  expect(before.tile_id).toBeTruthy()

  const historicalPrompt = 'Record the first invoice retry decision.'
  const historicalAnswer = 'Start with `retryInvoice()`.'
  await sendScriptedMarkdownTurn(page, modelScript, { prompt: historicalPrompt, answer: historicalAnswer })
  await expect(assistantBubbles(page).locator('code')).toHaveText('retryInvoice()')
  const lastFirstTurnSeq = (await transcript(cli, source)).at(-1)!.seq
  // One turn with many calls moves the first turn out of the latest page. Many turns would take a minute.
  const checks = Array.from({ length: 25 }, (_, index) => ({
    text: `I check invoice scenario ${index + 1}.`,
    toolCalls: [bashToolCall(AgentProvider.CODEX, `invoice-scenario-${index + 1}`, 'true')],
  }))
  await modelScript.queue(...checks, { text: 'Checked each invoice scenario.' })
  await sendMessage(page, modelScript.prompt('Check each invoice scenario.'))
  await expect(assistantBubbles(page).filter({ hasText: 'Checked each invoice scenario.' })).toHaveCount(1)
  await waitForAgentIdle(page)
  const startOfLatestPage = (await transcript(cli, source))[0]!.seq
  expect(startOfLatestPage).toBeGreaterThan(lastFirstTurnSeq)

  const failedStep = await modelScript.queue({ error: { status: 400, message: 'The fixture turn failed.', code: 'context_length_exceeded' } })
  await sendMessage(page, failure)
  await modelScript.waitForSteps(failedStep + 1)
  const banner = page.getByTestId('failed-turn-failover-banner')
  await expect(banner).toBeVisible()
  await capturePhase2(banner, 'failed-turn-failover-banner')
  await tabById(page, source).click({ button: 'right' })
  const tabMenu = page.locator('[data-testid="tab-bar-tab-menu"]:popover-open')
  await expect(tabMenu.getByRole('menuitem', { name: 'Failover to Another Agent…' })).toBeVisible()
  await capturePhase2(tabMenu, 'tab-context-menu')
  await page.keyboard.press('Escape')

  await runCLI(cli, ['agent', 'queue', 'pause', source])
  const queuedPrompt = 'Check the staged patch.'
  await runCLI(cli, ['agent', 'send', source, modelScript.prompt(queuedPrompt)])

  const desktopViewport = page.viewportSize()
  if (desktopViewport)
    await page.setViewportSize({ ...desktopViewport, height: Math.max(desktopViewport.height, 1000) })
  await banner.getByRole('button', { name: 'Failover…' }).click()
  const dialog = page.getByTestId('failover-agent-dialog')
  await expect(dialog.getByRole('button', { name: 'Fail Over' })).toBeEnabled()
  const notice = dialog.getByRole('status').filter({ hasText: 'LeapMux starts the replacement first and keeps the previous transcript. Inputs that depend on the previous agent session stay with that attempt.' })
  await expect(notice).toBeInViewport({ ratio: 1 })
  await expect.poll(async () => {
    const [noticeBox, footerBox] = await Promise.all([notice.boundingBox(), dialog.locator('footer').boundingBox()])
    return noticeBox !== null && footerBox !== null && noticeBox.y + noticeBox.height <= footerBox.y
  }).toBe(true)
  await expect(dialog.getByRole('button', { name: 'Fail Over' })).toBeInViewport({ ratio: 1 })
  await capturePhase2(dialog, 'failover-agent-dialog')
  await captureFailoverMedia(page, dialog)
  if (desktopViewport) {
    await page.setViewportSize({ width: 390, height: 844 })
    await expect(dialog.getByRole('button', { name: 'Fail Over' })).toBeInViewport()
    await capturePhase2(dialog, 'failover-agent-dialog-mobile')
    await page.setViewportSize(desktopViewport)
  }
  await dialog.getByRole('textbox', { name: 'Handoff note (optional)' }).fill(handoff)
  await dialog.getByRole('button', { name: 'Fail Over' }).click()
  await expect(dialog).toHaveCount(0)

  const replacement = await runCLI(cli, ['agent', 'get', source]) as { id: string }
  expect(replacement.id).not.toBe(source)
  await expect(tabById(page, replacement.id)).toBeVisible()
  const after = await runCLI(cli, ['tab', 'get', replacement.id]) as { tile_id: string }
  expect(after.tile_id).toBe(before.tile_id)
  const queued = await runCLI(cli, ['agent', 'queue', 'list', replacement.id])
  expect(JSON.stringify(queued)).toContain('Check the staged patch.')

  await page.getByTestId('agent-info-trigger').click()
  const info = page.getByTestId('agent-info-popover')
  await expect(info.getByTestId('previous-agent-attempt')).toBeVisible()
  await capturePhase2(info, 'agent-info-attempt')
  await info.getByTestId('previous-agent-attempt').click()
  const history = page.getByTestId('previous-attempt-dialog')
  await expect(history).toBeVisible()
  const latestPrompt = history.getByText('Exercise the provider failure path.', { exact: false }).first()
  await expect(latestPrompt).toBeVisible()
  const firstPrompt = history.getByText(historicalPrompt, { exact: false }).first()
  await expect(firstPrompt).toHaveCount(0)
  const older = history.getByRole('button', { name: 'Load Earlier Messages' })
  await older.click()
  await expect(older).toHaveCount(0)
  await history.getByTestId('previous-attempt-transcript').locator('[data-chat-scroll-container]').press('Home')
  await expect(firstPrompt).toBeVisible()
  await expect(history.locator('code')).toHaveText('retryInvoice()')
  await expect(history.locator('[data-chat-input]')).toHaveCount(0)
  await history.getByRole('button', { name: 'Open in Tab' }).click()
  await expect(history).toHaveCount(0)
  const transcriptTab = page.locator('[data-testid="tab"][data-tab-type="previous-attempt"]:visible')
  await expect(transcriptTab).toHaveAttribute('data-selected', 'true')
  await expect(transcriptTab).not.toHaveAttribute('data-tab-id', source)
  await expect(page.getByTestId('previous-attempt-transcript').getByText('Exercise the provider failure path.', { exact: false }).first()).toBeVisible()
  await tabById(page, replacement.id).click()

  const queueBeforeCLI = await runCLI(cli, ['agent', 'queue', 'list', replacement.id]) as QueueSnapshot
  expect(queueBeforeCLI.paused).toBe(true)
  expect(queueBeforeCLI.items).toMatchObject([
    { text: handoff, state: 'queued' },
    { text: expect.stringContaining(queuedPrompt), state: 'queued' },
  ])
  const next = await runCLI(cli, ['agent', 'failover', replacement.id, '--provider', 'codex']) as {
    id: string
    migrated_queue_items: number
  }
  expect(next.id).not.toBe(replacement.id)
  expect(next.migrated_queue_items).toBe(queueBeforeCLI.items.length)
  await expect(tabById(page, next.id)).toBeVisible()
  await expect(page.getByTestId('agent-editor-panel').filter({ visible: true })).toHaveAttribute('data-agent-id', next.id)
  const nextTab = await runCLI(cli, ['tab', 'get', next.id]) as { tile_id: string }
  expect(nextTab.tile_id).toBe(after.tile_id)
  const queueAfterCLI = await runCLI(cli, ['agent', 'queue', 'list', next.id]) as QueueSnapshot
  expect(queueAfterCLI.paused).toBe(true)
  expect(queueAfterCLI.items).toMatchObject(queueBeforeCLI.items.map(({ text, state }) => ({ text, state })))

  await modelScript.queue({ text: 'The replacement read the handoff.' }, { text: 'The replacement checked the staged patch.' })
  await runCLI(cli, ['agent', 'queue', 'resume', next.id])
  await expect(assistantBubbles(page).filter({ hasText: 'The replacement read the handoff.' })).toHaveCount(1)
  await expect(userBubbles(page).filter({ hasText: queuedPrompt })).toHaveCount(1)
  await expect(assistantBubbles(page).filter({ hasText: 'The replacement checked the staged patch.' })).toHaveCount(1)
})

failoverTest('leads from a side chat about an earlier attempt back to its message', async ({ page, modelScript, failoverWorkspace, leapmuxServer }) => {
  expect(await activeWorkspaceId(page)).toBe(failoverWorkspace.workspaceId)
  const { id: source } = await currentNativeAgent({ page, leapmuxServer })
  const cli = await mintCLITokenForAdmin(leapmuxServer)
  await sendScriptedMarkdownTurn(page, modelScript, { prompt: 'Record the first invoice retry decision.', answer: 'Start with `retryInvoice()`.' })
  // The replacement must not ask the model in this test.
  await runCLI(cli, ['agent', 'queue', 'pause', source])
  const replacement = await runCLI(cli, ['agent', 'failover', source, '--provider', 'claude']) as { id: string }
  await expect(tabById(page, replacement.id)).toBeVisible()

  await page.getByTestId('agent-info-trigger').click()
  await page.getByTestId('agent-info-popover').getByTestId('previous-agent-attempt').click()
  const history = page.getByTestId('previous-attempt-dialog')
  await selectText(page, history.locator('code'), 'retryInvoice()')
  await page.getByTestId('side-chat-selection-button').click()
  const chat = floatingSideChat(page)
  await modelScript.queue({ text: 'It retries one invoice.' })
  await askSideChat(chat, modelScript.prompt('What does this function do?'))
  await expectSideChatAnswers(chat, ['It retries one invoice.'])
  await chat.getByTestId('side-chat-close').click()
  await page.keyboard.press('Escape')
  await expect(history).toHaveCount(0)

  // The earlier attempt has no tab, so its side chat leads back to this dialog.
  await chooseInNewTabMenu(page, 'menu-open-side-chats')
  const sideChats = visibleOnly(page.getByTestId('side-chats-tab'))
  await sideChats.getByTestId('side-chats-row').click()
  await sideChats.getByTestId('side-chats-show-source').click()
  await expect(history.locator('code')).toBeInViewport()
  await page.keyboard.press('Escape')
  await expect(history).toHaveCount(0)
  await expect(composerEditor(page), 'the jump selects the tab of the replacement').toBeVisible()
})
