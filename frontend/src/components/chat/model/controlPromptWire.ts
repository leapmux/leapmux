import type { ControlPayloadFault, ControlPrompt, DialogPrompt, ElicitationFieldRule, ElicitationPicture, ElicitationRequest, PermissionOption, PermissionPrompt, PermissionScope, PlanChoice, PlanPermission, RequestedFileChange, RequestedFileChanges, RequestedFileText } from './controlPrompt'
import type { ControlQuestion, QuestionOption } from './question'
import type {
  ControlPrompt as WireControlPrompt,
  ControlQuestion as WireControlQuestion,
  DialogPrompt as WireDialogPrompt,
  ElicitationFieldCondition as WireElicitationFieldCondition,
  ElicitationFieldRule as WireElicitationFieldRule,
  ElicitationPicture as WireElicitationPicture,
  ElicitationPrompt as WireElicitationPrompt,
  PermissionOption as WirePermissionOption,
  PermissionPrompt as WirePermissionPrompt,
  PlanPrompt as WirePlanPrompt,
  RequestedFileChange as WireRequestedFileChange,
  RequestedFileChanges as WireRequestedFileChanges,
} from '~/generated/proto/leapmux/v1/agent_control_pb'
import { ACP_PERMISSION_KIND } from '~/generated/contracts/acp-protocol'
import {
  ControlEditorPurpose,
  ControlPayloadFault as ControlPayloadFaultWire,
  DialogVariant,
  ElicitationFieldComparison,
  ElicitationPurpose,
  PermissionOptionKind,
  PlanChoiceEffect,
  RequestedFileOperation,
  PermissionScope as WirePermissionScope,
} from '~/generated/proto/leapmux/v1/agent_control_pb'
import { uint8ArrayToBase64 } from '~/lib/base64'
import { parseExactJson } from '~/lib/exactJson'

/**
 * What the composer's editor does while one request waits: its text explains a
 * refusal (`feedback`), answers the request (`answer`), or is no part of it (`none`).
 */
export type ControlEditorRole = 'feedback' | 'answer' | 'none'

/**
 * The prompt that the Worker read from one control request, in the model that the
 * control banner draws.
 *
 * The Worker's provider package reads the provider's own payload, so this reads no
 * provider format at all: it only moves the neutral wire shape into the model. A
 * request with no prompt at all, which a Worker never sends, reads as a permission
 * with no options.
 */
export function controlPromptFromWire(prompt: WireControlPrompt | undefined): ControlPrompt {
  const kind = prompt?.kind
  switch (kind?.case) {
    case 'permission':
      return {
        kind: 'permission',
        permission: permissionFromWire(kind.value),
      }
    case 'plan':
      return {
        kind: 'plan',
        ...planFromWire(kind.value),
      }
    case 'question':
      return {
        kind: 'question',
        questions: kind.value.questions.map(questionFromWire),
        ...(kind.value.message
          ? { message: kind.value.message }
          : {}),
      }
    case 'elicitation':
      return {
        kind: 'elicitation',
        elicitation: elicitationFromWire(kind.value),
      }
    case 'dialog':
      return {
        kind: 'dialog',
        dialog: dialogFromWire(kind.value),
      }
    default:
      return {
        kind: 'permission',
        permission: { options: [] },
      }
  }
}

/**
 * Why the Worker could not read a request's payload, or undefined for a payload that it
 * read. Such a request offers no answer: the banner states the fault, and the stop is
 * the way out.
 *
 * A fault that this browser does not know, and an unstated one, read as `malformed`.
 * Either way the request is unreadable, so it still offers no answer.
 */
export function controlPayloadFaultFromWire(prompt: WireControlPrompt | undefined): ControlPayloadFault | undefined {
  if (prompt?.kind.case !== 'unreadable')
    return undefined
  switch (prompt.kind.value) {
    case ControlPayloadFaultWire.NOT_AN_OBJECT:
      return 'not-an-object'
    case ControlPayloadFaultWire.UNRECOGNIZED:
      return 'unrecognized'
    default:
      return 'malformed'
  }
}

/** The editor role of one prompt. An unstated purpose is feedback. */
export function controlEditorRoleFromWire(prompt: WireControlPrompt | undefined): ControlEditorRole {
  switch (prompt?.editorPurpose) {
    case ControlEditorPurpose.ANSWER:
      return 'answer'
    case ControlEditorPurpose.NONE:
      return 'none'
    default:
      return 'feedback'
  }
}

