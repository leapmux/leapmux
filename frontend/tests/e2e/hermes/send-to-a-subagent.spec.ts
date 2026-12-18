import { expect } from '@playwright/test'
import { withCleanup } from '../helpers/cleanup'
import { ruleRequest } from '../helpers/mockModelScript'
import { currentNativeAgent, nativeModelContextText } from '../helpers/nativeScenario'
import { bashToolCall, spawnSubagentToolCall } from '../helpers/providerToolCalls'
import { printfMarkerCommand, uniqueMarker } from '../helpers/shellArguments'
import { queuedInputRow, steerQueuedInput } from '../helpers/steer'
import { expectRowBecomesFinal, openChildTabFromRow, requireRegistryRow } from '../helpers/subagentRegistry'
import { assistantBubbles, sendMessage, tabById, userBubbles } from '../helpers/ui'
import { hermesTest } from '../hermes-fixtures'
import { answerChildReports, waitForChildReports } from './childScenario'

// A child of Hermes takes a message only while it runs, and reads it after its next tool. So the message waits in the
// queue of the child's tab, and Steer delivers it.
hermesTest('delivers a message from the tab of a running child to that child', async ({ native }) => {
  const { page, modelScript } = native
  const marker = uniqueMarker()
  const task = `HERMESCHILD${marker} run the marker command.`
  const message = `CHILDMESSAGE${marker} also report the colour.`
  const [reply, firstGate, replyRule] = [`The colour is cedar ${marker}.`, `child-first-${marker}`, 'the child reads the message']
  await answerChildReports(native)
  await modelScript.rule(
    {
      name: replyRule,
      when: { body: `CHILDMESSAGE${marker}` },
      once: true,
      respond: { text: reply },
    },
    {
      name: 'the child runs its command',
      when: { user: task },
      once: true,
      respond: {
        gate: firstGate,
        toolCalls: [
          bashToolCall(native.provider, `child-shell-${marker}`, printfMarkerCommand('CHILD_READY_', 42)),
        ],
      },
    },
  )
  const parent = await currentNativeAgent(native)
  const start = await modelScript.queue(
    {
      toolCalls: [
        spawnSubagentToolCall(native.provider, `spawn-${marker}`, {
          description: 'Report the marker',
          prompt: modelScript.prompt(task),
        }),
      ],
    },
    { text: 'The child runs in the background.' },
  )
  await sendMessage(page, modelScript.prompt('Start the native child.'))
  await modelScript.waitForSteps(start + 2)
  await modelScript.waitForGate(firstGate)
  const row = await requireRegistryRow(page)
  await withCleanup(async () => {
    await openChildTabFromRow(page, row)
    await steerQueuedInput(page, { message, match: `CHILDMESSAGE${marker}` })
  }, () => modelScript.releaseGate(firstGate))
  await expect(assistantBubbles(page).filter({ hasText: reply })).toHaveCount(1)
  await expect(queuedInputRow(page, `CHILDMESSAGE${marker}`)).toHaveCount(0)
  const request = nativeModelContextText(ruleRequest(await modelScript.status(), replyRule))
  expect(request).toContain(task)
  expect(request).toContain('CHILD_READY_42')
  await expectRowBecomesFinal(page, row)
  for (const reload of [false, true]) {
    if (reload)
      await page.reload()
    await expect(userBubbles(page).filter({ hasText: message })).toHaveCount(1)
    await expect(assistantBubbles(page).filter({ hasText: reply })).toHaveCount(1)
  }
  await tabById(page, parent.id).click()
  await waitForChildReports(native)
  await expect(userBubbles(page).filter({ hasText: message }), 'the parent got no message').toHaveCount(0)
})
