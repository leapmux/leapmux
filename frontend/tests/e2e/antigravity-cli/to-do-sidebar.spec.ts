import { expect } from '@playwright/test'
import { antigravityTest } from '../antigravity-fixtures'
import { expandGoalsAndTodosSection, goalsAndTodosList } from '../helpers/goalsAndTodos'
import { nativeTextStep, toolTurnSteps } from '../helpers/nativeScenario'
import { updateTodosToolCall } from '../helpers/providerToolCalls'
import { exerciseTodoListReplacement, TODO_LIST_STEPS } from '../helpers/todoSidebar'
import { chatScrollContainer, sendMessage, waitForAgentIdle } from '../helpers/ui'

antigravityTest.describe('Antigravity CLI to-do sidebar and transcript', () => {
  antigravityTest('renders update_steps in the transcript and sidebar, including skipped and failed statuses, and keeps it after a reload', async ({ native }) => {
    const { page, modelScript } = native

    await exerciseTodoListReplacement(native, {
      afterFirstList: async () => {
        const transcript = chatScrollContainer(page)
        for (const step of TODO_LIST_STEPS)
          await expect(transcript).toContainText(step)
        await expect(transcript.locator('[data-task-checkbox="completed"]').first()).toBeVisible()
        await expect(transcript.locator('[data-task-checkbox="in_progress"]').first()).toBeVisible()
        await expect(transcript.locator('[data-task-checkbox="pending"]').first()).toBeVisible()
        await expect(transcript).not.toContainText('Output file:')
      },
    })

    const statusSteps = toolTurnSteps([
      updateTodosToolCall(native.provider, 'todos-skipped-failed', [
        { step: 'Inspect build config', status: 'completed' },
        { step: 'Skip optional check', status: 'skipped' },
        { step: 'Verify integration run', status: 'failed' },
      ]),
    ], nativeTextStep(native, 'Updated the step statuses.'))
    const start = await modelScript.queue(...statusSteps)
    await sendMessage(page, modelScript.prompt('Record skipped and failed steps.'))
    await modelScript.waitForSteps(start + statusSteps.length)
    await waitForAgentIdle(page)

    const list = goalsAndTodosList(page)
    await expect(list).toContainText('Inspect build config')
    await expect(list).toContainText('Skip optional check')
    await expect(list).toContainText('Verify integration run')
    await expect(list.locator('[data-task-checkbox="completed"]')).toHaveCount(1)
    await expect(list.locator('[data-task-checkbox="skipped"]')).toHaveCount(1)
    await expect(list.locator('[data-task-checkbox="failed"]')).toHaveCount(1)

    const transcript = chatScrollContainer(page)
    await expect(transcript.locator('[data-task-checkbox="skipped"]').first()).toBeVisible()
    await expect(transcript.locator('[data-task-checkbox="failed"]').first()).toBeVisible()

    await page.reload()
    await expandGoalsAndTodosSection(page)
    await expect(list.locator('[data-task-checkbox="completed"]')).toHaveCount(1)
    await expect(list.locator('[data-task-checkbox="skipped"]')).toHaveCount(1)
    await expect(list.locator('[data-task-checkbox="failed"]')).toHaveCount(1)
  })
})
