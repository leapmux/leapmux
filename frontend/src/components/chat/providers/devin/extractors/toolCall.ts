import type { ToolCallSpec } from '../../../model/toolCall'
import type { ToolRequestByKind } from '../../../model/tools'
import type { QuestionAnswer } from '../../../model/tools/question'
import type { ACPToolCallAdapter, ACPToolFacts } from '../../acp/extractors/toolCall'
import { ACP_SUPPLEMENT_REQUEST } from '~/generated/contracts/acp-protocol'
import { DEVIN_META, DEVIN_TOOL } from '~/generated/contracts/devin-protocol'
import { isObject, pickBoolean, pickNumber, pickObject, pickString } from '~/lib/jsonPick'
import { mcpToolCallRequest, parseMcpContentItem, parseMcpToolName } from '../../../model/mcpToolCall'
import { failedResult, isUnparsedToolResult, proseResult } from '../../../model/toolCall'
import { acpRemapFacts, acpResultAvailable, acpSpecFor } from '../../acp/extractors/toolCall'
import { declinedToolCallSpec } from '../../declinedToolCall'
import { questionsFromWire } from '../../questionRecords'
import { DEVIN_TOOL_META } from '../protocol'
import { DEVIN_TOOL_KINDS, DEVIN_TOOL_NAME, isDevinTool } from '../toolKinds'
import { devinAgentRequest, devinAgentRun } from './agent'
import { devinCommandExit, devinCommandOutput, devinFileView, devinGlobResult, devinGrepResult, devinStoredImages, devinStoredText, devinWebSearchResult } from './results'

/** The tool that one call runs. */
function devinToolName(tool: Record<string, unknown>): string {
  return pickString(pickObject(tool, '_meta'), DEVIN_META.InferenceToolName)
}

/** The server, the tool and the arguments of one Model Context Protocol call, or null for another call. */
interface DevinMcpCall {
  server: string
  tool: string
  args: Record<string, unknown>
}

/**
 * Read one Model Context Protocol call.
 *
 * Devin announces the call twice. The first frame runs `mcp_call_tool` and holds the server, the tool and the arguments. The
 * second frame states the server and the tool in its name, `mcp__<server>__<tool>`, and the arguments of the server alone.
 * The row merges the arguments of both frames, so the record of the first frame can be a part of the second.
 */
function devinMcpCall(name: string, input: Record<string, unknown>): DevinMcpCall | null {
  const record = {
    server: pickString(input, 'server_name'),
    tool: pickString(input, 'tool_name'),
    args: pickObject(input, 'arguments') ?? {},
  }
  if (name === DEVIN_TOOL_NAME.McpCallTool)
    return record.tool ? record : null
  const pair = parseMcpToolName(name)
  if (!pair)
    return null
  return record.server === pair.server && record.tool === pair.tool
    ? record
    : { ...pair, args: input }
}

function devinMcpSpec(facts: ACPToolFacts, name: string, call: DevinMcpCall): ToolCallSpec {
  return {
    ...mcpToolCallRequest(call.server, call.tool, call.args),
    name,
    ...(acpResultAvailable(facts)
      ? {
          result: facts.status === 'failed'
            ? failedResult(facts.text)
            : {
                content: facts.content.map(parseMcpContentItem),
              },
        }
      : {}),
  }
}

/** The arguments of one call, in the keys that the shared readers know. */
function devinArgs(name: string, args: Record<string, unknown>): Record<string, unknown> {
  switch (name) {
    case DEVIN_TOOL_NAME.NotebookRead:
      return {
        ...args,
        path: pickString(args, 'notebook_path'),
      }
    case DEVIN_TOOL_NAME.NotebookEdit:
      return {
        ...args,
        path: pickString(args, 'notebook_path'),
        newText: pickString(args, 'new_source'),
      }
    default:
      return args
  }
}

/** The answers that the closing line states, `header: answer` for each question. */
function devinQuestionAnswers(text: string, questions: ToolRequestByKind['question']['questions']): QuestionAnswer[] {
  const lines = text.split('\n')
  const answers = questions.flatMap(({ header }): QuestionAnswer[] => {
    const line = header
      ? lines.find(candidate => candidate.startsWith(`${header}: `))
      : undefined
    return header && line !== undefined
      ? [
          {
            header,
            answer: line.slice(header.length + 2),
          },
        ]
      : []
  })
  return answers.length === questions.length
    ? answers
    : [
        { header: questions[0]?.header || questions[0]?.question || 'Question', answer: text },
      ]
}

