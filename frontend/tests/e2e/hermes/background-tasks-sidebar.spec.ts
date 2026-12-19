import { expect } from '@playwright/test'
import { finishCleanup, withCleanup } from '../helpers/cleanup'
import { currentNativeAgent } from '../helpers/nativeScenario'
import { backgroundBashToolCall } from '../helpers/providerToolCalls'
import { expectRunningChildCompletes } from '../helpers/runningChildProof'
import { quotePosixShellArgument } from '../helpers/shellArguments'
import { expectNoRegistryRows, expectRowBecomesFinal, requireRegistryRow } from '../helpers/subagentRegistry'
import { createToolOutputControl } from '../helpers/toolOutputControl'
import { assistantBubbles, messageContents, sendMessage, waitForAgentIdle } from '../helpers/ui'
import { hermesTest } from '../hermes-fixtures'
import { runningChild } from './childScenario'

hermesTest('keeps the native child in the sidebar from running through completion', async ({ native }) => {
  await expectRunningChildCompletes(await runningChild(native), { reload: true })
})

// The model asks for a notice about the end of the command, and Hermes brings it in a turn that nobody typed.
hermesTest('keeps a background command in the sidebar and shows the turn that reports its end', async ({ native }) => {
  const { page, modelScript, leapmuxServer } = native
  await expectNoRegistryRows(page, leapmuxServer)
  const control = createToolOutputControl((await currentNativeAgent(native)).workingDir)
  const report = 'the turn after the background command'
  const answer = 'The background command ended as planned.'
  await modelScript.rule({
    name: report,
    priority: 'high',
    when: { user: '\\[IMPORTANT: Background process' },
    respond: { text: answer },
  })
  // Hermes refuses a command whose inline script is this long, so the command runs the file of the script.
  const call = backgroundBashToolCall(native.provider, 'background-command', `node ${quotePosixShellArgument(control.scriptPath)}`)
  await withCleanup(async () => {
    const start = await modelScript.queue(
      {
        toolCalls: [
          {
            ...call,
            arguments: { ...call.arguments, notify_on_complete: true },
          },
        ],
      },
      { text: 'The command runs in the background.' },
    )
    await sendMessage(page, modelScript.prompt('Run the command in the background.'))
    await modelScript.waitForSteps(start + 2)
    await control.waitForFirstOutput()
    const row = await requireRegistryRow(page, 'shell')
    await expect(row).toHaveAttribute('data-status', 'running')
    await control.releaseFirstOutput()
    await control.waitForSecondOutput()
    await control.releaseFinalOutput()
    await expectRowBecomesFinal(page, row)
    await expect(row).toHaveAttribute('data-status', 'succeeded')
    await expect.poll(async () => (await modelScript.status()).ruleMatches[report] ?? 0).toBe(1)
    await waitForAgentIdle(page)
    for (const reload of [false, true]) {
      if (reload)
        await page.reload()
      await expect(assistantBubbles(page).filter({ hasText: answer })).toHaveCount(1)
      // The reason of the turn shows the end of the output, which is all that Hermes passes on.
      await expect(messageContents(page).filter({ hasText: control.secondLiveTail }).first()).toBeVisible()
    }
  }, () => finishCleanup([
    control.releaseFirstOutput(),
    control.releaseFinalOutput(),
  ]))
})
