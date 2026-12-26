import type { Accessor } from 'solid-js'
import type { FileAttachment, PendingAttachmentFile } from './attachments'
import type { AttachmentCapabilities } from './providers/registry'
import { showWarnToast } from '~/components/common/Toast'
import { formatBytes } from '~/lib/formatBytes'
import {
  collectDroppedAttachmentFiles,
  describeUnsupportedAttachment,
  inferAttachmentDetails,
  isAttachmentSupported,
  MAX_ATTACHMENTS_PER_ITEM,
  MAX_TOTAL_ATTACHMENT_SIZE,
  nextPastedImageName,
  readFileAsAttachment,
  totalAttachmentSize,
  validateAttachmentCountAndSize,
} from './attachments'

export const ATTACHMENT_SIZE_WARNING = `One message accepts at most ${formatBytes(MAX_TOTAL_ATTACHMENT_SIZE)} of text and attachments`
export const ATTACHMENT_COUNT_WARNING = `One message accepts at most ${MAX_ATTACHMENTS_PER_ITEM} attachments`

export interface AttachmentIngestionOptions<TSnap extends { key: string }> {
  attachments: Accessor<FileAttachment[]>
  capture: () => TSnap
  owns: (snap: TSnap) => boolean
  write: (next: FileAttachment[], snap: TSnap) => boolean
  capabilities: (snap: TSnap) => AttachmentCapabilities | undefined
  providerLabel: (snap: TSnap) => string
  textBytes?: () => number
  /** Count of attachments stored on sibling buckets that share the same per-item limit. */
  extraCount?: () => number
  /** Byte size of attachments stored on sibling buckets that share the same per-item limit. */
  extraBytes?: () => number
}

/**
 * Shared sequential attachment ingestion for both live chat composers and
 * pre-launch draft forms: size/count pre-check, pasted-image naming,
 * capability validation, post-await commit re-validation, grouped warning
 * toasts, and DataTransfer drop extraction.
 */
export function createAttachmentIngestion<TSnap extends { key: string }>(opts: AttachmentIngestionOptions<TSnap>) {
  const getTextBytes = () => opts.textBytes?.() ?? 0
  const getExtraCount = () => opts.extraCount?.() ?? 0
  const getExtraBytes = () => opts.extraBytes?.() ?? 0

  const readFiles = async (
    files: FileList | File[] | PendingAttachmentFile[],
    snap: TSnap,
    options: { isPastedImage?: boolean | undefined, sizeLimitHit?: boolean },
  ): Promise<number> => {
    if (!opts.owns(snap))
      return 0
    const initialTextBytes = getTextBytes()
    let currentSize = totalAttachmentSize(opts.attachments()) + getExtraBytes()
    let currentCount = opts.attachments().length + getExtraCount()

    const accepted: FileAttachment[] = []
    const rejectionReasons = new Map<string, number>()
    let sizeLimitHit = options.sizeLimitHit ?? false
    let countLimitHit = false

    // Read files in sequence to avoid a burst of I/O under the 10 MiB cap.
    for (const item of [...files]) {
      if (!opts.owns(snap))
        return 0
      const file = item instanceof File
        ? item
        : item.file
      const limitCheck = validateAttachmentCountAndSize(currentCount, currentSize, file.size, initialTextBytes)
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
        if (!opts.owns(snap))
          return 0
        const reason = `Could not read attachment "${filename ?? file.name}"`
        rejectionReasons.set(reason, (rejectionReasons.get(reason) ?? 0) + 1)
        continue
      }
      if (!opts.owns(snap))
        return 0
      const kind = attachment.kind ?? inferAttachmentDetails(attachment.filename, attachment.mimeType, attachment.data).kind
      const caps = opts.capabilities(snap)
      if (!isAttachmentSupported(kind, caps, attachment.mimeType)) {
        const reason = describeUnsupportedAttachment(kind, opts.providerLabel(snap), caps)
        rejectionReasons.set(reason, (rejectionReasons.get(reason) ?? 0) + 1)
        continue
      }
      accepted.push(attachment)
      currentCount++
      currentSize += file.size
    }

    if (!opts.owns(snap))
      return 0
    // Another selection or removal can finish while these files are read.
    // Commit against the current list and check aggregate count and size again.
    const currentAttachments = opts.attachments()
    const latestTextBytes = getTextBytes()
    currentCount = currentAttachments.length + getExtraCount()
    currentSize = totalAttachmentSize(currentAttachments) + getExtraBytes()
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
    if (additions.length > 0 && !opts.write([
      ...currentAttachments,
      ...additions,
    ], snap)) {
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
    readFiles(files, opts.capture(), { isPastedImage })

  const addDroppedDataTransfer = async (dataTransfer: DataTransfer): Promise<number> => {
    const snap = opts.capture()
    if (!opts.owns(snap))
      return 0
    let collected: Awaited<ReturnType<typeof collectDroppedAttachmentFiles>>
    try {
      collected = await collectDroppedAttachmentFiles(dataTransfer, getTextBytes() + getExtraBytes() + totalAttachmentSize(opts.attachments()))
    }
    catch {
      if (opts.owns(snap))
        showWarnToast('Could not read the dropped files')
      return 0
    }
    if (!opts.owns(snap))
      return 0
    const { files, sizeLimitHit, failures } = collected
    if (failures.length > 0) {
      const paths = failures.flatMap(failure => (failure.path === undefined
        ? []
        : [failure.path]))
      showWarnToast(`Could not read the dropped files${paths.length > 0
        ? `: ${paths.join(', ')}`
        : ''}`)
    }
    return readFiles(files, snap, { sizeLimitHit })
  }

  return { addFiles, addDroppedDataTransfer }
}
