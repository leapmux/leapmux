/**
 * Codex subagent lifecycle and transcript routing.
 *
 * Covers: the V2 activity-based registry row, its readable title, a child tab
 * with an isolated read-only transcript and exact completion.
 */
import { expect } from '@playwright/test'
import { extractItem } from '../../../src/components/chat/providers/codex/extractors/item'
import { WS_CHANNEL_ROUTE } from '../../../src/generated/contracts/wire'
import { WorkerAgentService } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { decompressContentToString } from '../../../src/lib/decompress'
import { codexTest } from '../codex-fixtures'
import { createWorkspaceViaAPI, getTestChannel } from '../helpers/api'
import { mintCLITokenForAdmin, runCLI } from '../helpers/cli'
import { dragSidebarLeafTo } from '../helpers/drag'
import { stepRequest } from '../helpers/mockModelScript'
import { nativeAgentById, selectedAgentTabId } from '../helpers/nativeScenario'
import { nativeToolResult } from '../helpers/nativeToolResult'
import { codexWaitAgentToolCall, spawnSubagentToolCall } from '../helpers/providerToolCalls'
import { retryUntilPass } from '../helpers/retryUntilPass'
import { backgroundTaskRows, expectNoRegistryRows, expectRegistryRow, openChildTabFromRow, registryRowChildAgentId, requireRegistryRow } from '../helpers/subagentRegistry'
import { tabIdSelector } from '../helpers/tabSelectors'
import { assistantBubbles, composerEditor, openWorkspace, queuePauseButton, sendMessage, sidebarLeaves, tabById, workspaceRow } from '../helpers/ui'
import { expectReadOnlySubagentReason } from '../helpers/unsupportedSubagent'
import { openProviderAgent } from '../helpers/workspace'
import { CODEX_AGENT } from './scenarios'

