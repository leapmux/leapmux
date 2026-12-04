package developertools

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDisconnectInvalidatesAnUnpublishedWorkerGreeting(t *testing.T) {
	h, a := newTestHost(t)
	h.config.WorkerID = "worker"
	h.config.PolicyDirectory = filepath.Join(a.Home, "worker")
	require.NoError(t, os.Mkdir(h.config.PolicyDirectory, 0o700))
	entered, release := make(chan struct{}), make(chan struct{})
	h.config.Account = func(context.Context) (Account, error) { close(entered); <-release; return a, nil }
	var association SetupAssociation
	finished := make(chan error, 1)
	go func() { _, _, e := association.Publish(t.Context(), h, "hub", "owner"); finished <- e }()
	<-entered
	association.Disconnect()
	close(release)
	assert.ErrorIs(t, <-finished, ErrReviewChanged)
	_, online := association.Current()
	assert.False(t, online)
}

func TestEphemeralWorkerOffersInspectionWithoutMutation(t *testing.T) {
	h, a := fileTestHost(t)
	intent := &pb.SetupIntent{DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMMANDS}}
	req, _ := reviewedRequest(t, h, intent)
	h.config.EphemeralRegistration = true
	current, err := h.Inspect(t.Context(), nil)
	require.NoError(t, err)
	assert.False(t, current.HasActionableSetup)
	for _, o := range current.Options {
		assert.False(t, o.Applicable)
		assert.Contains(t, o.Reason, "persistent Worker")
	}
	review, err := h.Preview(t.Context(), &pb.PreviewSetupRequest{Intent: intent})
	require.NoError(t, err)
	assert.Empty(t, review.ReviewDigest)
	_, err = h.Apply(t.Context(), req)
	assert.ErrorIs(t, err, errPersistentWorker)
	assert.NoDirExists(t, a.stateRoot())
}

func TestSshWorkerKeepsOnlyItsStableCommandSource(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	path := filepath.Join(root, "bin", "version", "leapmux")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	testutil.WriteExecutable(t, path, "cli")
	assert.Empty(t, StableWorkerCLI(path, filepath.Join(root, "hubs", "key")))
	assert.Empty(t, StableWorkerCLI(path, filepath.Join(root, "ephemeral", "run")))
}

func TestReplacementAdmissionWaitsForVerifiedRegistrationEvidence(t *testing.T) {
	h, a := newTestHost(t)
	h.config.WorkerID = "worker"
	h.config.PolicyDirectory = filepath.Join(a.Home, "worker")
	require.NoError(t, os.Mkdir(h.config.PolicyDirectory, 0o700))
	association := new(SetupAssociation)
	original, _, err := association.Publish(t.Context(), h, "hub", "owner")
	require.NoError(t, err)
	entered, release := make(chan SetupDescriptor, 1), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, _, err := association.PublishVerified(t.Context(), h, "hub", "replacement", func(next SetupDescriptor) error {
			entered <- next
			<-release
			return nil
		})
		done <- err
	}()
	replacement := <-entered
	_, online := association.Current()
	assert.False(t, online)
	_, err = association.Bind(original, "worker", original.OwnerID, "", false)
	assert.ErrorIs(t, err, ErrReviewChanged)
	_, err = association.Bind(replacement, "worker", replacement.OwnerID, "", false)
	assert.ErrorIs(t, err, ErrReviewChanged)
	close(release)
	require.NoError(t, <-done)
	current, online := association.Current()
	require.True(t, online)
	assert.Equal(t, replacement.OwnerID, current.OwnerID)
	assert.Greater(t, current.Generation, original.Generation)
}
