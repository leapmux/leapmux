import type { MessageInitShape } from '@bufbuild/protobuf'
import type { LaunchDefaultsSchema } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import type { MemoryLevelSchema, MemoryRoleSchema } from '../../../src/generated/proto/leapmux/v1/memory_pb'
import type { ServerInfo } from '../fixtures'
import { AgentProvider, DefaultPermission } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { WorkerMemoryService } from '../../../src/generated/proto/leapmux/v1/memory_pb'
import { WorkerPrivateService } from '../../../src/generated/proto/leapmux/v1/worker_private_pb'
import { generateId } from '../../../src/lib/sync/id'
import { getTestChannel } from './api'

type MemoryServer = Pick<ServerInfo, 'hubUrl' | 'adminToken' | 'workerId'>
type Level = MessageInitShape<typeof MemoryLevelSchema>

export const USER_LEVEL: Level = { level: { case: 'user', value: {} } }

/** The level of a repository, by its key, such as `github.com/acme/payments-api`. */
export function repositoryLevel(key: string): Level {
  return { level: { case: 'repositoryKey', value: key } }
}

/** The level of the repository that a folder of the Worker belongs to. */
export function folderLevel(folder: string): Level {
  return { level: { case: 'repositoryPath', value: folder } }
}

export function workspaceLevel(workspaceId: string): Level {
  return { level: { case: 'workspaceId', value: workspaceId } }
}

export function roleLevel(roleId: string): Level {
  return { level: { case: 'roleId', value: roleId } }
}

/** Turn the shared memory of the test user on or off. */
export async function setMemoryViaAPI(server: MemoryServer, enabled: boolean): Promise<void> {
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  await channel.callWorker(server.workerId, WorkerMemoryService.method.setMemorySettings, { enabled, changeId: generateId() })
}

/** Save one entry, and return its ID. The user is the author, so no question comes up. */
export async function addMemoryEntryViaAPI(server: MemoryServer, title: string, text: string, level: Level = USER_LEVEL): Promise<string> {
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  const entryId = generateId()
  await channel.callWorker(server.workerId, WorkerMemoryService.method.changeMemoryEntries, {
    changeId: generateId(),
    changes: [{ entryId, change: { case: 'add', value: { title, text, level } } }],
  })
  return entryId
}

/** Get the task that writes the entries of the repository of `workingDir` into its AGENTS.md. */
export async function memoryTaskViaAPI(server: MemoryServer, workingDir: string): Promise<string> {
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  return (await channel.callWorker(server.workerId, WorkerMemoryService.method.getMemoryIncorporationPrompt, { workingDir })).prompt
}

/** Write the instructions of a level that has none. */
export async function setMemoryInstructionsViaAPI(server: MemoryServer, level: Level, text: string): Promise<void> {
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  await channel.callWorker(server.workerId, WorkerMemoryService.method.setMemoryInstructions, { level, text, changeId: generateId() })
}

/** Create a role, and return its ID. */
export async function addMemoryRoleViaAPI(server: MemoryServer, role: MessageInitShape<typeof MemoryRoleSchema>): Promise<string> {
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  const roleId = generateId()
  await channel.callWorker(server.workerId, WorkerMemoryService.method.saveMemoryRole, { roleId, role, changeId: generateId() })
  return roleId
}

/** Delete a role with everything on it. */
export async function deleteMemoryRoleViaAPI(server: MemoryServer, roleId: string): Promise<void> {
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  await channel.callWorker(server.workerId, WorkerMemoryService.method.deleteMemoryRole, { roleId, changeId: generateId() })
}

/** Read what the test user saved, without what differs between two accounts, such as the times and the revisions. */
export async function readMemoryViaAPI(server: MemoryServer) {
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  const { method } = WorkerMemoryService
  const [{ entries, instructions }, { roles }] = await Promise.all([
    channel.callWorker(server.workerId, method.listMemory, {}),
    channel.callWorker(server.workerId, method.listMemoryRoles, {}),
  ])
  const byText = (a: { text?: string | undefined }, b: { text?: string | undefined }) => (a.text ?? '').localeCompare(b.text ?? '')
  return {
    entries: entries.map(({ entryId, entry }) => ({ entryId, title: entry?.title, text: entry?.text, level: entry?.level, confirmed: entry?.confirmed })).toSorted(byText),
    instructions: instructions.map(({ instructions }) => ({ text: instructions?.text, level: instructions?.level })).toSorted(byText),
    roles: roles.map(({ roleId, role }) => ({ roleId, role })),
  }
}

/**
 * Remove the shared memory of the test user, and turn it off. An entry that a test leaves behind would stand in the
 * first model request of every later agent.
 */
export async function resetMemoryViaAPI(server: MemoryServer): Promise<void> {
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  const { workerId } = server
  const { method } = WorkerMemoryService
  await channel.callWorker(workerId, WorkerPrivateService.method.getAccountStore, { refresh: true })
  const [{ entries, instructions }, { roles }, { requests }, { notices }] = await Promise.all([
    channel.callWorker(workerId, method.listMemory, {}),
    channel.callWorker(workerId, method.listMemoryRoles, {}),
    channel.callWorker(workerId, method.listMemoryRequests, {}),
    channel.callWorker(workerId, method.listMemoryNotices, {}),
  ])
  for (const { requestId } of requests)
    await channel.callWorker(workerId, method.decideMemoryRequest, { requestId, allow: false, changeId: generateId() })
  for (const { noticeId, changeId } of notices)
    await channel.callWorker(workerId, method.setMemoryNotice, { noticeId, expectedChangeId: changeId, action: { case: 'dismiss', value: {} }, changeId: generateId() })
  for (const { roleId } of roles)
    await channel.callWorker(workerId, method.deleteMemoryRole, { roleId, changeId: generateId() })
  for (const { instructions: stored, changeId: expectedChangeId } of instructions)
    await channel.callWorker(workerId, method.setMemoryInstructions, { level: stored?.level, text: '', expectedChangeId, changeId: generateId() })
  const kept = entries.filter(entry => entry.entry?.level?.level.case !== 'roleId')
  for (let start = 0; start < kept.length; start += 100) {
    await channel.callWorker(workerId, method.changeMemoryEntries, {
      changeId: generateId(),
      changes: kept.slice(start, start + 100).map(({ entryId }) => ({ entryId, change: { case: 'delete' as const, value: {} } })),
    })
  }
  await setMemoryViaAPI(server, false)
  const resetRow = {
    provider: AgentProvider.UNSPECIFIED,
    model: '',
    effort: '',
    permission: DefaultPermission.AGENT_DEFAULT,
  }
  await setLaunchDefaultsViaAPI(server, {
    newTabs: resetRow,
    openedByAgents: resetRow,
    newAutomations: resetRow,
  })
}

/** Update one or more launch default rows for the test user. */
export async function setLaunchDefaultsViaAPI(
  server: MemoryServer,
  defaults: MessageInitShape<typeof LaunchDefaultsSchema>,
): Promise<void> {
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  await channel.callWorker(server.workerId, WorkerPrivateService.method.setLaunchDefaults, {
    changeId: generateId(),
    defaults,
  })
}
