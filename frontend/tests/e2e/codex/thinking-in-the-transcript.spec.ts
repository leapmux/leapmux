import { expect } from '@playwright/test'
import { AgentProvider } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { codexTest } from '../codex-fixtures'
import { withCleanup } from '../helpers/cleanup'
import { exerciseCompletedMessageRows } from '../helpers/completedMessageRows'
import { bashToolCall } from '../helpers/providerToolCalls'
import { assistantBubbles, bandRows, chatScrollContainer, sendMessage, toolRows, waitForAgentIdle } from '../helpers/ui'

codexTest.describe('codex tool execution', () => {
  codexTest('persists completed reasoning during shell command execution', async ({ authenticatedCodexWorkspace, page, modelScript }) => {
    void authenticatedCodexWorkspace // fixture trigger
    await page.evaluate(() => {
      const state = window as Window & { __codexReasoningSeen?: boolean }
      const reasoningVisible = () => Array.from(document.querySelectorAll<HTMLElement>('[data-band="thought"]'))
        .some((element) => {
          const style = getComputedStyle(element)
          return style.display !== 'none'
            && style.visibility !== 'hidden'
            && element.getClientRects().length > 0
            && element.textContent?.includes('Thinking')
        })
      const observer = new MutationObserver(() => {
        if (reasoningVisible()) {
          state.__codexReasoningSeen = true
          observer.disconnect()
        }
      })
      state.__codexReasoningSeen = reasoningVisible()
      observer.observe(document.body, { childList: true, subtree: true, characterData: true })
    })
    // Two separate shell calls, each with its own reasoning, then the report.
    // The reasoning is what the thought band draws. The command text and the
    // prompt state no `codex-42`, so only the second command's own output can put
    // it in a tool row. The scripted reply states it, so the reply check below
    // proves that the reply is drawn, before and after the reload.
    await modelScript.queue(
      {
        reasoning: 'First I check the working directory.',
        toolCalls: [
          bashToolCall(AgentProvider.CODEX, 'pwd-call', 'pwd'),
        ],
      },
      {
        reasoning: 'Now the arithmetic, in its own call.',
        toolCalls: [
          bashToolCall(AgentProvider.CODEX, 'echo-call', 'echo "codex-$((40 + 2))"'),
        ],
      },
      { text: 'The first call printed the working directory and the second printed codex-42.' },
    )
    await sendMessage(page, modelScript.prompt('First run pwd. Then, in a separate shell call, run the arithmetic command. Compare the two results and report both. Do not modify files.'))
    await modelScript.waitForSteps()
    await waitForAgentIdle(page)

    await expect(toolRows(page).filter({ hasText: 'codex-42' }).first()).toBeVisible()
    await expect(assistantBubbles(page).filter({ hasText: 'codex-42' }).first()).toBeVisible()
    await expect(bandRows(page, 'thought').locator('ul > li').first()).toBeVisible()
    expect(await page.evaluate(() => (window as Window & { __codexReasoningSeen?: boolean }).__codexReasoningSeen)).toBe(true)

    await page.reload()
    await expect(bandRows(page, 'thought').filter({ hasText: 'Thinking' }).first()).toBeVisible()
    await expect(bandRows(page, 'thought').locator('ul > li').first()).toBeVisible()
    await expect(assistantBubbles(page).filter({ hasText: 'codex-42' }).first()).toBeVisible()
  })
})

codexTest('shows the completed thought while the following answer is unfinished', async ({ native }, testInfo) => {
  const { page, modelScript } = native
  const reasoning = '**Updating Ledger Status**\n\nCheck the `G` groups.'
  const answer = 'The ledger is up to date. The additional checks are complete.'
  const pause = 'during-answer'
  await withCleanup(async () => {
    await modelScript.queue({
      reasoning,
      text: answer,
      stream: {
        chunkChars: reasoning.length,
        delayMs: 0,
        gates: [
          { afterChunk: 2, name: pause },
        ],
      },
    })
    await sendMessage(page, modelScript.prompt('Check the groups.'))
    await modelScript.waitForGate(pause)
    const thought = bandRows(page, 'thought')
    await expect(thought.locator('strong')).toHaveText('Updating Ledger Status')
    await expect(thought.locator('code')).toHaveText('G')
    expect(await chatScrollContainer(page).textContent()).not.toContain('The ledger is up to date.')
    await testInfo.attach('completed-thought', { body: await thought.screenshot(), contentType: 'image/png' })
    await modelScript.releaseGate(pause)
    await waitForAgentIdle(page)
    await expect(thought).toHaveCount(1)
    await expect(bandRows(page, 'text').filter({ hasText: answer })).toHaveCount(1)
  }, async () => { await modelScript.releaseGateIfHeld(pause) })
})

codexTest('shows completed thoughts, messages and tool results before the turn ends', async ({ native }) => {
  await exerciseCompletedMessageRows(native)
})
