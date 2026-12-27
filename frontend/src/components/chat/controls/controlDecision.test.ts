import type { ControlPrompt, PermissionOption } from '../model/controlPrompt'
import type { ControlQuestion } from '../model/question'
import { describe, expect, it } from 'vitest'
import { MCP_ELICITATION_ACTION } from '~/generated/contracts/mcp-elicitation'
import { DialogAction, ElicitationAction } from '~/generated/proto/leapmux/v1/agent_control_pb'
import { testAttachment } from '~/test-support/attachments'
import { decisionValue } from '~/test-support/controlDecisions'
import {
  approvePlanDecision,
  cancelQuestionDecision,
  composerDecision,
  dialogDecision,
  elicitationDecision,
  permissionDecision,
  planChoiceDecision,
  questionDecision,
  questionDecisionFromSlice,
  refusePlanDecision,
  selectedOptions,
  typedWithOptions,
} from './controlDecision'
import { createControlAnswerState } from './types'

const APPROVAL = { permissionMode: 'acceptEdits', clearContext: true }

describe('permissionDecision', () => {
  it('chooses the option with no reason by default', () => {
    expect(decisionValue(permissionDecision('allow_once'), 'permission')).toMatchObject({ optionId: 'allow_once', feedback: '' })
  })

  it('carries the reason of a refusal', () => {
    expect(decisionValue(permissionDecision('reject_once', 'use the other file'), 'permission')).toMatchObject({ optionId: 'reject_once', feedback: 'use the other file' })
  })

  it('carries attachments on a refusal', () => {
    const file = testAttachment({ filename: 'shot.png', mimeType: 'image/png' })
    const decision = decisionValue(permissionDecision('reject_once', '', [file]), 'permission')
    expect(decision.optionId).toBe('reject_once')
    expect(decision.feedback).toBe('')
    expect(decision.attachments).toHaveLength(1)
    expect(decision.attachments[0]).toMatchObject({
      filename: 'shot.png',
      mimeType: 'image/png',
      data: file.data,
    })
  })
})

describe('approvePlanDecision', () => {
  it('approves with the settings and no choice', () => {
    expect(decisionValue(approvePlanDecision(APPROVAL), 'plan')).toMatchObject({
      approve: true,
      choiceId: '',
      permissionMode: 'acceptEdits',
      clearContext: true,
      feedback: '',
    })
  })

  it('approves with one of the plan\'s approving choices', () => {
    expect(decisionValue(approvePlanDecision({ permissionMode: '', clearContext: false }, 'yes-auto'), 'plan')).toMatchObject({
      approve: true,
      choiceId: 'yes-auto',
      permissionMode: '',
      clearContext: false,
    })
  })
})

describe('refusePlanDecision', () => {
  it('refuses with what to change and no settings', () => {
    expect(decisionValue(refusePlanDecision('split the migration'), 'plan')).toMatchObject({
      approve: false,
      feedback: 'split the migration',
      choiceId: '',
      permissionMode: '',
      clearContext: false,
    })
  })

  it('refuses with no text', () => {
    expect(decisionValue(refusePlanDecision(), 'plan')).toMatchObject({ approve: false, feedback: '' })
  })

  it('refuses with attachments and empty text', () => {
    const file = testAttachment({ filename: 'spec.pdf', mimeType: 'application/pdf' })
    const decision = decisionValue(refusePlanDecision('', [file]), 'plan')
    expect(decision.approve).toBe(false)
    expect(decision.feedback).toBe('')
    expect(decision.attachments).toHaveLength(1)
    expect(decision.attachments[0]).toMatchObject({
      filename: 'spec.pdf',
      mimeType: 'application/pdf',
      data: file.data,
    })
  })
})

