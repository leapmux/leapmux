import type { MessageInitShape } from '@bufbuild/protobuf'
import type { Accessor } from 'solid-js'
import type { FileAttachment, PendingAttachmentFile } from '~/components/chat/attachments'
import type { AttachmentCapabilities } from '~/components/chat/providers/registry'
import type { AgentProvider, AttachmentSchema } from '~/generated/proto/leapmux/v1/agent_pb'
import type { DraftAttachmentMeta } from '~/stores/draftTabs.store'
import { createEffect, createMemo, createSignal, on, onCleanup } from 'solid-js'
import {
  buildAcceptAttribute,
  clearAttachments,
  collectDroppedAttachmentFiles,
  describeUnsupportedAttachment,
  draftAttachmentKey,
  getAttachments,
  inferAttachmentDetails,
  isAttachmentSupported,
  MAX_ATTACHMENTS_PER_ITEM,
  MAX_TOTAL_ATTACHMENT_SIZE,
  nextPastedImageName,
  readFileAsAttachment,
  setAttachments as setAttachmentsCache,
  totalAttachmentSize,
  validateAttachmentCountAndSize,
} from '~/components/chat/attachments'
import { providerFor } from '~/components/chat/providers/registry'
import { agentProviderLabel } from '~/components/common/AgentProviderIcon'
import { showWarnToast } from '~/components/common/Toast'
import { formatBytes } from '~/lib/formatBytes'

