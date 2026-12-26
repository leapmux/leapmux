import type { MockModelRequestRecord } from './mockModelScript'
import type { ManagedNativeScenarioContext } from './nativeScenario'
import { mkdirSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { isObject } from '../../../src/lib/jsonPick'
import { jsonStringValues } from './jsonStringValues'
import { setMemoryViaAPI } from './memory'
import { requestToolDescriptors } from './modelRequestBody'
import { openNativeAgent } from './nativeAgentOpen'
import { sendNativeAnswer } from './nativeConversation'
import { currentNativeAgent } from './nativeScenario'
import { deliberateWorkingDir } from './providerWorkingDir'
import { uniqueMarker } from './shellArguments'

/** What the model sees of the memory that a program has without LeapMux. */
export interface OwnMemory {
  /** Write a note with `marker` where the program reads its own notes, and return the texts that a request has only because of them. */
  writeNote?: (workingDir: string, marker: string) => readonly string[]
  /** The tools with which the model reads and writes these notes. */
  tools?: readonly string[]
  /** The program has no own memory in a session of LeapMux, also while the shared memory is off. */
  isOffInLeapMux?: boolean
}

/** Write one file below `folder`, and create the folder. */
export function writeOwnNote(folder: string, name: string, text: string): void {
  mkdirSync(folder, { recursive: true })
  writeFileSync(join(folder, name), text)
}

/** The names of all tools of a request, also the ones that stand in a namespace. */
function toolNames({ protocol, body }: MockModelRequestRecord): unknown[] {
  return (requestToolDescriptors(protocol, body) ?? []).flatMap(({ name, tools }) => [
    name,
    ...(Array.isArray(tools) ? tools.map((tool: unknown) => isObject(tool) && tool.name) : []),
  ])
}

/**
 * Prove that a program of `ownMemoryPrograms` starts without its own memory while the shared memory is on. The first
 * agent starts while the shared memory is off, and it shows that the program would use its own memory here.
 */
export async function exerciseOwnMemory(context: ManagedNativeScenarioContext, { writeNote, tools = [], isOffInLeapMux = false }: OwnMemory): Promise<void> {
  const workingDir = deliberateWorkingDir((await currentNativeAgent(context)).workingDir, 'The program can keep its notes for one directory.')
  const texts = writeNote?.(workingDir, uniqueMarker('OWNNOTE')) ?? []
  const shown = async () => {
    // A program reads its notes at the start of a session.
    await openNativeAgent(context, { workingDir })
    const request = await sendNativeAnswer(context, 'Which port does the test database need?', uniqueMarker('ANSWER'))
    const body = jsonStringValues(request.body).join('\n')
    const names = toolNames(request)
    return [...texts.filter(text => body.includes(text)), ...tools.filter(tool => names.includes(tool))]
  }
  await setMemoryViaAPI(context.leapmuxServer, false)
  expect(await shown(), 'the own memory while the shared memory is off').toEqual(isOffInLeapMux
    ? []
    : [...texts, ...tools])
  await setMemoryViaAPI(context.leapmuxServer, true)
  expect(await shown(), 'the own memory while the shared memory is on').toEqual([])
}
