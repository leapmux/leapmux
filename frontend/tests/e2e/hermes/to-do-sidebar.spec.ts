import { expect } from '@playwright/test'
import { TodoStatus } from '../../../src/generated/proto/leapmux/v1/agent_pb'
import { expandGoalsAndTodosSection, goalsAndTodosList } from '../helpers/goalsAndTodos'
import { readNativeSidebarSnapshot } from '../helpers/nativeSidebarSnapshot'
import { runNativeToolTurn } from '../helpers/nativeToolExecution'
import { nativeToolResult } from '../helpers/nativeToolResult'
import { updateTodosToolCall } from '../helpers/providerToolCalls'
import { hermesTest } from '../hermes-fixtures'

hermesTest('updates the whole native to-do list and keeps the sidebar status after reload', async ({ native }) => {
  const { page } = native
  const stored = async () => (await readNativeSidebarSnapshot(native)).todos.map(todo => ({ content: todo.content, status: todo.status }))
  const creation = await runNativeToolTurn(native, {
    toolCalls: [
      updateTodosToolCall(native.provider, 'native-todo-create', [
        { step: 'Inspect the native source', status: 'in_progress' },
        { step: 'Report the native result', status: 'pending' },
      ]),
    ],
    prompt: 'Create the to-do list.',
    answer: 'The native to-do list is ready.',
  })
  expect(nativeToolResult(creation.resultRequest, 'native-todo-create')).toContain('"in_progress": 1')
  expect(await stored()).toEqual([
    { content: 'Inspect the native source', status: TodoStatus.IN_PROGRESS },
    { content: 'Report the native result', status: TodoStatus.PENDING },
  ])
  await expandGoalsAndTodosSection(page)
  const list = goalsAndTodosList(page)
  await expect(list).toContainText('Inspect the native source')
  await expect(list).toContainText('Report the native result')
  await expect(list.locator('[data-task-checkbox="in_progress"]')).toHaveCount(1)
  await runNativeToolTurn(native, {
    toolCalls: [
      updateTodosToolCall(native.provider, 'native-todo-complete', [
        { step: 'Inspect the native source', status: 'completed' },
        { step: 'Report the native result', status: 'completed' },
      ]),
    ],
    prompt: 'Complete both entries.',
    answer: 'The native to-do work completed.',
  })
  const completed = [
    { content: 'Inspect the native source', status: TodoStatus.COMPLETED },
    { content: 'Report the native result', status: TodoStatus.COMPLETED },
  ]
  for (const reload of [false, true]) {
    if (reload) {
      await page.reload()
      await expandGoalsAndTodosSection(page)
    }
    await expect(list.locator('[data-task-checkbox="completed"]')).toHaveCount(2)
    expect(await stored()).toEqual(completed)
  }
})
