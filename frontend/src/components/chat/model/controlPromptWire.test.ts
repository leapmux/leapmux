import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ControlPrompt as WireControlPrompt } from '~/generated/proto/leapmux/v1/agent_control_pb'
import { create } from '@bufbuild/protobuf'
import { describe, expect, it } from 'vitest'
import {
  ControlEditorPurpose,
  ControlPayloadFault,
  ControlPromptSchema,
  DialogVariant,
  ElicitationFieldComparison,
  ElicitationPurpose,
  PermissionOptionKind,
  PermissionScope,
  PlanChoiceEffect,
  RequestedFileOperation,
} from '~/generated/proto/leapmux/v1/agent_control_pb'
import { controlEditorRoleFromWire, controlPayloadFaultFromWire, controlPromptFromWire, ELICITATION_PICTURE_MAX_BYTES } from './controlPromptWire'

/** The kind of a prompt, as `create` takes it. */
type PromptKind = NonNullable<Exclude<MessageInitShape<typeof ControlPromptSchema>, WireControlPrompt>['kind']>

function prompt(kind: PromptKind, editorPurpose = ControlEditorPurpose.UNSPECIFIED): WireControlPrompt {
  return create(ControlPromptSchema, { kind, editorPurpose })
}

describe('controlPromptFromWire', () => {
  it('reads a request with no prompt as a permission with no options', () => {
    expect(controlPromptFromWire(undefined)).toEqual({
      kind: 'permission',
      permission: { options: [] },
    })
    expect(controlPromptFromWire(create(ControlPromptSchema, {}))).toEqual({
      kind: 'permission',
      permission: { options: [] },
    })
  })

  it('reads each form of a requested file change, and keeps apart an empty text and none', () => {
    const read = controlPromptFromWire(prompt({
      case: 'permission',
      value: {
        fileChanges: {
          changes: [
            { path: 'a', operation: RequestedFileOperation.EDIT, text: { case: 'replacement', value: { before: '', after: 'x', everywhere: true } } },
            { path: 'b', operation: RequestedFileOperation.WRITE, text: { case: 'whole', value: '' } },
            { path: 'c', operation: RequestedFileOperation.ADD, text: { case: 'hunks', value: '@@' } },
            { path: 'd', operation: RequestedFileOperation.EDIT, text: { case: 'part', value: 'cell' } },
            { path: 'e', previousPath: 'f', operation: RequestedFileOperation.MOVE },
            { path: 'g', operation: RequestedFileOperation.DELETE },
            { path: 'h' },
          ],
          patch: '*** Begin Patch',
          otherArgumentsJson: '{"line":1}',
        },
      },
    }))
    expect(read).toEqual({
      kind: 'permission',
      permission: {
        options: [],
        fileChanges: {
          changes: [
            { path: 'a', operation: 'edit', text: { kind: 'replacement', before: '', after: 'x', everywhere: true } },
            { path: 'b', operation: 'write', text: { kind: 'whole', text: '' } },
            { path: 'c', operation: 'add', text: { kind: 'hunks', hunks: '@@' } },
            { path: 'd', operation: 'edit', text: { kind: 'part', text: 'cell' } },
            { path: 'e', previousPath: 'f', operation: 'move' },
            { path: 'g', operation: 'delete' },
            { path: 'h', operation: 'unknown' },
          ],
          patch: '*** Begin Patch',
          otherArguments: { line: 1 },
        },
      },
    })
    expect(controlPromptFromWire(prompt({ case: 'permission', value: { fileChanges: {} } })), 'a change without a file is a change').toEqual({ kind: 'permission', permission: { options: [], fileChanges: { changes: [] } } })
  })

  it('reads the call that a request leaves to its row', () => {
    const permission = (call: { command?: string, inputJson?: string, incomplete?: boolean, reasonArgument?: string, isStandardReason?: boolean }) => controlPromptFromWire(prompt({ case: 'permission', value: { call } }))
    expect(permission({ command: 'ls', inputJson: '{"timeout":5}' })).toEqual({ kind: 'permission', permission: { options: [], call: { command: 'ls', input: { timeout: 5 }, isIncomplete: false } } })
    expect(permission({ inputJson: '{"why":"It is risky."}', reasonArgument: 'why' })).toEqual({ kind: 'permission', permission: { options: [], call: { input: { why: 'It is risky.' }, isIncomplete: false, reasonArgument: 'why' } } })
    expect(permission({ inputJson: '{"why":"I always ask."}', reasonArgument: 'why', isStandardReason: true })).toEqual({ kind: 'permission', permission: { options: [], call: { input: { why: 'I always ask.' }, isIncomplete: false, reasonArgument: 'why', isStandardReason: true } } })
    expect(permission({ incomplete: true })).toEqual({ kind: 'permission', permission: { options: [], call: { isIncomplete: true } } })
  })

  it('reads a permission with its options, its input and only the text it states', () => {
    const read = controlPromptFromWire(prompt({
      case: 'permission',
      value: {
        title: 'Bash',
        command: 'ls',
        inputJson: '{"command":"ls"}',
        independentOptions: true,
        options: [
          { optionId: 'once', kind: PermissionOptionKind.ALLOW_ONCE, name: 'Allow' },
          {
            optionId: 'always',
            kind: PermissionOptionKind.ALLOW_ALWAYS,
            name: 'Always',
            scope: PermissionScope.PROJECT,
          },
          { optionId: 'no', kind: PermissionOptionKind.REJECT_ONCE, endsTurn: true },
          { optionId: 'why', kind: PermissionOptionKind.REJECT_ONCE, endsTurnWithoutFeedback: true },
          { optionId: 'x', kind: PermissionOptionKind.OTHER, name: 'Ask later' },
        ],
      },
    }))
    expect(read).toEqual({
      kind: 'permission',
      permission: {
        title: 'Bash',
        command: 'ls',
        input: { command: 'ls' },
        independentOptions: true,
        options: [
          { optionId: 'once', kind: 'allow_once', name: 'Allow' },
          {
            optionId: 'always',
            kind: 'allow_always',
            name: 'Always',
            scope: 'project',
          },
          { optionId: 'no', kind: 'reject_once', endsTurn: true },
          { optionId: 'why', kind: 'reject_once', endsTurnWithoutFeedback: true },
          { optionId: 'x', kind: 'other', name: 'Ask later' },
        ],
      },
    })
  })

  it('reads the scope label of an option, and an empty one as absent', () => {
    const read = controlPromptFromWire(prompt({
      case: 'permission',
      value: {
        options: [
          {
            optionId: 'host',
            kind: PermissionOptionKind.ALLOW_ALWAYS,
            scope: PermissionScope.USER,
            scopeLabel: 'Host rule',
          },
          {
            optionId: 'block',
            kind: PermissionOptionKind.REJECT_ALWAYS,
            scope: PermissionScope.USER,
            scopeLabel: 'Host rule',
          },
          {
            optionId: 'session',
            kind: PermissionOptionKind.ALLOW_ALWAYS,
            scope: PermissionScope.SESSION,
            scopeLabel: '',
          },
        ],
      },
    }))
    expect(read).toEqual({
      kind: 'permission',
      permission: {
        options: [
          {
            optionId: 'host',
            kind: 'allow_always',
            scope: 'user',
            scopeLabel: 'Host rule',
          },
          {
            optionId: 'block',
            kind: 'reject_always',
            scope: 'user',
            scopeLabel: 'Host rule',
          },
          { optionId: 'session', kind: 'allow_always', scope: 'session' },
        ],
      },
    })
  })

  it('keeps an input that is not JSON as its text', () => {
    const read = controlPromptFromWire(prompt({
      case: 'permission',
      value: { inputJson: 'not json', options: [] },
    }))
    expect(read).toEqual({
      kind: 'permission',
      permission: { input: 'not json', options: [] },
    })
  })

  // The views write these values again, and the reader approves what they show.
  it('keeps each digit of a number in the arguments', () => {
    const json = '{"channel_id":1234567890123456789,"limit":1e999,"price":1.50,"offset":-0,"list":[{"id":9007199254740993}],"text":"1e999","small":5}'
    const permission = controlPromptFromWire(prompt({ case: 'permission', value: { inputJson: json, call: { inputJson: json }, fileChanges: { otherArgumentsJson: json } } }))
    const elicitation = controlPromptFromWire(prompt({ case: 'elicitation', value: { argumentsJson: json } }))
    expect.assert(permission.kind === 'permission' && elicitation.kind === 'elicitation')
    const { input, call, fileChanges } = permission.permission
    for (const value of [input, call?.input, fileChanges?.otherArguments, elicitation.elicitation.arguments]) {
      expect(JSON.stringify(value)).toBe(json)
      expect(value).toMatchObject({ text: '1e999', small: 5 })
    }
  })

  // The form calculates with these numbers.
  it('reads each number of a form as a number', () => {
    const read = controlPromptFromWire(prompt({ case: 'elicitation', value: { schemaJson: '{"minimum":1.0,"maximum":1e3}' } }))
    expect(read).toMatchObject({ elicitation: { schema: { minimum: 1, maximum: 1000 } } })
  })

  it('reads the effect of each plan choice, and an unstated effect as other', () => {
    const read = controlPromptFromWire(prompt({
      case: 'plan',
      value: {
        text: 'Step 1',
        choices: [
          { id: 'a', label: 'Approve', effect: PlanChoiceEffect.APPROVE },
          {
            id: 'r',
            label: 'Refuse',
            effect: PlanChoiceEffect.REFUSE,
            description: 'Keep planning',
          },
          { id: 'u', label: 'Later', effect: PlanChoiceEffect.UNSPECIFIED },
        ],
      },
    }))
    expect(read).toEqual({
      kind: 'plan',
      text: 'Step 1',
      choices: [
        { id: 'a', label: 'Approve', effect: 'approve' },
        {
          id: 'r',
          label: 'Refuse',
          effect: 'refuse',
          description: 'Keep planning',
        },
        { id: 'u', label: 'Later', effect: 'other' },
      ],
    })
  })

  it('reads a question with its context, its counts and its option values', () => {
    const read = controlPromptFromWire(prompt({
      case: 'question',
      value: {
        message: 'Set up the service.',
        questions: [
          {
            id: 'q1',
            header: 'Extras',
            context: 'The build runs nightly.',
            question: 'Which extras?',
            multiSelect: true,
            allowEmpty: true,
            allowCustomText: false,
            minimumSelections: 1,
            maximumSelections: 2,
            options: [
              { label: 'Cache', value: 'cache', description: 'Faster' },
              { label: 'Logs' },
            ],
          },
        ],
      },
    }))
    expect(read).toEqual({
      kind: 'question',
      message: 'Set up the service.',
      questions: [
        {
          id: 'q1',
          header: 'Extras',
          context: 'The build runs nightly.',
          question: 'Which extras?',
          multiSelect: true,
          allowEmpty: true,
          allowCustomText: false,
          minimumSelections: 1,
          maximumSelections: 2,
          options: [
            { label: 'Cache', value: 'cache', description: 'Faster' },
            { label: 'Logs' },
          ],
        },
      ],
    })
  })

  it('tells an unset initial selection from an empty one, which is an answer', () => {
    const questionsOf = (initialSelections?: { values: string[] }) => {
      const read = controlPromptFromWire(prompt({
        case: 'question',
        value: {
          questions: [
            {
              question: 'Pick',
              options: [
                { label: 'A' },
              ],
              ...(initialSelections
                ? { initialSelections }
                : {}),
            },
          ],
        },
      }))
      return read.kind === 'question'
        ? read.questions
        : []
    }
    expect(questionsOf()[0]).not.toHaveProperty('initialSelections')
    expect(questionsOf({ values: [] })[0]?.initialSelections).toEqual([])
    expect(questionsOf({
      values: ['A'],
    })[0]?.initialSelections).toEqual(['A'])
  })

  // A raster picture reaches the form as a data URL of its bytes, and an SVG as its markup, which the form colours
  // in the theme. A picture of another type, of no bytes, of more bytes than the cap, a raster picture of no size, or
  // an SVG that is no UTF-8 text states nothing. An SVG states no size: the form draws it in a box.
  it('reads the pictures of a field: raster data URLs and SVG markup alone', () => {
    const png = new Uint8Array([0x89, 0x50, 0x4E, 0x47])
    const read = controlPromptFromWire(prompt({
      case: 'elicitation',
      value: {
        mode: 'form',
        message: '',
        schemaJson: '{"type":"object","properties":{"card1":{"type":"boolean"}}}',
        fieldRules: [
          {
            key: 'card1',
            pictures: [
              {
                mimeType: 'image/png',
                data: png,
                alt: 'Logo',
                width: 3,
                height: 2,
              },
              {
                mimeType: 'image/svg+xml',
                data: new TextEncoder().encode('<svg>Café</svg>'),
                alt: 'Vector',
                width: 0,
                height: 0,
              },
              {
                mimeType: 'image/svg+xml',
                data: new Uint8Array([0x3C, 0xFF]),
                alt: 'No text',
                width: 0,
                height: 0,
              },
              {
                mimeType: 'image/png',
                data: new Uint8Array(),
                alt: 'Empty',
                width: 1,
                height: 1,
              },
              {
                mimeType: 'image/gif',
                data: new Uint8Array(ELICITATION_PICTURE_MAX_BYTES + 1),
                alt: 'Huge',
                width: 1,
                height: 1,
              },
              {
                mimeType: 'image/webp',
                data: new Uint8Array([0x52]),
                alt: 'No size',
                width: 0,
                height: 1,
              },
            ],
          },
          {
            key: 'card2',
            pictures: [
              {
                mimeType: 'text/html',
                data: new Uint8Array([0x3C]),
                alt: 'Page',
                width: 1,
                height: 1,
              },
            ],
          },
        ],
      },
    }))
    expect(read.kind === 'elicitation' && read.elicitation.fieldRules).toEqual([
      {
        key: 'card1',
        pictures: [
          {
            kind: 'raster',
            src: 'data:image/png;base64,iVBORw==',
            alt: 'Logo',
            width: 3,
            height: 2,
          },
          {
            kind: 'vector',
            markup: '<svg>Café</svg>',
            alt: 'Vector',
          },
        ],
      },
      { key: 'card2' },
    ])
  })

  it('reads the field rules of a form, and drops a condition that states nothing', () => {
    const read = controlPromptFromWire(prompt({
      case: 'elicitation',
      value: {
        mode: 'form',
        message: 'Deploy',
        schemaJson: '{"type":"object","properties":{"env":{"type":"string"}}}',
        fieldRules: [
          { key: 'token', hidden: true },
          { key: 'password', secret: true },
          { key: 'notes', multiline: true, placeholder: 'Write here' },
          {
            key: 'region',
            conditions: [
              { field: 'env', comparison: ElicitationFieldComparison.EQUAL, valueJson: '"prod"' },
              { field: 'replicas', comparison: ElicitationFieldComparison.NOT_EQUAL, valueJson: '0' },
              { field: 'dry', comparison: ElicitationFieldComparison.EQUAL, valueJson: 'false' },
              { field: 'env', comparison: ElicitationFieldComparison.UNSPECIFIED, valueJson: '"dev"' },
              { field: 'env', comparison: ElicitationFieldComparison.EQUAL, valueJson: '["prod"]' },
              { field: 'env', comparison: ElicitationFieldComparison.EQUAL, valueJson: 'prod' },
              { field: 'env', comparison: ElicitationFieldComparison.EQUAL, valueJson: '' },
            ],
          },
          { key: 'plain' },
        ],
      },
    }))
    expect(read).toEqual({
      kind: 'elicitation',
      elicitation: {
        mode: 'form',
        message: 'Deploy',
        schema: {
          type: 'object',
          properties: {
            env: { type: 'string' },
          },
        },
        fieldRules: [
          { key: 'token', hidden: true },
          { key: 'password', secret: true },
          { key: 'notes', multiline: true, placeholder: 'Write here' },
          {
            key: 'region',
            conditions: [
              { field: 'env', comparison: 'equal', value: 'prod' },
              { field: 'replicas', comparison: 'not-equal', value: 0 },
              { field: 'dry', comparison: 'equal', value: false },
            ],
          },
          { key: 'plain' },
        ],
      },
    })
  })

  it('reads a form with no field rules without the member', () => {
    const read = controlPromptFromWire(prompt({
      case: 'elicitation',
      value: {
        mode: 'url',
        message: 'Sign In',
        url: 'https://example.com',
        purpose: ElicitationPurpose.PERMISSION,
        acceptChoices: [
          { key: 's', label: 'Session' },
        ],
      },
    }))
    expect(read).toEqual({
      kind: 'elicitation',
      elicitation: {
        mode: 'url',
        message: 'Sign In',
        url: 'https://example.com',
        purpose: 'permission',
        acceptChoices: [
          { key: 's', label: 'Session' },
        ],
      },
    })
  })

  it('reads a dialog of no stated variant as a confirm, with its timeout', () => {
    expect(controlPromptFromWire(prompt({
      case: 'dialog',
      value: { title: 'Go?', timeoutMs: 5000n },
    })))
      .toEqual({
        kind: 'dialog',
        dialog: { title: 'Go?', variant: 'confirm', timeoutMs: 5000 },
      })
    expect(controlPromptFromWire(prompt({
      case: 'dialog',
      value: { title: 'Name', variant: DialogVariant.INPUT, placeholder: 'main' },
    })))
      .toEqual({
        kind: 'dialog',
        dialog: { title: 'Name', variant: 'input', placeholder: 'main' },
      })
    expect(controlPromptFromWire(prompt({
      case: 'dialog',
      value: { title: 'Sudo password', variant: DialogVariant.SECRET, message: 'Hermes runs a command with sudo.' },
    })))
      .toEqual({
        kind: 'dialog',
        dialog: { title: 'Sudo password', variant: 'secret', message: 'Hermes runs a command with sudo.' },
      })
  })
})

