import type { NumberedFileLine, ReadFileResult } from '../../../model/readFileResult'
import type { ReadRequest } from '../../../model/tools/read'
import type { AntigravityStep } from './toolCommon'
import type { ImageResultSource } from '~/lib/imageBlocks'
import { parseImageBlock, withFallbackFilePath } from '~/lib/imageBlocks'
import { isObject, pickObject, pickString } from '~/lib/jsonPick'
import { fileUriToPath } from '~/lib/paths'
import { antigravityGenericResult } from './toolCommon'

const FILE_READ_HEADER = /^(?:Created At: [^\r\n]+\r?\n)?(?:Completed At: [^\r\n]+\r?\n)?Showing lines \d+-\d+ of \d+(?:\r?\n|$)/
const BINARY_IMAGE_NOTICE = /^(?:Created At: [^\r\n]+\r?\n)?(?:Completed At: [^\r\n]+\r?\n)?Showing binary file of type (image\/[a-z0-9.+-]+)(?: \([^)\r\n]*\))?[\r\n]*$/i
const TEMP_MEDIA_SEGMENT = /(?:^|[\\/])\.tempmediaStorage(?:[\\/]|$)/

function binaryImageNoticeMime(text: string): string | undefined {
  const match = BINARY_IMAGE_NOTICE.exec(text.trim())
  return match?.[1]?.toLowerCase()
}

export function isAntigravityBinaryImageNotice(text: string): boolean {
  return binaryImageNoticeMime(text) !== undefined
}

function uriToPath(uri: string): string {
  return uri
    ? (fileUriToPath(uri) ?? uri)
    : ''
}

function pickMediaURI(entry: Record<string, unknown> | null | undefined): string {
  const rawUri = pickString(entry, 'uri')
  const sourceUri = pickString(entry, 'sourceUri') || pickString(entry, 'source_uri')
  if (rawUri && !TEMP_MEDIA_SEGMENT.test(uriToPath(rawUri)))
    return rawUri
  return sourceUri || rawUri
}

function resolveMediaPath(uri: string, fallbackPath: string, preferFallbackOnTemp: boolean): string {
  const resolvedUri = uriToPath(uri)
  if (!resolvedUri)
    return fallbackPath
  if (preferFallbackOnTemp && fallbackPath && TEMP_MEDIA_SEGMENT.test(resolvedUri))
    return fallbackPath
  return resolvedUri
}

function mediaEntryToImage(
  entry: Record<string, unknown>,
  fallbackPath: string,
  preferFallbackOnTemp: boolean,
): ImageResultSource | null {
  const mimeType = (pickString(entry, 'mimeType') || pickString(entry, 'mime_type')).toLowerCase()
  const isImageMime = mimeType.startsWith('image/')
  const data = pickString(entry, 'base64Data')
    || pickString(entry, 'base64_data')
    || pickString(entry, 'inlineData')
    || pickString(entry, 'inline_data')
  if (mimeType && !isImageMime)
    return null
  const uri = pickString(entry, 'uri')
  const sourcePath = uriToPath(pickString(entry, 'sourceUri') || pickString(entry, 'source_uri'))
  const effectiveFallback = (fallbackPath && (!preferFallbackOnTemp || !TEMP_MEDIA_SEGMENT.test(fallbackPath)))
    ? fallbackPath
    : (sourcePath || fallbackPath)
  const filePath = resolveMediaPath(uri, effectiveFallback, preferFallbackOnTemp)
  if (data) {
    const image = parseImageBlock({
      type: 'image',
      data,
      ...(mimeType
        ? { mimeType }
        : {}),
    })
    return image
      ? withFallbackFilePath(image, filePath)
      : null
  }
  if (!isImageMime || !filePath)
    return null
  return { filePath, mimeType }
}

function genericMediaEntries(step: AntigravityStep): Record<string, unknown>[] {
  const generic = pickObject(step.raw, 'generic')
  const result = pickObject(generic, 'result')
  const candidates = [
    result?.media,
    generic?.media,
    step.raw.media,
    result?.images,
    generic?.images,
  ]
  for (const candidate of candidates) {
    if (Array.isArray(candidate) && candidate.length > 0)
      return candidate.filter(isObject)
  }
  return []
}

export function antigravityReadRequest(step: AntigravityStep): ReadRequest {
  const view = pickObject(step.raw, 'viewFile')
  const binaryURI = pickMediaURI(pickObject(view, 'binaryData')) || pickMediaURI(pickObject(view, 'mediaData'))
  const uri = pickString(view, 'absolutePathUri') || binaryURI
  return { path: pickString(step.args, 'Path') || fileUriToPath(uri) || uri }
}

export function antigravityReadResult(step: AntigravityStep): ReadFileResult {
  const content = pickString(pickObject(step.raw, 'viewFile'), 'content')
  const body = content.replace(FILE_READ_HEADER, '')
  if (!body)
    return { lines: [], fallbackContent: '' }
  const lines: NumberedFileLine[] = []
  for (const line of body.split(/\r?\n/)) {
    const match = /^(\d+): ?(.*)$/.exec(line)
    if (!match?.[1])
      return { lines: null, fallbackContent: body }
    lines.push({
      num: Number(match[1]),
      text: match[2] ?? '',
    })
  }
  return { lines, fallbackContent: body }
}

export function antigravityReadImages(step: AntigravityStep): ImageResultSource[] {
  const requestPath = antigravityReadRequest(step).path
  const view = pickObject(step.raw, 'viewFile')
  const binary = pickObject(view, 'binaryData')
  const media = pickObject(view, 'mediaData')
  const viewUri = pickString(view, 'absolutePathUri')
  const viewFallback = requestPath || (viewUri
    ? (fileUriToPath(viewUri) ?? viewUri)
    : '')
  for (const entry of [binary, media]) {
    if (!entry)
      continue
    const image = mediaEntryToImage(entry, viewFallback, true)
    if (image)
      return [image]
  }

  const genericText = antigravityGenericResult(step)
  const noticeMime = binaryImageNoticeMime(genericText) ?? binaryImageNoticeMime(pickString(view, 'content'))
  const genericEntries = genericMediaEntries(step)
  if (genericEntries.length > 0) {
    const preferRequestPath = genericEntries.length === 1 && noticeMime !== undefined
    const extracted = genericEntries
      .map(entry => mediaEntryToImage(entry, requestPath, preferRequestPath))
      .filter((image): image is ImageResultSource => image !== null)
    if (extracted.length > 0)
      return extracted
  }

  if (noticeMime && requestPath) {
    return [
      { filePath: requestPath, mimeType: noticeMime },
    ]
  }
  return []
}
