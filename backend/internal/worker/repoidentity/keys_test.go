package repoidentity

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

func noAlias(host string) string { return host }

type normalizeCases struct {
	Cases []struct {
		Name string `json:"name"`
		URL  string `json:"url"`
		// SSHHosts is what the configuration of ssh says about short names.
		SSHHosts map[string]string `json:"sshHosts"`
		Key      string            `json:"key"`
		Path     string            `json:"path"`
	} `json:"cases"`
}

func TestNormalize_Conformance(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(testutil.RepoPath(t, "testdata", "repository_key_conformance.json"))
	require.NoError(t, err)
	var fixture normalizeCases
	require.NoError(t, json.Unmarshal(raw, &fixture))
	require.NotEmpty(t, fixture.Cases)
	for _, c := range fixture.Cases {
		key, path := Normalize(c.URL, func(host string) string {
			if real, ok := c.SSHHosts[host]; ok {
				return real
			}
			return host
		})
		assert.Equal(t, c.Key, key, c.Name)
		assert.Equal(t, c.Path, path, c.Name)
	}
}

func TestNormalize_ALongKey(t *testing.T) {
	t.Parallel()
	long := "example.com/" + strings.Repeat("x", contracts.MemoryLimitsRepositoryKeyMaxBytes-len("example.com/"))
	key, _ := Normalize("https://"+long, noAlias)
	assert.Equal(t, long, key)
	key, _ = Normalize("https://"+long+"x", noAlias)
	assert.Empty(t, key)
}

func TestWithoutCredentials(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"https://user:secret@github.com/acme/api.git": "https://github.com/acme/api.git",
		"https://token@github.com/acme/api":           "https://github.com/acme/api",
		"HTTP://a:b@c@example.com/x":                  "HTTP://example.com/x",
		"https://github.com/acme/a@b":                 "https://github.com/acme/a@b",
		"https://user:secret@example.com":             "https://example.com",
		"https://user:secret@example.com?x=@":         "https://example.com?x=@",
		"ssh://git@github.com/acme/api":               "ssh://git@github.com/acme/api",
		"ssh://git:secret@example.com:2222/acme/api":  "ssh://git@example.com:2222/acme/api",
		"ssh://git:a:b@c@example.com/acme/api":        "ssh://git@example.com/acme/api",
		"ssh://:secret@example.com/acme/api":          "ssh://example.com/acme/api",
		"ssh://example.com/acme/a:b@c":                "ssh://example.com/acme/a:b@c",
		"ftp://user:secret@example.com/acme/api":      "ftp://user@example.com/acme/api",
		"gcrypt::https://user:secret@example.com/api": "gcrypt::https://example.com/api",
		"gcrypt::ssh://git:secret@example.com/api":    "gcrypt::ssh://git@example.com/api",
		"gcrypt::git@example.com:acme/api":            "gcrypt::git@example.com:acme/api",
		"a::b::https://user:secret@example.com/api":   "a::b::https://example.com/api",
		"file:///srv/git/a:b@c":                       "file:///srv/git/a:b@c",
		"git@github.com:acme/api":                     "git@github.com:acme/api",
		"/srv/git/a@b.git":                            "/srv/git/a@b.git",
		"https://user:pa/ss@host/a/b":                 "https://host/a/b",
		"ssh://user:pa/ss@host/a/b":                   "ssh://user@host/a/b",
		"user:secret@host:a/b":                        "user@host:a/b",
		"me:sec/ret@github.com:acme/app":              "me@github.com:acme/app",
		"gcrypt::user:secret@host:a/b":                "gcrypt::user@host:a/b",
		"https://example.com:8080/acme/a@b":           "https://example.com:8080/acme/a@b",
		"":                                            "",
	} {
		assert.Equal(t, want, WithoutCredentials(in), in)
	}
}