const textEncoder = new TextEncoder()
const ATTACHMENT_SIZE_WARNING = `One message accepts at most ${formatBytes(MAX_TOTAL_ATTACHMENT_SIZE)} of text and attachments`
const ATTACHMENT_COUNT_WARNING = `One message accepts at most ${MAX_ATTACHMENTS_PER_ITEM} attachments`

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
  addFiles: (files: FileList | File[] | PendingAttachmentFile[], isPastedImage?: boolean) => Promise<number>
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

  const promptBytes = createMemo(() => textEncoder.encode(opts.prompt()).byteLength)

  const incompatibleAttachments = createMemo(() => {
    const caps = capabilities()
    return attachments().filter((att) => {
      const details = inferAttachmentDetails(att.filename, att.mimeType, att.data)
      return !isAttachmentSupported(details.kind, caps, details.mimeType)
    })
  })

  const payloadError = createMemo(() => {
    const list = attachments()
    if (list.length === 0)
      return undefined
    if (list.length > MAX_ATTACHMENTS_PER_ITEM)
      return ATTACHMENT_COUNT_WARNING
    if (promptBytes() + totalAttachmentSize(list) > MAX_TOTAL_ATTACHMENT_SIZE)
      return ATTACHMENT_SIZE_WARNING
    return undefined
  })

  const capture = () => ({
    id: opts.draftId(),
    key: draftAttachmentKey(opts.draftId()),
    lifetime,
    capabilities: capabilities(),
    providerLabel: providerLabel(),
  })

  const owns = (snap: ReturnType<typeof capture>) =>
    !disposed && snap.id !== '' && snap.lifetime === lifetime && snap.id === opts.draftId()

  const write = (next: FileAttachment[], snap: ReturnType<typeof capture>, user: boolean): boolean => {
    if (!owns(snap))
      return false
    setAttachmentsCache(snap.key, next)
    setAttachments(next)
    opts.onMetadataChange(toMeta(next), user)
    return true
  }

  const readFiles = async (
    files: FileList | File[] | PendingAttachmentFile[],
    snap: ReturnType<typeof capture>,
    options: { isPastedImage?: boolean | undefined, sizeLimitHit?: boolean },
  ): Promise<number> => {
    if (!owns(snap))
      return 0
    const textBytes = promptBytes()
    let currentSize = totalAttachmentSize(attachments())
    let currentCount = attachments().length
    const accepted: FileAttachment[] = []
    const rejectionReasons = new Map<string, number>()
    let sizeLimitHit = options.sizeLimitHit ?? false
    let countLimitHit = false

    for (const item of [...files]) {
      if (!owns(snap))
        return 0
      const file = item instanceof File
        ? item
        : item.file
      const limitCheck = validateAttachmentCountAndSize(currentCount, currentSize, file.size, textBytes)
      if (limitCheck === 'count') {
        countLimitHit = true
        break
      }
      if (limitCheck === 'size') {
        sizeLimitHit = true
        break
      }
      const filename = options.isPastedImage
        ? `${nextPastedImageName(snap.key)}.${file.type.split('/')[1] || 'png'}`
        : (item instanceof File
            ? undefined
            : item.filename)
      let attachment: FileAttachment
      try {
        attachment = await readFileAsAttachment(file, filename)
      }
      catch {
        if (!owns(snap))
          return 0
        const reason = `Could not read attachment "${filename ?? file.name}"`
        rejectionReasons.set(reason, (rejectionReasons.get(reason) ?? 0) + 1)
        continue
      }
      if (!owns(snap))
        return 0
      const details = inferAttachmentDetails(attachment.filename, attachment.mimeType, attachment.data)
      if (!isAttachmentSupported(details.kind, snap.capabilities, details.mimeType)) {
        const reason = describeUnsupportedAttachment(details.kind, snap.providerLabel, snap.capabilities)
        rejectionReasons.set(reason, (rejectionReasons.get(reason) ?? 0) + 1)
        continue
      }
      accepted.push(attachment)
      currentCount++
      currentSize += file.size
    }

    if (!owns(snap))
      return 0
    const current = attachments()
    const latestTextBytes = promptBytes()
    currentCount = current.length
    currentSize = totalAttachmentSize(current)
    const additions: FileAttachment[] = []
    for (const attachment of accepted) {
      const limitCheck = validateAttachmentCountAndSize(currentCount, currentSize, attachment.size, latestTextBytes)
      if (limitCheck === 'count') {
        countLimitHit = true
        break
      }
      if (limitCheck === 'size') {
        sizeLimitHit = true
        break
      }
      additions.push(attachment)
      currentCount++
      currentSize += attachment.size
    }
    if (additions.length > 0 && !write([
      ...current,
      ...additions,
    ], snap, true)) {
      return 0
    }

    for (const [reason, count] of rejectionReasons) {
      showWarnToast(count === 1
        ? reason
        : `${reason} (${count} files)`)
    }
    if (countLimitHit)
      showWarnToast(ATTACHMENT_COUNT_WARNING)
    if (sizeLimitHit)
      showWarnToast(ATTACHMENT_SIZE_WARNING)

    return additions.length
  }

  const addFiles = (files: FileList | File[] | PendingAttachmentFile[], isPastedImage?: boolean) =>
    readFiles(files, capture(), { isPastedImage })

  const addDroppedDataTransfer = async (dataTransfer: DataTransfer): Promise<number> => {
    const snap = capture()
    if (!owns(snap))
      return 0
    let collected: Awaited<ReturnType<typeof collectDroppedAttachmentFiles>>
    try {
      collected = await collectDroppedAttachmentFiles(dataTransfer, promptBytes() + totalAttachmentSize(attachments()))
    }
    catch {
      if (owns(snap))
        showWarnToast('Could not read the dropped files')
      return 0
    }
    if (!owns(snap))
      return 0
    const { files, sizeLimitHit, failures } = collected
    if (failures.length > 0) {
      const paths = failures.flatMap(f => (f.path === undefined
        ? []
        : [f.path]))
      showWarnToast(`Could not read the dropped files${paths.length > 0
        ? `: ${paths.join(', ')}`
        : ''}`)
    }
    return readFiles(files, snap, { sizeLimitHit })
  }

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

  const toProtoAttachments = (): MessageInitShape<typeof AttachmentSchema>[] =>
    attachments().map(att => ({
      filename: att.filename,
      mimeType: att.mimeType,
      data: att.data,
    }))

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
    toProtoAttachments,
  }
}