describe('controlPayloadFaultFromWire', () => {
  it('reads the fault of an unreadable payload, and none for a readable one', () => {
    expect(controlPayloadFaultFromWire(prompt({ case: 'unreadable', value: ControlPayloadFault.NOT_AN_OBJECT }))).toBe('not-an-object')
    expect(controlPayloadFaultFromWire(prompt({ case: 'unreadable', value: ControlPayloadFault.MALFORMED }))).toBe('malformed')
    expect(controlPayloadFaultFromWire(prompt({ case: 'unreadable', value: ControlPayloadFault.UNRECOGNIZED }))).toBe('unrecognized')
    expect(controlPayloadFaultFromWire(prompt({
      case: 'permission',
      value: { options: [] },
    }))).toBeUndefined()
    expect(controlPayloadFaultFromWire(undefined)).toBeUndefined()
  })

  // The request is unreadable whatever its fault, so it must still offer no answer.
  it('reads an unstated fault, and one that this browser does not know, as malformed', () => {
    expect(controlPayloadFaultFromWire(prompt({ case: 'unreadable', value: ControlPayloadFault.UNSPECIFIED }))).toBe('malformed')
    expect(controlPayloadFaultFromWire(prompt({ case: 'unreadable', value: 99 as ControlPayloadFault }))).toBe('malformed')
  })
})

describe('controlEditorRoleFromWire', () => {
  it('reads each purpose, and an unstated one as feedback', () => {
    expect(controlEditorRoleFromWire(prompt({ case: undefined }, ControlEditorPurpose.ANSWER))).toBe('answer')
    expect(controlEditorRoleFromWire(prompt({ case: undefined }, ControlEditorPurpose.NONE))).toBe('none')
    expect(controlEditorRoleFromWire(prompt({ case: undefined }, ControlEditorPurpose.FEEDBACK))).toBe('feedback')
    expect(controlEditorRoleFromWire(prompt({ case: undefined }))).toBe('feedback')
    expect(controlEditorRoleFromWire(undefined)).toBe('feedback')
  })
})