/** One call that manages background work by its id: a shell or a subagent. */
function devinTaskSpec(facts: ACPToolFacts, name: string): ToolCallSpec {
  const taskId = pickString(facts.args, 'shell_id') || pickString(facts.args, 'agent_id')
  const timeoutMs = pickNumber(facts.args, 'timeout')
  const block = pickBoolean(facts.args, 'block')
  const spec = {
    kind: 'task' as const,
    name,
    title: pickString(facts.tool, 'title'),
    request: {
      action: name === DEVIN_TOOL_NAME.KillShell
        ? 'stop' as const
        : name === DEVIN_TOOL_NAME.WriteToProcess
          ? 'input' as const
          : 'output' as const,
      ...(taskId
        ? { taskId }
        : {}),
      ...(timeoutMs !== null
        ? { timeoutMs }
        : {}),
      ...(typeof block === 'boolean'
        ? { block }
        : {}),
    },
  }
  if (!acpResultAvailable(facts))
    return spec
  if (facts.status === 'failed') {
    return {
      ...spec,
      result: failedResult(facts.text),
    }
  }
  return {
    ...spec,
    result: {
      outcome: name === DEVIN_TOOL_NAME.KillShell
        ? 'stopped'
        : 'completed',
      output: devinStoredText(facts) ?? facts.text,
    },
  }
}

/** The command of one shell call, or the script of one `scripted_tools` call. */
function devinExecuteSpec(facts: ACPToolFacts, name: string, command: string): ToolCallSpec {
  const description = pickString(facts.args, 'description')
  const exit = devinCommandExit(facts)
  return {
    kind: 'execute',
    name,
    // Devin words its title in the past tense from the first frame on ("Ran touch"), so the row shows the command instead.
    title: undefined,
    request: {
      command,
      ...(description
        ? { description }
        : {}),
    },
    ...(acpResultAvailable(facts)
      ? {
          result: {
            commands: [
              {
                // A failed call states its reason as its text, which is no output of a command that printed nothing.
                output: facts.status === 'failed'
                  ? facts.text
                  : devinCommandOutput(facts.text),
                ...exit,
              },
            ],
            unresolvedTerminals: [],
          },
        }
      : {}),
  }
}

/** One read: a file, a picture or a notebook. The Worker adds the text and the pictures from the session store. */
function devinReadSpec(facts: ACPToolFacts, name: string): ToolCallSpec {
  const spec = acpSpecFor(facts, 'read')
  if (!acpResultAvailable(facts) || facts.status === 'failed')
    return { ...spec, name }
  const images = devinStoredImages(facts, spec.request.path || undefined)
  if (images.length > 0) {
    return {
      ...spec,
      name,
      images,
      result: { lines: null, fallbackContent: '' },
    }
  }
  const stored = devinStoredText(facts)
  return {
    ...spec,
    name,
    result: stored === undefined
      ? { lines: null, fallbackContent: facts.text }
      : devinFileView(stored),
  }
}

