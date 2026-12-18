import type { ToolKind } from '../../model/toolKind'

/**
 * The tools of the Devin CLI, as `_meta["cognition.ai/inferenceToolName"]` states them.
 *
 * `run_subagent` is in the contract as `DEVIN_TOOL.RunSubagent`, because the Worker reads it too. The tools of one model
 * family differ from those of another: a GPT model has `apply_patch` and `view_image` in place of `edit` and `read`.
 */
export const DEVIN_TOOL_NAME = {
  ApplyPatch: 'apply_patch',
  AskUserQuestion: 'ask_user_question',
  Edit: 'edit',
  Exec: 'exec',
  ExitPlanMode: 'exit_plan_mode',
  FindFileByName: 'find_file_by_name',
  GetOutput: 'get_output',
  Grep: 'grep',
  KillShell: 'kill_shell',
  McpCallTool: 'mcp_call_tool',
  NotebookEdit: 'notebook_edit',
  NotebookRead: 'notebook_read',
  Read: 'read',
  ReadSubagent: 'read_subagent',
  ScriptedTools: 'scripted_tools',
  Skill: 'skill',
  ViewImage: 'view_image',
  WebFetch: 'webfetch',
  WebSearch: 'web_search',
  Write: 'write',
  WriteToProcess: 'write_to_process',
} as const

/**
 * The kind of each tool, by its name.
 *
 * Devin states no `kind` for most of its tools, and its `kind` of `write`, `web_search` and `write_to_process` is the one
 * of a wider group. `run_subagent` and `mcp_call_tool` are absent, because the adapter builds each from a branch of its
 * own. A tool without a typed card is absent too, and it takes the generic card.
 *
 * `scripted_tools` runs a script, so it states the script the way a shell call states its command.
 */
export const DEVIN_TOOL_KINDS = {
  [DEVIN_TOOL_NAME.ApplyPatch]: 'edit',
  [DEVIN_TOOL_NAME.AskUserQuestion]: 'question',
  [DEVIN_TOOL_NAME.Edit]: 'edit',
  [DEVIN_TOOL_NAME.Exec]: 'execute',
  [DEVIN_TOOL_NAME.ExitPlanMode]: 'switch_mode',
  [DEVIN_TOOL_NAME.FindFileByName]: 'glob',
  [DEVIN_TOOL_NAME.GetOutput]: 'task',
  [DEVIN_TOOL_NAME.Grep]: 'grep',
  [DEVIN_TOOL_NAME.KillShell]: 'task',
  [DEVIN_TOOL_NAME.NotebookEdit]: 'edit',
  [DEVIN_TOOL_NAME.NotebookRead]: 'read',
  [DEVIN_TOOL_NAME.Read]: 'read',
  [DEVIN_TOOL_NAME.ReadSubagent]: 'task',
  [DEVIN_TOOL_NAME.ScriptedTools]: 'execute',
  [DEVIN_TOOL_NAME.Skill]: 'skill',
  [DEVIN_TOOL_NAME.ViewImage]: 'read',
  [DEVIN_TOOL_NAME.WebFetch]: 'fetch',
  [DEVIN_TOOL_NAME.WebSearch]: 'web_search',
  [DEVIN_TOOL_NAME.Write]: 'write',
  [DEVIN_TOOL_NAME.WriteToProcess]: 'task',
} as const satisfies Record<string, ToolKind>

/**
 * Whether the kind table lists this tool.
 *
 * `Object.hasOwn` and not `??`, because `name` comes from the wire, and a name such as `toString` is a member of
 * `Object.prototype`.
 */
export function isDevinTool(name: string): name is keyof typeof DEVIN_TOOL_KINDS {
  return Object.hasOwn(DEVIN_TOOL_KINDS, name)
}
