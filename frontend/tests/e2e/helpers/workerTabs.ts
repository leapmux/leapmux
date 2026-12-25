import type { JsonValue } from '@bufbuild/protobuf'
import type { GitCommitComparison } from '../../../src/generated/proto/leapmux/v1/git_pb'
import type { TabCloseOutcome } from '../../../src/generated/proto/leapmux/v1/worker_tab_pb'
import type { WorkspaceTab } from '../../../src/generated/proto/leapmux/v1/workspace_pb'
import type { AgentServer } from './api'
import type { ManagedNativeScenarioContext } from './nativeScenario'
import { create, fromJson, toJson } from '@bufbuild/protobuf'
import { expect } from '@playwright/test'
import { TAB_CLOSE_CLIENT_WAIT_MS } from '../../../src/generated/contracts/tab-close'
import {
  AgentStatus,
  WorkerAgentService,
} from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { TabType, WorktreeAction } from '../../../src/generated/proto/leapmux/v1/common_pb'
import {
  WorkerGitService,
} from '../../../src/generated/proto/leapmux/v1/git_pb'
import {
  ExecuteLayoutCommandsRequestSchema,
  ExecuteLayoutCommandsResponseSchema,
  GetLayoutSnapshotResponseSchema,
  LayoutCommandEnvelopeSchema,
} from '../../../src/generated/proto/leapmux/v1/layout_pb'
import {
  TerminalStatus,
  WorkerTerminalService,
} from '../../../src/generated/proto/leapmux/v1/terminal_pb'
import { WorkerPrivateService } from '../../../src/generated/proto/leapmux/v1/worker_private_pb'
import { WorkerTabService } from '../../../src/generated/proto/leapmux/v1/worker_tab_pb'
import { ListTabsResponseSchema } from '../../../src/generated/proto/leapmux/v1/workspace_pb'
import { isObject, pickString } from '../../../src/lib/jsonPick'
import { buildCloseTabsCommand, layoutStateFromSnapshot, planTabClose } from '../../../src/lib/layout'
import { generateId } from '../../../src/lib/sync/id'
import { API_POLL_INTERVAL_MS, callHub, getTestChannel } from './api'
import { mintCLITokenForAdmin, runCLI } from './cli'
import { nativeAgentById } from './nativeScenario'
import { retryUntilPass } from './retryUntilPass'
import { waitTimeoutBeforeTestDeadline } from './testDeadline'

/*
 * The Worker RPCs that read, close, and inspect the tabs of a workspace, through
 * the E2EE channel. A Worker RPC takes tab IDs, so each list first reads the
 * workspace's tabs from the Hub.
 */

/**
 * Wait until the workspace holds `expectedCount` agents and none is still
 * AGENT_STATUS_STARTING.
 *
 * `waitForAgentsViaAPI` waits only for an agent to APPEAR, which OpenAgent
 * satisfies as soon as the DB row exists. The git-mode work (creating a worktree,
 * checking a branch out) and the `worktree_tabs` registration both happen on the
 * async startup goroutine AFTER that. So a test that acts on those effects --
 * reading the branch off disk, or closing a sibling tab and expecting the
 * worktree to still be referenced -- has to wait for startup, not for arrival.
 * Reading immediately is a race that fails more often than it passes.
 * Use the test's remaining wait budget by default so a slow native handshake
 * can finish while the test still has time.
 */
