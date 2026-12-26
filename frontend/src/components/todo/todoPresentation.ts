import type { TodoItem } from '~/models/todo'

function todoStatusRank(status: TodoItem['status']): number {
  switch (status) {
    case 'in_progress':
      return 0
    case 'failed':
      return 1
    case 'blocked':
      return 2
    case 'pending':
      return 3
    case 'completed':
      return 4
    case 'skipped':
      return 5
    case 'deleted':
      return 6
  }
}

export function sortTodos(todos: TodoItem[]): TodoItem[] {
  return todos.toSorted((a, b) => todoStatusRank(a.status) - todoStatusRank(b.status))
}

export function todoDisplayLabel(todo: { status: TodoItem['status'], content: string, activeForm?: string }): string {
  if (todo.status === 'in_progress' && todo.activeForm)
    return todo.activeForm
  return todo.content
}
