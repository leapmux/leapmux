import type { McpContentItem } from '../../../model/mcpToolCall'
import type { ProseResult, ToolCall, ToolCallEnvelope, ToolCallSpecReader, ToolCallSpecReaderTable, ToolCallSpecVariant, ToolFailureResult, UnparsedToolResult } from '../../../model/toolCall'
import type { ToolKind } from '../../../model/toolKind'
import type { ToolRequestByKind, ToolResultByKind } from '../../../model/tools'
import type { RowExtractionInput } from '../../../rowExtractionTypes'
import type { HermesToolAnswer } from '../toolAnswer'
import { HERMES_TOOL } from '~/generated/contracts/hermes-protocol'
import { prettifyArgsJson } from '~/lib/jsonFormat'
import { isObject, pickNumber, pickObject, pickString } from '~/lib/jsonPick'
import { createToolCall } from '../../../model/createToolCall'
import { parseMcpToolName } from '../../../model/mcpToolCall'
import { failedResult, proseResult, readToolCallSpec, unparsedResult } from '../../../model/toolCall'
import { DEFAULT_TOOL_REQUESTS } from '../../defaultToolRequests'
import { retainedOutcome, retainedRowIsFinal } from '../../registry'
import { hermesResultRequest, hermesToolOutcome, hermesToolRequest } from '../protocol'
import { hermesAnswerImages, hermesFailureText, hermesToolAnswer } from '../toolAnswer'
import { hermesToolKind } from '../toolKinds'
import { hermesAgentRequest, hermesAgentResult, hermesAgentsText, hermesQuestionRequest, hermesQuestionResult, hermesTodoItems } from './conversation'
import { hermesCommandMetadata, hermesCommandResult, hermesExecuteRequest, hermesProcessRequest, hermesProcessResult } from './execute'
import { hermesAppliedPatch, hermesReadResult, hermesSearchResult, hermesSessionSearchResult, hermesToolSearchResult } from './files'

interface ToolFacts {
  name: string
  args: Record<string, unknown>
  /** The answer, once the result row states one. */
  answer?: HermesToolAnswer
  failed: boolean
  /** The user, or a rule of the user, refused the call. Nothing ran. */
  refused: boolean
  durationSeconds?: number
}

/** The words of a refused call. Hermes keeps them for the model and for the user. */
const BLOCKED = 'blocked'

/**
 * The result of one call: none before the answer lands, the reason of a call that failed,
 * and the typed result otherwise. An answer that the reader cannot type keeps its text.
 *
 * A failure replaces only the result. The call keeps the kind, the request and the icon
 * that its arguments state, so its header reads the same before and after the failure.
 */
function landed<K extends ToolKind>(facts: ToolFacts, typed: (answer: HermesToolAnswer) => ToolResultByKind[K] | null): Pick<ToolCallSpecVariant<K>, 'result'> {
  const { answer } = facts
  if (!answer)
    return {}
  if (facts.failed || facts.refused) {
    return {
      result: failedResult(hermesFailureText(answer)),
    }
  }
  return { result: typed(answer) ?? unparsedResult(answer.text) }
}

/** The result of a kind that answers with text for the reader. Every such kind has one result type. */
function prose(facts: ToolFacts, text: (answer: HermesToolAnswer) => string, format: ProseResult['format'] = 'plain'): { result?: ProseResult | ToolFailureResult | UnparsedToolResult } {
  return landed<'memory'>(facts, answer => proseResult(text(answer), format))
}

/** A kind that no Hermes tool takes. The row then shows the arguments and the text. */
function generic<K extends ToolKind>(kind: K): ToolCallSpecReader<ToolFacts, K> {
  return (facts): ToolCallSpecVariant<K> => ({
    kind,
    request: DEFAULT_TOOL_REQUESTS[kind](facts.args),
    ...landed<K>(facts, () => null),
  })
}

function answerMessage(answer: HermesToolAnswer): string {
  return pickString(answer.value, 'message') || answer.text
}

function executeSpec(facts: ToolFacts): ToolCallSpecVariant<'execute'> {
  const { answer } = facts
  const resultMetadata = answer
    ? hermesCommandMetadata(answer)
    : []
  return {
    kind: 'execute',
    request: hermesExecuteRequest(facts.name, facts.args),
    ...(resultMetadata.length > 0
      ? { resultMetadata }
      : {}),
    // A command that failed still has its output and its exit code.
    ...landed<'execute'>(facts.refused
      ? facts
      : { ...facts, failed: facts.failed && answer?.value === undefined && !answer?.cut }, answer => ({
      commands: [
        hermesCommandResult(answer, facts.durationSeconds),
      ],
      unresolvedTerminals: [],
    })),
  }
}

