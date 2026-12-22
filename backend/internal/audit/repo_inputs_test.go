package audit

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// parentSteps matches a run of parent directories, in one path literal or as
// elements of filepath.Join.
var parentSteps = regexp.MustCompile(`"(?:\.\./)+(?:\.\.)?|(?:"\.\.",\s*)+`)

// repoInputExemptions are the test files that leave the module by hand, each
// with the reason.
var repoInputExemptions = map[string]string{
	"internal/audit/repo_inputs_test.go":                            "it holds the examples of this rule",
	"cmd/leapmux/main_docker_test.go":                               "it needs the path before any test runs, and calls TrackRepoInput itself",
	"internal/worker/service/output_notification_transport_test.go": "it writes a report below .tmp, and reads nothing there",
}

// leavesTheModule reports whether a test file in a package that lies depth
// directories below the module root builds a path above that root by hand.
func leavesTheModule(source string, depth int) bool {
	for _, run := range parentSteps.FindAllString(source, -1) {
		if strings.Count(run, "..") > depth {
			return true
		}
	}
	return false
}

// A test reads a file outside the module only through testutil.RepoPath. Go
// repeats the cached result of a test after a change of such a file, and
// RepoPath is what prevents that.
func TestTestsReadRepositoryFilesThroughRepoPath(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	scanned := 0
	leaving := map[string]bool{}
	require.NoError(t, filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		scanned++
		if leavesTheModule(string(source), strings.Count(rel, "/")) {
			leaving[rel] = true
		}
		return nil
	}))
	require.Greater(t, scanned, 200, "the walk scanned suspiciously few test files")
	for rel := range leaving {
		assert.Contains(t, repoInputExemptions, rel, "%s leaves backend/ with a path of its own; use testutil.RepoPath, so that Go does not repeat an old result", rel)
	}
	for rel := range repoInputExemptions {
		assert.True(t, leaving[rel], "%s needs no exemption any more", rel)
	}
}

func TestLeavesTheModule(t *testing.T) {
	t.Parallel()
	for source, want := range map[string]bool{
		`os.ReadFile("../../testdata/a.json")`:                    false,
		`os.ReadFile("../../../testdata/a.json")`:                 true,
		`filepath.Join(wd, "../../..")`:                           true,
		`filepath.Join("..", "..", "worker")`:                     false,
		"filepath.Join(\"..\", \"..\", \"..\",\n\t\"contracts\")": true,
		`filepath.Join(wd, "..", "..", "..", "docker")`:           true,
	} {
		assert.Equal(t, want, leavesTheModule(source, 2), source)
	}
}