codexTest.describe('codex subagent lifecycle', () => {
  codexTest('opens and isolates a V2 subagent transcript', async ({ native }) => {
    const { page, leapmuxServer, modelScript } = native

    // 1. Precondition.
    await expectNoRegistryRows(page, leapmuxServer)
    const parentTabId = await selectedAgentTabId(page)

    // 2. Spawn one V2 subagent with a fixed canonical task name. Spell the
    // output marker as parts so it is absent from the root's user bubble.
    // `spawn_agent` takes the description with its spaces turned into
    // underscores, which is where the canonical task name comes from.
    const taskName = 'codex_probe_child'
    // A RULE rather than a queued step: the child runs its own turns, and how
    // many is the provider's business, not this test's.
    //
    // Matched on the BODY, not on the user text. `spawn_agent` FORKS the
    // parent's conversation -- `fork_turns` defaults to `all` -- so the child's
    // last user turn is the ROOT's prompt, and its own task arrives as an
    // `agent_message` addressed to it with the payload in `encrypted_content`.
    // A `user` matcher therefore sees the root's words in both agents and can
    // tell them apart in neither.
    //
    // Both patterns must hold: `NEW_TASK` appears only in an agent that RECEIVED
    // a task, and the task name pins it to this child rather than another.
    await modelScript.rule({
      name: 'the child answers with its marker',
      when: {
        body: ['NEW_TASK', taskName],
      },
      respond: { text: 'CHILD_DONE' },
    })
    const start = await modelScript.queue(
      {
        toolCalls: [
          spawnSubagentToolCall(native.provider, 'spawn-child', {
            description: taskName.replaceAll('_', ' '),
            prompt: modelScript.prompt('reply with the child marker'),
          }),
        ],
      },
      { text: 'ROOT_DONE' },
    )
    await sendMessage(page, modelScript.prompt('Spawn one child and report when it finishes.'))
    await modelScript.waitForSteps(start + 2)

    // 3. This request is explicit, so a missing row is a failure. The canonical
    // task path supplies the row and tab title before child output starts.
    const row = await requireRegistryRow(page)
    await expect(row).toContainText(taskName)

    // 4. Click the row. `openChildTabFromRow` waits until the row links a child
    //    transcript, and the child tab opens adjacent to the parent.
    const childTabId = await openChildTabFromRow(page, row)
    await expect(tabById(page, childTabId)).toContainText(taskName)

    // The child answer belongs only to the child transcript.
    const childAnswer = assistantBubbles(page).filter({ hasText: /^CHILD_DONE$/ })
    await expect(childAnswer).toBeVisible()

    // 5. Multi-Agent V2 rejects direct app-server input for spawned children.
    await expectReadOnlySubagentReason(page)

    // 6. Worker-backed: the child exists with parent linkage and reports the
    //    read-only capability. Query the worker directly for the child tab ID
    //    (the child tab propagates to the hub's ListTabs async).
    await retryUntilPass(async () => {
      const child = await nativeAgentById(native, childTabId)
      expect(child && !child.acceptsMessages
        ? 'read-only'
        : null, 'the Worker holds the child as a read-only agent').toBe('read-only')
    })

    // 7. Select the parent and prove the child answer did not leak into it.
    await tabById(page, parentTabId).click()
    await expect(assistantBubbles(page).filter({ hasText: /^CHILD_DONE$/ })).toHaveCount(0)

    // 8. The completed child turn is an exact final signal. A generic final
    // status would let a failed child pass this happy-path regression.
    await expect(row).toHaveAttribute('data-status', 'succeeded')
  })

  codexTest('keeps a new transcript read-only until the Worker answers its placement', async ({ native }) => {
    const { page, leapmuxServer, modelScript } = native
    await expectNoRegistryRows(page, leapmuxServer)
    const parentTabId = await selectedAgentTabId(page)
    const taskName = 'codex_unhydrated_child'
    await modelScript.rule({
      name: 'the child answers before its tab hydrates',
      when: {
        body: ['NEW_TASK', taskName],
      },
      respond: { text: 'CHILD_DONE' },
    })
    const start = await modelScript.queue(
      {
        toolCalls: [
          spawnSubagentToolCall(native.provider, 'spawn-child', {
            description: taskName.replaceAll('_', ' '),
            prompt: modelScript.prompt('reply with the child marker'),
          }),
        ],
      },
      { text: 'ROOT_DONE' },
    )
    await sendMessage(page, modelScript.prompt('Spawn one child and report when it finishes.'))
    await modelScript.waitForSteps(start + 2)
    const row = await requireRegistryRow(page)
    const childTabId = await registryRowChildAgentId(row)

    // The Worker answers each call of this page on one channel. While `held` is
    // set, the test keeps the frames that arrive from the Worker, and sends
    // them on in order when the check ends.
    const forwards: Array<() => void> = []
    let held = false
    await page.routeWebSocket(url => url.pathname === WS_CHANNEL_ROUTE, (browser) => {
      const server = browser.connectToServer()
      server.onMessage((message) => {
        const forward = () => browser.send(message)
        if (held)
          forwards.push(forward)
        else
          forward()
      })
    })
    // The page connects its channel when it loads, so the load follows the route.
    await page.reload()
    try {
      await requireRegistryRow(page)
      held = true
      await row.click()
      // The Hub lists the transcript before the Worker answers the placement.
      // A click on the tab selects it in that interval, without metadata.
      const transcript = tabById(page, childTabId)
      await expect(transcript).toBeVisible()
      await transcript.click()
      await expect.poll(() => forwards.length, 'the Worker answers on the held channel').toBeGreaterThan(0)
      await expectReadOnlySubagentReason(page)
      await expect(composerEditor(page)).toHaveAttribute('contenteditable', 'false')
      await expect(queuePauseButton(page)).toHaveCount(0)
    }
    finally {
      held = false
      for (const forward of forwards.splice(0))
        forward()
    }

    // The Worker's answer hydrates the transcript. It stays read-only, and it
    // holds its own answer alone.
    await expect(assistantBubbles(page).filter({ hasText: /^CHILD_DONE$/ })).toBeVisible()
    await retryUntilPass(async () => {
      const child = await nativeAgentById(native, childTabId)
      expect(child && !child.acceptsMessages
        ? 'read-only'
        : null, 'the Worker holds the child as a read-only agent').toBe('read-only')
    })
    await expectReadOnlySubagentReason(page)
    await tabById(page, parentTabId).click()
    await expect(assistantBubbles(page).filter({ hasText: /^CHILD_DONE$/ })).toHaveCount(0)
  })

  codexTest('opens an unplaced sibling into the workspace that shows a moved transcript', async ({ native }) => {
    const { page, leapmuxServer, modelScript, workspaceId } = native
    const cli = await mintCLITokenForAdmin(leapmuxServer)
    const destination = await createWorkspaceViaAPI(leapmuxServer.hubUrl, leapmuxServer.adminToken, 'Moved transcript')
    await expectNoRegistryRows(page, leapmuxServer)
    const parentTabId = await selectedAgentTabId(page)
    // Two children of one root. Each rule answers the child that received its
    // own task name.
    const taskNames = ['first_sibling', 'second_sibling']
    for (const taskName of taskNames) {
      await modelScript.rule({
        name: `${taskName} answers`,
        when: {
          body: ['NEW_TASK', taskName],
        },
        respond: { text: 'CHILD_DONE' },
      })
    }
    const start = await modelScript.queue(
      {
        toolCalls: taskNames.map(taskName => spawnSubagentToolCall(native.provider, `spawn-${taskName}`, {
          description: taskName.replaceAll('_', ' '),
          prompt: modelScript.prompt('reply with the child marker'),
        })),
      },
      { text: 'ROOT_DONE' },
    )
    await sendMessage(page, modelScript.prompt('Spawn two children and report when both finish.'))
    await modelScript.waitForSteps(start + 2)
    const firstRow = await expectRegistryRow(page, { kind: 'subagent', titleContains: taskNames[0]! })
    const secondRow = await expectRegistryRow(page, { kind: 'subagent', titleContains: taskNames[1]! })
    const firstTabId = await openChildTabFromRow(page, firstRow)
    const secondTabId = await registryRowChildAgentId(secondRow)
    expect(secondTabId).not.toBe(firstTabId)
    const tilesOf = async (workspace: string) => {
      const listed = await runCLI(cli, [
        'tab',
        'list',
        '--workspace',
        workspace,
      ]) as { tabs: { id: string, tile_id: string }[] }
      return Object.fromEntries(listed.tabs.map(tab => [tab.id, tab.tile_id]))
    }

    // The first transcript moves to another workspace. The root stays in the
    // first one, so the second transcript has no parent tile to open beside.
    await dragSidebarLeafTo(sidebarLeaves(page, workspaceId).and(page.locator(tabIdSelector(firstTabId))), workspaceRow(page, destination))
    await expect.poll(() => tilesOf(destination)).toEqual({
      [firstTabId]: expect.any(String),
    })
    await openWorkspace(page, destination)
    await expect(tabById(page, firstTabId)).toBeVisible()

    // The view of the moved transcript lists the tasks of its root. The
    // Worker places the unplaced sibling into the workspace on screen.
    await backgroundTaskRows(page, { childAgentId: secondTabId }).first().click()
    await expect(tabById(page, secondTabId)).toHaveAttribute('aria-selected', 'true')
    const moved = await tilesOf(destination)
    expect(moved).toEqual({ [firstTabId]: moved[firstTabId], [secondTabId]: moved[firstTabId] })
    expect(await tilesOf(workspaceId)).toEqual({
      [parentTabId]: expect.any(String),
    })
  })
})

