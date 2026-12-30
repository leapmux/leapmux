package launchspec

import (
	"errors"
	"strings"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/yamlfile"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
)

// Git holds how a new agent or a new terminal prepares its working folder. It has at most one of its first four values.
type Git struct {
	Worktree Text `json:"worktree,omitzero" yaml:"worktree,omitempty"`
	// UseWorktree is a path, path:<path>, or branch:<branch>.
	UseWorktree Text `json:"use_worktree,omitzero" yaml:"use_worktree,omitempty"`
	Checkout    Text `json:"checkout,omitzero" yaml:"checkout,omitempty"`
	NewBranch   Text `json:"new_branch,omitzero" yaml:"new_branch,omitempty"`
	BaseBranch  Text `json:"base_branch,omitzero" yaml:"base_branch,omitempty"`
}

// ReadGit takes the keys of Git from an object of a file.
func ReadGit(o *yamlfile.Object) Git {
	return Git{
		Worktree:    yamlfile.Take[string](o, keyWorktree),
		UseWorktree: yamlfile.Take[string](o, keyUseWorktree),
		Checkout:    yamlfile.Take[string](o, keyCheckout),
		NewBranch:   yamlfile.Take[string](o, keyNewBranch),
		BaseBranch:  yamlfile.Take[string](o, keyBaseBranch),
	}
}

type keyed struct {
	key   string
	value Text
}

func written(values []keyed) []keyed {
	var out []keyed
	for _, v := range values {
		if v.value.Set {
			out = append(out, v)
		}
	}
	return out
}

func (g *Git) modes() []keyed {
	return []keyed{{keyWorktree, g.Worktree}, {keyUseWorktree, g.UseWorktree}, {keyCheckout, g.Checkout}, {keyNewBranch, g.NewBranch}}
}

// Setup returns the GitSetup, or nil when nobody wrote one. An empty base branch means the current branch.
func (g *Git) Setup(names Names) (*leapmuxv1.GitSetup, error) {
	modes := written(g.modes())
	switch {
	case len(modes) > 1:
		var all []string
		line := 0
		for _, mode := range modes {
			all, line = append(all, names.of(mode.key)), max(line, mode.value.Line)
		}
		return nil, yamlfile.Errorf(line, "%s exclude each other", strings.Join(all, " and "))
	case len(modes) == 0 && g.BaseBranch.Set:
		return nil, yamlfile.Errorf(g.BaseBranch.Line, "%s needs %s or %s", names.of(keyBaseBranch), names.of(keyWorktree), names.of(keyNewBranch))
	case len(modes) == 0:
		return nil, nil
	}
	mode, base := modes[0], g.BaseBranch.V
	// Git refuses white space of ASCII around the name of a branch. Other white space can belong to the name.
	branch := gitutil.TrimRefPadding(mode.value.V)
	if branch == "" {
		return nil, yamlfile.Errorf(mode.value.Line, "%s is empty", names.of(mode.key))
	}
	if base != "" && mode.key != keyWorktree && mode.key != keyNewBranch {
		return nil, yamlfile.Errorf(g.BaseBranch.Line, "%s applies only to %s and %s", names.of(keyBaseBranch), names.of(keyWorktree), names.of(keyNewBranch))
	}
	switch mode.key {
	case keyWorktree:
		return &leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_CreateWorktree{CreateWorktree: &leapmuxv1.GitCreateWorktree{Branch: branch, BaseBranch: base}}}, nil
	case keyUseWorktree:
		selector, err := ParseWorktreeSelector(mode.value.V)
		if err != nil {
			return nil, yamlfile.Errorf(mode.value.Line, "%s", err)
		}
		return &leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_UseWorktree{UseWorktree: selector}}, nil
	case keyCheckout:
		return &leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_CheckoutBranch{CheckoutBranch: branch}}, nil
	default:
		return &leapmuxv1.GitSetup{Mode: &leapmuxv1.GitSetup_CreateBranch{CreateBranch: &leapmuxv1.GitCreateBranch{Name: branch, BaseBranch: base}}}, nil
	}
}

const (
	worktreePathPrefix   = "path:"
	worktreeBranchPrefix = "branch:"
)

// ParseWorktreeSelector reads a path, path:<path>, or branch:<branch>.
func ParseWorktreeSelector(raw string) (*leapmuxv1.GitWorktreeSelector, error) {
	if branch, ok := strings.CutPrefix(raw, worktreeBranchPrefix); ok {
		branch = gitutil.TrimRefPadding(branch)
		if branch == "" {
			return nil, errors.New("the worktree branch is empty")
		}
		return &leapmuxv1.GitWorktreeSelector{Selector: &leapmuxv1.GitWorktreeSelector_Branch{Branch: branch}}, nil
	}
	path, _ := strings.CutPrefix(raw, worktreePathPrefix)
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("the worktree path is empty")
	}
	return &leapmuxv1.GitWorktreeSelector{Selector: &leapmuxv1.GitWorktreeSelector_Path{Path: path}}, nil
}

// gitOf returns the values that Setup turns into setup.
func gitOf(setup *leapmuxv1.GitSetup) Git {
	var g Git
	base := func(branch string) {
		if branch != "" {
			g.BaseBranch = yamlfile.Of(branch)
		}
	}
	switch mode := setup.GetMode().(type) {
	case *leapmuxv1.GitSetup_CreateWorktree:
		g.Worktree = yamlfile.Of(mode.CreateWorktree.GetBranch())
		base(mode.CreateWorktree.GetBaseBranch())
	case *leapmuxv1.GitSetup_UseWorktree:
		if branch, ok := mode.UseWorktree.GetSelector().(*leapmuxv1.GitWorktreeSelector_Branch); ok {
			g.UseWorktree = yamlfile.Of(worktreeBranchPrefix + branch.Branch)
		} else {
			g.UseWorktree = yamlfile.Of(worktreePathPrefix + mode.UseWorktree.GetPath())
		}
	case *leapmuxv1.GitSetup_CheckoutBranch:
		g.Checkout = yamlfile.Of(mode.CheckoutBranch)
	case *leapmuxv1.GitSetup_CreateBranch:
		g.NewBranch = yamlfile.Of(mode.CreateBranch.GetName())
		base(mode.CreateBranch.GetBaseBranch())
	}
	return g
}
