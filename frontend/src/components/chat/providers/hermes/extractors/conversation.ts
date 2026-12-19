import type { AgentRequest, AgentResult } from '../../../model/tools/agent'
import type { QuestionRequest, QuestionResult } from '../../../model/tools/question'
import type { HermesToolAnswer } from '../toolAnswer'
import type { TodoItem } from '~/models/todo'
import { isObject, pickString } from '~/lib/jsonPick'
import { todoRowKey } from '~/models/todo'
import { normalizeTodoStatus } from '../../../normalizers/todo'

interface DelegatedTask {
  goal: string
  context: string
}

function delegatedTasks(args: Record<string, unknown>): DelegatedTask[] {
  return Array.isArray(args.tasks)
    ? args.tasks.filter(isObject).map(task => ({
        goal: pickString(task, 'goal'),
        context: pickString(task, 'context'),
      }))
    : []
}

/** The subagents that one `delegate_task` call starts. Several of them are one batch. */
export function hermesAgentRequest(args: Record<string, unknown>): AgentRequest {
  const tasks = delegatedTasks(args)
  const first = tasks[0]
  if (!first)
    return { description: '', prompt: '' }
  if (tasks.length === 1) {
    return {
      description: first.goal,
      prompt: [first.goal, first.context].filter(Boolean).join('\n\n'),
    }
  }
  return {
    description: `${tasks.length} subagents`,
    prompt: tasks.map((task, index) => [`${index + 1}. ${task.goal}`, task.context].filter(Boolean).join('\n')).join('\n\n'),
  }
}

/**
 * The subagents that Hermes started. They run on after the call, and their reports reach
 * the main agent as later messages.
 */
export function hermesAgentResult(answer: HermesToolAnswer, args: Record<string, unknown>): AgentResult | null {
  const ids = answer.value?.subagent_ids
  if (!Array.isArray(ids))
    return null
  const tasks = delegatedTasks(args)
  return {
    agents: ids.filter((id): id is string => typeof id === 'string').map((agentId, index) => ({
      description: tasks[index]?.goal ?? '',
      agentId,
      outcome: 'running' as const,
      metadata: [],
      body: '',
    })),
  }
}

/** The running subagents that `delegate_task` lists, one to a line. */
export function hermesAgentsText(answer: HermesToolAnswer): string {
  const agents = answer.value?.subagents
  if (!Array.isArray(agents))
    return answer.text
  return agents.length === 0
    ? 'No running subagents'
    : agents.filter(isObject).map(agent => [
        pickString(agent, 'subagent_id'),
        pickString(agent, 'status'),
        pickString(agent, 'goal'),
      ].filter(Boolean).join('  ')).join('\n')
}

export function hermesQuestionRequest(args: Record<string, unknown>): QuestionRequest {
  return {
    questions: Array.isArray(args.questions)
      ? args.questions.filter(isObject).map(question => ({
          question: pickString(question, 'question'),
          options: Array.isArray(question.choices)
            ? question.choices.filter((choice): choice is string => typeof choice === 'string').map(label => ({ label }))
            : [],
        }))
      : [],
  }
}

function answerText(value: unknown): string | null {
  if (Array.isArray(value))
    return value.filter(item => typeof item === 'string').join(', ') || null
  return typeof value === 'string' && value !== ''
    ? value
    : null
}

export function hermesQuestionResult(answer: HermesToolAnswer): QuestionResult | null {
  const responses = answer.value?.responses
  return Array.isArray(responses)
    ? {
        answers: responses.filter(isObject).map(response => ({
          header: pickString(response, 'question'),
          answer: answerText(response.user_response),
        })),
      }
    : null
}

export function hermesTodoItems(raw: unknown): TodoItem[] {
  if (!Array.isArray(raw))
    return []
  return raw.filter(isObject).map((entry, index) => {
    const id = pickString(entry, 'id') || undefined
    const content = pickString(entry, 'content')
    return {
      ...(id !== undefined
        ? { id }
        : {}),
      rowKey: todoRowKey(id, index, content),
      content,
      status: normalizeTodoStatus(entry.status),
      activeForm: '',
    }
  })
}
