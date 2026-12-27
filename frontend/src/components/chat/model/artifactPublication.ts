import {
  MAX_ARTIFACT_PROVENANCE_ELEMENT_LABEL_CHARS,
  MAX_ARTIFACT_PROVENANCE_PAGE_ID_CHARS,
  MAX_ARTIFACT_PROVENANCE_PAGE_TITLE_CHARS,
  MAX_ARTIFACT_PROVENANCE_TAB_ID_CHARS,
  MAX_ARTIFACT_PROVENANCE_URL_CHARS,
  MAX_ARTIFACT_SOURCE_BYTES,
  MAX_ARTIFACT_SUMMARY_CHARS,
  MAX_ARTIFACT_TITLE_CHARS,
} from '~/generated/contracts/artifacts'
import { ArtifactBrowserCaptureKind, ArtifactKind } from '~/generated/proto/leapmux/v1/artifact_pb'
import { isObject } from '~/lib/jsonPick'

const kinds = new Map<string, ArtifactKind>()
for (const [name, kind] of Object.entries(ArtifactKind)) {
  if (typeof kind === 'number' && kind !== ArtifactKind.UNSPECIFIED)
    kinds.set(name.toLowerCase(), kind)
}

/** The kind that a token of a Worker envelope states, such as "image". */
export function artifactKindFromToken(token: unknown): ArtifactKind | undefined {
  return typeof token === 'string'
    ? kinds.get(token)
    : undefined
}

/** Tell whether a value has the form of the ID of an artifact, a version, or a group. */
export function isArtifactIdentifier(value: unknown): value is string {
  return typeof value === 'string' && /^[\w-]{1,80}$/.test(value)
}

export type ArtifactBrowserCaptureKindToken = Lowercase<Exclude<keyof typeof ArtifactBrowserCaptureKind, 'UNSPECIFIED'>>

const BROWSER_CAPTURE_KINDS = new Set<ArtifactBrowserCaptureKindToken>()
for (const [name, kind] of Object.entries(ArtifactBrowserCaptureKind)) {
  if (typeof kind === 'number' && kind !== ArtifactBrowserCaptureKind.UNSPECIFIED)
    BROWSER_CAPTURE_KINDS.add(name.toLowerCase() as ArtifactBrowserCaptureKindToken)
}

export interface ArtifactPublicationBrowserProvenance {
  kind: 'browser'
  captureKind: ArtifactBrowserCaptureKindToken
  tabId: string
  pageId: string
  sanitizedUrl: string
  pageTitle: string
  viewportWidth: number
  viewportHeight: number
  elementLabel: string
  capturedAtUnixMs: number
}

export interface ArtifactPublicationRow {
  kind: 'artifactPublication'
  artifactId: string
  revisionId: string
  ordinal: number
  artifactKind: ArtifactKind
  title: string
  summary: string
  inline: boolean
  mediaType: string
  fileName: string
  sourceSize: number
  provenance?: ArtifactPublicationBrowserProvenance | undefined
}

function isValidSanitizedUrl(raw: string): boolean {
  if (raw === '' || raw === 'about:blank')
    return true
  if (Array.from(raw).length > MAX_ARTIFACT_PROVENANCE_URL_CHARS || raw.includes('?') || raw.includes('#'))
    return false
  try {
    const parsed = new URL(raw)
    return (parsed.protocol === 'http:' || parsed.protocol === 'https:')
      && parsed.username === ''
      && parsed.password === ''
      && parsed.search === ''
      && parsed.hash === ''
  }
  catch {
    return false
  }
}

/** Tell whether a value is a string within the given Unicode codepoint limit. */
export function isCappedString(value: unknown, maxChars: number): value is string {
  return typeof value === 'string' && Array.from(value).length <= maxChars
}

function readOptionalCappedString(value: unknown, maxChars: number): string | undefined {
  if (value === undefined)
    return ''
  return isCappedString(value, maxChars)
    ? value
    : undefined
}

function readOptionalNonNegativeInt(value: unknown): number | undefined {
  if (value === undefined)
    return 0
  if (typeof value !== 'number' || !Number.isSafeInteger(value) || value < 0)
    return undefined
  return value
}