func TestNormalize_RejectsCredentialsWithSlashOrSCPPassword(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		"user:secret@host:a/b",
		"me:sec/ret@github.com:acme/app",
		"https://user:pa/ss@host/a/b",
	} {
		key, local := Normalize(raw, noAlias)
		assert.Empty(t, key, raw)
		assert.Empty(t, local, raw)
	}
}

// gitSource reads from real repositories, as gitutil does. Git finds the Git directory of a place by
// itself, because no test uses a bare repository with a configuration that forbids it.
func gitSource(t *testing.T) Source {
	t.Helper()
	output := func(ctx context.Context, folder string, args ...string) (string, error) {
		out, err := exec.CommandContext(ctx, "git", append([]string{"-C", folder}, args...)...).Output()
		return strings.TrimSpace(string(out)), err
	}
	return Source{
		Remotes: func(ctx context.Context, place Place) ([]Remote, error) {
			folder := place.Path
			names, err := output(ctx, folder, "remote")
			if err != nil {
				return nil, ErrNoRepository
			}
			if names == "" {
				return nil, nil
			}
			var remotes []Remote
			for name := range strings.SplitSeq(names, "\n") {
				url, err := output(ctx, folder, "remote", "get-url", name)
				require.NoError(t, err)
				remotes = append(remotes, Remote{Name: name, URL: url})
			}
			return remotes, nil
		},
		CommonGitDir: func(ctx context.Context, place Place) (string, error) {
			return output(ctx, place.Path, "rev-parse", "--path-format=absolute", "--git-common-dir")
		},
		FindGitDir: func(_ context.Context, path string) (string, error) { return FindGitDir(path) },
	}
}

func git(t *testing.T, folder string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", folder, "-c", "protocol.file.allow=always"}, args...)...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
}

func repository(t *testing.T, remotes ...string) string {
	t.Helper()
	folder := testutil.NewGitRepo(t)
	for i := 0; i < len(remotes); i += 2 {
		git(t, folder, "remote", "add", remotes[i], remotes[i+1])
	}
	return folder
}

func keysOf(t *testing.T, src Source, folder string) []string {
	t.Helper()
	keys, err := Keys(t.Context(), src, folder)
	require.NoError(t, err)
	return keys
}

func mainKeyOf(t *testing.T, src Source, folder string) string {
	t.Helper()
	key, err := MainKey(t.Context(), src, folder)
	require.NoError(t, err)
	return key
}

// After a failure of Git, nobody can say which key a repository has. An empty result would say that
// it has none, and a new ID would then hide the real one.
func TestKeys_GitFails(t *testing.T) {
	t.Parallel()
	folder := repository(t, "origin", "https://github.com/acme/api")
	works := gitSource(t)
	failure := errors.New("bad config line 1")
	for name, src := range map[string]Source{
		"it reads no remote": {CommonGitDir: works.CommonGitDir, Remotes: func(context.Context, Place) ([]Remote, error) { return nil, failure }},
		"it finds no Git directory": {
			Remotes:      func(context.Context, Place) ([]Remote, error) { return nil, nil },
			CommonGitDir: func(context.Context, Place) (string, error) { return "", failure },
		},
		"it reads no remote of the source": {
			CommonGitDir: works.CommonGitDir,
			FindGitDir:   func(_ context.Context, path string) (string, error) { return path, nil },
			Remotes: func(_ context.Context, place Place) ([]Remote, error) {
				if place.Path == folder {
					return []Remote{{Name: "origin", URL: "/srv/git/api.git"}}, nil
				}
				return nil, failure
			},
		},
		"it cannot look at the source": {
			CommonGitDir: works.CommonGitDir,
			FindGitDir:   func(context.Context, string) (string, error) { return "", failure },
			Remotes: func(context.Context, Place) ([]Remote, error) {
				return []Remote{{Name: "origin", URL: "/srv/git/api.git"}}, nil
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			keys, err := Keys(t.Context(), src, folder)
			assert.Empty(t, keys)
			require.ErrorIs(t, err, failure)
			key, err := MainKey(t.Context(), src, folder)
			assert.Empty(t, key)
			require.ErrorIs(t, err, failure)
			_, err = EnsureKey(t.Context(), src, folder)
			require.ErrorIs(t, err, failure)
			require.NotErrorIs(t, err, ErrNoRepository)
			assert.NoFileExists(t, localIDPath(filepath.Join(folder, ".git")))
		})
	}
}

