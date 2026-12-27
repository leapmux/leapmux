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
  trackAttachmentRead,
  validateAttachmentCountAndSize,
} from './attachments'

export const ATTACHMENT_SIZE_WARNING = `One message accepts at most ${formatBytes(MAX_TOTAL_ATTACHMENT_SIZE)} of text and attachments`
export const ATTACHMENT_COUNT_WARNING = `One message accepts at most ${MAX_ATTACHMENTS_PER_ITEM} attachments`

/** The user sends while a file is still being read. The send waits for a second press. */
export const ATTACHMENT_READ_PENDING_WARNING = 'LeapMux still reads an attached file. Send again when the file appears.'

/** Files from a file input, a paste, a drop, or a caller. */
export type AttachmentFiles = FileList | File[] | PendingAttachmentFile[]

/**
 * What an ingestion reads and writes. `capture` runs once, when the user adds the files, and
 * every other member gets that snapshot: the composer can show another draft before the read
 * ends, and the files still belong to the draft that they were added to.
 */
export interface AttachmentIngestionOptions<TSnap extends { key: string }> {
  /** The attachments that the draft of `snap` holds now. */
  attachments: (snap: TSnap) => readonly FileAttachment[]
  capture: () => TSnap
  /** Whether the host still accepts files for the draft of `snap`. */
  owns: (snap: TSnap) => boolean
  write: (next: FileAttachment[], snap: TSnap) => void
  capabilities: (snap: TSnap) => AttachmentCapabilities | undefined
  providerLabel: (snap: TSnap) => string
  /** UTF-8 bytes of the text that the same message or answer holds. */
  textBytes?: (snap: TSnap) => number
  /** Attachments of the other pages of the same answer. They share its count and size limits. */
  siblingAttachments?: (snap: TSnap) => readonly FileAttachment[]
}

/**
 * Shared sequential attachment ingestion for both live chat composers and
 * pre-launch draft forms: size/count pre-check, pasted-image naming,
 * capability validation, post-await commit re-validation, grouped warning
 * toasts, and DataTransfer drop extraction.
 *
 * Each call is a read in progress of its draft (`hasPendingAttachmentReads`) from the
 * event to the last file. A clear of the draft ends the read, and its files are dropped.
 */
export function createAttachmentIngestion<TSnap extends { key: string }>(opts: AttachmentIngestionOptions<TSnap>) {
  const getTextBytes = (snap: TSnap) => opts.textBytes?.(snap) ?? 0
  /** The files that count toward the limits of the message or answer now. */
  const currentTotals = (snap: TSnap) => {
    const files = [
      ...opts.attachments(snap),
      ...(opts.siblingAttachments?.(snap) ?? []),
    ]
    return { count: files.length, size: totalAttachmentSize(files) }
  }

  /** Runs one ingestion as a read in progress of the draft that the composer shows now. */
  const ingest = (run: (snap: TSnap, owned: () => boolean) => Promise<number>): Promise<number> => {
    const snap = opts.capture()
    if (!opts.owns(snap))
      return Promise.resolve(0)
    return trackAttachmentRead(snap.key, isLive => run(snap, () => isLive() && opts.owns(snap)))
  }

  const readFiles = async (
    files: AttachmentFiles,
    snap: TSnap,
    owned: () => boolean,
    options: { isPastedImage?: boolean | undefined, sizeLimitHit?: boolean },
  ): Promise<number> => {
    if (!owned())
      return 0
    const initialTextBytes = getTextBytes(snap)
    let totals = currentTotals(snap)

    const accepted: FileAttachment[] = []
    const rejectionReasons = new Map<string, number>()
    let sizeLimitHit = options.sizeLimitHit ?? false
    let countLimitHit = false

    // Read files in sequence to avoid a burst of I/O under the 10 MiB cap.
    for (const item of [...files]) {
      if (!owned())
        return 0
      const file = item instanceof File
        ? item
        : item.file
      const limitCheck = validateAttachmentCountAndSize(totals.count, totals.size, file.size, initialTextBytes)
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
        if (!owned())
          return 0
        const reason = `Could not read attachment "${filename ?? file.name}"`
        rejectionReasons.set(reason, (rejectionReasons.get(reason) ?? 0) + 1)
        continue
      }
      if (!owned())
        return 0
      const kind = attachment.kind ?? inferAttachmentDetails(attachment.filename, attachment.mimeType, attachment.data).kind
      const caps = opts.capabilities(snap)
      if (!isAttachmentSupported(kind, caps, attachment.mimeType)) {
        const reason = describeUnsupportedAttachment(kind, opts.providerLabel(snap), caps)
        rejectionReasons.set(reason, (rejectionReasons.get(reason) ?? 0) + 1)
        continue
      }
      accepted.push(attachment)
      totals.count++
      totals.size += file.size
    }

    if (!owned())
      return 0
    // Another selection or removal can finish while these files are read.
    // Commit against the current list and check aggregate count and size again.
    const latestTextBytes = getTextBytes(snap)
    totals = currentTotals(snap)
    const additions: FileAttachment[] = []
    for (const attachment of accepted) {
      const limitCheck = validateAttachmentCountAndSize(totals.count, totals.size, attachment.size, latestTextBytes)
      if (limitCheck === 'count') {
        countLimitHit = true
        break
      }
      if (limitCheck === 'size') {
        sizeLimitHit = true
        break
      }
      additions.push(attachment)
      totals.count++
      totals.size += attachment.size
    }
    if (additions.length > 0) {
      opts.write([
        ...opts.attachments(snap),
        ...additions,
      ], snap)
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

  // `files` can be a promise, for a clipboard that delivers its image later. `ingest`
  // captures the draft before that promise settles, so the image cannot reach another draft.
  const addFiles = (files: AttachmentFiles | Promise<AttachmentFiles>, isPastedImage?: boolean): Promise<number> =>
    ingest((snap, owned) => files instanceof Promise
      ? files.then(resolved => readFiles(resolved, snap, owned, { isPastedImage }))
      : readFiles(files, snap, owned, { isPastedImage }))

  const addDroppedDataTransfer = (dataTransfer: DataTransfer): Promise<number> => ingest(async (snap, owned) => {
    let collected: Awaited<ReturnType<typeof collectDroppedAttachmentFiles>>
    try {
      collected = await collectDroppedAttachmentFiles(dataTransfer, getTextBytes(snap) + currentTotals(snap).size)
    }
    catch {
      if (owned())
        showWarnToast('Could not read the dropped files')
      return 0
    }
    if (!owned())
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
    return readFiles(files, snap, owned, { sizeLimitHit })
  })

  return { addFiles, addDroppedDataTransfer }
}