describe('planChoiceDecision', () => {
  it('approves through an approving choice with the approval settings', () => {
    expect(decisionValue(planChoiceDecision({ id: 'yes', label: 'Yes', effect: 'approve' }, APPROVAL), 'plan')).toMatchObject({
      approve: true,
      choiceId: 'yes',
      permissionMode: 'acceptEdits',
      clearContext: true,
    })
  })

  it.each(['refuse', 'other'] as const)('sends a choice of the %s effect with no settings', (effect) => {
    expect(decisionValue(planChoiceDecision({ id: 'later', label: 'Later', effect }, APPROVAL), 'plan')).toMatchObject({
      approve: false,
      choiceId: 'later',
      permissionMode: '',
      clearContext: false,
      feedback: '',
    })
  })
})

describe('questionDecision', () => {
  const questions: ControlQuestion[] = [
    {
      question: 'Which colors?',
      multiSelect: true,
      options: [
        { label: 'Red' },
        { label: 'Blue' },
      ],
    },
    {
      question: 'Which size?',
      options: [
        { label: 'S' },
        { label: 'M' },
      ],
    },
    { question: 'Anything else?', options: [] },
  ]

  it('answers every question in order, with an empty answer where the reader gave none', () => {
    const state = createControlAnswerState({
      selections: {
        1: ['M'],
      },
    })
    expect(decisionValue(questionDecision(state, { questions }), 'question').answers.map(({ selected, customText }) => ({ selected, customText }))).toEqual([
      { selected: [], customText: '' },
      {
        selected: ['M'],
        customText: '',
      },
      { selected: [], customText: '' },
    ])
  })

  it('keeps both the chosen options and the typed text of a multiple choice', () => {
    const state = createControlAnswerState({
      selections: {
        0: ['Red', 'Blue'],
      },
      customTexts: { 0: 'Green' },
    })
    const answer = decisionValue(questionDecision(state, { questions }), 'question').answers[0]
    expect(answer?.selected).toEqual(['Red', 'Blue'])
    expect(answer?.customText).toBe('Green')
  })

  it('drops the typed text beside the selection of a single choice', () => {
    const state = createControlAnswerState({
      selections: {
        1: ['S'],
      },
      customTexts: { 1: 'XL' },
    })
    expect(decisionValue(questionDecision(state, { questions }), 'question').answers[1]).toMatchObject({
      selected: ['S'],
      customText: '',
    })
  })

  it('sends the typed text of a single choice with no selection', () => {
    const state = createControlAnswerState({
      customTexts: { 1: 'XL' },
    })
    expect(decisionValue(questionDecision(state, { questions }), 'question').answers[1]).toMatchObject({ selected: [], customText: 'XL' })
  })

  it('sends the typed text of a question with no option', () => {
    const state = createControlAnswerState({
      customTexts: { 2: 'Ship it on Friday' },
    })
    expect(decisionValue(questionDecision(state, { questions }), 'question').answers[2]?.customText).toBe('Ship it on Friday')
  })

  it('copies the selection rather than sharing the state\'s array', () => {
    const selected = ['Red']
    const state = createControlAnswerState({
      selections: { 0: selected },
    })
    const decision = questionDecision(state, { questions })
    selected.push('Blue')
    expect(decisionValue(decision, 'question').answers[0]?.selected).toEqual(['Red'])
  })

  it('answers no question for a prompt that asks none', () => {
    const decision = questionDecision(createControlAnswerState({
      selections: {
        0: ['Red'],
      },
    }), { questions: [] })
    expect(decisionValue(decision, 'question')).toMatchObject({ answers: [], cancelled: false })
  })

  it('answers a single choice with its file in place of the option, and a multiple choice with both', () => {
    const file = testAttachment({ filename: 'diagram.pdf', mimeType: 'application/pdf' })
    const state = createControlAnswerState({
      selections: { 0: ['S'], 1: ['A'], 2: ['S'] },
      customTexts: { 0: 'see file', 1: 'see file' },
      pageAttachments: page => page === 2
        ? []
        : [file],
    })
    const single: ControlQuestion = { question: 'Size?', options: [{ label: 'S' }] }
    const multiple: ControlQuestion = { question: 'Parts?', multiSelect: true, options: [{ label: 'A' }] }
    const { answers } = decisionValue(questionDecisionFromSlice(state, [single, multiple, single]), 'question')
    const sent = { filename: 'diagram.pdf', mimeType: 'application/pdf', data: file.data }
    expect(answers).toMatchObject([
      { selected: [], customText: 'see file', attachments: [sent] },
      { selected: ['A'], customText: 'see file', attachments: [sent] },
      { selected: ['S'], customText: '', attachments: [] },
    ])
  })
})