function readSpec(facts: ToolFacts): ToolCallSpecVariant<'read'> {
  const vision = facts.name === HERMES_TOOL.VisionAnalyze
  const images = facts.answer && !facts.failed
    ? hermesAnswerImages(facts.answer)
    : []
  return {
    kind: 'read',
    request: vision
      ? {
          path: pickString(facts.args, 'image_url'),
        }
      : DEFAULT_TOOL_REQUESTS.read(facts.args),
    ...landed<'read'>(facts, answer => vision
      ? { lines: null, fallbackContent: pickString(answer.value, 'analysis') || textOf(answer.items) }
      : hermesReadResult(answer)),
    ...(images.length > 0
      ? { images }
      : {}),
  }
}

function textOf(items: readonly McpContentItem[]): string {
  return items.flatMap(item => item.type === 'text'
    ? [item.text]
    : []).join('\n')
}

function searchSpec(facts: ToolFacts): ToolCallSpecVariant<'search'> {
  const queries = [facts.args.queries, facts.args.names].find(Array.isArray)
  const pattern = queries
    ? queries.filter((query): query is string => typeof query === 'string').join(', ')
    : pickString(facts.args, 'query')
  return {
    kind: 'search',
    request: { pattern, paths: [] },
    ...landed<'search'>(facts, facts.name === HERMES_TOOL.SessionSearch
      ? hermesSessionSearchResult
      : hermesToolSearchResult),
  }
}

function fetchSpec(facts: ToolFacts): ToolCallSpecVariant<'fetch'> {
  const urls = Array.isArray(facts.args.urls)
    ? facts.args.urls.filter((url): url is string => typeof url === 'string')
    : []
  return {
    kind: 'fetch',
    request: {
      url: urls.join(', '),
    },
    ...landed<'fetch'>(facts, (answer) => {
      const pages = pagesOf(answer)
      return pages
        ? {
            result: pages.map(page => [
              ...(pages.length > 1
                ? [`# ${pickString(page, 'title') || pickString(page, 'url')}`]
                : []),
              pickString(page, 'content') || pickString(page, 'error'),
            ].join('\n\n')).join('\n\n'),
          }
        : null
    }),
  }
}

function pagesOf(answer: HermesToolAnswer): Record<string, unknown>[] | null {
  const results = answer.value?.results
  return Array.isArray(results)
    ? results.filter(isObject)
    : null
}

/** The reason why no page of `web_extract` loaded. The answer itself states no error. */
function pageErrors(answer: HermesToolAnswer): string {
  return (pagesOf(answer) ?? []).map(page => pickString(page, 'error')).filter(Boolean).join('\n')
}

function webSearchSpec(facts: ToolFacts): ToolCallSpecVariant<'web_search'> {
  return {
    kind: 'web_search',
    request: DEFAULT_TOOL_REQUESTS.web_search(facts.args),
    ...landed<'web_search'>(facts, (answer) => {
      const links = pickObject(answer.value, 'data')?.web
      return Array.isArray(links)
        ? {
            links: links.filter(isObject).map(link => ({
              title: pickString(link, 'title') || pickString(link, 'url'),
              url: pickString(link, 'url'),
            })),
            summary: '',
          }
        : null
    }),
  }
}

function todoSpec(facts: ToolFacts): ToolCallSpecVariant<'todo'> {
  return {
    kind: 'todo',
    request: {
      items: hermesTodoItems(facts.args.todos),
    },
    ...landed<'todo'>(facts, answer => Array.isArray(answer.value?.todos)
      ? {
          items: hermesTodoItems(answer.value.todos),
          emptyText: 'The to-do list is empty',
        }
      : null),
  }
}

function mcpSpec(facts: ToolFacts): ToolCallSpecVariant<'mcp'> {
  const tool = parseMcpToolName(facts.name)
  const { answer } = facts
  return {
    kind: 'mcp',
    request: { server: tool?.server ?? '', tool: tool?.tool ?? facts.name, args: facts.args },
    // A server states its failure in its content, so a failed call keeps it.
    ...(answer
      ? {
          result: {
            content: mcpContent(answer),
          },
        }
      : {}),
  }
}

/** Hermes puts the text of an MCP server into `{"result": "..."}`, or into `error`. */
function mcpText(text: string): string {
  const value = hermesToolAnswer(text).value
  return pickString(value, 'result') || pickString(value, 'error') || text
}

