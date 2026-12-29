import type { PermissionPrompt } from './controlPrompt'
import { showHiddenCharacters, showHiddenInCode, trimBlanks } from '~/lib/hiddenCharacters'
import { isObject } from '~/lib/jsonPick'
import { isAbsolute } from '~/lib/paths'

/** The permission with everything that its call does. The chat shows the missing part in the row of the call. */
export function wholePermission(permission: PermissionPrompt): PermissionPrompt {
  const { call } = permission
  return call
    ? { ...permission, ...(call.command !== undefined && { command: call.command }), ...(call.input !== undefined && { input: call.input }) }
    : permission
}

/**
 * The arguments that hold the file or the folder of a call, in the order of preference.
 * Keep in sync with `filePathArguments` in
 * `backend/internal/worker/agent/providers/internal/providerkit/file_changes.go`.
 */
const PATH_ARGUMENTS = ['file_path', 'filePath', 'notebook_path', 'path', 'fileName', 'directory']

/** The path that a call without a command is about. Empty when its arguments state none. */
function statedPath({ command = '', input }: PermissionPrompt): string {
  if (trimBlanks(command) !== '' || !isObject(input))
    return ''
  const paths = PATH_ARGUMENTS.map(key => input[key]).filter(value => typeof value === 'string').map(trimBlanks)
  return paths.find(path => path !== '') ?? ''
}

/**
 * What a permission prompt is about, on as few lines as possible: the command, the path, or the
 * text that the agent asks to approve. Empty when the prompt states none of them.
 */
export function permissionSubject(permission: PermissionPrompt): string {
  return statedCode(permission) || trimBlanks(permission.text ?? '')
}

/** The command or the path of a prompt. A shell or a program reads it, so each of its characters counts. */
function statedCode(permission: PermissionPrompt): string {
  return trimBlanks(permission.command ?? '') || statedPath(permission)
}

/** Whether `permissionSubject` is a text for a reader. */
export function subjectIsProse(permission: PermissionPrompt): boolean {
  return statedCode(permission) === ''
}

/**
 * What the agent says about its command, in its own words. Only beside a command is a `description` such a comment. In
 * the arguments of another tool, such as one that creates an issue, it is a part of what the tool does.
 */
export function commandDescription({ command = '', input }: PermissionPrompt): string | undefined {
  return trimBlanks(command) && isObject(input) && typeof input.description === 'string'
    ? trimBlanks(input.description) || undefined
    : undefined
}

/**
 * The arguments of a permission prompt without the ones that `permissionSubject` and `commandDescription` show.
 * Undefined when none is left.
 */
export function otherArguments(permission: PermissionPrompt): unknown {
  const { input } = permission
  if (!isObject(input))
    return input ?? undefined
  const [subject, description] = [permissionSubject(permission), commandDescription(permission)]
  const isShown = (key: string, value: unknown) => typeof value === 'string'
    && ((['command', ...PATH_ARGUMENTS].includes(key) && trimBlanks(value) === subject) || (key === 'description' && description !== undefined))
  const left = Object.entries(input).filter(([key, value]) => !isShown(key, value))
  return left.length > 0
    ? Object.fromEntries(left)
    : undefined
}

/** The arguments without the one that states the reason of the program. */
function withoutReason(permission: PermissionPrompt, args: unknown): unknown {
  if (statedReason(permission) === undefined || !isObject(args))
    return args
  const left = Object.entries(args).filter(([key]) => key !== permission.call?.reasonArgument)
  return left.length > 0
    ? Object.fromEntries(left)
    : undefined
}

/** Whether two paths are the same folder. macOS has a second name for three of its folders, and one is the temporary one. */
function isSameFolder(one: string, other: string): boolean {
  const plain = (path: string) => path.replace(/^\/private(?=\/(?:tmp|var|etc)(?:\/|$))/, '').replace(/(?<=.)[\\/]+$/, '')
  return plain(one) === plain(other)
}

/** Whether an argument says something. A null and an empty value say nothing, and `false` can turn a protection off. */
function saysSomething(value: unknown): boolean {
  return value !== null && value !== '' && !(typeof value === 'object' && Object.keys(value).length === 0)
}

/** The arguments that a prompt states beside its subject and its reason, as one line of JSON. Empty when they say nothing more. */
function otherArgumentsLine(permission: PermissionPrompt): string {
  const others = withoutReason(permission, otherArguments(permission))
  if (others === undefined)
    return ''
  // Without a subject, the arguments are all that the prompt says, so each one stays.
  if (permissionSubject(permission) === '' || !isObject(others))
    return JSON.stringify(others)
  // No name is on a list here: only the reader of a program knows which of its arguments change nothing.
  const stated = Object.entries(others).filter(([, value]) => saysSomething(value))
  return stated.length > 0
    ? JSON.stringify(Object.fromEntries(stated))
    : ''
}

/**
 * What a prompt asks to approve, without its folder. Empty for a prompt that does not say it. Each hidden character has
 * a sign, and in a command, a path, and the arguments also each space that a shell does not take for one.
 */
function statedLines(permission: PermissionPrompt): string[] {
  const [subject, others, title] = [permissionSubject(permission), showHiddenInCode(otherArgumentsLine(permission)), showHiddenCharacters(trimBlanks(permission.title ?? ''))]
  if (subject !== '')
    return [subjectIsProse(permission) ? showHiddenCharacters(subject) : showHiddenInCode(subject), others]
  if (others !== '')
    return [`${title} ${others}`.trimStart()]
  // Nothing else says what the approval does. For the trust in a folder, the reason says that the answer stays.
  return title === ''
    ? []
    : [title, showHiddenCharacters(trimBlanks(permission.reason ?? ''))]
}

/**
 * The text that an approval from the sidebar approves. The command, the path, or the text of the prompt stands first.
 * Below it stands everything else that changes what the approval does:
 *
 * - The other arguments. A prompt without such a first line has at least them, with the name of the tool that gets them.
 * - The folder of the call, when it is not `folder`, the one of the agent. A complete path alone needs none.
 */
export function approvedText(permission: PermissionPrompt, folder = ''): string {
  const { workingDirectory = '' } = permission
  const lines = statedLines(permission).filter(line => line !== '')
  if (lines.length === 0)
    return ''
  const isPathAlone = lines.length === 1 && isAbsolute(statedPath(permission))
  const isFolderClear = workingDirectory === '' || isPathAlone || isSameFolder(workingDirectory, folder)
  return [...lines, ...(isFolderClear ? [] : [showHiddenInCode(`in ${workingDirectory}`)])].join('\n')
}

/** Why the program asks about its call, in its own words. Undefined for a program that does not say it apart from its other arguments. */
function statedReason({ call, input }: PermissionPrompt): string | undefined {
  const reason = call?.reasonArgument !== undefined && isObject(input)
    ? input[call.reasonArgument]
    : undefined
  return typeof reason === 'string'
    ? showHiddenCharacters(trimBlanks(reason)) || undefined
    : undefined
}

/**
 * What the program says about its call when it asks. It stands below the text that an approval approves, because it
 * changes nothing about the approval. Undefined for a reason that says nothing about the call, which only
 * the dialog of the whole prompt shows.
 */
export function approvalReason(permission: PermissionPrompt): string | undefined {
  return permission.call?.isStandardReason
    ? undefined
    : statedReason(permission)
}
