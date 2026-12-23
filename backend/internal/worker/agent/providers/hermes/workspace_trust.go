package hermes

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
	"github.com/leapmux/leapmux/util/pathutil"
)

// Project trust.
//
// Hermes loads the skills of a project, `.hermes/skills` and `.agents/skills`
// under its Git root, only when the profile lists that root in
// `skills.trusted_project_dirs`. Only the classic terminal UI mentions an
// untrusted project, and it asks nothing. LeapMux asks through
// providerkit.WorkspaceTrust when the project holds skills that Hermes does not
// trust. Trust runs `hermes skills trust`, the command that Hermes gives the user
// for it. The running session can then load a skill by its name. Hermes lists the
// skills to the model at the first turn of a conversation, so a conversation that
// already began lists them after `/clear`.
//
// The instruction files of a project, such as AGENTS.md, load in every case. The
// question states the skills alone.

// trustedConfiguration is what the trust controls, as the question states it.
var trustedConfiguration = []string{"skills"}

// trustCommandTimeout limits `hermes skills trust`.
const trustCommandTimeout = 60 * time.Second

// projectSkillDirs are the skill directories of a project.
var projectSkillDirs = []string{filepath.Join(".hermes", "skills"), filepath.Join(".agents", "skills")}

// trustHost is the trust list of the profile.
type trustHost struct{ a *Agent }

var _ providerkit.WorkspaceTrustHost = trustHost{}

// WorkspaceTrusted reports whether Hermes loads the skills of the project. A
// project without skills needs no trust.
func (h trustHost) WorkspaceTrusted() (bool, error) {
	root := projectRoot(h.a.workingDir)
	if root == "" || !hasProjectSkills(root) {
		return true, nil
	}
	config, err := readProfileConfig(h.a.gateway.profile())
	if err != nil {
		return false, err
	}
	if config.Skills.ProjectDiscovery != nil && !*config.Skills.ProjectDiscovery {
		// The user turned the skills of every project off.
		return true, nil
	}
	for _, trusted := range config.Skills.trustedDirs() {
		if sameDirectory(trusted, root) {
			return true, nil
		}
	}
	return false, nil
}

// TrustWorkspace adds the project to the trust list of the profile.
func (h trustHost) TrustWorkspace() error {
	root := projectRoot(h.a.workingDir)
	if root == "" {
		return errors.New("the folder is no longer a Git project")
	}
	if _, err := h.a.cli.command(h.a.ctx, trustCommandTimeout, "skills", "trust", root); err != nil {
		return fmt.Errorf("trust the project in Hermes: %w", err)
	}
	// The command also exits with success when it changed nothing.
	trusted, err := h.WorkspaceTrusted()
	if err != nil {
		return err
	}
	if !trusted {
		return errors.New("the trusted projects of Hermes do not list the project")
	}
	return nil
}

// checkWorkspaceTrust asks the user once for each session.
func (a *Agent) checkWorkspaceTrust() {
	root := projectRoot(a.workingDir)
	if root == "" || a.IsStopped() {
		return
	}
	a.trust.Ask(a.sink, trustHost{a}, a.session(), root, trustedConfiguration)
}

// projectRoot returns the nearest directory with a `.git` entry, as Hermes finds
// it, or "". The home directory is never a project.
func projectRoot(directory string) string {
	current, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return ""
	}
	home, _ := os.UserHomeDir()
	for {
		if _, err := os.Stat(filepath.Join(current, ".git")); err == nil {
			if sameDirectory(current, home) {
				return ""
			}
			return current
		}
		parent := filepath.Dir(current)
		if parent == current {
			return ""
		}
		current = parent
	}
}

// hasProjectSkills reports whether a skill directory of the project holds a
// SKILL.md. Hermes also reads nested categories.
func hasProjectSkills(root string) bool {
	found := errors.New("found")
	for _, name := range projectSkillDirs {
		err := filepath.WalkDir(filepath.Join(root, name), func(_ string, entry fs.DirEntry, err error) error {
			if err != nil {
				return fs.SkipDir
			}
			if !entry.IsDir() && entry.Name() == "SKILL.md" {
				return found
			}
			return nil
		})
		if errors.Is(err, found) {
			return true
		}
	}
	return false
}

// sameDirectory compares two directories that can be spelled in different ways.
func sameDirectory(left, right string) bool {
	if left == "" || right == "" {
		return false
	}
	if pathutil.SamePath(left, right) {
		return true
	}
	leftInfo, leftErr := os.Stat(left)
	rightInfo, rightErr := os.Stat(right)
	return leftErr == nil && rightErr == nil && os.SameFile(leftInfo, rightInfo)
}

// profileConfig is the part of the profile's config.yaml that the agent reads.
// The file can also hold credentials, so nothing may log it.
type profileConfig struct {
	Skills skillsConfig `yaml:"skills"`
}

type skillsConfig struct {
	ProjectDiscovery *bool     `yaml:"project_discovery"`
	Trusted          yaml.Node `yaml:"trusted_project_dirs"`
}

// trustedDirs returns the trusted roots. Hermes accepts one path or a list.
func (c skillsConfig) trustedDirs() []string {
	var list []string
	if c.Trusted.Decode(&list) != nil {
		var single string
		if c.Trusted.Decode(&single) == nil && single != "" {
			list = []string{single}
		}
	}
	home, _ := os.UserHomeDir()
	for index, path := range list {
		list[index] = pathutil.ExpandHome(strings.TrimSpace(os.ExpandEnv(path)), home)
	}
	return list
}

func readProfileConfig(profileHome string) (profileConfig, error) {
	var config profileConfig
	if profileHome == "" {
		return config, errors.New("the Hermes gateway states no profile home")
	}
	raw, err := regularfile.Read(filepath.Join(profileHome, "config.yaml"), regularfile.ConfigLimit)
	if errors.Is(err, fs.ErrNotExist) {
		return config, nil
	}
	if err != nil {
		return config, fmt.Errorf("read the Hermes configuration: %w", err)
	}
	if yaml.Unmarshal(raw, &config) != nil {
		// The parser quotes the line that it cannot read, which can hold a secret.
		return config, errors.New("the Hermes configuration is not valid YAML")
	}
	return config, nil
}