func TestKeys_Remotes(t *testing.T) {
	t.Parallel()
	const own, source, other = "git@github.com:me/api.git", "https://github.com/acme/api", "https://git.example.com/team/api"
	for name, c := range map[string]struct {
		remotes []string
		want    []string
	}{
		"only origin":                  {[]string{"origin", source}, []string{"github.com/acme/api"}},
		"a fork":                       {[]string{"origin", own, "upstream", source}, []string{"github.com/acme/api", "github.com/me/api"}},
		"the same repository twice":    {[]string{"origin", "git@github.com:Acme/Api.git", "upstream", source}, []string{"github.com/acme/api"}},
		"another name alone":           {[]string{"company", other}, []string{"git.example.com/team/api"}},
		"two other names":              {[]string{"company", other, "mirror", source}, nil},
		"origin counts before another": {[]string{"company", other, "origin", source}, []string{"github.com/acme/api"}},
		"a URL that says nothing":      {[]string{"origin", "https://github.com/"}, nil},
		"no remote":                    {nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			folder := repository(t, c.remotes...)
			assert.Equal(t, c.want, keysOf(t, gitSource(t), folder))
			main := ""
			if len(c.want) > 0 {
				main = c.want[0]
			}
			assert.Equal(t, main, mainKeyOf(t, gitSource(t), folder))
			assert.NoFileExists(t, localIDPath(filepath.Join(folder, ".git")), "a read creates nothing")
		})
	}
	assert.Empty(t, keysOf(t, gitSource(t), t.TempDir()), "outside of a repository")
}

// Each status of each checkout reads the main key, so a usual remote must not cost a second Git command.
func TestMainKey_AsksGitOnceForAUsualRemote(t *testing.T) {
	t.Parallel()
	var calls []string
	src := Source{
		Remotes: func(context.Context, Place) ([]Remote, error) {
			calls = append(calls, "remotes")
			return []Remote{{Name: "origin", URL: "https://github.com/acme/api"}}, nil
		},
		CommonGitDir: func(context.Context, Place) (string, error) {
			calls = append(calls, "common dir")
			return "", nil
		},
		FindGitDir: func(context.Context, string) (string, error) {
			calls = append(calls, "find")
			return "", nil
		},
	}
	assert.Equal(t, "github.com/acme/api", mainKeyOf(t, src, "/src/api"))
	assert.Equal(t, []string{"remotes"}, calls)
}

