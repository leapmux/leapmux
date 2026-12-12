import type { McpContentItem } from '../model/mcpToolCall'
import type { ChatRow } from '../model/row'
import type { ToolCall } from '../model/toolCall'
import type { InspectedArtifactRaster } from '~/components/artifacts/artifactRasterSource'
import type { ImageResultSource } from '~/lib/imageBlocks'
import { inspectArtifactRaster, isArtifactRasterMediaType } from '~/components/artifacts/artifactRasterSource'
import { decodeImageBytes, imageRenderInfo, parseDataImageUrl } from '~/lib/imageBlocks'
import { rowDrawsResult } from '../model/derivations'
import { isGenericCall, typedResult } from '../model/toolCall'

function contentImages(content: readonly McpContentItem[]): ImageResultSource[] {
  return content.flatMap(item => item.type === 'image'
    ? [item.source]
    : [])
}

export function extraImages(call: ToolCall): ImageResultSource[] {
  return contentImages(call.extraContent ?? [])
}

export function resultImages(call: ToolCall): ImageResultSource[] {
  const result = isGenericCall(call)
    ? typedResult(call)
    : undefined
  return result
    ? contentImages(result.content)
    : []
}

export function imagesForRow(row: ChatRow | null | undefined): ImageResultSource[] {
  if (row?.kind !== 'tool' || !rowDrawsResult(row))
    return []
  return [
    ...resultImages(row.call),
    ...extraImages(row.call),
    ...row.call.images,
  ]
}

type AnimationMetadata = Omit<InspectedArtifactRaster, 'bytes'>

// The source belongs to the immutable extracted row. Keep only metadata for
// the lifetime of that revision. The visible player reads its bytes on demand.
const animations = new WeakMap<ImageResultSource, AnimationMetadata>()

export function prepareRowAnimations(row: ChatRow): void {
  if (row.kind !== 'tool')
    return
  for (const source of imagesForRow(row)) {
    const inline = parseDataImageUrl(imageRenderInfo(source).src)
    if (!inline || inline.mimeType === 'image/jpeg' || !isArtifactRasterMediaType(inline.mimeType))
      continue
    const image = decodeImageBytes(source)
    if (!image)
      continue
    const raster = inspectArtifactRaster(image.content, image.mimeType)
    if (raster?.animated) {
      const { bytes: _bytes, ...metadata } = raster
      animations.set(source, metadata)
    }
  }
}

export function rowAnimation(source: ImageResultSource): AnimationMetadata | undefined {
  return animations.get(source)
}