function readBrowserProvenance(raw: unknown): ArtifactPublicationBrowserProvenance | undefined {
  if (!isObject(raw))
    return undefined
  if (raw.kind !== 'browser')
    return undefined
  if (typeof raw.captureKind !== 'string' || !BROWSER_CAPTURE_KINDS.has(raw.captureKind as ArtifactBrowserCaptureKindToken))
    return undefined
  const tabId = readOptionalCappedString(raw.tabId, MAX_ARTIFACT_PROVENANCE_TAB_ID_CHARS)
  const pageId = readOptionalCappedString(raw.pageId, MAX_ARTIFACT_PROVENANCE_PAGE_ID_CHARS)
  const sanitizedUrl = readOptionalCappedString(raw.sanitizedUrl, MAX_ARTIFACT_PROVENANCE_URL_CHARS)
  const pageTitle = readOptionalCappedString(raw.pageTitle, MAX_ARTIFACT_PROVENANCE_PAGE_TITLE_CHARS)
  const elementLabel = readOptionalCappedString(raw.elementLabel, MAX_ARTIFACT_PROVENANCE_ELEMENT_LABEL_CHARS)
  const viewportWidth = readOptionalNonNegativeInt(raw.viewportWidth)
  const viewportHeight = readOptionalNonNegativeInt(raw.viewportHeight)
  const capturedAtUnixMs = readOptionalNonNegativeInt(raw.capturedAtUnixMs)
  if (tabId === undefined || pageId === undefined || sanitizedUrl === undefined || pageTitle === undefined
    || elementLabel === undefined || viewportWidth === undefined || viewportHeight === undefined
    || capturedAtUnixMs === undefined || !isValidSanitizedUrl(sanitizedUrl)) {
    return undefined
  }
  return {
    kind: 'browser',
    captureKind: raw.captureKind as ArtifactBrowserCaptureKindToken,
    tabId,
    pageId,
    sanitizedUrl,
    pageTitle,
    viewportWidth,
    viewportHeight,
    elementLabel,
    capturedAtUnixMs,
  }
}

export function readArtifactPublication(value: unknown): ArtifactPublicationRow | undefined {
  if (!isObject(value) || !isObject(value.artifactPublication))
    return undefined
  const { artifactId, revisionId, ordinal, kind, title, summary, inline, mediaType, fileName, sourceSize, provenance } = value.artifactPublication
  const artifactKind = artifactKindFromToken(kind)
  if (artifactKind === undefined)
    return undefined
  if (!isArtifactIdentifier(artifactId) || !isArtifactIdentifier(revisionId)
    || typeof ordinal !== 'number' || ordinal < 1 || !Number.isSafeInteger(ordinal)
    || !isCappedString(title, MAX_ARTIFACT_TITLE_CHARS) || title.trim() === ''
    || !isCappedString(summary, MAX_ARTIFACT_SUMMARY_CHARS)
    || typeof inline !== 'boolean' || (inline && (artifactKind === ArtifactKind.BINARY || artifactKind === ArtifactKind.HTML || artifactKind === ArtifactKind.PDF))
    || typeof mediaType !== 'string' || mediaType.length < 1 || mediaType.length > 127
    || !isCappedString(fileName, 255)
    || typeof sourceSize !== 'number' || sourceSize < 1 || sourceSize > MAX_ARTIFACT_SOURCE_BYTES || !Number.isSafeInteger(sourceSize)) {
    return undefined
  }
  let parsedProvenance: ArtifactPublicationBrowserProvenance | undefined
  if (provenance !== undefined) {
    parsedProvenance = readBrowserProvenance(provenance)
    if (parsedProvenance === undefined)
      return undefined
  }

  return {
    kind: 'artifactPublication',
    artifactId,
    revisionId,
    ordinal,
    artifactKind,
    title,
    summary,
    inline,
    mediaType,
    fileName,
    sourceSize,
    ...(parsedProvenance
      ? { provenance: parsedProvenance }
      : {}),
  }
}
