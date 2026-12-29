package memory

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/seal"
)

func TestAudit_MoveToUserPlusUndoBypassesForeignNoUndoAndStripsGoneBranch(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	repoLevel := Level{Kind: LevelRepository, ID: "github.com/acme/foreign"}.Proto()
	mainOrigin := &leapmuxv1.MemoryOrigin{
		RepositoryKey: "github.com/acme/foreign",
		Branch:        "main",
		Commit:        "1111111111111111111111111111111111111111",
		DefaultBranch: true,
	}
	goneOrigin := &leapmuxv1.MemoryOrigin{
		RepositoryKey: "github.com/acme/foreign",
		Branch:        "feat/gone",
		Commit:        "2222222222222222222222222222222222222222",
	}

	rev1 := Version{
		ChangeID:  "chg-1",
		ChangedAt: now.Add(-48 * time.Hour),
		Object: &leapmuxv1.StoredObject{
			ObjectId: seal.MemoryObjectPrefix + "entry-foreign",
			Revision: 1,
			Body: &leapmuxv1.StoredObject_MemoryEntry{MemoryEntry: &leapmuxv1.MemoryEntry{
				Title:    "Old fact on main",
				Text:     "Written on main.",
				Level:    repoLevel,
				Origin:   mainOrigin,
				StatedAt: timestamppb.New(now.Add(-48 * time.Hour)),
			}},
		},
	}
	rev2 := Version{
		ChangeID:  "chg-2",
		ChangedAt: now.Add(-24 * time.Hour),
		Object: &leapmuxv1.StoredObject{
			ObjectId:         seal.MemoryObjectPrefix + "entry-foreign",
			Revision:         2,
			ReplacesChangeId: "chg-1",
			Body: &leapmuxv1.StoredObject_MemoryEntry{MemoryEntry: &leapmuxv1.MemoryEntry{
				Title:    "New fact on gone branch",
				Text:     "Written on feat/gone.",
				Level:    repoLevel,
				Origin:   goneOrigin,
				StatedAt: timestamppb.New(now.Add(-24 * time.Hour)),
			}},
		},
	}
	settings := Version{
		ChangeID: "chg-settings",
		Object: &leapmuxv1.StoredObject{
			ObjectId: seal.MemoryObjectPrefix + SettingsID,
			Body: &leapmuxv1.StoredObject_MemorySettings{MemorySettings: &leapmuxv1.MemorySettings{
				Enabled: true,
			}},
		},
	}
	branches := Version{
		ChangeID: "chg-branches",
		Object: &leapmuxv1.StoredObject{
			ObjectId: seal.MemoryObjectPrefix + BranchesID,
			Body: &leapmuxv1.StoredObject_MemoryBranches{MemoryBranches: &leapmuxv1.MemoryBranches{
				Branches: []*leapmuxv1.MemoryBranch{{
					RepositoryKey: "github.com/acme/foreign",
					Branch:        "feat/gone",
					Commit:        "2222222222222222222222222222222222222222",
					MissingOn:     []string{"machine-1"},
					MissingSince:  timestamppb.New(now.Add(-10 * 24 * time.Hour)),
				}},
			}},
		},
	}

	m := New([]Version{settings, branches, rev2}, Options{
		Now:      now,
		NewID:    func() string { return "req-1" },
		Machines: func() []string { return []string{"machine-1"} },
		Versions: func(objectID string) ([]Version, error) {
			if objectID == seal.MemoryObjectPrefix+"entry-foreign" {
				return []Version{rev2, rev1}, nil
			}
			return nil, nil
		},
	})

	state, _ := m.BranchOf(rev2.Entry().GetOrigin())
	require.Equal(t, leapmuxv1.MemoryBranchState_MEMORY_BRANCH_STATE_GONE, state)

	tidyActor := Actor{
		Agent:  &leapmuxv1.AgentActor{AgentId: "tidy-agent-1"},
		Levels: AgentLevels{}, // Scratch agent gets only LevelUser, NOT github.com/acme/foreign.
		Tidies: map[string]bool{"entry-foreign": true},
	}

	// Sanity check: direct Undo on a printed foreign entry is refused.
	_, err := Apply(m, tidyActor, []*leapmuxv1.MemoryEntryChange{{
		EntryId: "entry-foreign",
		Change:  &leapmuxv1.MemoryEntryChange_Undo{Undo: &emptypb.Empty{}},
	}})
	require.Error(t, err, "direct undo on foreign entry must be refused")

	// EXPLOIT: [MoveTo(user), Undo()] in one batch on the same printed foreign entry.
	// Spec Section 3.38 forbids undo on a foreign level and forbids stripping a gone branch origin.
	applied, err := Apply(m, tidyActor, []*leapmuxv1.MemoryEntryChange{
		{
			EntryId: "entry-foreign",
			Change:  &leapmuxv1.MemoryEntryChange_MoveTo{MoveTo: Level{Kind: LevelUser}.Proto()},
		},
		{
			EntryId: "entry-foreign",
			Change:  &leapmuxv1.MemoryEntryChange_Undo{Undo: &emptypb.Empty{}},
		},
	})
	assert.Error(t, err, "batch [MoveTo(user), Undo] on a foreign entry must be refused; got outcome=%v objects=%d", applied.Results, len(applied.Objects))
}
