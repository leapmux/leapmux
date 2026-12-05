//go:build darwin || linux

package developertools

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestKeepChecksTheReviewedFileAtExecution(t *testing.T) {
	for _, action := range []string{"save", "replace", "remove", "unchanged"} {
		t.Run(action, func(t *testing.T) {
			h, a := fileTestHost(t)
			profile := filepath.Join(a.Home, ".zshrc")
			require.NoError(t, os.WriteFile(profile, []byte("compinit\n"), 0o600))
			initial, _ := reviewedRequest(t, h, completionIntent(a))
			_, err := h.Apply(t.Context(), initial)
			require.NoError(t, err)
			edited := []byte("# personal settings\n")
			require.NoError(t, os.WriteFile(profile, edited, 0o600))
			inv, err := h.Inspect(t.Context(), nil)
			require.NoError(t, err)
			index := slices.IndexFunc(inv.Resources, func(r *pb.SetupResource) bool { return r.Path == profile })
			require.NotEqual(t, -1, index)
			row := inv.Resources[index]
			req, _ := reviewedRequest(t, h, &pb.SetupIntent{DestinationId: a.destinationID(), Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Repairs: []*pb.SetupRepair{{ResourceId: row.Id, Revision: row.Revision, Decision: pb.SetupEditDecision_SETUP_EDIT_DECISION_KEEP}}})
			var once sync.Once
			h.config.AdmitUnit = func(context.Context, Principal) (func(), error) {
				return func() {
					once.Do(func() {
						switch action {
						case "save":
							require.NoError(t, os.WriteFile(profile, []byte("# updated\n"), 0o600))
						case "replace":
							require.NoError(t, os.Rename(profile, profile+".old"))
							require.NoError(t, os.WriteFile(profile, edited, 0o600))
						case "remove":
							require.NoError(t, os.Remove(profile))
						}
					})
				}, nil
			}
			result, err := h.Apply(t.Context(), req)
			require.NoError(t, err)
			require.Len(t, result.Receipt.Items, 1)
			item := result.Receipt.Items[0]
			if action == "unchanged" {
				assert.Equal(t, pb.SetupOutcome_SETUP_OUTCOME_KEPT, item.Outcome)
			} else {
				assert.NotEqual(t, pb.SetupOutcome_SETUP_OUTCOME_KEPT, item.Outcome)
				assert.Equal(t, pb.SetupRecovery_SETUP_RECOVERY_REVIEW_AGAIN, item.NextAction)
			}
		})
	}
}