function mcpContent(answer: HermesToolAnswer): McpContentItem[] {
  if (answer.items.length === 0) {
    return [
      {
        type: 'text',
        text: mcpText(answer.text),
      },
    ]
  }
  return answer.items.map(item => item.type === 'text'
    ? {
        type: 'text',
        text: mcpText(item.text),
      }
    : item)
}

const CRON_ACTIONS: ReadonlyMap<string, ToolRequestByKind['trigger']['action']> = new Map([
  ['create', 'create'],
  ['update', 'update'],
  ['remove', 'delete'],
  ['list', 'list'],
  ['run', 'run'],
] as const)

function triggerRequest(args: Record<string, unknown>): ToolRequestByKind['trigger'] {
  const triggerId = pickString(args, 'job_id')
  return {
    ...DEFAULT_TOOL_REQUESTS.trigger(args),
    action: CRON_ACTIONS.get(pickString(args, 'action')) ?? 'other',
    ...(triggerId
      ? { triggerId }
      : {}),
  }
}

function skillRequest(args: Record<string, unknown>): ToolRequestByKind['skill'] {
  const name = pickString(args, 'name')
  const rest = Object.fromEntries(Object.entries(args).filter(([key]) => key !== 'name'))
  return {
    ...(name
      ? { name }
      : {}),
    ...(Object.keys(rest).length > 0
      ? {
          args: prettifyArgsJson(rest),
        }
      : {}),
  }
}

/** `skill_view` gives the text of a skill, `skills_list` their names. */
function skillText(answer: HermesToolAnswer): string {
  const value = answer.value
  return Array.isArray(value?.skills)
    ? value.skills.filter(isObject).map(skill => `- **${pickString(skill, 'name')}**: ${pickString(skill, 'description')}`).join('\n')
    : pickString(value, 'content') || answerMessage(answer)
}

const SPEC_READERS: ToolCallSpecReaderTable<ToolFacts> = {
  execute: executeSpec,
  read: readSpec,
  search: searchSpec,
  fetch: fetchSpec,
  web_search: webSearchSpec,
  todo: todoSpec,
  mcp: mcpSpec,
  grep: (facts): ToolCallSpecVariant<'grep'> => ({
    kind: 'grep',
    request: DEFAULT_TOOL_REQUESTS.grep(facts.args),
    ...landed<'grep'>(facts, hermesSearchResult),
  }),
  glob: (facts): ToolCallSpecVariant<'glob'> => ({
    kind: 'glob',
    request: DEFAULT_TOOL_REQUESTS.glob(facts.args),
    ...landed<'glob'>(facts, hermesSearchResult),
  }),
  write: (facts): ToolCallSpecVariant<'write'> => {
    const path = pickString(facts.args, 'path')
    const changes = path
      ? [
          {
            filePath: path,
            operation: 'add' as const,
            oldStr: '',
            newStr: pickString(facts.args, 'content'),
            structuredPatch: null,
          },
        ]
      : []
    // The answer states the size only, so the written text is the one that the call holds.
    return {
      kind: 'write',
      request: { changes },
      ...landed<'write'>(facts, () => ({ changes })),
    }
  },
  edit: (facts): ToolCallSpecVariant<'edit'> => {
    const request = DEFAULT_TOOL_REQUESTS.edit(facts.args)
    return {
      kind: 'edit',
      request: facts.args.replace_all === true
        ? { ...request, replaceAll: true }
        : request,
      ...landed<'edit'>(facts, answer => ({ changes: hermesAppliedPatch(answer, request.changes) ?? request.changes })),
    }
  },
  task: (facts): ToolCallSpecVariant<'task'> => facts.name === HERMES_TOOL.DelegateTask
    ? {
        kind: 'task',
        request: {
          action: 'stop',
          taskId: pickString(facts.args, 'subagent_id'),
        },
        ...landed<'task'>(facts, answer => ({
          outcome: 'stopped',
          output: answerMessage(answer),
        })),
      }
    : {
        kind: 'task',
        request: hermesProcessRequest(facts.args),
        ...landed<'task'>(facts, hermesProcessResult),
      },
  agent: (facts): ToolCallSpecVariant<'agent'> => ({
    kind: 'agent',
    request: hermesAgentRequest(facts.args),
    ...landed<'agent'>(facts, answer => hermesAgentResult(answer, facts.args)),
  }),
  question: (facts): ToolCallSpecVariant<'question'> => ({
    kind: 'question',
    request: hermesQuestionRequest(facts.args),
    ...landed<'question'>(facts, hermesQuestionResult),
  }),
  image: (facts): ToolCallSpecVariant<'image'> => ({
    kind: 'image',
    request: DEFAULT_TOOL_REQUESTS.image(facts.args),
    ...landed<'image'>(facts, () => ({})),
    ...(facts.answer && !facts.failed && !facts.refused && pickString(facts.answer.value, 'image')
      ? {
          images: [
            generatedImage(pickString(facts.answer.value, 'image')),
          ],
        }
      : {}),
  }),
  agents: (facts): ToolCallSpecVariant<'agents'> => ({
    kind: 'agents',
    request: {},
    ...prose(facts, hermesAgentsText),
  }),
  message: (facts): ToolCallSpecVariant<'message'> => ({
    kind: 'message',
    request: {
      to: pickString(facts.args, 'subagent_id'),
      text: pickString(facts.args, 'message'),
    },
    ...prose(facts, answerMessage),
  }),
  memory: (facts): ToolCallSpecVariant<'memory'> => ({
    kind: 'memory',
    request: DEFAULT_TOOL_REQUESTS.memory(facts.args),
    ...prose(facts, answerMessage),
  }),
  trigger: (facts): ToolCallSpecVariant<'trigger'> => ({
    kind: 'trigger',
    request: triggerRequest(facts.args),
    ...prose(facts, answerMessage),
  }),
  skill: (facts): ToolCallSpecVariant<'skill'> => ({
    kind: 'skill',
    request: skillRequest(facts.args),
    ...prose(facts, skillText, 'markdown'),
  }),
  unspecified: generic('unspecified'),
  other: generic('other'),
  chart: generic('chart'),
  delete: generic('delete'),
  list: generic('list'),
  move: generic('move'),
  report: generic('report'),
  switch_mode: generic('switch_mode'),
  think: generic('think'),
  wait: generic('wait'),
}

