import type { Locator, Page } from '@playwright/test'
import type { CLIConfigDir } from '../helpers/cli'
import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { expect } from '@playwright/test'
/** Test child tab identity and isolated transcripts. Preserve the completed span edge cases. */
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { claudeTest } from '../claude-fixtures'
import { mintCLITokenForAdmin, runCLI } from '../helpers/cli'
import { cssAttributeValue } from '../helpers/cssAttribute'
import { withExtraClients } from '../helpers/multiClient'
import { nativeAgentById, selectedAgentTabId } from '../helpers/nativeScenario'
import { spawnSubagentToolCall } from '../helpers/providerToolCalls'
import { retryUntilPass } from '../helpers/retryUntilPass'
import { backgroundTasksSection, expectNoRegistryRows, expectRowBecomesFinal, expectSectionPersists, openChildTabFromRow, requireRegistryRow } from '../helpers/subagentRegistry'
import { tabIdSelector } from '../helpers/tabSelectors'
import { selectText } from '../helpers/textSelection'
import { ASSISTANT_BUBBLE_SELECTOR, assistantBubbles, expectAgentTabCount, loginViaToken, openWorkspace, sendMessage, tabById, visibleOnly, waitForAgentIdle } from '../helpers/ui'

/**
 * Spawn one subagent through the script, wait until its row is final, and open
 * its transcript beside the root. Returns the tab IDs of the root and the child
 * and the registry row of the child.
 *
 * The subagent's job is to WRITE something, with no shell in it anywhere.
 * Asking it to `echo` a marker gave the model a one-line shortcut it took
 * every time -- it ran the echo itself as a background Bash, produced a
 * SHELL row instead of a subagent one, and the spec skipped on every run
 * while covering nothing. A task Bash cannot do removes the shortcut. The
 * prompt is directive about the TOOL as well, since the outcome alone did
 * not imply it.
 */
async function openScriptedTranscript(
  context: Pick<ManagedNativeScenarioContext, 'page' | 'modelScript' | 'leapmuxServer'>,
  subject: string,
): Promise<{ parentTabId: string, childTabId: string, row: Locator }> {
  const { page, modelScript } = context
  // Precondition: no registry row yet.
  await expectNoRegistryRows(page, context.leapmuxServer)
  const parentTabId = await selectedAgentTabId(page)
  // The CHILD's prompt carries the marker too, so the turns it runs on its own
  // reach this script rather than the ambient scenario.
  const marker = `SUBAGENT-MARKER-${subject.toUpperCase()}`
  await modelScript.fallback({ text: `The subagent wrote about the ${subject} and ended with ${marker}.` })
  const start = await modelScript.queue({
    toolCalls: [
      spawnSubagentToolCall(AgentProvider.CLAUDE_CODE, `spawn-${subject}`, {
        description: `Write about the ${subject}`,
        prompt: modelScript.prompt(`Write two sentences about the ${subject}, then end your reply with the token ${marker}.`),
      }),
    ],
  })
  await sendMessage(page, modelScript.prompt(`Spawn one general-purpose subagent to write about the ${subject}, then tell me what it wrote.`))
  await modelScript.waitForSteps(start + 1)
  await waitForAgentIdle(page)

  // The spawn is scripted, so a missing row is a defect, and requireRegistryRow
  // fails on it. `openChildTabFromRow` waits until the row links a child
  // transcript: EnsureChildAgent runs at task_started, and the next broadcast
  // carries the child agent ID. The helper requires exactly one new agent tab
  // and returns its ID.
  const row = await requireRegistryRow(page)
  const childTabId = await openChildTabFromRow(page, row)
  await expectRowBecomesFinal(page, row)
  return { parentTabId, childTabId, row }
}

/** The tile of each tab of one workspace, as the Hub lists them. */
async function tileOfEachTab(cli: CLIConfigDir, workspaceId: string): Promise<Record<string, string>> {
  const listed = await runCLI(cli, [
    'tab',
    'list',
    '--workspace',
    workspaceId,
  ]) as { tabs: { id: string, tile_id: string }[] }
  return Object.fromEntries(listed.tabs.map(tab => [tab.id, tab.tile_id]))
}

