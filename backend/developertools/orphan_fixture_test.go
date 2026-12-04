package developertools

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/shelldiscovery"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/util/version"
	"github.com/stretchr/testify/require"
)

func OrphanCLIFixtureHost(home string) *Host {
	account := Account{ID: "user", Name: "user", Home: home, InstallationID: "orphan-cli-fixture"}
	return New(Config{
		Account:         func(context.Context) (Account, error) { return account, nil },
		PolicyDirectory: filepath.Join(home, "worker"),
		Generator:       filepath.Join(home, "generator"),
		Shells: func() shelldiscovery.Inventory {
			shell := filepath.Join(home, "zsh")
			return shelldiscovery.Inventory{Paths: []string{shell}, Default: shell}
		},
		Getenv: func(string) string { return "" },
	})
}

func OrphanCLIFixtureBinding(t *testing.T, home string) *pb.SetupPolicyBinding {
	t.Helper()
	store, err := PolicyStoreIdentity(filepath.Join(home, "worker"))
	require.NoError(t, err)
	return &pb.SetupPolicyBinding{AuthorityId: "fixture-authority", WorkerId: "fixture-worker", OwnerId: "owner", StoreId: store}
}

// InterruptOrphanCLIFixture exits at the point a Worker would have to recover
// its captured profile after a process crash.
func InterruptOrphanCLIFixture(t *testing.T, home string) {
	t.Helper()
	host := OrphanCLIFixtureHost(home)
	b := OrphanCLIFixtureBinding(t, home)
	host.config.WorkerID = b.WorkerId
	host = host.ForPrincipal(Principal{Kind: "worker", AuthorityID: b.AuthorityId, WorkerID: b.WorkerId, UserID: b.OwnerId, PolicyOwnerID: b.OwnerId, PolicyStoreID: b.StoreId, CanReadFiles: true})
	testutil.WriteExecutable(t, host.config.Generator, "#!/bin/sh\nif [ \"$1\" = --version ]; then\n  printf '%s\\n' '"+version.Format()+"'\nelse\n  printf 'fixture completion for leapmux\\n'\nfi\n")
	testutil.WriteExecutable(t, filepath.Join(home, "zsh"), "#!/bin/sh\nexit 1\n")
	profile := filepath.Join(home, ".zshrc")
	host.afterCapture = func(path string) {
		if path == profile {
			os.Exit(73)
		}
	}
	status, err := host.Inspect(t.Context(), nil)
	require.NoError(t, err)
	req, _ := reviewedRequest(t, host, &pb.SetupIntent{DestinationId: status.DestinationId, Mode: pb.SetupMode_SETUP_MODE_CONFIGURE, Tools: []pb.SetupTool{pb.SetupTool_SETUP_TOOL_COMPLETION}})
	_, err = host.Apply(t.Context(), req)
	t.Fatalf("Apply returned before capturing %s: %v", profile, err)
}