describe('selectedOptions', () => {
  const single: ControlQuestion = { question: 'Size?', options: [{ label: 'S' }] }

  it('hides the option of a single choice while a file is attached, and gives it back without the file', () => {
    let files = [testAttachment()]
    const state = createControlAnswerState({ selections: { 0: ['S'] }, pageAttachments: () => files })
    expect(selectedOptions(state, single, 0)).toEqual([])
    files = []
    expect(selectedOptions(state, single, 0)).toEqual(['S'])
  })

  it('answers no option for a page that holds none', () => {
    expect(selectedOptions(createControlAnswerState(), single, 3)).toEqual([])
    expect(selectedOptions(createControlAnswerState({ selections: { 0: ['S'] } }), undefined, 0)).toEqual(['S'])
  })
})

describe('typedWithOptions', () => {
  it('keeps the typed text beside the chosen options of a multiple choice', () => {
    expect(typedWithOptions({ question: 'Which?', multiSelect: true, options: [] })).toBe(true)
  })

  it('keeps single-choice options and typed text mutually exclusive', () => {
    const single = { question: 'Which?', options: [] }
    expect(typedWithOptions(single)).toBe(false)
    expect(typedWithOptions({ ...single, multiSelect: false })).toBe(false)
  })

  it('returns false for an absent question', () => {
    expect(typedWithOptions(undefined)).toBe(false)
  })
})

describe('cancelQuestionDecision', () => {
  it('cancels with the reason', () => {
    expect(decisionValue(cancelQuestionDecision('not now'), 'question')).toMatchObject({ cancelled: true, feedback: 'not now', answers: [] })
  })

  it('cancels with no reason', () => {
    expect(decisionValue(cancelQuestionDecision(), 'question')).toMatchObject({ cancelled: true, feedback: '' })
  })
})

describe('elicitationDecision', () => {
  it('accepts with the form as JSON, keeping zero, false and the empty string', () => {
    const value = decisionValue(elicitationDecision(MCP_ELICITATION_ACTION.Accept, { count: 0, enabled: false, text: '' }, 'session'), 'elicitation')
    expect(value.action).toBe(ElicitationAction.ACCEPT)
    expect(JSON.parse(value.contentJson)).toEqual({ count: 0, enabled: false, text: '' })
    expect(value.acceptChoiceKey).toBe('session')
  })

  it('accepts a form with no content as no content', () => {
    expect(decisionValue(elicitationDecision(MCP_ELICITATION_ACTION.Accept), 'elicitation')).toMatchObject({
      action: ElicitationAction.ACCEPT,
      contentJson: '',
      acceptChoiceKey: '',
    })
  })

  it.each([
    [MCP_ELICITATION_ACTION.Decline, ElicitationAction.DECLINE],
    [MCP_ELICITATION_ACTION.Cancel, ElicitationAction.CANCEL],
  ])('sends no form and no accept choice with %s', (action, wire) => {
    const value = decisionValue(elicitationDecision(action, { secret: 'unused' }, 'session'), 'elicitation')
    expect(value).toMatchObject({ action: wire, contentJson: '', acceptChoiceKey: '' })
    expect(JSON.stringify(value)).not.toContain('secret')
  })
})

describe('dialogDecision', () => {
  it.each([
    ['confirm', DialogAction.CONFIRM],
    ['refuse', DialogAction.REFUSE],
    ['cancel', DialogAction.CANCEL],
  ] as const)('sends %s with no text', (action, wire) => {
    expect(decisionValue(dialogDecision(action), 'dialog')).toMatchObject({ action: wire, value: '' })
  })

  it('sends the text of a submit, including an empty one', () => {
    expect(decisionValue(dialogDecision('submit', 'v2'), 'dialog')).toMatchObject({ action: DialogAction.SUBMIT, value: 'v2' })
    expect(decisionValue(dialogDecision('submit', ''), 'dialog')).toMatchObject({ action: DialogAction.SUBMIT, value: '' })
  })
})