/** The floating windows of one workspace, as the Hub lists them. */
async function floatingWindowIds(cli: CLIConfigDir, workspaceId: string): Promise<string[]> {
  const listed = await runCLI(cli, ['window', 'list', workspaceId]) as { windows: { id: string }[] }
  return listed.windows.map(window => window.id)
}

/** Move one tab into a floating window through the menu of the tab itself. */
async function popOutTab(page: Page, tabId: string): Promise<void> {
  await tabById(page, tabId).click({ button: 'right' })
  const menu = page.locator('[data-testid="tab-bar-tab-menu"]:popover-open')
  await menu.locator('[data-testid="tab-menu-pop"]').click()
  await expect(page.getByTestId('floating-window')).toBeVisible()
}

claudeTest.describe('subagent background tasks for Claude', () => {
  claudeTest('subagent spawn creates a registry row, a child tab, and isolates the transcript', async ({
    authenticatedWorkspace,
    page,
    leapmuxServer,
    modelScript,
  }) => {
    // 1, 2 and 4. No registry row, one scripted spawn, and the first open of
    // the child transcript from its row.
    const { parentTabId, childTabId, row } = await openScriptedTranscript({ page, modelScript, leapmuxServer }, 'ocean')

    // 3. Sidebar: the section and a subagent row are present.
    await expect(backgroundTasksSection(page)).toBeVisible()

    // A clickable row is a <button>, which Oat's base button rule renders at
    // var(--font-medium). The row must override that and stay at the normal
    // weight, so a subagent does not read as emphasized against the shell rows.
    // Only a real browser resolves the cascade, so no unit test can see this.
    await expect(row).toHaveCSS('font-weight', '400')

    // 5. Worker-backed: the child agent exists, links its parent, and holds a
    //    spawn span ID. Query the worker directly for that tab ID.
    const child = await retryUntilPass(async () => {
      const found = await nativeAgentById({ leapmuxServer }, childTabId)
      if (!found)
        throw new Error(`The Worker holds no child agent ${childTabId}.`)
      return found
    })
    expect(child.parentAgentId).toBe(parentTabId)
    expect(child.spawnSpanId).not.toBe('')

    // 6. The finished row survives a reload of the page.
    await tabById(page, parentTabId).click()
    await expectSectionPersists(page)

    // 7. The registry's kind tabs. A subagent row lives under Subagents and not
    //    under Shell, and All shows it again. Only a real spawn puts a row in
    //    the section at all, which is why this rides on this test rather than
    //    standing alone.
    const kindTab = (key: string) => page.locator(`[data-testid="bg-task-filter-${key}"]:visible`)
    await expect(kindTab('all')).toHaveAttribute('aria-selected', 'true')
    await kindTab('subagent').click()
    await expect(row).toBeVisible()
    await kindTab('shell').click()
    await expect(row).not.toBeVisible()
    await kindTab('all').click()
    await expect(row).toBeVisible()

    // 8. Closing the parent tab takes its subagent tab with it. The child is a
    //    transcript the parent's process feeds, so left behind it is a tab
    //    nothing can add to. A late child report can start a parent
    //    continuation. Handle its busy confirmation as well as the worktree
    //    confirmation, or a direct close.
    //
    //    The companion sits alone in a floating window, and a terminal stays
    //    in the main layout. The close of the root must remove that window
    //    too, and leave the terminal.
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { workspaceId } = authenticatedWorkspace
    const survivor = await runCLI(cli, [
      'terminal',
      'open',
      '--workspace',
      workspaceId,
      '--worker',
      leapmuxServer.workerId,
      '--dir',
      authenticatedWorkspace.workingDir ?? leapmuxServer.dataDir,
      '--title',
      'Surviving shell',
    ]) as { id: string }
    await popOutTab(page, childTabId)
    await expect.poll(() => floatingWindowIds(cli, workspaceId)).toHaveLength(1)

    await tabById(page, parentTabId).getByTestId('tab-close').click()
    const closeDialog = page.getByRole('dialog').filter({
      has: page.getByRole('button', { name: 'Close Anyway', exact: true }),
    })
    await expect.poll(async () =>
      await closeDialog.count() > 0 || await tabById(page, parentTabId).count() === 0,
    ).toBe(true)
    if (await closeDialog.count() > 0) {
      await closeDialog.getByRole('button', { name: 'Close Anyway' }).click()
      await closeDialog.getByRole('button', { name: 'Confirm?' }).click()
    }

    await expect(tabById(page, childTabId)).toHaveCount(0)
    await expectAgentTabCount(page, 0)
    await expect(tabById(page, survivor.id)).toBeVisible()
    await expect(page.getByTestId('floating-window')).toHaveCount(0)
    await expect.poll(() => floatingWindowIds(cli, workspaceId)).toEqual([])
  })

  claudeTest('a transcript tab keeps its title and status in another browser when it closes and returns', async ({ authenticatedWorkspace, browser, page, leapmuxServer, modelScript }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { workspaceId } = authenticatedWorkspace
    const { parentTabId, childTabId } = await openScriptedTranscript({ page, modelScript, leapmuxServer }, 'title')
    await expect(tabById(page, childTabId)).toContainText('Write about the title')

    await withExtraClients(browser, leapmuxServer, 1, async ([second]) => {
      await loginViaToken(second, leapmuxServer.adminToken)
      await openWorkspace(second, workspaceId)
      await tabById(second, parentTabId).click()
      await expect(tabById(second, childTabId)).toContainText('Write about the title')
      await runCLI(cli, [
        'tab',
        'status',
        'set',
        childTabId,
        'Proofreading',
      ])
      await expect(tabById(second, childTabId).getByTestId('tab-status-text')).toHaveText('Proofreading')

      // Neither browser may show the transcript when it returns. A browser that
      // shows it advances its read position, and the Worker answers with the
      // state that this test must not depend on. So the CLI places the tab, and
      // this browser selects the root first: a tile selects its remembered tab
      // again when that tab returns.
      await tabById(page, parentTabId).click()
      await tabById(page, childTabId).getByTestId('tab-close').click()
      await expect(tabById(page, childTabId)).toHaveCount(0)
      await expect(tabById(second, childTabId)).toHaveCount(0)
      await runCLI(cli, [
        'agent',
        'open-tab',
        childTabId,
        '--workspace',
        workspaceId,
      ])
      for (const client of [page, second]) {
        await expect(tabById(client, childTabId)).toContainText('Write about the title')
        await expect(tabById(client, childTabId).getByTestId('tab-status-text')).toHaveText('Proofreading')
        await expect(tabById(client, childTabId)).toHaveAttribute('aria-selected', 'false')
      }
    })
  })

  // Only the tab of a subagent comes back with the same ID. Every other tab gets a new one, and cannot show old text.
  claudeTest('a transcript tab that closed comes back without its unsaved comment and its side chat', async ({ authenticatedWorkspace, page, leapmuxServer, modelScript }) => {
    void authenticatedWorkspace
    const { parentTabId, childTabId } = await openScriptedTranscript({ page, modelScript, leapmuxServer }, 'draft')
    const answer = assistantBubbles(page).filter({ hasText: 'The subagent wrote about the draft' }).first()
    const openSideChat = visibleOnly(page.getByTestId('composer-btw'))
    const sideChat = visibleOnly(page.getByTestId('side-chat-card'))
    const question = sideChat.getByTestId('side-chat-editor').locator('[contenteditable="true"]')
    const comment = visibleOnly(page.getByTestId('floating-comment-popover'))
    const commentText = comment.locator('[contenteditable="true"]')

    await openSideChat.click()
    await question.click()
    await question.fill('Is this correct?')
    await selectText(page, answer, 'wrote about')
    await page.getByTestId('comment-selection-button').click()
    await commentText.locator(':scope > :first-child').click()
    await commentText.fill('Not saved yet.')

    // A tab that stays open keeps both, so the end of the tab is what ends them.
    await tabById(page, parentTabId).click()
    await expect(sideChat).toHaveCount(0)
    await tabById(page, childTabId).click()
    await expect(question).toHaveText('Is this correct?')
    await expect(commentText).toHaveText('Not saved yet.')

    await tabById(page, childTabId).getByTestId('tab-close').click()
    await expect(tabById(page, childTabId)).toHaveCount(0)
    await page.locator('[data-testid="tab-more-menu"]:visible').first().click()
    await page.locator('menu[popover]:visible').getByTestId('menu-reopen-closed-tab').click()
    await expect(tabById(page, childTabId)).toHaveAttribute('aria-selected', 'true')
    await expect(answer).toBeVisible()
    await expect(openSideChat).toBeEnabled()
    await expect(comment).toHaveCount(0)
    await expect(sideChat).toHaveCount(0)
  })

  claudeTest('closing a native transcript alone in a floating window removes the window', async ({ authenticatedWorkspace, page, leapmuxServer, modelScript }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { workspaceId } = authenticatedWorkspace
    const { parentTabId, childTabId } = await openScriptedTranscript({ page, modelScript, leapmuxServer }, 'window')
    await popOutTab(page, childTabId)
    await expect.poll(() => floatingWindowIds(cli, workspaceId)).toHaveLength(1)

    await tabById(page, childTabId).getByTestId('tab-close').click()

    // The Hub acknowledged the close of the native view. Its window held
    // nothing else, so the window goes with it and the root stays.
    await expect(tabById(page, childTabId)).toHaveCount(0)
    await expect(page.getByTestId('floating-window')).toHaveCount(0)
    await expect(tabById(page, parentTabId)).toBeVisible()
    await expect.poll(() => floatingWindowIds(cli, workspaceId)).toEqual([])
    expect(Object.keys(await tileOfEachTab(cli, workspaceId))).toEqual([parentTabId])
  })

  claudeTest('closing a native transcript alone in a split moves focus to the surviving tab', async ({ authenticatedWorkspace, page, leapmuxServer, modelScript }) => {
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const { workspaceId } = authenticatedWorkspace
    const { parentTabId, childTabId } = await openScriptedTranscript({ page, modelScript, leapmuxServer }, 'split')
    // The transcript moves into a split of its own. The root stays in the
    // original tile, which keeps this split apart from the removal of a window.
    await runCLI(cli, [
      'tile',
      'split',
      (await tileOfEachTab(cli, workspaceId))[parentTabId]!,
      '--direction',
      'horizontal',
    ])
    const layout = await runCLI(cli, ['layout', 'get', workspaceId]) as { tree: { children: { node_id: string }[] } }
    const rootTile = (await tileOfEachTab(cli, workspaceId))[parentTabId]!
    const splitTile = layout.tree.children.find(tile => tile.node_id !== rootTile)!.node_id
    await runCLI(cli, [
      'tab',
      'move',
      childTabId,
      '--tile',
      splitTile,
    ])
    expect(await tileOfEachTab(cli, workspaceId)).toEqual({ [parentTabId]: rootTile, [childTabId]: splitTile })

    const tile = (tileId: string) => page.locator(`[data-testid="tile"][data-tile-id="${cssAttributeValue(tileId)}"]`)
    const transcript = tile(splitTile).locator(tabIdSelector(childTabId))
    await expect(transcript).toBeVisible()
    await transcript.click()
    await expect(tile(splitTile).and(page.locator('[class*="tileFocused"]'))).toHaveCount(1)

    await transcript.getByTestId('tab-close').click()

    // An empty split stays, as it does after the close of an ordinary tab. The
    // root is the tab that the user returns to.
    await expect(transcript).toHaveCount(0)
    await expect(tile(splitTile)).toHaveCount(1)
    await expect(tile(splitTile).and(page.locator('[class*="tileFocused"]'))).toHaveCount(0)
    await expect(tile(rootTile).and(page.locator('[class*="tileFocused"]'))).toHaveCount(1)
    await expect(tabById(page, parentTabId)).toHaveAttribute('aria-selected', 'true')
    expect(await tileOfEachTab(cli, workspaceId)).toEqual({ [parentTabId]: rootTile })
  })
})