/** The kinds whose result the shared build cannot read, with the text that Devin gave the model. */
function devinToolSpec(facts: ACPToolFacts, name: keyof typeof DEVIN_TOOL_KINDS): ToolCallSpec {
  const kind = DEVIN_TOOL_KINDS[name]
  const landed = acpResultAvailable(facts) && facts.status !== 'failed'
  const stored = devinStoredText(facts)
  switch (kind) {
    case 'task':
      return devinTaskSpec(facts, name)
    case 'execute':
      return devinExecuteSpec(facts, name, name === DEVIN_TOOL_NAME.ScriptedTools
        ? facts.argsText ?? ''
        : pickString(facts.args, 'command'))
    case 'read':
      return devinReadSpec(facts, name)
    case 'grep': {
      const spec = acpSpecFor(facts, kind)
      const result = landed && stored !== undefined
        ? devinGrepResult(stored, facts.args.output_mode)
        : null
      return result
        ? { ...spec, name, result }
        : { ...spec, name }
    }
    case 'glob': {
      const spec = acpSpecFor(facts, kind)
      return landed && stored !== undefined
        ? {
            ...spec,
            name,
            result: devinGlobResult(stored),
          }
        : { ...spec, name }
    }
    case 'web_search': {
      const spec = acpSpecFor(facts, kind)
      const urls = pickObject(facts.tool, '_meta')?.[DEVIN_TOOL_META.ResultUrls]
      return landed
        ? {
            ...spec,
            name,
            result: devinWebSearchResult(stored ?? facts.text, Array.isArray(urls)
              ? urls.filter((url): url is string => typeof url === 'string')
              : []),
          }
        : { ...spec, name }
    }
    case 'fetch': {
      const spec = acpSpecFor(facts, kind)
      return landed
        ? {
            ...spec,
            name,
            result: { result: stored ?? facts.text },
          }
        : { ...spec, name }
    }
    case 'skill': {
      const spec = acpSpecFor(facts, kind)
      return landed && (stored !== undefined || facts.text)
        ? {
            ...spec,
            name,
            result: proseResult(stored ?? facts.text, 'markdown'),
          }
        : { ...spec, name }
    }
    case 'question': {
      const questions = questionsFromWire(facts.args.questions)
      const spec = {
        kind,
        name,
        title: pickString(facts.tool, 'title'),
        request: { questions },
      }
      if (!acpResultAvailable(facts))
        return spec
      if (facts.status === 'failed') {
        return {
          ...spec,
          result: failedResult(facts.text),
        }
      }
      return facts.text
        ? {
            ...spec,
            result: {
              answers: devinQuestionAnswers(facts.text, questions),
            },
          }
        : spec
    }
    case 'switch_mode': {
      const spec = acpSpecFor(facts, kind)
      return {
        ...spec,
        name,
        request: { mode: 'Code', declinedTitle: 'Plan sent back' },
        ...(spec.result !== undefined && isUnparsedToolResult(spec.result)
          ? {
              result: proseResult(facts.text),
            }
          : {}),
      }
    }
    default:
      return {
        ...acpSpecFor(facts, kind),
        name,
      }
  }
}

function devinToolCall(facts: ACPToolFacts, base: () => ToolCallSpec): ToolCallSpec {
  const name = devinToolName(facts.tool)
  if (!name)
    return base()
  if (name === DEVIN_TOOL.RunSubagent) {
    const request = devinAgentRequest(facts.args, pickString(facts.tool, 'title'), pickString(facts.tool, 'toolCallId'))
    return {
      kind: 'agent',
      name,
      request,
      ...(facts.finished
        ? {
            result: {
              agents: [
                devinAgentRun(facts, request),
              ],
            },
          }
        : {}),
    }
  }
  const mcp = devinMcpCall(name, facts.args)
  if (mcp)
    return devinMcpSpec(facts, name, mcp)
  if (!isDevinTool(name)) {
    return {
      ...base(),
      name,
    }
  }
  const input = facts.tool[ACP_SUPPLEMENT_REQUEST.RawInput]
  const remapped = acpRemapFacts(facts, {
    tool: isObject(input)
      ? {
          ...facts.tool,
          [ACP_SUPPLEMENT_REQUEST.RawInput]: devinArgs(name, input),
        }
      : facts.tool,
    kind: DEVIN_TOOL_KINDS[name],
  })
  return devinToolSpec(remapped, name)
}

/**
 * Devin's own reading of one call, by `_meta["cognition.ai/inferenceToolName"]`. Its titles are prose, and most of its frames
 * state no `kind`.
 *
 * Devin reports a refused call and a stopped call as failed, and its closing update states which of them it is. The wrapper
 * reads both for every tool.
 */
export const devinToolCallAdapter: ACPToolCallAdapter = (facts, base) => {
  const spec = devinToolCall(facts, base)
  if (facts.status !== 'failed')
    return spec
  const meta = pickObject(facts.tool, '_meta')
  if (meta?.[DEVIN_TOOL_META.Rejected] === true)
    return declinedToolCallSpec(spec, facts.text)
  return meta?.[DEVIN_TOOL_META.Canceled] === true
    ? { ...spec, statusOverride: 'cancelled' }
    : spec
}