codexTest.describe('provider tool rendering', () => {
  codexTest('reveals messages after an empty Codex wait result', async ({ page, authenticatedEmptyWorkspace, leapmuxServer, modelScript }) => {
    const { agentId } = await openProviderAgent(leapmuxServer, authenticatedEmptyWorkspace.workspaceId, CODEX_AGENT, { directoryPrefix: 'renderer-empty-codex-wait-' })
    // The native wait emits a completed agent item with no receivers or states.
    // Its model result reports the timeout. The empty agent item must reveal later rows.
    const callId = 'empty-wait'
    const stepIndex = await modelScript.queue(
      {
        toolCalls: [
          codexWaitAgentToolCall(callId, 1),
        ],
      },
      { text: 'VISIBLE_AFTER_EMPTY_WAIT' },
    )
    await page.reload()
    await openWorkspace(page, authenticatedEmptyWorkspace.workspaceId)
    await sendMessage(page, modelScript.prompt('Wait for the agents that are not running.'))
    const status = await modelScript.waitForSteps(stepIndex + 2)
    const nativeResult = nativeToolResult(stepRequest(status, stepIndex + 1), callId)
    expect(JSON.parse(nativeResult)).toMatchObject({
      timed_out: true,
      message: expect.stringContaining('Wait timed out.'),
    })
    expect(nativeResult).not.toMatch(/unsupported call|failed to parse function arguments/)

    const chat = page.locator('[data-chat-scroll-container="true"]').filter({ visible: true })
    await expect(chat.getByText('VISIBLE_AFTER_EMPTY_WAIT', { exact: true }).filter({ visible: true })).toBeVisible()

    const channel = await getTestChannel(leapmuxServer.hubUrl, leapmuxServer.adminToken)
    if (!agentId)
      throw new Error('The empty native wait proof needs the Worker agent ID.')
    const workerId = leapmuxServer.workerId
    if (!workerId)
      throw new Error('The empty native wait proof needs an online Worker ID.')
    const response = await channel.callWorker(workerId, WorkerAgentService.method.listAgentMessages, { agentId, limit: 200 })
    const completed = response.messages
      .filter(message => message.spanId === callId && message.spanType === 'collabAgentToolCall')
      .map((message) => {
        const content = decompressContentToString(message.content, message.contentCompression)
        if (content === null)
          throw new Error('The native wait item could not be decompressed.')
        return extractItem(JSON.parse(content))
      })
      .filter(item => item?.id === callId && item.status === 'completed')
    expect(completed).toHaveLength(1)
    expect(completed[0]).toMatchObject({ type: 'collabAgentToolCall', tool: 'wait', prompt: null })
    expect(completed[0]?.receiverThreadIds).toEqual([])
    expect(completed[0]?.agentsStates).toEqual({})
    expect(completed[0]?.senderThreadId).toEqual(expect.any(String))
    expect(completed[0]?.senderThreadId).not.toBe('')
  })
})