/**
 * The Claude Agent tool's result header.
 *
 * The middle part is the TASK title when the payload carries one -- a launch
 * does, quoted and with spaces in it -- and the agent id when it does not, which
 * is the fallback when neither the result nor the paired tool_use input supplies
 * a description. The alternation covers both while keeping each side anchored.
 *
 * A synchronous result now receives its description from the paired tool_use
 * input, so the quoted form appears for synchronous runs as well.
 *
 * NOT `.+?`, which this pattern used and which fails in both directions: `.`
 * matches a space, so it crosses out of the header into ordinary assistant prose
 * ("I'll launch the Agent tool and report once it completed"), and that row
 * sits EARLIER in the DOM, so `.first()` picks a plain text row whose
 * data-span-columns is trivially 0 -- the assertion below then passes however
 * the spawn card renders. `.` also does not match a newline, so a model-written
 * title with a line break made the locator find nothing.
 *
 * Inside the quotes: `[\s\S]*?`, LAZY, and not `[^"]*`. The title is model
 * prose, so a double quote in it is possible -- and `[^"]*` stops dead at that
 * quote, then demands a status where the next character sits, so the whole
 * locator matched nothing and the assertion failed red against a card that
 * rendered correctly. `[\s\S]` spans a newline, and the lazy quantifier stops at
 * the FIRST quote that a status follows rather than running to the last quote on
 * the page. `\S+` keeps the bare-id form from crossing a space.
 */
