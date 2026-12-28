import { basename, extname } from './paths'

// Single source of truth for image extension → MIME-type mapping.
// `IMAGE_EXTENSIONS` is derived from these keys so adding a new image
// format here automatically updates `isImageExtension` too.
const IMAGE_MIME_BY_EXT: Record<string, string> = {
  png: 'image/png',
  jpg: 'image/jpeg',
  jpeg: 'image/jpeg',
  gif: 'image/gif',
  bmp: 'image/bmp',
  webp: 'image/webp',
  svg: 'image/svg+xml',
  ico: 'image/x-icon',
  avif: 'image/avif',
}

const IMAGE_EXTENSIONS = new Set(Object.keys(IMAGE_MIME_BY_EXT))

const MARKDOWN_EXTENSIONS = new Set([
  'md',
  'markdown',
  'mdx',
])

/**
 * Extensions that we treat as binary up front, without ever fetching a
 * byte. Used by `FileViewer` to skip the 256 KiB probe read for files
 * we already know we can't render inline (archives, executables, office
 * docs, PDFs, fonts, media, databases, disk images).
 *
 * Membership is a deny-list signal only — the cost of a false positive
 * is a single user click on "Show anyway" to render the bytes anyway.
 * Files with no extension or with an extension absent from this set
 * still fall through to the fetch+probe path where `isBinaryContent`
 * decides.
 */
const LIKELY_BINARY_EXTENSIONS = new Set([
  // Archives
  'zip',
  'tar',
  'gz',
  'tgz',
  '7z',
  'rar',
  'bz2',
  'xz',
  'zst',
  // Executables / objects
  'exe',
  'dll',
  'so',
  'dylib',
  'a',
  'o',
  'lib',
  'obj',
  'bin',
  'dat',
  'pak',
  // Office / PDF
  'pdf',
  'doc',
  'docx',
  'xls',
  'xlsx',
  'ppt',
  'pptx',
  'odt',
  'ods',
  'odp',
  // JVM / .NET
  'jar',
  'war',
  'class',
  'dex',
  // Media (non-image)
  'mp3',
  'mp4',
  'mkv',
  'avi',
  'mov',
  'wav',
  'flac',
  'ogg',
  'webm',
  'm4a',
  'aac',
  // Fonts
  'ttf',
  'otf',
  'woff',
  'woff2',
  'eot',
  // Databases
  'db',
  'sqlite',
  'sqlite3',
  // Disk images / firmware
  'iso',
  'img',
  'dmg',
])

// Ext-aware predicates: callers that have already extracted the
// extension (e.g. via a shared `createMemo(() => extname(path))`)
// avoid re-running `extname` once per helper. The path-based versions
// below are thin wrappers for callers that don't have a pre-extracted
// extension handy.

/** Image extension check against a pre-extracted extension. */
export function isImageExt(ext: string): boolean {
  return IMAGE_EXTENSIONS.has(ext)
}

/** Markdown extension check against a pre-extracted extension. */
export function isMarkdownExt(ext: string): boolean {
  return MARKDOWN_EXTENSIONS.has(ext)
}

/** SVG extension check against a pre-extracted extension. */
export function isSvgExt(ext: string): boolean {
  return ext === 'svg'
}

/** Binary-deny-list check against a pre-extracted extension. */
export function isLikelyBinaryExt(ext: string): boolean {
  return LIKELY_BINARY_EXTENSIONS.has(ext)
}

/**
 * MIME type for a pre-extracted extension that is one of
 * `IMAGE_EXTENSIONS`. Returns `application/octet-stream` for unknown
 * extensions so callers can hand the result straight to
 * `new Blob({ type })`.
 */
export function imageMimeFromExt(ext: string): string {
  return IMAGE_MIME_BY_EXT[ext] ?? 'application/octet-stream'
}

/** Check if a file path has an image extension. */
export function isImageExtension(path: string): boolean {
  return isImageExt(extname(path))
}

const IMAGE_HEADER_DECODER = new TextDecoder('latin1')

/** MIME type for an image path; see `imageMimeFromExt`. */
export function getImageMimeType(path: string): string {
  return imageMimeFromExt(extname(path))
}

