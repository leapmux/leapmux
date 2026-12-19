import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import type { HeldNativeChild } from '../helpers/runningChildProof'
import { writeFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { readToolCall, spawnSubagentToolCall } from '../helpers/providerToolCalls'
import { HELD_NATIVE_CHILD_DESCRIPTION, openRunningNativeChild } from '../helpers/runningChildProof'
import { uniqueMarker } from '../helpers/shellArguments'
import { waitForAgentIdle } from '../helpers/ui'

/** The opening of the prompt with which Hermes reports finished children to their parent, in a turn of its own. */
export const CHILD_REPORT_PATTERN = '\\[ASYNC DELEGATION'

/** What the parent answers to the report of a child. */
export const CHILD_REPORT_ANSWER = 'The native parent read the report of its child.'

const CHILD_REPORT_RULE = 'the parent reads the report of its child'

export interface HermesChild extends HeldNativeChild {
  /** The task that the child got, without the scenario marker. */
  task: string
  /** The call ID of the native Read that the child makes. */
  readCallId: string
  /** The text of the file that the child reads. */
  fileText: string
  /** The final answer of the child. */
  report: string
  /** Wait until the parent answered the report of the child, which starts a turn of the parent. */
  waitForReport: () => Promise<void>
}

/** Answer each report that Hermes brings to the parent. A test can have several children, and one turn can report two. */
export async function answerChildReports(context: ManagedNativeScenarioContext): Promise<void> {
  await context.modelScript.rule({
    name: CHILD_REPORT_RULE,
    priority: 'high',
    when: { user: CHILD_REPORT_PATTERN },
    respond: { text: CHILD_REPORT_ANSWER },
  })
}

/** Wait until the parent answered `count` reports. */
export async function waitForChildReports(context: ManagedNativeScenarioContext, count = 1): Promise<void> {
  await expect.poll(async () => (await context.modelScript.status()).ruleMatches[CHILD_REPORT_RULE] ?? 0, 'the parent got the report of its child').toBeGreaterThanOrEqual(count)
  await waitForAgentIdle(context.page)
}

/**
 * Start one native child that reads a file, and hold its final answer.
 * `finish` releases the answer, and waits for the turn in which Hermes reports it to the parent.
 */
export async function runningChild(context: ManagedNativeScenarioContext): Promise<HermesChild> {
  const { workingDir } = await currentNativeAgent(context)
  const marker = uniqueMarker()
  const task = `HERMESCHILD${marker} read the supplied file.`
  const fileText = `NATIVE_CHILD_FILE${marker}`
  const report = `NATIVE_CHILD_REPORT${marker}`
  const path = join(workingDir, `native-child-${marker}.txt`)
  writeFileSync(path, `${fileText}\n`)
  const readCallId = `child-read-${marker}`
  await answerChildReports(context)
  const child = await openRunningNativeChild(context, {
    gate: `native-child-${marker}`,
    child: {
      matcher: { user: task },
      tool: readToolCall(context.provider, readCallId, path),
      finalStep: { text: report },
    },
    spawn: spawnSubagentToolCall(context.provider, `spawn-${marker}`, {
      description: HELD_NATIVE_CHILD_DESCRIPTION,
      prompt: context.modelScript.prompt(task),
    }),
  })
  const waitForReport = () => waitForChildReports(context)
  return {
    ...child,
    task,
    readCallId,
    fileText,
    report,
    waitForReport,
    finish: async () => {
      await child.finish()
      await waitForReport()
    },
  }
}