const AGENT_RESULT_HEADER = /Agent (?:"[\s\S]*?"|\S+) (?:completed|failed|launched asynchronously|launched remotely)/

/** The Agent tool's own card title, which carries the subagent type. */
const AGENT_TYPE = 'general-purpose'

claudeTest.describe('subagent spawn has no span', () => {
  claudeTest('the spawn rows draw no rail of their own', async ({ authenticatedWorkspace, page, modelScript }) => {
    void authenticatedWorkspace

    // The spawn is the one tool this turn runs, which is what makes the rail
    // count below unambiguous: a column the spawn rows DID draw could otherwise
    // belong to some other tool the model chose to run beside it.
    const MARKER = 'SPAN-SPAWN-MARKER'
    // How many turns a CHILD runs is the provider's business, not this test's:
    // it summarises, it reports, and each of those is a request the queue never
    // planned for. The fallback answers them so an unplanned turn does not fail
    // a test whose subject is the rail geometry of two rows.
    await modelScript.fallback({ text: `The subagent wrote about the tide and ended with ${MARKER}.` })
    await modelScript.rule({
      name: 'the child writes its sentence',
      when: { user: 'one sentence about the tide' },
      respond: { text: `The tide turns twice a day. ${MARKER}` },
    })
    const start = await modelScript.queue(
      {
        toolCalls: [
          spawnSubagentToolCall(AgentProvider.CLAUDE_CODE, 'spawn-tide', {
            description: 'Write about the tide',
            prompt: modelScript.prompt(`Write one sentence about the tide, then end your reply with the token ${MARKER}.`),
          }),
        ],
      },
      { text: `The subagent wrote about the tide and ended with ${MARKER}.` },
    )
    await sendMessage(page, modelScript.prompt('Spawn one general-purpose subagent to write about the tide, then tell me what it wrote.'))
    await modelScript.waitForSteps(start + 2)
    await waitForAgentIdle(page)

    // The spawn is scripted, so a missing row fails the test.
    await requireRegistryRow(page)

    // Rows are scoped to :visible — ChatView renders every unmeasured row twice
    // and the sidebar is mounted twice, so an unscoped locator picks the wrong
    // copy.
    const spawnResultRow = page
      .locator('[data-span-columns]:visible')
      .filter({ hasText: AGENT_RESULT_HEADER })
      .first()
    await expect(spawnResultRow).toBeVisible()

    // The spawn's own result draws no rail. Any column it DOES show would have
    // to come from another tool that is still running, and this prompt asks for
    // no other tool.
    await expect(spawnResultRow).toHaveAttribute('data-span-columns', '0')

    // Its tool_use card -- the row titled with the subagent type -- draws none
    // either. Before the change this row was the one that opened the rail.
    //
    // Restricted to an AGENT row: the prompt above contains the literal
    // "general-purpose", so the user's own message row matches AGENT_TYPE too,
    // and it sits FIRST. Without this filter the assertion reads that row,
    // which never draws a rail, and passes however the spawn card renders.
    const spawnCardRow = page
      .locator('[data-span-columns]:visible')
      .filter({
        has: page.locator(ASSISTANT_BUBBLE_SELECTOR),
      })
      .filter({ hasText: AGENT_TYPE })
      .first()
    await expect(spawnCardRow).toBeVisible()
    await expect(spawnCardRow).toHaveAttribute('data-span-columns', '0')
  })
})
