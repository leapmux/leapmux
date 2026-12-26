import type { MockModelRequestRecord } from './mockModelScript'
import type { ManagedNativeScenarioContext } from './nativeScenario'
import { expect } from '@playwright/test'
import { WorkerAgentService } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { isObject } from '../../../src/lib/jsonPick'
import { getTestChannel } from './api'
import { restartDirectoryAgent } from './forkDirectory'
import { jsonStringValues } from './jsonStringValues'
import { addMemoryEntryViaAPI, setMemoryViaAPI } from './memory'
import { isSystemRow, requestRows, requestSystemFields } from './modelRequestBody'
import { sendNativeAnswer } from './nativeConversation'
import { currentNativeAgent, nativeAgentById } from './nativeScenario'
import { retryUntilPass } from './retryUntilPass'
import { uniqueMarker } from './shellArguments'
import { sendMessage, visibleOnly } from './ui'

/** Who says a text to the model: the system prompt, or a message of the user. */
type Speaker = 'system' | 'user'

/**
 * List who says `marker` in a model request, one item for each place. It reads the system fields and the messages
 * only, because a program can put more into its request, such as a log of the session.
 */
export function speakersOf(request: Pick<MockModelRequestRecord, 'protocol' | 'body'>, marker: string): Speaker[] {
  const { protocol, body } = request
  const say = (speaker: Speaker, value: unknown) => {
    const places = jsonStringValues(value).reduce((sum, text) => sum + text.split(marker).length - 1, 0)
    return Array.from({ length: places }, () => speaker)
  }
  const rows = requestRows(protocol, body)
  return [
    ...requestSystemFields(protocol, body).flatMap(field => say('system', field)),
    ...(Array.isArray(rows) ? rows : [rows]).flatMap(row => say(isObject(row) && isSystemRow(protocol, row) ? 'system' : 'user', row)),
  ]
}

export interface SharedMemoryPlaces {
  /** Who says the start text of a new session. */
  start: Speaker
  /** Who says a change before an input. */
  change?: Speaker
}

/**
 * Prove where the shared memory reaches the model:
 * - A change comes once, before the next input of a running agent.
 * - A new session gets the whole memory at its start or with its first input.
 * - A restart of the process repeats nothing and loses nothing.
 * The chat and the list of the stored sessions never show it.
 */
export async function exerciseSharedMemory(context: ManagedNativeScenarioContext, places: SharedMemoryPlaces): Promise<void> {
  const { page, leapmuxServer: server } = context
  const { start, change = 'user' } = places
  const port = uniqueMarker('MEMORYPORT')
  const queue = uniqueMarker('MEMORYQUEUE')

  // The agent runs since before the switch, so its next input explains the memory.
  await setMemoryViaAPI(server, true)
  await addMemoryEntryViaAPI(server, 'The staging port', `The staging port is ${port}.`)
  const first = await sendNativeAnswer(context, 'Which port does the staging server use?', uniqueMarker('ANSWER'))
  expect(speakersOf(first, port)).toEqual([change])
  expect(speakersOf(first, '# How to save a fact')).toEqual([change])

  await addMemoryEntryViaAPI(server, 'The queue', `The queue is ${queue}.`)
  const second = await sendNativeAnswer(context, 'Is the queue slow?', uniqueMarker('ANSWER'))
  expect(speakersOf(second, queue)).toEqual([change])
  const third = await sendNativeAnswer(context, 'Go on.', uniqueMarker('ANSWER'))
  expect(speakersOf(third, queue), 'the block comes once').toEqual([change])

  // A new session.
  const before = await currentNativeAgent(context)
  await sendMessage(page, '/clear')
  await expect(visibleOnly(page.getByText('Context cleared', { exact: true })).first()).toBeVisible()
  await retryUntilPass(async () => {
    expect((await nativeAgentById(context, before.id))?.agentSessionId ?? '').not.toBe(before.agentSessionId)
  })
  const fresh = await sendNativeAnswer(context, 'Which port does the staging server use now?', uniqueMarker('ANSWER'))
  expect(speakersOf(fresh, port)).toEqual([start])
  expect(speakersOf(fresh, queue)).toEqual([start])

  // The same session in a new process.
  const running = await currentNativeAgent(context)
  await context.waitForNativeCheckpoint?.(running.agentSessionId)
  const restarted = await restartDirectoryAgent(context, running.id)
  const resumed = await sendNativeAnswer(context, 'Is it still the same port?', uniqueMarker('ANSWER'))
  expect(speakersOf(resumed, port)).toEqual([start])
  expect(speakersOf(resumed, queue)).toEqual([start])

  await expect(page.getByText('leapmux-memory')).toHaveCount(0)
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  const { sessions } = await channel.callWorker(server.workerId, WorkerAgentService.method.listAgentSessions, {
    agentProvider: context.provider,
    workingDir: restarted.workingDir,
  })
  expect(sessions.length, 'the program stores the session').toBeGreaterThan(0)
  expect(sessions.map(session => session.title).join('\n')).not.toMatch(/leapmux-memory|shared memory/i)
}
