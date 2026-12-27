import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ArtifactCatalogEntrySchema, ArtifactSummarySchema, ListArtifactsResponse } from '~/generated/proto/leapmux/v1/artifact_pb'
import { create } from '@bufbuild/protobuf'
import { ArtifactCatalogEntrySchema as EntrySchema, ListArtifactsResponseSchema } from '~/generated/proto/leapmux/v1/artifact_pb'

export interface ArtifactListPageInit {
  artifacts?: readonly MessageInitShape<typeof ArtifactSummarySchema>[] | undefined
  entries?: readonly MessageInitShape<typeof ArtifactCatalogEntrySchema>[] | undefined
  nextCursor?: string | undefined
}

/**
 * Build a `ListArtifactsResponse` from either `entries` or shorthand `artifacts` summaries.
 */
export function artifactListPage(init: ArtifactListPageInit = {}): ListArtifactsResponse {
  const entries = init.entries
    ? init.entries.map(entry => create(EntrySchema, entry))
    : (init.artifacts ?? []).map(value => create(EntrySchema, { item: { case: 'artifact', value } }))
  return create(ListArtifactsResponseSchema, {
    entries,
    nextCursor: init.nextCursor ?? '',
  })
}