describe('composerDecision', () => {
  function permission(...options: PermissionOption[]): ControlPrompt {
    return {
      kind: 'permission',
      permission: { options },
    }
  }
  const allowOnce = { optionId: 'a1', kind: 'allow_once' }
  const allowAlways = { optionId: 'a2', kind: 'allow_always' }
  const rejectOnce = { optionId: 'r1', kind: 'reject_once' }
  const rejectAlways = { optionId: 'r2', kind: 'reject_always' }

  it.each(['', '  \n'])('approves a permission once for a send of %j', (text) => {
    expect(decisionValue(composerDecision(permission(rejectOnce, allowAlways, allowOnce), text), 'permission')).toMatchObject({ optionId: 'a1', feedback: '' })
  })

  it('refuses a permission once with the typed text as the reason', () => {
    expect(decisionValue(composerDecision(permission(allowOnce, rejectAlways, rejectOnce), 'not that file'), 'permission')).toMatchObject({ optionId: 'r1', feedback: 'not that file' })
  })

  it('refuses with the remembered refusal when the prompt offers no one-time refusal', () => {
    expect(decisionValue(composerDecision(permission(allowOnce, rejectAlways), 'never'), 'permission')).toMatchObject({ optionId: 'r2', feedback: 'never' })
  })

  it('sends nothing when the prompt offers no option of the needed kind', () => {
    expect(composerDecision(permission(allowAlways, rejectOnce), '')).toBeUndefined()
    expect(composerDecision(permission(allowOnce, allowAlways), 'no')).toBeUndefined()
    expect(composerDecision(permission(), '')).toBeUndefined()
  })

  it('refuses a plan with the typed text, and with none', () => {
    const plan: ControlPrompt = { kind: 'plan', text: '1. Do it' }
    expect(decisionValue(composerDecision(plan, 'smaller steps'), 'plan')).toMatchObject({ approve: false, feedback: 'smaller steps' })
    expect(decisionValue(composerDecision(plan, ''), 'plan')).toMatchObject({ approve: false, feedback: '' })
  })

  it('refuses a permission or plan when text is empty and attachments are present', () => {
    const file = testAttachment({ filename: 'error.png', mimeType: 'image/png' })
    const permOnce = decisionValue(composerDecision(permission(allowOnce, rejectAlways, rejectOnce), '', [file]), 'permission')
    expect(permOnce.optionId).toBe('r1')
    expect(permOnce.feedback).toBe('')
    expect(permOnce.attachments).toHaveLength(1)
    expect(permOnce.attachments[0]?.filename).toBe('error.png')

    const permAlways = decisionValue(composerDecision(permission(allowOnce, rejectAlways), '   ', [file]), 'permission')
    expect(permAlways.optionId).toBe('r2')
    expect(permAlways.attachments).toHaveLength(1)

    const planDecision = decisionValue(composerDecision({ kind: 'plan', text: '1. Do it' }, '', [file]), 'plan')
    expect(planDecision.approve).toBe(false)
    expect(planDecision.feedback).toBe('')
    expect(planDecision.attachments).toHaveLength(1)
    expect(planDecision.attachments[0]?.filename).toBe('error.png')
  })

  it.each<ControlPrompt>([
    {
      kind: 'question',
      questions: [
        { question: 'Which?', options: [] },
      ],
    },
    {
      kind: 'elicitation',
      elicitation: { mode: 'form', message: 'Fill it' },
    },
    {
      kind: 'dialog',
      dialog: { variant: 'confirm', title: 'Sure?' },
    },
  ])('sends nothing for a $kind prompt', (prompt) => {
    expect(composerDecision(prompt, 'text')).toBeUndefined()
  })
})