/** A generated image is a URL of the service, or a file of the profile. */
function generatedImage(location: string): { url: string } | { filePath: string } {
  return /^(?:https?|data):/.test(location)
    ? { url: location }
    : { filePath: location }
}

/**
 * One call from the row's own message and, for a stored result, the earlier request.
 *
 * A request row reads its own message only, so it keeps its kind and its arguments
 * whatever the result states.
 */
export function hermesToolCall(input: RowExtractionInput): ToolCall | null {
  const row = input.resolved.parentObject
  const outcome = hermesToolOutcome(row)
  const own = hermesToolRequest(row)
  const id = outcome?.id ?? own?.id
  if (!id)
    return null
  const sibling = hermesToolRequest(input.span.request?.parentObject)
  const request = own
    ?? (outcome && hermesResultRequest(outcome))
    ?? (sibling?.id === id
      ? sibling
      : undefined)
  const name = request?.name || outcome?.name || input.spanType || ''
  const completion = input.completion ?? input.resolved.completion
  const retained = retainedOutcome(completion)
  const answer = outcome
    ? hermesToolAnswer(outcome.content)
    : undefined
  const failed = outcome !== undefined && (outcome.payload?.is_error === true || retained === 'failed')
  const durationSeconds = pickNumber(outcome?.payload, 'duration_s', undefined)
  const facts: ToolFacts = {
    name,
    args: request?.args ?? {},
    failed,
    refused: answer?.value?.status === BLOCKED,
    ...(answer !== undefined
      ? {
          answer: withPageErrors(name, failed, answer),
        }
      : {}),
    ...(durationSeconds !== undefined
      ? { durationSeconds }
      : {}),
  }
  const envelope: ToolCallEnvelope = {
    id,
    name,
    lifecycle: {
      frameStatus: outcome
        ? 'unstated'
        : 'in_progress',
      providerOutcome: facts.refused
        ? 'declined'
        : failed
          ? 'failed'
          : null,
      retainedOutcome: retained,
      rowFinal: outcome !== undefined || retainedRowIsFinal(completion),
      resultFrameLanded: outcome !== undefined,
    },
  }
  return createToolCall(envelope, readToolCallSpec(SPEC_READERS, hermesToolKind(name, facts.args), facts))
}

/** A failed `web_extract` states its reasons on the pages, so lift them to the answer. */
function withPageErrors(name: string, failed: boolean, answer: HermesToolAnswer): HermesToolAnswer {
  const error = failed && name === HERMES_TOOL.WebExtract
    ? pageErrors(answer)
    : ''
  return error
    ? {
        ...answer,
        value: { ...answer.value, error },
      }
    : answer
}
