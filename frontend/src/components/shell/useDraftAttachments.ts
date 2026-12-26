import type { MessageInitShape } from '@bufbuild/protobuf'
import type { Accessor } from 'solid-js'
import type { AttachmentFiles } from '~/components/chat/attachmentIngestion'
import type { FileAttachment } from '~/components/chat/attachments'
import type { AttachmentCapabilities } from '~/components/chat/providers/registry'
import type { AgentProvider } from '~/generated/proto/leapmux/v1/agent_pb'
import type { AttachmentSchema } from '~/generated/proto/leapmux/v1/common_pb'
import type { DraftAttachmentMeta } from '~/stores/draftTabs.store'
import { createEffect, createMemo, createSignal, on, onCleanup, untrack } from 'solid-js'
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
  setAttachments as setAttachmentsCache,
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
  metadata?: Accessor<readonly DraftAttachmentMeta[]> | undefined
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
  const [attachments, setAttachments] = createSignal<FileAttachment[]>([])
  let lifetime = {}
  let disposed = false

  const invalidate = () => {
    lifetime = {}
  }
  onCleanup(() => {
    disposed = true
    invalidate()
  })

  createEffect(on(opts.draftId, (id) => {
    invalidate()
    const cached = id
      ? getAttachments(draftAttachmentKey(id))
      : []
    setAttachments(cached)
    opts.onMetadataChange(toMeta(cached), false)
  }))

  createEffect(on(() => opts.metadata?.(), (meta) => {
    if (!meta)
      return
    const id = untrack(opts.draftId)
    if (!id)
      return
    const current = untrack(attachments)
    if (meta.length === current.length && meta.every((item, i) => item.id === current[i]?.id))
      return
    setAttachments(getAttachments(draftAttachmentKey(id)))
  }, { defer: true }))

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
    if (hasPendingAttachmentReads(draftAttachmentKey(opts.draftId())))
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

  const capture = () => ({
    id: opts.draftId(),
    key: draftAttachmentKey(opts.draftId()),
    lifetime,
  })

  const owns = (snap: ReturnType<typeof capture>) =>
    !disposed && snap.id !== '' && snap.lifetime === lifetime && snap.id === opts.draftId()

  const write = (next: FileAttachment[], snap: ReturnType<typeof capture>, user: boolean) => {
    if (!owns(snap))
      return
    setAttachmentsCache(snap.key, next)
    setAttachments(next)
    opts.onMetadataChange(toMeta(next), user)
  }

  const { addFiles, addDroppedDataTransfer } = createAttachmentIngestion({
    attachments,
    capture,
    owns,
    write: (next, snap) => write(next, snap, true),
    capabilities: () => capabilities(),
    providerLabel: () => providerLabel(),
    textBytes: getPromptBytes,
  })

  const removeAttachment = (id: string) => {
    const updated = attachments().filter(a => a.id !== id)
    write(updated, capture(), true)
  }

  const removeUnsupported = () => {
    const unsupportedIds = new Set(incompatibleAttachments().map(a => a.id))
    if (unsupportedIds.size === 0)
      return
    const updated = attachments().filter(a => !unsupportedIds.has(a.id))
    write(updated, capture(), true)
  }

  const clear = (user = false) => {
    if (disposed)
      return
    invalidate()
    const id = opts.draftId()
    if (id)
      clearAttachments(draftAttachmentKey(id))
    setAttachments([])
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