export async function waitForAgentStartupViaAPI(
  hubUrl: string,
  token: string,
  workerId: string,
  workspaceId: string,
  expectedCount = 1,
  timeoutMs = waitTimeoutBeforeTestDeadline() || 30_000,
  intervalMs = API_POLL_INTERVAL_MS,
): Promise<Array<{ id: string, title: string, workingDir: string, status: number, startupError: string }>> {
  const deadline = Date.now() + timeoutMs
  const reads: AgentListReads = {}
  while (true) {
    const agents = await listAgentsForWait(hubUrl, token, workerId, workspaceId, reads)
    // A FAILED startup is terminal, so waiting longer cannot help -- and it is
    // the interesting case: the git-mode work is what failed, so every
    // downstream assertion (the worktree exists, the branch is checked out)
    // would report a confusing false instead of the worker's actual error.
    const failed = agents.filter(a => a.status === AgentStatus.STARTUP_FAILED)
    if (failed.length > 0) {
      throw new Error(
        `waitForAgentStartupViaAPI: agent startup failed: ${failed.map(a => `${a.id}: ${a.startupError || '(no startup_error reported)'}`).join('; ')}`,
      )
    }
    if (agents.length >= expectedCount && agents.every(a => a.status !== AgentStatus.STARTING)) {
      return agents
    }
    if (Date.now() >= deadline) {
      throw new Error(
        `waitForAgentStartupViaAPI: ${expectedCount} agent(s) did not finish starting within ${timeoutMs}ms `
        + `(saw ${JSON.stringify(agents)})${lastFailedRead(reads)}`,
      )
    }
    await new Promise(r => setTimeout(r, intervalMs))
  }
}

/** The verdict of one CloseTab: empty strings for a clean close. */
export interface CloseTabVerdict {
  worktreePath: string
  worktreeId: string
  failureMessage: string
  failureDetail: string
}

// The Worker verifies retirement on the Hub before touching a live process.
// A direct provider test must submit the same guarded close as the browser.
async function retireTestTab(hubUrl: string, cookie: string, workerId: string, tabType: TabType, tabId: string) {
  const { snapshot } = fromJson(GetLayoutSnapshotResponseSchema, await callHub<JsonValue>(hubUrl, 'LayoutService/GetLayoutSnapshot', {}, { cookie, operation: 'read the tab before closing it' }))
  if (!snapshot)
    throw new Error('The Hub returned no layout snapshot before tab retirement.')
  const state = layoutStateFromSnapshot(snapshot)
  const tab = state.tabs[tabId]
  if (!tab)
    return
  if (tab.workerId !== workerId || tab.tabType !== tabType)
    throw new Error('The selected tab has another Worker or type.')
  const topology = planTabClose(state, [tabId], true)
  if (topology.ordinary.length > 1)
    throw new Error('Use the reviewed tree close for an agent with child tabs.')
  if (topology.ordinary.length === 0 && topology.native.length === 0)
    return
  const cmd = buildCloseTabsCommand(topology)
  const idempotencyKey = generateId()
  const request = toJson(ExecuteLayoutCommandsRequestSchema, create(ExecuteLayoutCommandsRequestSchema, {
    commands: [
      create(LayoutCommandEnvelopeSchema, {
        clientSeq: 1n,
        idempotencyKey,
        command: cmd,
      }),
    ],
  }))
  const { results } = fromJson(ExecuteLayoutCommandsResponseSchema, await callHub<JsonValue>(hubUrl, 'LayoutService/ExecuteLayoutCommands', request, { cookie, operation: 'retire the selected test tab' }))
  const result = results[0]
  if (result?.idempotencyKey !== idempotencyKey || result.outcome.case !== 'committed') {
    throw new Error(`The Hub did not retire ${tabId}. ${result?.outcome.case === 'rejected'
      ? result.outcome.value.message || result.outcome.value.reason
      : 'No matching commit receipt.'}`)
  }
}

/**
 * Close one tab via E2EE channel through the Worker's one close RPC, and wait
 * for its outcome. Pass `worktreeAction` to remove the worktree after the
 * teardown (REMOVE) or keep it (KEEP).
 *
 * The Worker acknowledges CloseTab at once and closes the tab in the
 * background. It reports the outcome as the private event TabCloseFinished,
 * which carries the close_id of the request. The helper subscribes before it
 * sends the request, and the bootstrap of a subscription replays every outcome
 * that the Worker keeps, so the outcome cannot pass unseen. An outcome of
 * another close_id belongs to another close and is ignored.
 */
