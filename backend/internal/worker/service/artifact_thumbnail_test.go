package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

func thumbnailRequest(address *leapmuxv1.ArtifactAddress, offset uint64, limit uint32) *leapmuxv1.GetArtifactRequest {
	return &leapmuxv1.GetArtifactRequest{
		Address: address, Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_THUMBNAIL, Offset: offset, Limit: limit,
	}
}

func (f *groupFixture) thumbnail(t *testing.T, caller channel.Caller, address *leapmuxv1.ArtifactAddress) *leapmuxv1.GetArtifactResponse {
	t.Helper()
	var response leapmuxv1.GetArtifactResponse
	callArtifactRPC(t, f.dispatcher, caller, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure, thumbnailRequest(address, 0, 0), &response)
	return &response
}

func TestGetArtifactThumbnailAuthorizationCachingAndGC(t *testing.T) {
	t.Parallel()
	f := newGroupFixture(t)
	published := f.publish(t, f.agent, &leapmuxv1.ArtifactGroupBatch{Title: "Shots", Items: []*leapmuxv1.ArtifactGroupItemInput{
		{RelativePath: "large.png", Source: testPNGBytes(t, 1200, 800)}, {RelativePath: "small.png", Source: testPNGBytes(t, 40, 30)},
		groupItem("notes.md", "# Notes"),
	}})
	messageID := published.GetGroup().GetOrigin().GetMessageId()
	f.pinGroup(t, "viewer", published.GetGroup().GetGroupId())
	large, small, notes := published.GetItems()[0].GetView().GetRevision().GetRef(), published.GetItems()[1].GetView().GetRevision().GetRef(), published.GetItems()[2].GetView().GetRevision().GetRef()
	for name, source := range map[string]*leapmuxv1.ArtifactSource{
		"library":       artifactLibrarySource(),
		"message":       artifactMessageSource(messageID),
		"group tab":     {Reference: &leapmuxv1.ArtifactSource_GroupTabId{GroupTabId: "viewer"}},
		"group message": {Reference: &leapmuxv1.ArtifactSource_GroupMessageId{GroupMessageId: messageID}},
	} {
		response := f.thumbnail(t, f.direct, &leapmuxv1.ArtifactAddress{Ref: large, Source: source})
		assert.Equal(t, leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_THUMBNAIL, response.GetRepresentation(), name)
		assert.Equal(t, "image/png", response.GetMediaType(), name)
		assert.LessOrEqual(t, response.GetTotalSize(), uint64(contracts.MaxArtifactThumbnailBytes), name)
	}
	cached := func() int {
		f.svc.thumbnailCache.mu.Lock()
		defer f.svc.thumbnailCache.mu.Unlock()
		return f.svc.thumbnailCache.recent.Len()
	}
	assert.Equal(t, 1, cached(), "one snapshot has one thumbnail, whatever the source")

	library := &leapmuxv1.ArtifactAddress{Ref: large, Source: artifactLibrarySource()}
	whole := f.thumbnail(t, f.direct, library).GetChunk()
	var paged []byte
	for uint64(len(paged)) < uint64(len(whole)) {
		var chunk leapmuxv1.GetArtifactResponse
		callArtifactRPC(t, f.dispatcher, f.direct, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure, thumbnailRequest(library, uint64(len(paged)), 700), &chunk)
		assert.Equal(t, "image/png", chunk.GetMediaType(), "each chunk states the type")
		assert.EqualValues(t, len(whole), chunk.GetTotalSize())
		paged = append(paged, chunk.GetChunk()...)
		if len(paged) > 700 {
			// The pages of one thumbnail stay consistent when the cache loses it.
			f.svc.PurgeArtifactCaches()
		}
	}
	assert.Equal(t, whole, paged)

	source := f.thumbnail(t, f.direct, &leapmuxv1.ArtifactAddress{Ref: small, Source: artifactLibrarySource()})
	assert.Equal(t, leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE, source.GetRepresentation())
	assert.Empty(t, source.GetMediaType(), "the revision states the type of its own source")
	assert.Equal(t, testPNGBytes(t, 40, 30), source.GetChunk())
	f.refuse(t, f.direct, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure,
		thumbnailRequest(&leapmuxv1.ArtifactAddress{Ref: notes, Source: artifactLibrarySource()}, 0, 0), codes.InvalidArgument, "a document")

	// The cache holds the thumbnail, and still no caller gets it without access.
	f.thumbnail(t, f.direct, library)
	foreign := f.direct
	foreign.UserID = userid.MustNew("other-owner")
	f.refuse(t, foreign, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure, thumbnailRequest(library, 0, 0), codes.PermissionDenied, "another user")
	f.exec(t, "UPDATE agents SET workspace_archived = 1 WHERE id = ?", f.agent.SourceTabID)
	f.refuse(t, f.tabA, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure, thumbnailRequest(library, 0, 0), codes.PermissionDenied, "an archived revision")
	assert.NotEmpty(t, f.thumbnail(t, f.direct, library).GetChunk())

	f.exec(t, "DELETE FROM messages")
	f.exec(t, "DELETE FROM worker_tab_payloads")
	f.svc.archiveCache.put("stale-archive", []byte("zip"))
	require.NotZero(t, cached())
	runCleanup(t.Context(), f.svc.DB, f.svc.InputQueue, f.svc.Clock.Now().Add(2*cleanupRetention), f.svc.PurgeArtifactCaches)
	assert.Zero(t, cached(), "the cleanup releases the thumbnails of deleted content")
	_, archiveKept := f.svc.archiveCache.get("stale-archive")
	assert.False(t, archiveKept, "the cleanup releases cached archives of deleted content")
}