/**
 * Parse JSON text that the Worker read from a payload, or undefined for empty text.
 * Text that does not parse stays a string, so a reader still sees what arrived. For the
 * same reason, a number keeps each of its digits: the views write these values again.
 */
function parseWireJson(text: string, parse: (text: string) => unknown = parseExactJson): unknown {
  if (text === '')
    return undefined
  try {
    return parse(text)
  }
  catch {
    return text
  }
}

/** Set `key` on `target` only for a non-empty string, as the model's optional fields expect. */
function assignText<T extends object, K extends keyof T>(target: T, key: K, value: string): void {
  if (value !== '')
    target[key] = value as T[K]
}

function permissionFromWire(wire: WirePermissionPrompt): PermissionPrompt {
  const permission: PermissionPrompt = {
    options: wire.options.map(permissionOptionFromWire),
  }
  assignText(permission, 'title', wire.title)
  assignText(permission, 'reason', wire.reason)
  assignText(permission, 'text', wire.text)
  assignText(permission, 'command', wire.command)
  assignText(permission, 'workingDirectory', wire.workingDirectory)
  const input = parseWireJson(wire.inputJson)
  if (input !== undefined)
    permission.input = input
  if (wire.fileChanges)
    permission.fileChanges = fileChangesFromWire(wire.fileChanges)
  if (wire.call) {
    permission.call = { isIncomplete: wire.call.incomplete }
    assignText(permission.call, 'command', wire.call.command)
    assignText(permission.call, 'reasonArgument', wire.call.reasonArgument)
    if (wire.call.isStandardReason)
      permission.call.isStandardReason = true
    const callInput = parseWireJson(wire.call.inputJson)
    if (callInput !== undefined)
      permission.call.input = callInput
  }
  if (wire.independentOptions)
    permission.independentOptions = true
  return permission
}

const FILE_OPERATIONS: Partial<Record<RequestedFileOperation, RequestedFileChange['operation']>> = {
  [RequestedFileOperation.EDIT]: 'edit',
  [RequestedFileOperation.WRITE]: 'write',
  [RequestedFileOperation.ADD]: 'add',
  [RequestedFileOperation.DELETE]: 'delete',
  [RequestedFileOperation.MOVE]: 'move',
}

function fileChangesFromWire(wire: WireRequestedFileChanges): RequestedFileChanges {
  const requested: RequestedFileChanges = {
    changes: wire.changes.map(({ path, previousPath, operation, text }) => {
      const change: RequestedFileChange = { path, operation: FILE_OPERATIONS[operation] ?? 'unknown' }
      assignText(change, 'previousPath', previousPath)
      const sent = fileTextFromWire(text)
      if (sent)
        change.text = sent
      return change
    }),
  }
  assignText(requested, 'patch', wire.patch)
  const otherArguments = parseWireJson(wire.otherArgumentsJson)
  if (otherArguments !== undefined)
    requested.otherArguments = otherArguments
  return requested
}

function fileTextFromWire(text: WireRequestedFileChange['text']): RequestedFileText | undefined {
  switch (text.case) {
    case 'replacement': {
      const { before, after, everywhere, wholeFile } = text.value
      return { kind: 'replacement', before, after, everywhere, ...(wholeFile && { wholeFile }) }
    }
    case 'whole':
      return { kind: 'whole', text: text.value }
    case 'hunks':
      return { kind: 'hunks', hunks: text.value }
    case 'part':
      return { kind: 'part', text: text.value }
    default:
      return undefined
  }
}

/** The option kinds of the model. An option of another kind keeps its name as its label. */
const OPTION_KINDS: Record<PermissionOptionKind, string> = {
  [PermissionOptionKind.UNSPECIFIED]: 'other',
  [PermissionOptionKind.ALLOW_ONCE]: ACP_PERMISSION_KIND.AllowOnce,
  [PermissionOptionKind.ALLOW_ALWAYS]: ACP_PERMISSION_KIND.AllowAlways,
  [PermissionOptionKind.REJECT_ONCE]: ACP_PERMISSION_KIND.RejectOnce,
  [PermissionOptionKind.REJECT_ALWAYS]: ACP_PERMISSION_KIND.RejectAlways,
  [PermissionOptionKind.OTHER]: 'other',
}

const SCOPES: Partial<Record<WirePermissionScope, PermissionScope>> = {
  [WirePermissionScope.SESSION]: 'session',
  [WirePermissionScope.WORKSPACE]: 'workspace',
  [WirePermissionScope.PROJECT]: 'project',
  [WirePermissionScope.USER]: 'user',
}

