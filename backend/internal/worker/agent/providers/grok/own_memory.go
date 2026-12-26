package grok

import (
	"context"
	"log/slog"
	"path/filepath"
	"strings"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/notefiles"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/sessionstore"
)

// observationSchema is the only form of an observation that LeapMux knows.
const observationSchema = 2

// readNotes reads the notes that Grok Build wrote for every project and for one repository: the
// topics, and the observations that wait for a topic.
func readNotes(ctx context.Context, q agent.NoteQuery) ([]agent.Note, error) {
	home := sessionstore.HomeDirFromEnv(q.StoredSessionQuery, "GROK_HOME", ".grok")
	if home == "" {
		return nil, nil
	}
	r := notefiles.NewReader(q.Home())
	add := func(scope string, folder notefiles.Folder) error {
		for _, notes := range []string{"topics", filepath.Join("observations", "_inbox")} {
			folder.Root = filepath.Join(scope, notes)
			if err := r.AddFiles(folder, observationSchema); err != nil {
				return err
			}
		}
		return nil
	}
	memory := filepath.Join(home, "memory-v2")
	if err := add(filepath.Join(memory, "global"), notefiles.Folder{OfUser: true}); err != nil {
		return nil, err
	}
	workspaces := filepath.Join(memory, "workspaces")
	names, err := notefiles.FolderNames(workspaces)
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		scope := filepath.Join(workspaces, name)
		if err := add(scope, notefiles.Folder{Of: checkoutOf(ctx, q, storedRepository(ctx, scope))}); err != nil {
			return nil, err
		}
	}
	return r.Notes()
}

// storedRepository returns the repository of a scope, such as "acme/payments-api". The name of its
// folder has a hash whose input nobody knows. An empty string costs only a suggestion.
func storedRepository(ctx context.Context, scope string) string {
	db, err := sessionstore.OpenImmutable(ctx, filepath.Join(scope, "memory_state.sqlite"))
	if err != nil {
		return ""
	}
	defer func() { _ = db.Close() }()
	var repository string
	// An older scope has no such table.
	if err := db.QueryRowContext(ctx, "SELECT repo_key FROM memory_v2_server_store LIMIT 1").Scan(&repository); err != nil {
		slog.Debug("a memory of Grok Build states no repository", "error", err)
	}
	return repository
}

// checkoutOf returns a checkout of a repository whose key ends with the name of the repository. It
// is empty when none has it, and when two repositories have it.
func checkoutOf(ctx context.Context, q agent.NoteQuery, repository string) string {
	if !strings.Contains(repository, "/") || q.RepositoryKey == nil {
		return ""
	}
	var found, foundKey string
	for _, checkouts := range q.Checkouts {
		if len(checkouts) == 0 {
			continue
		}
		key := q.RepositoryKey(ctx, checkouts[0])
		if !strings.HasSuffix(strings.ToLower(key), "/"+strings.ToLower(repository)) || key == foundKey {
			continue
		}
		if found != "" {
			return ""
		}
		found, foundKey = checkouts[0], key
	}
	return found
}