func TestEnsureKey_ALocalID(t *testing.T) {
	t.Parallel()
	src := gitSource(t)
	folder := repository(t)
	key, err := EnsureKey(t.Context(), src, folder)
	require.NoError(t, err)
	assert.True(t, IsLocal(key))
	assert.True(t, id.IsGenerated(strings.TrimPrefix(key, localPrefix)))
	assert.Equal(t, []string{key}, keysOf(t, src, folder))
	again, err := EnsureKey(t.Context(), src, folder)
	require.NoError(t, err)
	assert.Equal(t, key, again)

	other := repository(t)
	forgotten, err := EnsureKey(t.Context(), src, other)
	require.NoError(t, err)
	gitDir := filepath.Join(other, ".git")
	require.NoError(t, ForgetLocalID(gitDir, key), "the ID of another repository")
	assert.Equal(t, []string{forgotten}, keysOf(t, src, other))
	for range 2 { // The second call has nothing to do.
		require.NoError(t, ForgetLocalID(gitDir, forgotten))
		assert.Empty(t, keysOf(t, src, other))
	}
	next, err := EnsureKey(t.Context(), src, other)
	require.NoError(t, err)
	assert.NotEqual(t, forgotten, next, "the memory under the old ID never comes back")

	moved := filepath.Join(t.TempDir(), "moved")
	require.NoError(t, os.Rename(folder, moved))
	assert.Equal(t, key, mainKeyOf(t, src, moved), "the ID moves with the folder")

	git(t, moved, "remote", "add", "origin", "https://github.com/acme/api")
	assert.Equal(t, []string{"github.com/acme/api", key}, keysOf(t, src, moved), "a remote that arrives later is the main key, and the old one stays")
	ensured, err := EnsureKey(t.Context(), src, moved)
	require.NoError(t, err)
	assert.Equal(t, "github.com/acme/api", ensured)
	assert.False(t, IsLocal(ensured))

	_, err = EnsureKey(t.Context(), src, t.TempDir())
	assert.ErrorIs(t, err, ErrNoRepository, "outside of a repository")
}

func TestEnsureKey_AtTheSameMoment(t *testing.T) {
	t.Parallel()
	folder := repository(t)
	src := gitSource(t)
	keys := make([]string, 8)
	var wg sync.WaitGroup
	for i := range keys {
		wg.Go(func() { keys[i], _ = EnsureKey(t.Context(), src, folder) })
	}
	wg.Wait()
	for _, key := range keys {
		assert.Equal(t, keys[0], key)
	}
	assert.NotEmpty(t, keys[0])
}

func TestKeys_ADamagedID(t *testing.T) {
	t.Parallel()
	folder := repository(t)
	path := localIDPath(filepath.Join(folder, ".git"))
	require.NoError(t, os.Mkdir(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("../../evil\n"), 0o600))
	assert.Empty(t, keysOf(t, gitSource(t), folder))
	key, err := EnsureKey(t.Context(), gitSource(t), folder)
	require.NoError(t, err)
	assert.Equal(t, key, mainKeyOf(t, gitSource(t), folder))
}

// One repository has one key, in each of its checkouts and in each clone of its path.
func TestKeys_WorktreesClonesAndSubmodules(t *testing.T) {
	t.Parallel()
	src := gitSource(t)
	key := func(folder string) string { return mainKeyOf(t, src, folder) }

	main := repository(t)
	ensured, err := EnsureKey(t.Context(), src, main)
	require.NoError(t, err)
	worktree := filepath.Join(t.TempDir(), "worktree")
	git(t, main, "worktree", "add", worktree)
	assert.Equal(t, ensured, key(worktree), "a linked worktree")
	folder := filepath.Join(main, "a", "b")
	require.NoError(t, os.MkdirAll(folder, 0o755))
	assert.Equal(t, ensured, key(folder), "a folder below the top")

	clone := filepath.Join(t.TempDir(), "clone")
	git(t, main, "clone", main, clone)
	assert.Equal(t, ensured, key(clone), "a clone of a path")
	git(t, clone, "remote", "set-url", "origin", testutil.LocalGitFileURL(main))
	assert.Equal(t, ensured, key(clone))
	relative, err := filepath.Rel(clone, main)
	require.NoError(t, err)
	git(t, clone, "remote", "set-url", "origin", filepath.ToSlash(relative))
	assert.Equal(t, ensured, key(clone))
	below := filepath.Join(clone, "x")
	require.NoError(t, os.Mkdir(below, 0o755))
	assert.Equal(t, ensured, key(below), "Git reads a relative path from the top")

	module := repository(t)
	git(t, main, "submodule", "add", module, "module")
	git(t, main, "commit", "-m", "Add the module")
	inMain := filepath.Join(main, "module")
	assert.NotEqual(t, ensured, key(inMain), "a submodule is another repository")
	ensuredModule, err := EnsureKey(t.Context(), src, inMain)
	require.NoError(t, err)
	assert.Equal(t, ensuredModule, key(module), "the ID belongs to the source")
	git(t, worktree, "merge", "--ff-only", "main")
	git(t, worktree, "submodule", "update", "--init")
	assert.Equal(t, ensuredModule, key(filepath.Join(worktree, "module")), "the same submodule in a worktree")
}