export async function closeTabViaAPI(
  hubUrl: string,
  token: string,
  workerId: string,
  tabType: TabType,
  tabId: string,
  worktreeAction: WorktreeAction,
): Promise<CloseTabVerdict> {
  const channel = await getTestChannel(hubUrl, token)
  await retireTestTab(hubUrl, token, workerId, tabType, tabId)
  const closeId = crypto.randomUUID()
  const channelId = await channel.getOrOpenChannel(workerId)
  const events = channel.stream(channelId, WorkerPrivateService.method.watchWorkerPrivateEvents, {})
  let timer: ReturnType<typeof setTimeout> | undefined
  const finished = new Promise<TabCloseOutcome>((resolve, reject) => {
    timer = setTimeout(() => reject(new Error(`The Worker reported no outcome for the close of ${tabId} within ${TAB_CLOSE_CLIENT_WAIT_MS} ms.`)), TAB_CLOSE_CLIENT_WAIT_MS)
    events.onMessage((event) => {
      if (event.payload.case === 'stateUpdate'
        && event.payload.value.update.case === 'tabCloseFinished'
        && event.payload.value.update.value.closeId === closeId
        && event.payload.value.update.value.outcome) {
        resolve(event.payload.value.update.value.outcome)
      }
    })
    events.onError(reject)
    events.onEnd(() => reject(new Error(`The private event stream ended before the close of ${tabId} reported its outcome.`)))
  })
  // A refused request ends the wait below before it reads this promise.
  finished.catch(() => {})
  try {
    await channel.callWorker(workerId, WorkerTabService.method.closeTab, {
      tab: { tabType, tabId },
      worktreeAction,
      closeId,
    })
    const outcome = await finished
    return {
      worktreePath: outcome.worktreePath,
      worktreeId: outcome.worktreeId,
      failureMessage: outcome.failureMessage,
      failureDetail: outcome.failureDetail,
    }
  }
  finally {
    clearTimeout(timer)
    events.cancel()
  }
}

/** Close a terminal via E2EE channel. See {@link closeTabViaAPI}. */
export function closeTerminalViaAPI(
  hubUrl: string,
  token: string,
  workerId: string,
  terminalId: string,
  worktreeAction: WorktreeAction = WorktreeAction.KEEP,
): Promise<CloseTabVerdict> {
  return closeTabViaAPI(hubUrl, token, workerId, TabType.TERMINAL, terminalId, worktreeAction)
}

/** Close an agent via E2EE channel. See {@link closeTabViaAPI}. */
export function closeAgentViaAPI(
  hubUrl: string,
  token: string,
  workerId: string,
  agentId: string,
  worktreeAction: WorktreeAction = WorktreeAction.KEEP,
): Promise<CloseTabVerdict> {
  return closeTabViaAPI(hubUrl, token, workerId, TabType.AGENT, agentId, worktreeAction)
}

/**
 * Retire the tab at the Hub and wait for the Worker to finish closing the agent.
 * The Worker refuses a direct CloseTab while the Hub still lists the live tab.
 */
export async function closeNativeAgentAndWait(
  context: Pick<ManagedNativeScenarioContext, 'leapmuxServer'>,
  agentId: string,
): Promise<void> {
  if (!agentId)
    throw new Error('The native agent close requires an agent ID.')
  const cli = await mintCLITokenForAdmin(context.leapmuxServer)
  const closed = await runCLI(cli, [
    'tab',
    'close',
    agentId,
    '--allow-busy',
    '--worktree',
    'keep',
  ])
  if (!isObject(closed) || closed.id !== agentId || closed.tombstoned !== true)
    throw new Error(`The Hub did not confirm retirement of agent ${agentId}.`)
  const failure = pickString(closed, 'worker_close_error') || pickString(closed, 'worker_close_failure')
  const detail = pickString(closed, 'worker_close_failure_detail')
  if (failure || detail) {
    const reason = detail
      ? `${failure || 'no message'} (${detail})`
      : failure
    throw new Error(`The Worker refused to close agent ${agentId}: ${reason}`)
  }
  await waitForWorkerAgentsClosed(context, [agentId])
}

/**
 * Wait until the Worker's `ListAgents` omits each agent of `agentIds`. The Worker lists only rows that are not closed,
 * so the omission shows that it recorded each completed close, whatever started the close: an API call, or a dialog
 * of the page.
 *
 * The read asks the Worker for the agent IDs themselves. A read through the Hub's tab list cannot prove a close,
 * because the Hub's tombstone removes the tabs from that list before the Worker closes the agents.
 */
