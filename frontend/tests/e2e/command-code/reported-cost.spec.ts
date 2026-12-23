import type { ManagedNativeScenarioContext } from '../helpers/nativeScenario'
import { appendFileSync, readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect } from '@playwright/test'
import { commandCodeTest } from '../command-code-fixtures'
import { assertPrivateNativePath } from '../helpers/nativePrivatePath'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { exerciseReportedCost, expectNoReportedCost, PRICED_USAGE_USD } from '../helpers/reportedCost'
import { getGlobalState } from '../helpers/server'

/** The file in which Command Code stores the session of the current agent. */
async function sessionFile(context: ManagedNativeScenarioContext): Promise<string> {
  const { agentSessionId } = await currentNativeAgent(context)
  const projects = join(context.leapmuxServer.agentEnv!.HOME!, '.commandcode', 'projects')
  const files = readdirSync(projects, { recursive: true, encoding: 'utf8' }).filter(name => name.endsWith(`${agentSessionId}.jsonl`))
  expect(files, 'Command Code stores the session in one file').toHaveLength(1)
  const path = join(projects, files[0]!)
  assertPrivateNativePath(path, getGlobalState().tmpDir)
  return path
}

commandCodeTest('shows the cost that Command Code stores in its session file', async ({ native }) => {
  // Command Code has prices only for the models of its own service, which the mock cannot replace. So a real reply has no
  // cost here, and the test adds a copy of it with the field that Command Code writes for a model with a price.
  await expectNoReportedCost(native)
  const path = await sessionFile(native)
  const reply = readFileSync(path, 'utf8').trimEnd().split('\n').map(line => JSON.parse(line)).findLast(entry => entry.message?.role === 'assistant')
  expect(reply.usage).toMatchObject({ inputTokens: 12_000, outputTokens: 40 })
  expect(reply.usage).not.toHaveProperty('costUsd')
  appendFileSync(path, `${JSON.stringify({
    ...reply,
    id: 'priced-reply',
    parentId: reply.id,
    usage: { ...reply.usage, costUsd: PRICED_USAGE_USD },
  })}\n`)
  await exerciseReportedCost(native)
})
