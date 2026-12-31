package cmd

import (
	"context"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
)

func newBrowserProfileCommand() *cobra.Command {
	return cli.Group("profile", "Manage persistent browser profiles on a Worker",
		browserLeaf(cli.Leaf{
			Use: "list", Short: "List browser profiles on a Worker",
			Examples: []cli.Example{{Command: "leapmux browser profile list"}},
			Run:      runBrowserProfileList,
		}),
		browserLeaf(cli.Leaf{
			Use: "create <name>", Aliases: []string{"new"}, Short: "Create a persistent browser profile", Mutates: true,
			Args:     map[string]string{"name": "The name to show in the profile picker."},
			Examples: []cli.Example{{Command: "leapmux browser profile create Staging"}},
			Run:      runBrowserProfileCreate,
		}),
		browserLeaf(cli.Leaf{
			Use: "rename <profile> <name>", Short: "Rename a persistent browser profile", Mutates: true,
			Args:     map[string]string{"profile": "The profile ID or current name.", "name": "The new profile name."},
			Examples: []cli.Example{{Command: "leapmux browser profile rename Staging QA"}},
			Run:      func(inv *cli.Invocation) (any, error) { return runBrowserProfileEdit(inv, false) },
		}),
		browserLeaf(cli.Leaf{
			Use: "delete <profile>", Short: "Delete an idle profile and its saved browser data", Mutates: true,
			Args:     map[string]string{"profile": "The profile ID or name."},
			Examples: []cli.Example{{Command: "leapmux browser profile delete Staging"}},
			Run:      func(inv *cli.Invocation) (any, error) { return runBrowserProfileEdit(inv, true) },
		}),
	)
}

type browserProfileRow struct {
	ID          string `json:"id" table:"ID,short"`
	Name        string `json:"name" table:"NAME"`
	ActiveTabID string `json:"active_tab_id,omitempty" table:"ACTIVE TAB,short"`
}

func browserProfileRowOf(profile *v1.BrowserProfile) browserProfileRow {
	return browserProfileRow{ID: profile.GetId(), Name: profile.GetName(), ActiveTabID: profile.GetActiveTabId()}
}

func (p browserProfileRow) QuietLines() []string { return []string{p.ID} }

type browserProfileList struct {
	Profiles []browserProfileRow `json:"profiles"`
}

func (p browserProfileList) QuietLines() []string {
	ids := make([]string, 0, len(p.Profiles))
	for _, profile := range p.Profiles {
		ids = append(ids, profile.ID)
	}
	return ids
}

func readBrowserProfiles(ctx context.Context, w workerCall) ([]*v1.BrowserProfile, error) {
	var response v1.ListBrowserProfilesResponse
	err := w.Call(ctx, leapmuxv1connect.WorkerBrowserServiceListBrowserProfilesProcedure, &v1.ListBrowserProfilesRequest{}, &response)
	return response.GetProfiles(), err
}

func findBrowserProfile(ctx context.Context, w workerCall, ref string) (*v1.BrowserProfile, error) {
	profiles, err := readBrowserProfiles(ctx, w)
	if err != nil {
		return nil, err
	}
	return selectBrowserProfile(profiles, strings.TrimSpace(ref))
}

func selectBrowserProfile(profiles []*v1.BrowserProfile, ref string) (*v1.BrowserProfile, error) {
	if ref == "" {
		return nil, cli.Usagef("give a browser profile ID or name")
	}
	for _, field := range []func(*v1.BrowserProfile) string{(*v1.BrowserProfile).GetId, (*v1.BrowserProfile).GetName} {
		i := slices.IndexFunc(profiles, func(profile *v1.BrowserProfile) bool { return field(profile) == ref })
		if i >= 0 {
			return profiles[i], nil
		}
	}
	return nil, cli.Newf(cli.CodeNotFound, "no browser profile matches %q on this Worker", ref)
}

func withBrowserProfileWorker(inv *cli.Invocation, call func(context.Context, workerCall) (any, error)) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	workerID, err := s.workerScope()
	if err != nil {
		return nil, err
	}
	var result any
	err = withWorkerChannel(s.ctx, s.c, workerID, func(w workerCall) error {
		var err error
		result, err = call(s.ctx, w)
		return err
	})
	return result, browserWorkerError(err)
}

func runBrowserProfileList(inv *cli.Invocation) (any, error) {
	return withBrowserProfileWorker(inv, func(ctx context.Context, w workerCall) (any, error) {
		profiles, err := readBrowserProfiles(ctx, w)
		if err != nil {
			return nil, err
		}
		rows := make([]browserProfileRow, 0, len(profiles))
		for _, profile := range profiles {
			rows = append(rows, browserProfileRowOf(profile))
		}
		return browserProfileList{Profiles: rows}, nil
	})
}

func runBrowserProfileCreate(inv *cli.Invocation) (any, error) {
	return withBrowserProfileWorker(inv, func(ctx context.Context, w workerCall) (any, error) {
		var response v1.CreateBrowserProfileResponse
		err := w.Call(ctx, leapmuxv1connect.WorkerBrowserServiceCreateBrowserProfileProcedure,
			&v1.CreateBrowserProfileRequest{Name: inv.Arg("name")}, &response)
		return browserProfileRowOf(response.GetProfile()), err
	})
}

func runBrowserProfileEdit(inv *cli.Invocation, deleting bool) (any, error) {
	return withBrowserProfileWorker(inv, func(ctx context.Context, w workerCall) (any, error) {
		profile, err := findBrowserProfile(ctx, w, inv.Arg("profile"))
		if err != nil {
			return nil, err
		}
		if deleting {
			err := w.Call(ctx, leapmuxv1connect.WorkerBrowserServiceDeleteBrowserProfileProcedure,
				&v1.DeleteBrowserProfileRequest{ProfileId: profile.GetId()}, &v1.DeleteBrowserProfileResponse{})
			return browserProfileRowOf(profile), err
		}
		var response v1.UpdateBrowserProfileResponse
		err = w.Call(ctx, leapmuxv1connect.WorkerBrowserServiceUpdateBrowserProfileProcedure,
			&v1.UpdateBrowserProfileRequest{ProfileId: profile.GetId(), Name: inv.Arg("name")}, &response)
		return browserProfileRowOf(response.GetProfile()), err
	})
}