export function imageDownloadName(mime: string, path?: string): string {
  const name = path && basename(path, 'win32')
  if (name && isImageExtension(name) && getImageMimeType(name) === mime && !/[:"<>*?|\p{Cc}\p{Cf}]/u.test(name))
    return name
  const extension = Object.keys(IMAGE_MIME_BY_EXT).find(ext => IMAGE_MIME_BY_EXT[ext] === mime)
  return `image.${extension ?? 'bin'}`
}

function isAvifFtypBox(bytes: Uint8Array, head: string): boolean {
  if (bytes.length < 12 || head.slice(4, 8) !== 'ftyp')
    return false
  const boxSize = (((bytes[0] ?? 0) << 24) | ((bytes[1] ?? 0) << 16) | ((bytes[2] ?? 0) << 8) | (bytes[3] ?? 0)) >>> 0
  if (boxSize !== 0 && boxSize < 12)
    return false
  const majorBrand = head.slice(8, 12)
  if (majorBrand === 'avif' || majorBrand === 'avis')
    return true
  // Bytes 12..15 are minor_version; compatible brands are 4-byte aligned from offset 16.
  const limit = Math.min(boxSize === 0
    ? head.length
    : boxSize, head.length)
  for (let offset = 16; offset + 4 <= limit; offset += 4) {
    const brand = head.slice(offset, offset + 4)
    if (brand === 'avif' || brand === 'avis')
      return true
  }
  return false
}

/** Recognize common raster image signatures from leading magic bytes, or undefined if unrecognized. */
export function sniffRasterImageMime(bytes: Uint8Array): string | undefined {
  if (bytes.length < 3)
    return undefined
  const head = IMAGE_HEADER_DECODER.decode(bytes.subarray(0, 64))
  if (bytes.length >= 4 && bytes[0] === 0x89 && head.slice(1, 4) === 'PNG')
    return 'image/png'
  if (bytes[0] === 0xFF && bytes[1] === 0xD8 && bytes[2] === 0xFF)
    return 'image/jpeg'
  if (bytes.length >= 6 && (head.startsWith('GIF87a') || head.startsWith('GIF89a')))
    return 'image/gif'
  if (bytes.length >= 12 && head.startsWith('RIFF') && head.slice(8, 12) === 'WEBP')
    return 'image/webp'
  if (isAvifFtypBox(bytes, head))
    return 'image/avif'
  return undefined
}

/**
 * Recognize common raster image signatures from the leading magic bytes,
 * falling back to `getImageMimeType(path)` for extension-identified formats
 * (such as SVG, ICO, and BMP) or short/empty buffers.
 */
export function sniffImageMime(path: string, bytes: Uint8Array): string {
  return sniffRasterImageMime(bytes) ?? getImageMimeType(path)
}

/** Check if a file path has a markdown extension. */
export function isMarkdownExtension(path: string): boolean {
  return isMarkdownExt(extname(path))
}

/** Check if a file path has an SVG extension. */
export function isSvgExtension(path: string): boolean {
  return isSvgExt(extname(path))
}

/**
 * Whether the path's extension is one we treat as binary up front, so
 * the FileViewer can skip the 256 KiB probe read. Returns false for
 * paths with no extension and for any extension not in the deny-list.
 */
export function isLikelyBinaryExtension(path: string): boolean {
  return isLikelyBinaryExt(extname(path))
}

/** Check if content appears to be binary (contains null bytes or high ratio of non-printable chars). */
export function isBinaryContent(bytes: Uint8Array): boolean {
  const checkLen = Math.min(bytes.length, 512)
  let nonPrintable = 0
  for (let i = 0; i < checkLen; i++) {
    const b = bytes[i]
    if (b === undefined)
      break
    if (b === 0)
      return true
    if (b < 7 || (b > 14 && b < 32 && b !== 27))
      nonPrintable++
  }
  return checkLen > 0 && nonPrintable / checkLen > 0.3
}

export type FileViewMode = 'text' | 'image' | 'binary' | 'markdown' | 'html'

export function isHtmlExt(ext: string): boolean {
  const normalized = ext.toLowerCase()
  return normalized === 'html' || normalized === 'htm'
}

/** Detect the appropriate view mode from a pre-extracted extension. */
export function detectFileViewModeFromExt(ext: string, content: Uint8Array): FileViewMode {
  if (isImageExt(ext))
    return 'image'
  if (isMarkdownExt(ext))
    return 'markdown'
  if (sniffRasterImageMime(content) !== undefined)
    return 'image'
  if (isBinaryContent(content))
    return 'binary'
  if (isHtmlExt(ext))
    return 'html'
  return 'text'
}

/** Detect the appropriate view mode for a file path. */
export function detectFileViewMode(path: string, content: Uint8Array): FileViewMode {
  return detectFileViewModeFromExt(extname(path), content)
}