export async function waitForWorkerAgentsClosed(
  context: Pick<ManagedNativeScenarioContext, 'leapmuxServer'>,
  agentIds: readonly string[],
): Promise<void> {
  if (agentIds.length === 0 || agentIds.some(agentId => !agentId))
    throw new Error('The Worker close wait requires one or more agent IDs, each nonempty.')
  // A Worker read can fail for a moment during a reconnect, so the wait retries the reads and the match together.
  await retryUntilPass(async () => {
    const agents = await Promise.all(agentIds.map(agentId => nativeAgentById(context, agentId)))
    const listed = agents.flatMap(agent => agent
      ? [agent.id]
      : [])
    expect(listed, `The Worker still lists the closed agents ${listed.join(', ')}.`).toEqual([])
  })
}

/**
 * Poll `listAgentsViaAPI` until at least one agent is returned or the
 * timeout elapses.  Call this instead of `listAgentsViaAPI` directly when
 * the agent was just created via the UI or an API call that may not have
 * been persisted by the backend yet.
 */
export async function waitForAgentsViaAPI(
  hubUrl: string,
  token: string,
  workerId: string,
  workspaceId: string,
  timeoutMs = 15_000,
  intervalMs = API_POLL_INTERVAL_MS,
): Promise<Array<{ id: string, title: string, workingDir: string, status: number, startupError: string }>> {
  const deadline = Date.now() + timeoutMs
  const reads: AgentListReads = {}
  while (true) {
    const agents = await listAgentsForWait(hubUrl, token, workerId, workspaceId, reads)
    if (agents.length > 0) {
      return agents
    }
    if (Date.now() >= deadline) {
      throw new Error(`No agents appeared for workspace ${workspaceId} within ${timeoutMs}ms${lastFailedRead(reads)}`)
    }
    await new Promise(r => setTimeout(r, intervalMs))
  }
}

/** The last read of a wait loop over `listAgentsViaAPI` that threw. */
interface AgentListReads {
  lastFailure?: unknown
}

/**
 * Read the agents of the workspace for a wait loop. The Hub read and the channel read throw while the Hub or the Worker
 * restarts, so a read that throws reads as no agent, and `reads` keeps the error for the message of a timeout.
 */
async function listAgentsForWait(hubUrl: string, token: string, workerId: string, workspaceId: string, reads: AgentListReads) {
  try {
    return await listAgentsViaAPI(hubUrl, token, workerId, workspaceId)
  }
  catch (error) {
    reads.lastFailure = error
    return []
  }
}

/** State the last read that threw, as the tail of a timeout message, or '' when no read threw. */
function lastFailedRead(reads: AgentListReads): string {
  if (reads.lastFailure === undefined)
    return ''
  return `; the last read that failed: ${reads.lastFailure instanceof Error
    ? reads.lastFailure.message
    : String(reads.lastFailure)}`
}

/** Read the tabs of a workspace from the hub's ListTabs. */
export async function listTabsForWorkspace(hubUrl: string, token: string, workspaceId: string): Promise<WorkspaceTab[]> {
  return fromJson(ListTabsResponseSchema, await callHub<JsonValue>(
    hubUrl,
    'WorkspaceService/ListTabs',
    {
      workspaceIds: [workspaceId],
    },
    { cookie: token, operation: `listTabsForWorkspace(${workspaceId})` },
  )).tabs
}

/**
 * Read the IDs of the workspace's tabs of one type from the hub's ListTabs.
 * The hub's list is the first half of every Worker read below: a Worker RPC takes tab IDs, not a workspace ID.
 */
async function workspaceTabIdsViaAPI(
  hubUrl: string,
  token: string,
  workspaceId: string,
  tabType: TabType.AGENT | TabType.TERMINAL,
): Promise<string[]> {
  return (await listTabsForWorkspace(hubUrl, token, workspaceId)).flatMap(tab => tab.tab?.tabType === tabType
    ? [tab.tab.tabId]
    : [])
}

