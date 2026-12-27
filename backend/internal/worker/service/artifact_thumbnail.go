package service

import (
	"context"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

const (
	thumbnailCacheBytes   = 32 * 1024 * 1024
	thumbnailCacheEntries = 256
)

type artifactThumbnailCache = byteCache[artifact.Thumbnail]

func newArtifactThumbnailCache() *artifactThumbnailCache {
	return newByteCache(thumbnailCacheBytes, thumbnailCacheEntries, func(t artifact.Thumbnail) int { return len(t.Data) })
}

// PurgeArtifactCaches releases cached thumbnails and group archives after the
// cleanup loop deletes expired snapshots.
func (svc *Service) PurgeArtifactCaches() {
	svc.thumbnailCache.purge()
	svc.archiveCache.purge()
}

// artifactThumbnail returns the thumbnail of a snapshot that the caller can read.
// A snapshot never changes, so its ID identifies the thumbnail for good.
func (svc *Service) artifactThumbnail(ctx context.Context, row db.ArtifactSnapshot) (artifactReadBody, error) {
	thumbnail, err := svc.thumbnailCache.load(ctx, row.ID, func() (artifact.Thumbnail, error) {
		source, err := decodeArtifactSnapshot(row)
		if err != nil {
			return artifact.Thumbnail{}, err
		}
		return artifact.GenerateThumbnail(row.Kind, source)
	})
	if err != nil {
		return artifactReadBody{}, err
	}
	body := artifactReadBody{
		data: thumbnail.Data, mediaType: thumbnail.MediaType,
		representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_THUMBNAIL,
	}
	if thumbnail.IsSource() {
		body.representation = leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE
	}
	return body, nil
}
