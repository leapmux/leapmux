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
  /** Optional capability override (e.g., any file type during eligible control requests). */
  capabilitiesOverride?: Accessor<AttachmentCapabilities | undefined>
  /** Count of attachments on sibling buckets sharing the per-item limit. */
  extraCount?: () => number
  /** Byte size of attachments on sibling buckets sharing the per-item limit. */
  extraBytes?: () => number
}

export interface UseChatAttachmentsResult {
  attachments: Accessor<FileAttachment[]>
  activeDraftKey: Accessor<string>
  capabilities: Accessor<AttachmentCapabilities | undefined>
  acceptAttribute: Accessor<string | undefined>
  invalidateReads: () => void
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
  const attachments = createMemo(() => {
    const id = opts.agentId()
    return id ? getAttachments(id) : []
  })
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

  // Each mutation updates the reactive cache directly. A draft switch only
  // invalidates in-flight reads and moves `activeDraftKey`.
  createEffect(on(opts.agentId, (agentId, previousAgentId) => {
    if (agentId === previousAgentId)
      return
    invalidateReads()
    setActiveDraftKey(agentId)
  }))

  const capabilities = createMemo(() =>
    opts.capabilitiesOverride?.() ?? providerFor(opts.agentProvider())?.configuration?.attachments,
  )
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
    return true
  }

  const { addFiles, addDroppedDataTransfer } = createAttachmentIngestion({
    attachments,
    capture: captureDraft,
    owns: ownsDraft,
    write: writeAttachments,
    capabilities: draft => draft.capabilities,
    providerLabel: draft => draft.providerLabel,
    ...(opts.extraCount !== undefined
      ? { extraCount: opts.extraCount }
      : {}),
    ...(opts.extraBytes !== undefined
      ? { extraBytes: opts.extraBytes }
      : {}),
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
    invalidateReads,
    addFiles,
    removeAttachment,
    clearAllAttachments,
    replaceAttachments,
    handleFileInputChange,
    addDroppedDataTransfer,
  }
}
