import type { MockModelRequestRecord } from './mockModelScript'
import type { ManagedNativeScenarioContext } from './nativeScenario'
import { realpathSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { AgentInputKind, WorkerAgentInputService, WorkerAgentService } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { isObject } from '../../../src/lib/jsonPick'
import { generateId } from '../../../src/lib/sync/id'
import { getTestChannel } from './api'
import { restartDirectoryAgent } from './forkDirectory'
import { jsonStringValues } from './jsonStringValues'
import { addMemoryEntryViaAPI, folderLevel, memoryTaskViaAPI, setMemoryViaAPI } from './memory'
import { isSystemRow, requestRows, requestSystemFields } from './modelRequestBody'
import { sendNativeAnswer } from './nativeConversation'
import { currentNativeAgent, nativeAgentById, nativeTextStep } from './nativeScenario'
import { retryUntilPass } from './retryUntilPass'
import { createTestDirectory } from './runDirectory'
import { uniqueMarker } from './shellArguments'
import { sendMessage, visibleOnly, waitForAgentIdle } from './ui'
import { createGitRepo } from './worktree'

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
 * Write one file for each form of a file reference that a program can know, and return the references, and a reader
 * that lists the forms whose file a request holds. All files stand outside of the working directory, except the ones of
 * the relative references.
 */
function fileReferences(workingDir: string) {
  const outside = realpathSync(createTestDirectory('memory-reference-'))
  const forms = {
    'a path': { file: join(outside, 'plain.txt'), write: (file: string) => `@${file}` },
    'a path in double quotes': { file: join(outside, 'in double quotes.txt'), write: (file: string) => `@"${file}"` },
    'a path in single quotes': { file: join(outside, 'in single quotes.txt'), write: (file: string) => `@'${file}'` },
    'a path with an escaped space': { file: join(outside, 'an escape.txt'), write: (file: string) => `@${file.replaceAll(' ', '\\ ')}` },
    'a path with a kind': { file: join(outside, 'kind.txt'), write: (file: string) => `@file:${file}` },
    'a relative path': { file: join(workingDir, 'memory-reference.txt'), write: () => '@memory-reference.txt' },
    'a relative path with a kind': { file: join(workingDir, 'memory-kind.txt'), write: () => '@file:memory-kind.txt' },
  }
  const written = Object.entries(forms).map(([form, { file, write }]) => {
    const content = uniqueMarker('MEMORYFILE')
    writeFileSync(file, `${content}\n`)
    return { form, content, reference: write(file) }
  })
  return {
    text: written.map(({ reference }) => reference).join('\n'),
    formsIn: (body: string) => written.filter(({ content }) => body.includes(content)).map(({ form }) => form),
  }
}

/**
 * Send the task that writes an entry of a repository into its AGENTS.md, as a message of the user, and return the
 * model request of it. LeapMux writes the task, so it goes around the composer, as `leapmux memory incorporate` does.
 */
async function sendMemoryTask(context: ManagedNativeScenarioContext, entryText: string): Promise<MockModelRequestRecord> {
  const { leapmuxServer: server, modelScript, page } = context
  const repo = createGitRepo(realpathSync(createTestDirectory('memory-task-')), 'docs')
  await addMemoryEntryViaAPI(server, 'The files of the docs', entryText, folderLevel(repo))
  const task = await memoryTaskViaAPI(server, repo)
  const step = await modelScript.queue(nativeTextStep(context, uniqueMarker('ANSWER')))
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  await channel.callWorker(server.workerId, WorkerAgentInputService.method.enqueueAgentInput, {
    agentId: (await currentNativeAgent(context)).id,
    inputId: generateId(),
    text: modelScript.prompt(task),
    kind: AgentInputKind.USER_MESSAGE,
  })
  await modelScript.waitForSteps(step + 1)
  await waitForAgentIdle(page)
  return modelScript.requestAt(step)
}

/**
 * Prove where the shared memory reaches the model:
 * - A change comes once, before the next input of a running agent.
 * - A new session gets the whole memory at its start or with its first input.
 * - A restart of the process repeats nothing and loses nothing.
 * - A reference to a file stays a text: no program puts the content of the file into a request. This holds also for the
 *   task that writes an entry into AGENTS.md, which is a message of the user.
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
  const references = fileReferences((await currentNativeAgent(context)).workingDir)
  await addMemoryEntryViaAPI(server, 'The files', references.text)
  const first = await sendNativeAnswer(context, 'Which port does the staging server use?', uniqueMarker('ANSWER'))
  expect(speakersOf(first, port)).toEqual([change])
  expect(speakersOf(first, '# How to save a fact')).toEqual([change])

  await addMemoryEntryViaAPI(server, 'The queue', `The queue is ${queue}.`)
  const second = await sendNativeAnswer(context, 'Is the queue slow?', uniqueMarker('ANSWER'))
  expect(speakersOf(second, queue)).toEqual([change])
  const third = await sendNativeAnswer(context, 'Go on.', uniqueMarker('ANSWER'))
  expect(speakersOf(third, queue), 'the block comes once').toEqual([change])
  const task = await sendMemoryTask(context, references.text)
  expect(speakersOf(task, 'The files of the docs'), 'the model reads the task').toEqual(['user'])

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

  const { requests } = await context.modelScript.status()
  expect(requests.map(({ body }) => references.formsIn(JSON.stringify(body))), 'no request holds the content of a file').toEqual(requests.map(() => []))
  expect(speakersOf(resumed, 'plain.txt'), 'the model reads the words').toEqual([start])

  await expect(page.getByText('leapmux-memory')).toHaveCount(0)
  const channel = await getTestChannel(server.hubUrl, server.adminToken)
  const { sessions } = await channel.callWorker(server.workerId, WorkerAgentService.method.listAgentSessions, {
    agentProvider: context.provider,
    workingDir: restarted.workingDir,
  })
  expect(sessions.length, 'the program stores the session').toBeGreaterThan(0)
  // The first words of the task are a title of the user: some programs show the last message of a session.
  expect(sessions.map(session => session.title).join('\n')).not.toMatch(/leapmux-memory|(?<!Write facts of the )shared memory/i)
}
