package layout

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/sqlite"
	"github.com/leapmux/leapmux/internal/hub/store/storetest"
	"github.com/leapmux/leapmux/internal/hub/syncbus"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"
	"github.com/leapmux/leapmux/internal/seal/sealtest"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/util/userid"
)

type tripwireAuthChecker struct{ deniedWorker string }

func (c tripwireAuthChecker) CanAccessWorkspace(context.Context, store.Store, string, string) (bool, error) {
	return true, nil
}

func (c tripwireAuthChecker) CanUseWorker(_ context.Context, _ store.Store, workerID, _ string) (bool, error) {
	return workerID != c.deniedWorker, nil
}

// TestLayoutCommandWorkerIDTripwire enumerates every `worker_id` field across
// all LayoutCommand.kind oneof messages via protoreflect and verifies that
// ExecuteCommands rejects a command carrying a worker_id denied by AuthChecker
// with LAYOUT_COMMAND_REJECTION_REASON_INVALID_WORKER_REF. Adding a new
// LayoutCommand variant with a worker_id field without enforcing canUseWorker
// causes this test to fail immediately.
func TestLayoutCommandWorkerIDTripwire(t *testing.T) {
	t.Parallel()
	ctx := t.Context()

	st, err := sqlite.Open(":memory:", sqlitedb.Config{}, hubtestutil.TestKeystore(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Migrator().Migrate(ctx))

	u := storetest.SeedUser(t, st, "tripwire-owner")
	owner := userid.MustNew(u.ID)
	wsID := id.Generate()
	wsRoot := id.Generate()
	require.NoError(t, st.Workspaces().Create(ctx, store.CreateWorkspaceParams{
		ID:          wsID,
		OwnerUserID: owner,
		SealedMeta:  sealtest.WorkspaceMeta(t, owner.String(), wsID, "Tripwire WS"),
		RootNodeID:  wsRoot,
	}))
	require.NoError(t, st.Layout().UpsertNode(ctx, store.UpsertLayoutNodeParams{
		UserID:      owner,
		NodeID:      wsRoot,
		WorkspaceID: wsID,
		Kind:        leapmuxv1.NodeKind_NODE_KIND_LEAF,
	}))

	deniedWorker := id.Generate()
	broadcaster := syncbus.NewMemoryBroadcaster()
	t.Cleanup(broadcaster.Close)
	engine := NewEngine(st, broadcaster, tripwireAuthChecker{deniedWorker: deniedWorker})
	t.Cleanup(engine.Close)

	cmdDesc := (&leapmuxv1.LayoutCommand{}).ProtoReflect().Descriptor()
	kindOneof := cmdDesc.Oneofs().ByName("kind")
	require.NotNil(t, kindOneof, "LayoutCommand must have a `kind` oneof")

	type workerIDSite struct {
		caseName  protoreflect.Name
		msgName   string
		fieldName protoreflect.Name
	}
	var sites []workerIDSite
	for i := range kindOneof.Fields().Len() {
		caseField := kindOneof.Fields().Get(i)
		inner := caseField.Message()
		for j := range inner.Fields().Len() {
			f := inner.Fields().Get(j)
			if f.TextName() == "worker_id" {
				sites = append(sites, workerIDSite{caseField.Name(), string(inner.FullName()), f.Name()})
			}
		}
	}
	require.NotEmpty(t, sites, "expected at least one worker_id field across LayoutCommand.kind messages")

	for idx, site := range sites {
		t.Run(site.msgName+"."+string(site.fieldName), func(t *testing.T) {
			cmd := buildLayoutCommandWithWorkerID(t, site.caseName, site.fieldName, wsID, deniedWorker)
			resp, execErr := engine.ExecuteCommands(ctx, ExecuteInput{
				Owner:                   owner,
				PrincipalID:             owner.String(),
				ClientID:                "tripwire:layout",
				CanEditCheckoutPins:     true,
				CanCloseArtifactViewers: true,
				Commands: []*leapmuxv1.LayoutCommandEnvelope{
					{
						ClientSeq:      uint64(idx + 1),
						IdempotencyKey: id.Generate(),
						Command:        cmd,
					},
				},
			})
			require.NoError(t, execErr)
			require.Len(t, resp.GetResults(), 1)
			rej := resp.GetResults()[0].GetRejected()
			require.NotNil(t, rej, "%s.%s must reject an unauthorized worker_id", site.msgName, site.fieldName)
			assert.Equal(t,
				leapmuxv1.LayoutCommandRejectionReason_LAYOUT_COMMAND_REJECTION_REASON_INVALID_WORKER_REF,
				rej.GetReason(),
				"%s.%s must reject with INVALID_WORKER_REF when canUseWorker denies worker_id",
				site.msgName, site.fieldName,
			)
		})
	}
}

func buildLayoutCommandWithWorkerID(t *testing.T, caseName, fieldName protoreflect.Name, wsID, workerID string) *leapmuxv1.LayoutCommand {
	t.Helper()
	cmdDesc := (&leapmuxv1.LayoutCommand{}).ProtoReflect().Descriptor()
	caseField := cmdDesc.Oneofs().ByName("kind").Fields().ByName(caseName)
	require.NotNil(t, caseField)

	inner := dynamicpb.NewMessage(caseField.Message())
	// Populate common generated-ID required fields so validation reaches canUseWorker.
	for i := range inner.Descriptor().Fields().Len() {
		f := inner.Descriptor().Fields().Get(i)
		switch f.TextName() {
		case "workspace_id":
			inner.Set(f, protoreflect.ValueOfString(wsID))
		case "pin_id":
			inner.Set(f, protoreflect.ValueOfString(id.Generate()))
		}
	}
	workerField := inner.Descriptor().Fields().ByName(fieldName)
	require.NotNil(t, workerField)
	inner.Set(workerField, protoreflect.ValueOfString(workerID))

	dynCmd := dynamicpb.NewMessage(cmdDesc)
	dynCmd.Set(caseField, protoreflect.ValueOfMessage(inner))

	raw, err := proto.Marshal(dynCmd)
	require.NoError(t, err)
	out := &leapmuxv1.LayoutCommand{}
	require.NoError(t, proto.Unmarshal(raw, out))
	return out
}