function permissionOptionFromWire(wire: WirePermissionOption): PermissionOption {
  const option: PermissionOption = { optionId: wire.optionId, kind: OPTION_KINDS[wire.kind] ?? 'other' }
  assignText(option, 'name', wire.name)
  const scope = SCOPES[wire.scope]
  if (scope)
    option.scope = scope
  assignText(option, 'scopeLabel', wire.scopeLabel)
  if (wire.endsTurn)
    option.endsTurn = true
  if (wire.endsTurnWithoutFeedback)
    option.endsTurnWithoutFeedback = true
  return option
}

/** The effects of the model. A choice of no stated effect is `other`: nothing says what it does. */
const PLAN_CHOICE_EFFECTS: Partial<Record<PlanChoiceEffect, PlanChoice['effect']>> = {
  [PlanChoiceEffect.APPROVE]: 'approve',
  [PlanChoiceEffect.REFUSE]: 'refuse',
  [PlanChoiceEffect.OTHER]: 'other',
}

function planFromWire(wire: WirePlanPrompt): Omit<Extract<ControlPrompt, { kind: 'plan' }>, 'kind'> {
  const plan: { text?: string, permissions?: PlanPermission[], details?: string[], choices?: PlanChoice[] } = {}
  assignText(plan, 'text', wire.text)
  if (wire.permissions.length > 0)
    plan.permissions = wire.permissions.map(permission => ({ tool: permission.tool, prompt: permission.prompt }))
  if (wire.details.length > 0)
    plan.details = [...wire.details]
  if (wire.choices.length > 0) {
    plan.choices = wire.choices.map((choice) => {
      const planChoice: PlanChoice = { id: choice.id, label: choice.label, effect: PLAN_CHOICE_EFFECTS[choice.effect] ?? 'other' }
      assignText(planChoice, 'description', choice.description)
      return planChoice
    })
  }
  return plan
}

function questionFromWire(wire: WireControlQuestion): ControlQuestion {
  const question: ControlQuestion = {
    question: wire.question,
    options: wire.options.map((option) => {
      const read: QuestionOption = { label: option.label }
      if (option.value !== undefined)
        read.value = option.value
      assignText(read, 'description', option.description)
      assignText(read, 'preview', option.preview)
      return read
    }),
  }
  assignText(question, 'id', wire.id)
  assignText(question, 'header', wire.header)
  assignText(question, 'context', wire.context)
  if (wire.multiSelect)
    question.multiSelect = true
  if (wire.allowEmpty)
    question.allowEmpty = true
  if (wire.allowCustomText !== undefined)
    question.allowCustomText = wire.allowCustomText
  if (wire.minimumSelections !== undefined)
    question.minimumSelections = wire.minimumSelections
  if (wire.maximumSelections !== undefined)
    question.maximumSelections = wire.maximumSelections
  // A set selection, even an empty one, is the runtime's own answer: the
  // composer starts from it.
  if (wire.initialSelections !== undefined)
    question.initialSelections = [...wire.initialSelections.values]
  return question
}

function elicitationFromWire(wire: WireElicitationPrompt): ElicitationRequest {
  const elicitation: ElicitationRequest = { mode: wire.mode, message: wire.message }
  if (wire.purpose === ElicitationPurpose.PERMISSION)
    elicitation.purpose = 'permission'
  assignText(elicitation, 'title', wire.title)
  assignText(elicitation, 'description', wire.description)
  assignText(elicitation, 'server', wire.server)
  assignText(elicitation, 'url', wire.url)
  assignText(elicitation, 'argumentNotice', wire.argumentNotice)
  // The form calculates with the numbers of its schema.
  const schema = parseWireJson(wire.schemaJson, text => JSON.parse(text) as unknown)
  if (schema !== undefined)
    elicitation.schema = schema
  const args = parseWireJson(wire.argumentsJson)
  if (args !== undefined)
    elicitation.arguments = args
  if (wire.acceptChoices.length > 0)
    elicitation.acceptChoices = wire.acceptChoices.map(choice => ({ key: choice.key, label: choice.label }))
  if (wire.fieldRules.length > 0)
    elicitation.fieldRules = wire.fieldRules.map(fieldRuleFromWire)
  return elicitation
}

