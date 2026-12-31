package reviewmessage_test

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/reviewmessage"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

func TestReviewMessage_Conformance(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(testutil.RepoPath(t, "testdata", "review_message_conformance.json"))
	require.NoError(t, err)

	var corpus struct {
		Cases []struct {
			Name            string            `json:"name"`
			PartIndex       int               `json:"part_index"`
			PartCount       int               `json:"part_count"`
			Comments        []json.RawMessage `json:"comments"`
			Message         string            `json:"message"`
			InputIDsAgentID string            `json:"input_ids_agent_id"`
			InputIDs        []string          `json:"input_ids"`
		} `json:"cases"`
	}
	require.NoError(t, json.Unmarshal(raw, &corpus))
	require.NotEmpty(t, corpus.Cases)

	for _, tc := range corpus.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			comments := make([]*leapmuxv1.ReviewDraftComment, len(tc.Comments))
			for i, rawComment := range tc.Comments {
				c := &leapmuxv1.ReviewDraftComment{}
				require.NoError(t, protojson.Unmarshal(rawComment, c))
				comments[i] = c
			}
			first := comments[0].GetId()
			part := reviewmessage.Part{
				Index: tc.PartIndex,
				Count: tc.PartCount,
			}
			got := reviewmessage.FormatMessage(comments, part)
			assert.Equal(t, tc.Message, got)
			assert.Equal(t, first, comments[0].GetId(), "FormatMessage must not mutate the input slice order")
			if tc.InputIDsAgentID != "" {
				assert.Equal(t, tc.InputIDs, reviewmessage.DeriveInputIDs(tc.InputIDsAgentID, part, comments))
			}
		})
	}
}

