import type { MessageInitShape } from '@bufbuild/protobuf'
import type { Accessor } from 'solid-js'
import type { AttachmentFiles } from '~/components/chat/attachmentIngestion'
import type { FileAttachment } from '~/components/chat/attachments'
import type { AttachmentCapabilities } from '~/components/chat/providers/registry'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { AttachmentSchema } from '~/generated/proto/leapmux/v1/common_pb'
import type { DraftAttachmentMeta } from '~/stores/draftTabs.store'
import { createEffect, createMemo, on } from 'solid-js'
import {
  ATTACHMENT_COUNT_WARNING,
  ATTACHMENT_SIZE_WARNING,
  createAttachmentIngestion,
} from '~/components/chat/attachmentIngestion'
import {
  buildAcceptAttribute,
  clearAttachments,
  draftAttachmentKey,
  getAttachments,
  hasPendingAttachmentReads,
  inferAttachmentDetails,
  isAttachmentSupported,
  MAX_ATTACHMENTS_PER_ITEM,
  MAX_TOTAL_ATTACHMENT_SIZE,
  setAttachments,
  toProtoAttachments,
  totalAttachmentSize,
} from '~/components/chat/attachments'
import { providerFor } from '~/components/chat/providers/registry'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'

const textEncoder = new TextEncoder()

export interface UseDraftAttachmentsOptions {
  draftId: Accessor<string>
  provider: Accessor<AgentProvider | undefined>
  prompt: Accessor<string>
  onMetadataChange: (meta: DraftAttachmentMeta[], user: boolean) => void
}

export interface UseDraftAttachmentsResult {
  attachments: Accessor<FileAttachment[]>
  capabilities: Accessor<AttachmentCapabilities | undefined>
  acceptAttribute: Accessor<string | undefined>
  incompatibleAttachments: Accessor<FileAttachment[]>
  payloadError: Accessor<string | undefined>
  addFiles: (files: AttachmentFiles | Promise<AttachmentFiles>, isPastedImage?: boolean) => Promise<number>
  addDroppedDataTransfer: (dataTransfer: DataTransfer) => Promise<number>
  removeAttachment: (id: string) => void
  removeUnsupported: () => void
  clear: (user?: boolean) => void
  toProtoAttachments: () => MessageInitShape<typeof AttachmentSchema>[]
}

function toMeta(list: readonly FileAttachment[]): DraftAttachmentMeta[] {
  return list.map(({ id, filename, mimeType, size }) => ({ id, filename, mimeType, size }))
}

export function useDraftAttachments(opts: UseDraftAttachmentsOptions): UseDraftAttachmentsResult {
  const draftKey = createMemo(() => draftAttachmentKey(opts.draftId()))
  const attachments = createMemo(() => getAttachments(draftKey()))

  // A stored draft keeps the metadata of its files, but not their bytes. After a reload,
  // this report removes the metadata of the files that are gone.
  createEffect(on(draftKey, () => opts.onMetadataChange(toMeta(attachments()), false)))

  const capabilities = createMemo(() => {
    const p = opts.provider()
    return p === undefined
      ? undefined
      : providerFor(p)?.configuration?.attachments
  })
  const acceptAttribute = createMemo(() => buildAcceptAttribute(capabilities()))

  const providerLabel = () => {
    const p = opts.provider()
    return p === undefined
      ? 'This agent'
      : agentProviderLabel(p)
  }

  const getPromptBytes = () => textEncoder.encode(opts.prompt()).byteLength

  const incompatibleAttachments = createMemo(() => {
    const caps = capabilities()
    return attachments().filter((att) => {
      const kind = att.kind ?? inferAttachmentDetails(att.filename, att.mimeType, att.data).kind
      return !isAttachmentSupported(kind, caps, att.mimeType)
    })
  })

  const payloadError = createMemo(() => {
    // The agent would start without the file.
    if (hasPendingAttachmentReads(draftKey()))
      return 'LeapMux still reads an attached file.'
    const list = attachments()
    if (list.length === 0)
      return undefined
    if (list.length > MAX_ATTACHMENTS_PER_ITEM)
      return ATTACHMENT_COUNT_WARNING
    if (getPromptBytes() + totalAttachmentSize(list) > MAX_TOTAL_ATTACHMENT_SIZE)
      return ATTACHMENT_SIZE_WARNING
    return undefined
  })

  const write = (next: FileAttachment[], key = draftKey()) => {
    setAttachments(key, next)
    // The effect above reports the metadata of a draft that is not shown when the launcher
    // shows it again.
    if (key === draftKey())
      opts.onMetadataChange(toMeta(next), true)
  }

  const { addFiles, addDroppedDataTransfer } = createAttachmentIngestion({
    attachments: draft => getAttachments(draft.key),
    // The user can leave the launcher before a read ends. The file still belongs to the draft.
    capture: () => ({ key: draftKey() }),
    owns: () => opts.draftId() !== '',
    write: (next, draft) => write(next, draft.key),
    capabilities: () => capabilities(),
    providerLabel: () => providerLabel(),
    textBytes: getPromptBytes,
  })

  const removeAttachment = (id: string) => {
    write(attachments().filter(a => a.id !== id))
  }

  const removeUnsupported = () => {
    const unsupportedIds = new Set(incompatibleAttachments().map(a => a.id))
    if (unsupportedIds.size === 0)
      return
    write(attachments().filter(a => !unsupportedIds.has(a.id)))
  }

  const clear = (user = false) => {
    clearAttachments(draftKey())
    opts.onMetadataChange([], user)
  }

  return {
    attachments,
    capabilities,
    acceptAttribute,
    incompatibleAttachments,
    payloadError,
    addFiles,
    addDroppedDataTransfer,
    removeAttachment,
    removeUnsupported,
    clear,
    toProtoAttachments: () => toProtoAttachments(attachments()),
  }
}
