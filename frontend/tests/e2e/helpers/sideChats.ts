import type { Locator, Page } from '@playwright/test'
import { expect } from '@playwright/test'
import { visibleOnly } from './ui'

/** The floating card of a side chat. It does not match a card in a file or above a composer. */
export function floatingSideChat(page: Page): Locator {
  return page.getByTestId('side-chat-floating')
}

/** Types a question into the editor of a side chat and asks it. */
export async function askSideChat(chat: Locator, question: string): Promise<void> {
  const editor = visibleOnly(chat.getByTestId('side-chat-editor')).locator('[contenteditable="true"]')
  await expect(editor).toBeVisible()
  await editor.click()
  await editor.fill(question)
  await chat.getByTestId('side-chat-ask').click()
}

/** Requires exactly these answers in a side chat, in this order, and that each answer is complete. */
export async function expectSideChatAnswers(chat: Locator, answers: readonly string[]): Promise<void> {
  const shown = visibleOnly(chat.getByTestId('side-chat-answer'))
  await expect(shown).toHaveCount(answers.length)
  for (const [index, answer] of answers.entries())
    await expect(shown.nth(index)).toContainText(answer)
  await expect(visibleOnly(chat.getByTestId('side-chat-turn-meta'))).toHaveCount(answers.length)
}
