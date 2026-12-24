import type { Accessor } from 'solid-js'
import type { FileAttachment, PendingAttachmentFile } from './attachments'
import type { AttachmentCapabilities } from './providers/registry'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import { createEffect, createMemo, createSignal, on, onCleanup } from 'solid-js'
import { createAttachmentIngestion } from './attachmentIngestion'
import {
  buildAcceptAttribute,
  clearAttachments,
  getAttachments,
  setAttachments as setAttachmentsCache,
} from './attachments'
import { providerFor } from './providers/registry'

export interface UseChatAttachmentsOptions {
  agentId: Accessor<string>
  agentProvider: Accessor<AgentProvider>
  /** Display label for the current provider, used in attachment-rejection toasts. */
  providerLabel: Accessor<string>
}

export interface UseChatAttachmentsResult {
  attachments: Accessor<FileAttachment[]>
  activeDraftKey: Accessor<string>
  capabilities: Accessor<AttachmentCapabilities | undefined>
  acceptAttribute: Accessor<string | undefined>
  addFiles: (files: FileList | File[] | PendingAttachmentFile[], isPastedImage?: boolean) => Promise<number>
  removeAttachment: (id: string) => void
  clearAllAttachments: () => void
  replaceAttachments: (attachments: FileAttachment[]) => void
  /** Read files from a file input and add them. Pass the input element to also reset its value afterwards. */
  handleFileInputChange: (input: HTMLInputElement | undefined) => void
  /** Walk a DataTransfer (drop event) and add valid files; surfaces oversize toast. */
  addDroppedDataTransfer: (dataTransfer: DataTransfer) => Promise<number>
}

/**
 * Manages chat-message attachments for a single agent: per-agent storage cache,
 * size/kind validation against the provider's capabilities, and helpers for
 * file-input/drop/paste pathways.
 */
export function useChatAttachments(opts: UseChatAttachmentsOptions): UseChatAttachmentsResult {
  const [attachments, setAttachments] = createSignal<FileAttachment[]>([])
  const [activeDraftKey, setActiveDraftKey] = createSignal('')
  let draftLifetime = {}
  let disposed = false

  const invalidateReads = () => {
    draftLifetime = {}
  }
  onCleanup(() => {
    disposed = true
    invalidateReads()
  })

  // Each mutation updates the cache. A draft switch only loads its next owner.
  createEffect(on(opts.agentId, (agentId, previousAgentId) => {
    if (agentId === previousAgentId)
      return
    invalidateReads()
    setAttachments(agentId
      ? getAttachments(agentId)
      : [])
    setActiveDraftKey(agentId)
  }))

  const capabilities = createMemo(() => providerFor(opts.agentProvider())?.configuration?.attachments)
  const acceptAttribute = createMemo(() => buildAcceptAttribute(capabilities()))

  const captureDraft = () => ({
    key: opts.agentId(),
    provider: opts.agentProvider(),
    lifetime: draftLifetime,
    capabilities: capabilities(),
    providerLabel: opts.providerLabel(),
  })
  const ownsDraft = (draft: ReturnType<typeof captureDraft>) => !disposed && draft.key !== ''
    && draft.lifetime === draftLifetime && draft.key === opts.agentId() && draft.provider === opts.agentProvider()

  const writeAttachments = (next: FileAttachment[], draft: ReturnType<typeof captureDraft>): boolean => {
    if (!ownsDraft(draft))
      return false
    setAttachmentsCache(draft.key, next)
    setAttachments(next)
    return true
  }

  const { addFiles, addDroppedDataTransfer } = createAttachmentIngestion({
    attachments,
    capture: captureDraft,
    owns: ownsDraft,
    write: writeAttachments,
    capabilities: draft => draft.capabilities,
    providerLabel: draft => draft.providerLabel,
  })

  const removeAttachment = (id: string) => {
    const updated = attachments().filter(a => a.id !== id)
    writeAttachments(updated, captureDraft())
  }

  const clearAllAttachments = () => {
    if (disposed)
      return
    invalidateReads()
    const id = opts.agentId()
    if (id)
      clearAttachments(id)
    setAttachments([])
  }

  const replaceAttachments = (next: FileAttachment[]) => {
    invalidateReads()
    writeAttachments(next, captureDraft())
  }

  const handleFileInputChange = (input: HTMLInputElement | undefined) => {
    if (input?.files?.length) {
      void addFiles(input.files)
      input.value = ''
    }
  }

  return {
    attachments,
    activeDraftKey,
    capabilities,
    acceptAttribute,
    addFiles,
    removeAttachment,
    clearAllAttachments,
    replaceAttachments,
    handleFileInputChange,
    addDroppedDataTransfer,
  }
}