/**
 * List the agents of a workspace: the Hub's ListTabs gives the agent tab IDs, and the Worker's ListAgents reads those
 * agents. ListAgents takes tab IDs, not a workspace ID.
 *
 * A failed read throws, from the Hub or from the Worker, so a caller never takes a failed read for an empty list. A
 * wait that must outlast a reconnect retries the read: `waitForAgentsViaAPI` does, and so does a read inside
 * `retryUntilPass` (`./retryUntilPass.ts`).
 *
 * Do not wait for an empty list through this read to prove a close. The Hub's tombstone removes the tab from ListTabs
 * before the Worker closes the agent, and the read then asks the Worker for nothing. `waitForWorkerAgentsClosed` asks
 * the Worker for each closed agent.
 */
export async function listAgentsViaAPI(
  hubUrl: string,
  token: string,
  workerId: string,
  workspaceId: string,
): Promise<Array<{ id: string, title: string, workingDir: string, status: number, startupError: string }>> {
  const agentTabIds = await workspaceTabIdsViaAPI(hubUrl, token, workspaceId, TabType.AGENT)
  if (agentTabIds.length === 0) {
    return []
  }

  const channel = await getTestChannel(hubUrl, token)
  const resp = await channel.callWorker(
    workerId,
    WorkerAgentService.method.listAgents,
    { tabIds: agentTabIds },
  )
  return resp.agents.map(a => ({
    id: a.id,
    title: a.title,
    workingDir: a.workingDir,
    status: a.status,
    startupError: a.startupError,
  }))
}

/**
 * The status of one agent of the workspace, as its Worker reports it, or undefined while the Worker lists no such
 * agent. The Worker, not the tab bar, is the authority on an agent's state. A failed Hub or Worker read throws, so a
 * wait on this read uses `waitForAgentStatusViaAPI`, not `expect.poll`.
 */
export async function agentStatusViaAPI(server: AgentServer, workspaceId: string, agentId: string): Promise<number | undefined> {
  const agents = await listAgentsViaAPI(server.hubUrl, server.adminToken, server.workerId, workspaceId)
  return agents.find(agent => agent.id === agentId)?.status
}

/** Wait until the Worker reports `status` for one agent of the workspace. A read that throws starts the next read. */
export async function waitForAgentStatusViaAPI(server: AgentServer, workspaceId: string, agentId: string, status: AgentStatus): Promise<void> {
  await retryUntilPass(async () => {
    expect(await agentStatusViaAPI(server, workspaceId, agentId), `the Worker reports agent ${agentId} as ${AgentStatus[status]}`).toBe(status)
  })
}

/**
 * Whether the Worker reports one terminal of the workspace as exited, or undefined while it lists no such terminal.
 * A wait on this read uses `waitForTerminalExitViaAPI`, as `agentStatusViaAPI` explains.
 */
export async function terminalExitedViaAPI(server: AgentServer, workspaceId: string, terminalId: string): Promise<boolean | undefined> {
  const terminals = await listTerminalsViaAPI(server.hubUrl, server.adminToken, server.workerId, workspaceId)
  return terminals.find(terminal => terminal.id === terminalId)?.exited
}

/** Wait until the Worker reports one terminal of the workspace as exited. A read that throws starts the next read. */
export async function waitForTerminalExitViaAPI(server: AgentServer, workspaceId: string, terminalId: string): Promise<void> {
  await retryUntilPass(async () => {
    expect(await terminalExitedViaAPI(server, workspaceId, terminalId), `the Worker reports terminal ${terminalId} as exited`).toBe(true)
  })
}

/**
 * Wait until the workspace holds exactly one agent on its Worker, and return it.
 * More than one agent fails at once, because a test that reads "the" agent would then read an arbitrary one.
 */
export async function waitForSoleAgentViaAPI(
  server: AgentServer,
  workspaceId: string,
): Promise<{ id: string, title: string, workingDir: string, status: number, startupError: string }> {
  const agents = await waitForAgentsViaAPI(server.hubUrl, server.adminToken, server.workerId, workspaceId)
  const [agent, ...others] = agents
  if (!agent || others.length > 0)
    throw new Error(`Workspace ${workspaceId} must hold exactly one agent, but its Worker lists ${agents.length}: ${agents.map(item => item.id).join(', ')}.`)
  return agent
}

