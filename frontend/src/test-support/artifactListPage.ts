import type { MessageInitShape } from '@bufbuild/protobuf'
import type { ListArtifactsResponse } from '~/generated/proto/leapmux/v1/artifact_pb'
import { create } from '@bufbuild/protobuf'
import { ArtifactCatalogEntrySchema, ListArtifactsResponseSchema } from '~/generated/proto/leapmux/v1/artifact_pb'

/**
 * A ListArtifacts reply that serves a flat listing and a listing with groups.
 *
 * The Worker fills only one of the two lists, as the request selects. A test that states
 * `artifacts` gets the same rows in `entries`, as artifacts outside every group. State
 * `entries` to add a group.
 */
export function artifactListPage(init: MessageInitShape<typeof ListArtifactsResponseSchema> = {}): ListArtifactsResponse {
  const page = create(ListArtifactsResponseSchema, init)
  if (page.entries.length === 0)
    page.entries = page.artifacts.map(value => create(ArtifactCatalogEntrySchema, { item: { case: 'artifact', value } }))
  return page
}
