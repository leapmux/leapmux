import { vi } from 'vitest'

export interface CapturedAnchorClick {
  href: string
  download: string
  rel: string
}

export interface BlobDownloadSpy {
  blobs: Blob[]
  clicked: CapturedAnchorClick[]
  createObjectURL: ReturnType<typeof vi.spyOn>
  revokeObjectURL: ReturnType<typeof vi.spyOn>
  anchorClick: ReturnType<typeof vi.spyOn>
}

/**
 * Spy on `URL.createObjectURL`, `URL.revokeObjectURL`, and
 * `HTMLAnchorElement.prototype.click` to capture Blob downloads in Vitest tests.
 * Call `vi.restoreAllMocks()` in `afterEach` to clean up.
 */
export function spyOnBlobDownloads(urlPrefix = 'blob:download-test-'): BlobDownloadSpy {
  const blobs: Blob[] = []
  const clicked: CapturedAnchorClick[] = []
  const createObjectURL = vi.spyOn(URL, 'createObjectURL').mockImplementation((blob) => {
    blobs.push(blob as Blob)
    return `${urlPrefix}${blobs.length}`
  })
  const revokeObjectURL = vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
  const anchorClick = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
    clicked.push({
      href: this.href,
      download: this.download,
      rel: this.rel,
    })
  })
  return {
    blobs,
    clicked,
    createObjectURL,
    revokeObjectURL,
    anchorClick,
  }
}
