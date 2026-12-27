import type { AnswerAttachment } from './controlAttachmentBlock'

export type ControlResponseSummary
  = | { kind: 'label', text: string }
    /** The reason of a refusal. `message` is empty when the user attached files and typed nothing. */
    | { kind: 'feedback', message: string, attachments: AnswerAttachment[] }
