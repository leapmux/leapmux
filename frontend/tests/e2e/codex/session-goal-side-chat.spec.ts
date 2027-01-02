import { expect } from '@playwright/test'
import { codexTest } from '../codex-fixtures'
import { clearGoal, expandGoalsAndTodosSection, expectGoalStatus, openGoalMenu, submitGoal } from '../helpers/goalsAndTodos'
import { sendNativeAnswer } from '../helpers/nativeConversation'
import { askSideChat, expectSideChatAnswers, floatingSideChat } from '../helpers/sideChats'
import { visibleOnly } from '../helpers/ui'

codexTest('asks from the menu of a session goal', async ({ native }) => {
  const { page, modelScript } = native
  await sendNativeAnswer(native, 'Reply with the single word: ready', 'ready')
  // Codex starts turns of its own for a goal, so the gate holds the first one until the side chat has its answer.
  const gate = 'side-chat-goal'
  await modelScript.fallback({ text: 'The build is green.', gate })
  try {
    await expandGoalsAndTodosSection(page)
    await submitGoal(page, modelScript.prompt('Keep the build green.'))
    await expectGoalStatus(page, 'active')
    await modelScript.waitForGate(gate)

    await openGoalMenu(page)
    await visibleOnly(page.getByTestId('goal-reference-side-chat')).click()
    const chat = floatingSideChat(page)
    await expect(chat.getByTestId('side-chat-source')).toContainText('Goal of ')
    await expect(chat.getByTestId('side-chat-source')).toContainText('Keep the build green.')
    await modelScript.queue({ text: 'The build decides whether the goal is done.' })
    await askSideChat(chat, modelScript.prompt('What ends this goal?'))
    await expectSideChatAnswers(chat, ['The build decides whether the goal is done.'])
    await clearGoal(page)
  }
  finally {
    await modelScript.releaseGateIfHeld(gate)
  }
})