/**
 * Wait until one of the titles that `list` returns equals `title`, and state `message` on a timeout.
 * The Worker's database is the one durable home of a tab title, so `list` reads the Worker, for example through
 * `listTerminalsViaAPI`. A read that throws counts as a miss, and the wait reads again. A timeout reports the last
 * failure: the failed read, or the titles that the last read returned.
 */
export async function waitForWorkerTabTitle(
  list: () => Promise<ReadonlyArray<{ title: string }>>,
  title: string,
  message: string,
): Promise<void> {
  if (title === '')
    throw new Error('A stored tab title check needs a title, because a tab with no title would match an empty one.')
  // `expect.poll` cannot retry a read here: it ends at the first read that throws, and only a failed match starts its
  // next attempt. `toPass` retries the read and the match together.
  // The outer `expect` holds `message`, as waitTimeoutBeforeTestDeadline requires.
  await expect(async () => {
    expect((await list()).map(tab => tab.title)).toContain(title)
  }, message).toPass({
    timeout: waitTimeoutBeforeTestDeadline(),
  })
}

/**
 * List a workspace's terminals via hub ListTabs + worker ListTerminals.
 *
 * The worker's DB is the only durable home of a terminal's title, so this is
 * where a test asks whether a rename PERSISTED. The tab bar shows a rename
 * immediately -- the handler patches local metadata and fires
 * `RenameTerminal` without awaiting it -- so a reload or a worker restart
 * begun in that window drops the write and the failure reads as a
 * persistence regression. Sibling of `listAgentsViaAPI`, same two-step shape.
 *
 * A failed read throws, as `listAgentsViaAPI` states. A wait that must outlast a reconnect retries the read, as
 * `waitForWorkerTabTitle` and `waitForTerminalExitViaAPI` do.
 */
export async function listTerminalsViaAPI(
  hubUrl: string,
  token: string,
  workerId: string,
  workspaceId: string,
): Promise<Array<{ id: string, title: string, workingDir: string, status: number, exited: boolean }>> {
  const terminalTabIds = await workspaceTabIdsViaAPI(hubUrl, token, workspaceId, TabType.TERMINAL)
  if (terminalTabIds.length === 0) {
    return []
  }

  const channel = await getTestChannel(hubUrl, token)
  const resp = await channel.callWorker(
    workerId,
    WorkerTerminalService.method.listTerminals,
    { tabIds: terminalTabIds },
  )
  return resp.terminals.map(t => ({
    id: t.terminalId,
    title: t.title,
    workingDir: t.workingDir,
    status: t.status,
    exited: t.status === TerminalStatus.EXITED,
  }))
}

/**
 * Inspect the last-tab close state via E2EE channel.
 */
export async function inspectLastTabCloseViaAPI(
  hubUrl: string,
  token: string,
  workerId: string,
  tabType: TabType,
  tabId: string,
): Promise<{
  target: number
  shouldPrompt: boolean
  worktreePath: string
  worktreeId: string
  branchName: string
  canPush: boolean
  hasUncommittedChanges: boolean
  comparison: GitCommitComparison | undefined
  remoteBranchMissing: boolean
}> {
  const channel = await getTestChannel(hubUrl, token)
  const resp = await channel.callWorker(
    workerId,
    WorkerGitService.method.inspectLastTabClose,
    {
      tab: { tabType, tabId },
    },
  )
  const gs = resp.gitState
  return {
    target: resp.target,
    shouldPrompt: resp.shouldPrompt,
    worktreePath: resp.worktreePath,
    worktreeId: resp.worktreeId,
    branchName: resp.branchName,
    canPush: gs?.canPush ?? false,
    hasUncommittedChanges: gs?.hasUncommittedChanges ?? false,
    comparison: gs?.comparison,
    remoteBranchMissing: gs?.remoteBranchMissing ?? false,
  }
}

/**
 * Push or commit-and-push the branch a tab lives on, via E2EE channel.
 */
export async function pushBranchViaAPI(
  hubUrl: string,
  token: string,
  workerId: string,
  workingDir: string,
): Promise<void> {
  const channel = await getTestChannel(hubUrl, token)
  await channel.callWorker(
    workerId,
    WorkerGitService.method.pushBranch,
    { workingDir },
  )
}