func TestByteCacheBuildsOnceAndKeepsItsLimits(t *testing.T) {
	t.Parallel()
	cache := newByteCache(100, 3, func(value []byte) int { return len(value) })
	var builds atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	build := func() ([]byte, error) {
		if builds.Add(1) == 1 {
			close(started)
		}
		<-release
		return make([]byte, 10), nil
	}
	var waiters sync.WaitGroup
	for range 8 {
		waiters.Go(func() {
			value, err := cache.load(t.Context(), "shared", build)
			assert.NoError(t, err)
			assert.Len(t, value, 10)
		})
	}
	<-started
	close(release)
	waiters.Wait()
	assert.EqualValues(t, 1, builds.Load(), "concurrent requests build one value")

	has := func(key string) bool {
		_, ok := cache.get(key)
		return ok
	}
	for i := range 3 {
		_, err := cache.load(t.Context(), fmt.Sprint(i), func() ([]byte, error) { return make([]byte, 10), nil })
		require.NoError(t, err)
	}
	assert.False(t, has("shared"), "the fourth entry removes the oldest one")
	require.True(t, has("0"))
	_, err := cache.load(t.Context(), "big", func() ([]byte, error) { return make([]byte, 90), nil })
	require.NoError(t, err)
	assert.True(t, has("0"), "the most recently read value stays")
	assert.False(t, has("1"))
	assert.False(t, has("2"))
	assert.Equal(t, 100, cache.bytes)
	value, err := cache.load(t.Context(), "huge", func() ([]byte, error) { return make([]byte, 101), nil })
	require.NoError(t, err)
	assert.Len(t, value, 101, "a value past the limit is returned and not kept")
	assert.False(t, has("huge"))

	failure := errors.New("build failed")
	_, err = cache.load(t.Context(), "failed", func() ([]byte, error) { return nil, failure })
	require.ErrorIs(t, err, failure)
	value, err = cache.load(t.Context(), "failed", func() ([]byte, error) { return []byte("ok"), nil })
	require.NoError(t, err, "an error is not cached")
	assert.Equal(t, []byte("ok"), value)
	cache.purge()
	assert.False(t, has("failed"))
	assert.Zero(t, cache.bytes)
}

// Several callers can wait for one build. The caller that started it can go away, and
// its cancellation must not become the error of the others.
func TestByteCacheBuildsAgainWhenTheFirstCallerGoesAway(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		cache := newByteCache(100, 3, func(value []byte) int { return len(value) })
		first, leave := context.WithCancel(t.Context())
		var firstErr, secondErr error
		var value []byte
		var callers sync.WaitGroup
		callers.Go(func() {
			_, firstErr = cache.load(first, "archive", func() ([]byte, error) {
				<-first.Done()
				// A database driver can report an interruption in its own words.
				return nil, errors.New("interrupted")
			})
		})
		synctest.Wait()
		callers.Go(func() {
			value, secondErr = cache.load(t.Context(), "archive", func() ([]byte, error) { return []byte("zip"), nil })
		})
		synctest.Wait()
		leave()
		callers.Wait()
		require.Error(t, firstErr)
		require.NoError(t, secondErr)
		assert.Equal(t, []byte("zip"), value)
	})
}

func TestByteCacheWaitingCallerCancelsPromptly(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		cache := newByteCache(100, 3, func(value []byte) int { return len(value) })
		release := make(chan struct{})
		waiterCtx, cancelWaiter := context.WithCancel(t.Context())
		var leaderVal []byte
		var leaderErr, waiterErr error
		var wg sync.WaitGroup
		wg.Go(func() {
			leaderVal, leaderErr = cache.load(t.Context(), "slow", func() ([]byte, error) {
				<-release
				return []byte("done"), nil
			})
		})
		synctest.Wait()
		waiterDone := make(chan struct{})
		wg.Go(func() {
			defer close(waiterDone)
			_, waiterErr = cache.load(waiterCtx, "slow", func() ([]byte, error) {
				return []byte("unused"), nil
			})
		})
		synctest.Wait()
		cancelWaiter()
		<-waiterDone
		require.ErrorIs(t, waiterErr, context.Canceled)
		close(release)
		wg.Wait()
		require.NoError(t, leaderErr)
		assert.Equal(t, []byte("done"), leaderVal)
	})
}