func TestEnsureKey_AClone(t *testing.T) {
	t.Parallel()
	src := gitSource(t)
	source := repository(t)
	clones := []string{filepath.Join(t.TempDir(), "one"), filepath.Join(t.TempDir(), "two")}
	for _, clone := range clones {
		git(t, source, "clone", source, clone)
	}
	one, err := EnsureKey(t.Context(), src, clones[0])
	require.NoError(t, err)
	assert.Equal(t, []string{one}, keysOf(t, src, clones[1]), "both clones belong to one repository")
	assert.Equal(t, []string{one}, keysOf(t, src, source))
}

// A remote can point at itself, or two repositories at each other.
func TestKeys_ACircle(t *testing.T) {
	t.Parallel()
	src := gitSource(t)
	one, two := repository(t), repository(t)
	git(t, one, "remote", "add", "origin", two)
	git(t, two, "remote", "add", "origin", one)
	assert.Empty(t, keysOf(t, src, one))
	key, err := EnsureKey(t.Context(), src, one)
	require.NoError(t, err)
	assert.Equal(t, key, mainKeyOf(t, src, one))
	assert.Equal(t, key, mainKeyOf(t, src, two))

	gone := repository(t, "origin", filepath.Join(t.TempDir(), "deleted"))
	key, err = EnsureKey(t.Context(), src, gone)
	require.NoError(t, err, "a clone whose source is gone keeps an ID of its own")
	assert.Equal(t, key, mainKeyOf(t, src, gone))
}

func TestHostResolver(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	calls := map[string]int{}
	fails := true
	r := &hostResolver{now: func() time.Time { return now }, read: func(ctx context.Context, host string) (string, error) {
		calls[host]++
		if fails {
			return "", errors.New("no ssh")
		}
		return "github.com", nil
	}}
	assert.Equal(t, "work", r.resolve(t.Context(), "work"), "a failure keeps the name")
	assert.Equal(t, "work", r.resolve(t.Context(), "work"))
	assert.Equal(t, 1, calls["work"], "it does not run for each status")
	now, fails = now.Add(sshHostRetry), false
	assert.Equal(t, "github.com", r.resolve(t.Context(), "work"))
	now, fails = now.Add(time.Hour), true
	assert.Equal(t, "github.com", r.resolve(t.Context(), "work"))
	assert.Equal(t, 2, calls["work"])

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	assert.Equal(t, "home", r.resolve(canceled, "home"))
	fails = false
	assert.Equal(t, "github.com", r.resolve(t.Context(), "home"), "the end of one caller says nothing about the host")
}

func TestReadSSHHost(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for ssh is a shell script")
	}
	dir := t.TempDir()
	testutil.WriteExecutable(t, filepath.Join(dir, "ssh"), "#!/bin/sh\nprintf '%s\\n' \"$@\" > \""+dir+"/args\"\necho 'user me'\necho 'hostname github.com'\necho 'port 22'\n")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	host, err := readSSHHost(t.Context(), "work")
	require.NoError(t, err)
	assert.Equal(t, "github.com", host)
	args, err := os.ReadFile(filepath.Join(dir, "args"))
	require.NoError(t, err)
	assert.Equal(t, "-G\n--\nwork\n", string(args))

	// A command of `Match exec` that never ends.
	testutil.WriteExecutable(t, filepath.Join(dir, "ssh"), "#!/bin/sh\nsleep 60 &\nwait\n")
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err = readSSHHost(ctx, "work")
	assert.Error(t, err)
	assert.Less(t, time.Since(started), 10*time.Second)
}