function fieldRuleFromWire(wire: WireElicitationFieldRule): ElicitationFieldRule {
  const rule: ElicitationFieldRule = { key: wire.key }
  if (wire.hidden)
    rule.hidden = true
  if (wire.secret)
    rule.secret = true
  if (wire.multiline)
    rule.multiline = true
  if (wire.placeholder)
    rule.placeholder = wire.placeholder
  const pictures = wire.pictures.flatMap(pictureFromWire)
  if (pictures.length > 0)
    rule.pictures = pictures
  const conditions = wire.conditions.flatMap(fieldConditionFromWire)
  if (conditions.length > 0)
    rule.conditions = conditions
  return rule
}

/** The SVG type of a picture, which a form draws in a box of its own. */
export const ELICITATION_SVG_TYPE = 'image/svg+xml'

/** The types of a picture that a form draws: the raster types and SVG. The Worker sends no other. */
export const ELICITATION_PICTURE_TYPES: ReadonlySet<string> = new Set([
  'image/png',
  'image/jpeg',
  'image/gif',
  'image/webp',
  ELICITATION_SVG_TYPE,
])

/** The most bytes of one picture that a form draws, as the Worker caps it. */
export const ELICITATION_PICTURE_MAX_BYTES = 2 * 1024 * 1024

/**
 * One picture of a field, or none: a raster image as a `data:` URL of its bytes, and an SVG as its markup. A picture
 * of another type, of no bytes, of more bytes than the cap, a raster picture of no size, or an SVG that is no UTF-8
 * text states nothing, so the form never draws it. An SVG states no size: the form draws it in a box of its own.
 */
function pictureFromWire(wire: WireElicitationPicture): ElicitationPicture[] {
  if (!ELICITATION_PICTURE_TYPES.has(wire.mimeType) || wire.data.length === 0 || wire.data.length > ELICITATION_PICTURE_MAX_BYTES)
    return []
  if (wire.mimeType === ELICITATION_SVG_TYPE) {
    const markup = utf8Text(wire.data)
    return markup === undefined
      ? []
      : [
          { kind: 'vector', markup, alt: wire.alt },
        ]
  }
  if (wire.width === 0 || wire.height === 0)
    return []
  return [
    {
      kind: 'raster',
      src: `data:${wire.mimeType};base64,${uint8ArrayToBase64(wire.data)}`,
      alt: wire.alt,
      width: wire.width,
      height: wire.height,
    },
  ]
}

const UTF8 = new TextDecoder('utf-8', { fatal: true })

/** The UTF-8 text of `bytes`, or undefined for bytes that are no UTF-8 text. */
function utf8Text(bytes: Uint8Array): string | undefined {
  try {
    return UTF8.decode(bytes)
  }
  catch {
    // A fatal decoder throws only on bytes that are no UTF-8, which state no picture.
    return undefined
  }
}

type FieldCondition = NonNullable<ElicitationFieldRule['conditions']>[number]

const FIELD_COMPARISONS: Partial<Record<ElicitationFieldComparison, FieldCondition['comparison']>> = {
  [ElicitationFieldComparison.EQUAL]: 'equal',
  [ElicitationFieldComparison.NOT_EQUAL]: 'not-equal',
}

/**
 * One condition of a field rule, or none. A condition of an unknown comparison, or
 * whose value is not the JSON text of a string, a number or a boolean, states
 * nothing, so the form drops it, as a reader of the runtime's form drops it.
 */
function fieldConditionFromWire(wire: WireElicitationFieldCondition): FieldCondition[] {
  const comparison = FIELD_COMPARISONS[wire.comparison]
  let value: unknown
  try {
    value = JSON.parse(wire.valueJson) as unknown
  }
  catch {
    return []
  }
  if (!comparison || (typeof value !== 'string' && typeof value !== 'number' && typeof value !== 'boolean'))
    return []
  return [
    { field: wire.field, comparison, value },
  ]
}

const DIALOG_VARIANTS: Partial<Record<DialogVariant, DialogPrompt['variant']>> = {
  [DialogVariant.CONFIRM]: 'confirm',
  [DialogVariant.INPUT]: 'input',
  [DialogVariant.EDITOR]: 'editor',
  [DialogVariant.SECRET]: 'secret',
}

function dialogFromWire(wire: WireDialogPrompt): DialogPrompt {
  const dialog: DialogPrompt = { title: wire.title, variant: DIALOG_VARIANTS[wire.variant] ?? 'confirm' }
  assignText(dialog, 'message', wire.message)
  assignText(dialog, 'placeholder', wire.placeholder)
  assignText(dialog, 'prefill', wire.prefill)
  if (wire.timeoutMs !== undefined)
    dialog.timeoutMs = Number(wire.timeoutMs)
  return dialog
}
