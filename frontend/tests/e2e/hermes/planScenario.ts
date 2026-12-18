import type { MockModelRequestRecord } from '../helpers/mockModelScript'
import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { existsSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { currentNativeAgent, nativeModelContextText } from '../helpers/nativeScenario'
import { runNativeToolSteps } from '../helpers/nativeToolExecution'
import { nativeToolResult } from '../helpers/nativeToolResult'
import { readToolCall, writeToolCall } from '../helpers/providerToolCalls'
import { uniqueMarker } from '../helpers/shellArguments'

/** The opening of the instructions that Hermes puts around the task of a `/plan` command. */
export const PLAN_DIRECTIVE = '[/plan — plan mode]'

/**
 * Plan one task with the `/plan` command of Hermes. The model reads the context and writes the plan file that the
 * instructions ask for. Return the first request, which holds the instructions.
 */
export async function exerciseHermesPlan(context: ManagedNativeScenarioContext): Promise<MockModelRequestRecord> {
  const { workingDir } = await currentNativeAgent(context)
  const marker = uniqueMarker('HERMESPLAN')
  const source = join(workingDir, `plan-context-${marker}.txt`)
  const plan = join(workingDir, '.hermes', 'plans', `${marker}.md`)
  const content = `# Plan ${marker}\n\n1. Read the context.\n2. Change the parser.\n`
  writeFileSync(source, `${marker}\n`)
  const [readId, writeId] = [`read-${marker}`, `write-${marker}`]
  const start = await runNativeToolSteps(context, {
    prompt: `/plan Change the parser as ${marker} states.`,
    steps: [
      {
        toolCalls: [
          readToolCall(context.provider, readId, source),
        ],
      },
      {
        toolCalls: [
          writeToolCall(context.provider, writeId, { path: plan, content }),
        ],
      },
    ],
    answer: `The plan ${marker} is ready.`,
    permissions: 'none',
  })
  const request = await context.modelScript.requestAt(start)
  const text = nativeModelContextText(request)
  expect(text).toContain(PLAN_DIRECTIVE)
  expect(text).toContain(`Change the parser as ${marker} states.`)
  expect(nativeToolResult(await context.modelScript.requestAt(start + 1), readId)).toContain(marker)
  expect(existsSync(plan)).toBe(true)
  expect(readFileSync(plan, 'utf8')).toBe(content)
  return request
}
