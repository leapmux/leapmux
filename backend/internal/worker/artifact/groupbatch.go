package artifact

const (
	// MaxInlineGroupBatchBytes limits a PublishArtifactGroup request that holds its
	// batch. A larger batch arrives through StageArtifactGroupUpload.
	MaxInlineGroupBatchBytes = 2 * 1024 * 1024
	// MaxGroupUploadChunkBytes limits one chunk of a staged batch.
	MaxGroupUploadChunkBytes = 1024 * 1024
)
