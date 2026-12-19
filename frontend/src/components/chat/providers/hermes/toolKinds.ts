import type { ToolKind } from '../../model/toolKind'
import { HERMES_TOOL } from '~/generated/contracts/hermes-protocol'
import { pickString } from '~/lib/jsonPick'

const HERMES_TOOL_KINDS: ReadonlyMap<string, ToolKind> = new Map<string, ToolKind>([
  [HERMES_TOOL.Terminal, 'execute'],
  [HERMES_TOOL.ProcessManage, 'task'],
  [HERMES_TOOL.ReadFile, 'read'],
  [HERMES_TOOL.WriteFile, 'write'],
  [HERMES_TOOL.Patch, 'edit'],
  [HERMES_TOOL.SearchFiles, 'grep'],
  [HERMES_TOOL.WebSearch, 'web_search'],
  [HERMES_TOOL.WebExtract, 'fetch'],
  [HERMES_TOOL.BrowserExec, 'execute'],
  [HERMES_TOOL.ExecuteCode, 'execute'],
  [HERMES_TOOL.TodoList, 'todo'],
  [HERMES_TOOL.DelegateTask, 'agent'],
  [HERMES_TOOL.Clarify, 'question'],
  [HERMES_TOOL.VisionAnalyze, 'read'],
  [HERMES_TOOL.ImageGenerate, 'image'],
  [HERMES_TOOL.SkillsList, 'skill'],
  [HERMES_TOOL.SkillView, 'skill'],
  [HERMES_TOOL.SkillManage, 'skill'],
  [HERMES_TOOL.Memory, 'memory'],
  [HERMES_TOOL.SessionSearch, 'search'],
  [HERMES_TOOL.CronjobManage, 'trigger'],
  [HERMES_TOOL.ToolSearch, 'search'],
  [HERMES_TOOL.ToolDescribe, 'search'],
])

/** What one `delegate_task` call does. Without an action it starts subagents. */
const DELEGATE_ACTION_KINDS: ReadonlyMap<string, ToolKind> = new Map<string, ToolKind>([
  ['list', 'agents'],
  ['steer', 'message'],
  ['continue', 'message'],
  ['stop', 'task'],
])

/**
 * The kind of one call. Two Hermes tools do several jobs, so their arguments decide. A
 * name that Hermes does not declare belongs to an MCP server or to a plugin.
 */
export function hermesToolKind(name: string, args: Record<string, unknown> = {}): ToolKind {
  if (name === HERMES_TOOL.SearchFiles && args.target === 'files')
    return 'glob'
  if (name === HERMES_TOOL.DelegateTask)
    return DELEGATE_ACTION_KINDS.get(pickString(args, 'action')) ?? 'agent'
  return HERMES_TOOL_KINDS.get(name) ?? 'mcp'
}
