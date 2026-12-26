package layout_test

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/layout"
	"github.com/leapmux/leapmux/internal/hub/store"
)

// The Hub stores the presentation of a tab without end-to-end encryption, so
// a presentation field must not be able to hold text of the user, such as a
// branch name or a path. Only the identifiers that LeapMux generates are text.
func TestPresentationFieldsHoldNoText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		message     proto.Message
		identifiers []protoreflect.Name
	}{
		{message: &leapmuxv1.TabPresentation{}},
		{message: &leapmuxv1.SetTabPresentationCommand{}},
		{message: &leapmuxv1.SetTabAttentionModeCommand{}},
		{
			message: &leapmuxv1.LayoutTabRecord{},
			identifiers: []protoreflect.Name{
				"workspace_id", "tile_id", "worker_id", "position", "parent_tab_id", "native_root_agent_id",
			},
		},
	} {
		descriptor := tc.message.ProtoReflect().Descriptor()
		t.Run(string(descriptor.Name()), func(t *testing.T) {
			t.Parallel()
			var text []protoreflect.Name
			for i := range descriptor.Fields().Len() {
				field := descriptor.Fields().Get(i)
				if field.Kind() == protoreflect.StringKind || field.Kind() == protoreflect.BytesKind {
					text = append(text, field.Name())
				}
			}
			assert.Equal(t, tc.identifiers, text,
				"the Hub reads every field of this message; private text belongs in the TabPayload of the Worker")
		})
	}
}

// withTextDiffBase returns message with text encoded in the field number of
// file_diff_base, as a client that sends a Git reference encodes it.
func withTextDiffBase[M proto.Message](t *testing.T, message M, text string) M {
	t.Helper()
	field := message.ProtoReflect().Descriptor().Fields().ByName("file_diff_base")
	require.NotNil(t, field)
	raw, err := proto.Marshal(message)
	require.NoError(t, err)
	raw = protowire.AppendTag(raw, field.Number(), protowire.BytesType)
	raw = protowire.AppendString(raw, text)
	out := message.ProtoReflect().New().Interface().(M)
	require.NoError(t, proto.Unmarshal(raw, out))
	return out
}

// A Git reference in the place of the diff base must reach neither the
// database nor the log of the Hub, whatever a client sends.
func TestEngine_StoresNoGitReferenceOfAFileTab(t *testing.T) {
	t.Parallel()
	const reference = "feature/confidential-branch"
	dir := t.TempDir()
	var logs bytes.Buffer
	f := newLayoutFixtureAt(t, filepath.Join(dir, "hub.db"), nil,
		layout.WithLogger(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))))

	published, err := f.engine.PublishTab(t.Context(), f.owner, f.worker1, &leapmuxv1.TabPublication{
		TabType:             leapmuxv1.TabType_TAB_TYPE_FILE,
		InitiatingAuthority: &leapmuxv1.TabPublication_DirectClient{DirectClient: &emptypb.Empty{}},
		Creation: &leapmuxv1.TabCreation{
			TabId: "file-ref",
			Placement: &leapmuxv1.TabPlacement{
				WorkspaceId: f.ws1,
				Destination: &leapmuxv1.TabPlacement_TileId{TileId: f.ws1Root},
				Insertion:   leapmuxv1.TabInsertion_TAB_INSERTION_LAST,
			},
			Presentation: withTextDiffBase(t, &leapmuxv1.TabPresentation{
				FileViewMode: leapmuxv1.TabFileViewMode_TAB_FILE_VIEW_MODE_UNIFIED_DIFF.Enum(),
			}, reference),
		},
	}, func(context.Context, store.Store, ...string) (bool, error) { return true, nil })
	require.NoError(t, err)
	require.NotNil(t, published.GetPublished())

	resp := f.exec(t, "cli:layout", env(1, "k-ref", &leapmuxv1.LayoutCommand{
		Kind: &leapmuxv1.LayoutCommand_SetTabPresentation{
			SetTabPresentation: withTextDiffBase(t, &leapmuxv1.SetTabPresentationCommand{
				Tab:         &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_FILE, TabId: "file-ref"},
				DisplayMode: leapmuxv1.TabDisplayMode_TAB_DISPLAY_MODE_SOURCE.Enum(),
			}, reference),
		},
	}))
	require.NotNil(t, resp.GetResults()[0].GetCommitted())

	// Close the store, so that SQLite writes the WAL into the database file.
	f.engine.Close()
	require.NoError(t, f.st.Close())
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var storedTab bool
	for _, entry := range entries {
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		require.NoError(t, err)
		storedTab = storedTab || bytes.Contains(raw, []byte("file-ref"))
		assert.False(t, bytes.Contains(raw, []byte(reference)), "%s holds the Git reference", entry.Name())
	}
	assert.True(t, storedTab, "the test must read the file that holds the tab")
	assert.NotContains(t, logs.String(), reference)
}
