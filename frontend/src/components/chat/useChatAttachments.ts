import type { Accessor } from 'solid-js'
import type { AttachmentFiles } from './attachmentIngestion'
import type { FileAttachment } from './attachments'
import type { AttachmentCapabilities } from './providers/registry'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { createMemo } from 'solid-js'
import { createAttachmentIngestion } from './attachmentIngestion'
import {
  buildAcceptAttribute,
  getAttachments,
  setAttachments,
} from './attachments'
import { providerFor } from './providers/registry'

export interface UseChatAttachmentsOptions {
  /** The key of the draft that the composer shows now, or an empty string for none. */
  draftKey: Accessor<string>
  agentProvider: Accessor<AgentProvider>
  /** Display label for the current provider, used in attachment-rejection toasts. */
  providerLabel: Accessor<string>
  /** Optional capability override (e.g., any file type during eligible control requests). */
  capabilitiesOverride?: Accessor<AttachmentCapabilities | undefined>
  /** UTF-8 bytes of the text that the message or the answer of the shown draft holds. */
  textBytes?: () => number
  /** Attachments of the other pages of the answer that `draftKey` belongs to. They share its limits. */
  siblingAttachments?: (draftKey: string) => readonly FileAttachment[]
}

export interface UseChatAttachmentsResult {
  attachments: Accessor<FileAttachment[]>
  acceptAttribute: Accessor<string | undefined>
  /** Reads `files`, adds the valid ones to the draft that is shown at the call, and answers their number. */
  addFiles: (files: AttachmentFiles | Promise<AttachmentFiles>, isPastedImage?: boolean) => Promise<number>
  removeAttachment: (id: string) => void
  /** Walk a DataTransfer (drop event) and add valid files; surfaces oversize toast. */
  addDroppedDataTransfer: (dataTransfer: DataTransfer) => Promise<number>
}

/**
 * Manages the attachments of the draft that the composer shows: size/kind
 * validation against the provider's capabilities, and helpers for the drop and
 * paste pathways. The cache of `attachments.ts` holds the files of every draft,
 * so a read that ends after a draft switch still adds its files to the draft
 * that it started for.
 */
export function useChatAttachments(opts: UseChatAttachmentsOptions): UseChatAttachmentsResult {
  const attachments = createMemo(() => getAttachments(opts.draftKey()))

  const capabilities = createMemo(() =>
    opts.capabilitiesOverride?.() ?? providerFor(opts.agentProvider())?.configuration?.attachments,
  )
  const acceptAttribute = createMemo(() => buildAcceptAttribute(capabilities()))

  const { addFiles, addDroppedDataTransfer } = createAttachmentIngestion({
    attachments: draft => getAttachments(draft.key),
    // Everything that belongs to the shown draft now. The composer can show the draft of
    // another agent, with another provider and other text, before the read ends.
    capture: () => ({
      key: opts.draftKey(),
      capabilities: capabilities(),
      providerLabel: opts.providerLabel(),
      textBytes: opts.textBytes?.() ?? 0,
    }),
    owns: draft => draft.key !== '',
    write: (next, draft) => setAttachments(draft.key, next),
    capabilities: draft => draft.capabilities,
    providerLabel: draft => draft.providerLabel,
    textBytes: draft => draft.textBytes,
    siblingAttachments: draft => opts.siblingAttachments?.(draft.key) ?? [],
  })

  const removeAttachment = (id: string) => {
    const key = opts.draftKey()
    if (key)
      setAttachments(key, getAttachments(key).filter(attachment => attachment.id !== id))
  }

  return {
    attachments,
    acceptAttribute,
    addFiles,
    removeAttachment,
    addDroppedDataTransfer,
  }
}