func TestPartitionChunks(t *testing.T) {
	t.Parallel()
	makeComment := func(id, filePath string, line int32, body string, atts ...*leapmuxv1.ReviewDraftAttachment) *leapmuxv1.ReviewDraftComment {
		return &leapmuxv1.ReviewDraftComment{
			Id:         id,
			RepoRoot:   "/repo",
			BranchName: "feat/x",
			Anchor: &leapmuxv1.ReviewCommentAnchor{
				Target: &leapmuxv1.ReviewCommentAnchor_FileDiff{
					FileDiff: &leapmuxv1.FileDiffAnchor{
						FilePath:     filePath,
						Side:         leapmuxv1.ReviewCommentSide_REVIEW_COMMENT_SIDE_NEW,
						NewStartLine: line,
						NewEndLine:   line,
					},
				},
			},
			Body:        body,
			Attachments: atts,
			CreatedAtMs: 1,
		}
	}

	t.Run("empty input returns nil", func(t *testing.T) {
		t.Parallel()
		assert.Nil(t, reviewmessage.PartitionChunks(nil))
	})

	t.Run("fits in one chunk without part suffix", func(t *testing.T) {
		t.Parallel()
		c1 := makeComment("c1", "a.go", 1, "first")
		c2 := makeComment("c2", "b.go", 2, "second")
		chunks := reviewmessage.PartitionChunksWithLimits([]*leapmuxv1.ReviewDraftComment{c2, c1}, 4096, 10)
		require.Len(t, chunks, 1)
		assert.Equal(t, []string{"c1", "c2"}, []string{chunks[0][0].GetId(), chunks[0][1].GetId()})
	})

	t.Run("splits on byte limit using worst-case part suffix", func(t *testing.T) {
		t.Parallel()
		c1 := makeComment("c1", "a.go", 1, "first", &leapmuxv1.ReviewDraftAttachment{Id: "a1", Filename: "f1.bin", MimeType: "application/octet-stream", SizeBytes: 600})
		c2 := makeComment("c2", "b.go", 1, "second", &leapmuxv1.ReviewDraftAttachment{Id: "a2", Filename: "f2.bin", MimeType: "application/octet-stream", SizeBytes: 600})
		chunks := reviewmessage.PartitionChunksWithLimits([]*leapmuxv1.ReviewDraftComment{c2, c1}, 1000, 10)
		require.Len(t, chunks, 2)
		assert.Equal(t, "c1", chunks[0][0].GetId())
		assert.Equal(t, "c2", chunks[1][0].GetId())
	})

	t.Run("splits on attachment count limit", func(t *testing.T) {
		t.Parallel()
		att := func(id string) *leapmuxv1.ReviewDraftAttachment {
			return &leapmuxv1.ReviewDraftAttachment{Id: id, Filename: id + ".txt", MimeType: "text/plain", SizeBytes: 4}
		}
		c1 := makeComment("c1", "a.go", 1, "first", att("a1"), att("a2"))
		c2 := makeComment("c2", "b.go", 1, "second", att("a3"), att("a4"))
		chunks := reviewmessage.PartitionChunksWithLimits([]*leapmuxv1.ReviewDraftComment{c1, c2}, 100000, 3)
		require.Len(t, chunks, 2)
		assert.Equal(t, "c1", chunks[0][0].GetId())
		assert.Equal(t, "c2", chunks[1][0].GetId())
	})

	t.Run("emits single chunk for oversized comment without dropping", func(t *testing.T) {
		t.Parallel()
		c1 := makeComment("c1", "a.go", 1, "body exceeding tiny limit")
		chunks := reviewmessage.PartitionChunksWithLimits([]*leapmuxv1.ReviewDraftComment{c1}, 10, 10)
		require.Len(t, chunks, 1)
		assert.Equal(t, "c1", chunks[0][0].GetId())
	})

	t.Run("splits text-only drafts using worst-case part header reserve", func(t *testing.T) {
		t.Parallel()
		c1 := makeComment("c1", "a.go", 1, "alpha")
		c2 := makeComment("c2", "b.go", 2, "beta")
		c3 := makeComment("c3", "c.go", 3, "gamma")
		// Limit allows c1+c2 unchunked, forces multi-part because of c3, and leaves room for c1+c2 ONLY without WorstCasePart.
		pairUnchunked := len(reviewmessage.FormatMessage([]*leapmuxv1.ReviewDraftComment{c1, c2}, reviewmessage.Part{}))
		pairWorst := len(reviewmessage.FormatMessage([]*leapmuxv1.ReviewDraftComment{c1, c2}, reviewmessage.WorstCasePart))
		require.Greater(t, pairWorst, pairUnchunked)
		chunks := reviewmessage.PartitionChunksWithLimits([]*leapmuxv1.ReviewDraftComment{c1, c2, c3}, pairWorst-1, 10)
		require.Len(t, chunks, 3)
		assert.Equal(t, []string{"c1", "c2", "c3"}, []string{chunks[0][0].GetId(), chunks[1][0].GetId(), chunks[2][0].GetId()})
	})

	t.Run("AttachmentBytes prefers loaded data length over metadata size", func(t *testing.T) {
		t.Parallel()
		c := makeComment(
			"c1",
			"a.go",
			1,
			"body",
			&leapmuxv1.ReviewDraftAttachment{Id: "a1", Filename: "loaded.bin", MimeType: "application/octet-stream", SizeBytes: 999, Data: []byte("12345")},
			&leapmuxv1.ReviewDraftAttachment{Id: "a2", Filename: "meta.bin", MimeType: "application/octet-stream", SizeBytes: 42},
		)
		assert.Equal(t, int64(47), reviewmessage.AttachmentBytes(c))
	})

	t.Run("large batch incremental partitioning matches formatted chunk sizes", func(t *testing.T) {
		t.Parallel()
		comments := make([]*leapmuxv1.ReviewDraftComment, 0, 120)
		for i := 120; i >= 1; i-- {
			comments = append(comments, makeComment(
				fmt.Sprintf("c-%03d", i),
				fmt.Sprintf("pkg/file_%03d.go", i%20),
				int32(i),
				"Check edge case handling and error propagation.",
			))
		}
		const maxBytes = 1200
		chunks := reviewmessage.PartitionChunksWithLimits(comments, maxBytes, 100)
		require.Greater(t, len(chunks), 3)
		total := 0
		for idx, chunk := range chunks {
			total += len(chunk)
			msg := reviewmessage.FormatMessage(chunk, reviewmessage.Part{Index: idx + 1, Count: len(chunks)})
			assert.LessOrEqual(t, len(msg), maxBytes, "chunk %d exceeded maxBytes", idx+1)
		}
		assert.Equal(t, len(comments), total)
	})
}
