package providers

import (
	"fmt"
	"go/ast"
	"go/types"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/tools/go/packages"
)

const (
	launchPkgPath      = modulePath + agentTree + "/internal/launch"
	providerkitPkgPath = modulePath + providerTree + "/internal/providerkit"
)

// nonAgentWrapSites lists the production functions under providerTree (outside
// providers/internal) that call launch.Wrap for a non-agent probe rather than
// spawning an agent process. Each entry must exist in the loaded source, so an
// exemption cannot rot after the caller moves or disappears.
var nonAgentWrapSites = map[string]string{
	"zcode.newZCodeStorageQuery": "runs a read-only --prepare-storage probe with the caller's StoredSessionQuery environment",
}

// processlessProviders lists the registered providers that start no process for an
// agent, so they have no launch environment to finalize. The guard fails when one
// of them begins to call launch.Wrap, so an exemption cannot rot.
var processlessProviders = map[string]string{
	"hermes": "attaches to the gateway that the user's hermes installation runs; its short commands go through providerkit.RunCLI, which finalizes the environment itself",
}

type launchFuncInfo struct {
	relPkg                 string
	callsLaunchWrap        bool
	wrapPos                string
	callsFinalizeEnv       bool
	assignsFinalizedCmdEnv bool
	cmdEnvAssignCallees    []string
	callees                []string
}

func typesFuncKey(fn *types.Func) string {
	relPkg := strings.TrimPrefix(fn.Pkg().Path(), modulePath+providerTree+"/")
	if recv := fn.Signature().Recv(); recv != nil {
		receiver := recv.Type()
		if ptr, ok := receiver.(*types.Pointer); ok {
			receiver = ptr.Elem()
		}
		if named, ok := receiver.(*types.Named); ok {
			return fmt.Sprintf("%s.%s.%s", relPkg, named.Obj().Name(), fn.Name())
		}
	}
	return fmt.Sprintf("%s.%s", relPkg, fn.Name())
}

func isExecCmdEnvField(info *types.Info, expr ast.Expr) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Env" {
		return false
	}
	selection, ok := info.Selections[sel]
	if !ok || selection.Kind() != types.FieldVal {
		return false
	}
	recv := selection.Recv()
	if ptr, ok := recv.(*types.Pointer); ok {
		recv = ptr.Elem()
	}
	named, ok := recv.(*types.Named)
	return ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == "os/exec" && named.Obj().Name() == "Cmd"
}

// TestEveryProviderFinalizesItsLaunchEnvironment verifies two invariants across
// all registered providers and the shared ACP base:
//
//  1. Every production function that calls launch.Wrap (outside documented
//     non-agent probes in nonAgentWrapSites) assigns (*os/exec.Cmd).Env from an
//     expression that reaches providerkit.FinalizeAgentEnv, so no provider drops
//     opts.ExtraEnv (LEAPMUX_CONTROL_*), LEAPMUX_WORKER=1, GIT_OPTIONAL_LOCKS=0,
//     or identity scrubbing.
//  2. Every registered provider reaches a finalized launch.Wrap, either in its
//     own package or from its Start function through a shared base such as
//     acp.Start. processlessProviders lists the exceptions.
func TestEveryProviderFinalizesItsLaunchEnvironment(t *testing.T) {
	t.Parallel()

	registered := Registry().Providers()
	require.NotEmpty(t, registered, "the guard proves nothing against an empty registry")

	dirSet := map[string]bool{"acp": true}
	for _, id := range registered {
		dir, ok := providerDirs[id]
		require.Truef(t, ok, "%v has no package directory in providerDirs", id)
		dirSet[dir] = true
	}
	dirs := make([]string, 0, len(dirSet))
	for dir := range dirSet {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)

	patterns := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		patterns = append(patterns, modulePath+providerTree+"/"+dir)
	}
	loaded, err := packages.Load(&packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedSyntax | packages.NeedTypes | packages.NeedTypesInfo,
	}, patterns...)
	require.NoError(t, err)
	require.Len(t, loaded, len(patterns))

	graph := map[string]*launchFuncInfo{}
	providerPrefix := modulePath + providerTree + "/"
	internalPrefix := providerPrefix + "internal/"

	for _, pkg := range loaded {
		require.Empty(t, pkg.Errors, "%s must type-check", pkg.PkgPath)
		relPkg := strings.TrimPrefix(pkg.PkgPath, providerPrefix)
		for _, file := range pkg.Syntax {
			for _, decl := range file.Decls {
				fnDecl, ok := decl.(*ast.FuncDecl)
				if !ok {
					// Fail if launch.Wrap is called outside any function declaration
					// (e.g. in a package-level var initializer).
					ast.Inspect(decl, func(node ast.Node) bool {
						ident, ok := node.(*ast.Ident)
						if !ok {
							return true
						}
						if fn, ok := pkg.TypesInfo.Uses[ident].(*types.Func); ok &&
							fn.Pkg() != nil && fn.Pkg().Path() == launchPkgPath && fn.Name() == "Wrap" {
							assert.Failf(t, "unexpected top-level launch.Wrap",
								"%s calls launch.Wrap outside a function declaration", pkg.Fset.Position(ident.Pos()))
						}
						return true
					})
					continue
				}
				fnObj, ok := pkg.TypesInfo.Defs[fnDecl.Name].(*types.Func)
				if !ok || fnDecl.Body == nil {
					continue
				}
				key := typesFuncKey(fnObj)
				info := graph[key]
				if info == nil {
					info = &launchFuncInfo{relPkg: relPkg}
					graph[key] = info
				}
				seenCallee := map[string]bool{}
				seenCmdEnvCallee := map[string]bool{}
				ast.Inspect(fnDecl.Body, func(node ast.Node) bool {
					if assign, ok := node.(*ast.AssignStmt); ok && len(assign.Lhs) == len(assign.Rhs) {
						for i, lhs := range assign.Lhs {
							if !isExecCmdEnvField(pkg.TypesInfo, lhs) {
								continue
							}
							ast.Inspect(assign.Rhs[i], func(rhsNode ast.Node) bool {
								ident, ok := rhsNode.(*ast.Ident)
								if !ok {
									return true
								}
								used, ok := pkg.TypesInfo.Uses[ident].(*types.Func)
								if !ok || used.Pkg() == nil {
									return true
								}
								usedPkg := used.Pkg().Path()
								if usedPkg == providerkitPkgPath && used.Name() == "FinalizeAgentEnv" {
									info.assignsFinalizedCmdEnv = true
									return true
								}
								if strings.HasPrefix(usedPkg, providerPrefix) && !strings.HasPrefix(usedPkg, internalPrefix) {
									calleeKey := typesFuncKey(used)
									if !seenCmdEnvCallee[calleeKey] {
										seenCmdEnvCallee[calleeKey] = true
										info.cmdEnvAssignCallees = append(info.cmdEnvAssignCallees, calleeKey)
									}
								}
								return true
							})
						}
					}
					ident, ok := node.(*ast.Ident)
					if !ok {
						return true
					}
					used, ok := pkg.TypesInfo.Uses[ident].(*types.Func)
					if !ok || used.Pkg() == nil {
						return true
					}
					usedPkg := used.Pkg().Path()
					if usedPkg == launchPkgPath && used.Name() == "Wrap" {
						info.callsLaunchWrap = true
						if info.wrapPos == "" {
							info.wrapPos = pkg.Fset.Position(ident.Pos()).String()
						}
						return true
					}
					if usedPkg == providerkitPkgPath && used.Name() == "FinalizeAgentEnv" {
						info.callsFinalizeEnv = true
						return true
					}
					if strings.HasPrefix(usedPkg, providerPrefix) && !strings.HasPrefix(usedPkg, internalPrefix) {
						calleeKey := typesFuncKey(used)
						if !seenCallee[calleeKey] {
							seenCallee[calleeKey] = true
							info.callees = append(info.callees, calleeKey)
						}
					}
					return true
				})
			}
		}
	}

	reachesFinalizeEnv := func(startKey string) bool {
		visited := map[string]bool{startKey: true}
		queue := []string{startKey}
		for len(queue) > 0 {
			curr := queue[0]
			queue = queue[1:]
			info := graph[curr]
			if info == nil {
				continue
			}
			if info.callsFinalizeEnv {
				return true
			}
			for _, next := range info.callees {
				if !visited[next] {
					visited[next] = true
					queue = append(queue, next)
				}
			}
		}
		return false
	}

	assignsFinalizedEnv := func(info *launchFuncInfo) bool {
		if info.assignsFinalizedCmdEnv {
			return true
		}
		for _, callee := range info.cmdEnvAssignCallees {
			if reachesFinalizeEnv(callee) {
				return true
			}
		}
		return false
	}

	seenExempt := map[string]bool{}
	finalizedWrapByPkg := map[string]bool{}
	finalizedWrapKeys := map[string]bool{}
	agentWrapCount := 0

	keys := make([]string, 0, len(graph))
	for k := range graph {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, key := range keys {
		info := graph[key]
		if !info.callsLaunchWrap {
			continue
		}
		if _, exempt := nonAgentWrapSites[key]; exempt {
			seenExempt[key] = true
			continue
		}
		agentWrapCount++
		if assert.Truef(t, assignsFinalizedEnv(info),
			"%s (%s) calls launch.Wrap without assigning cmd.Env through providerkit.FinalizeAgentEnv; apply providerkit.FinalizeAgentEnv(prepared.Cmd.Environ(), opts) before starting the process",
			key, info.wrapPos) {
			finalizedWrapByPkg[info.relPkg] = true
			finalizedWrapKeys[key] = true
		}
	}

	// Grok and Devin share one ACP launch site. Hermes uses its gateway.
	require.GreaterOrEqual(t, agentWrapCount, 13, "the scan missed an agent launch site")
	for key := range nonAgentWrapSites {
		assert.Truef(t, seenExempt[key], "nonAgentWrapSites lists %s, which no longer calls launch.Wrap; remove the stale exemption", key)
	}

	reachesFinalizedWrap := func(startKey string) bool {
		visited := map[string]bool{startKey: true}
		queue := []string{startKey}
		for len(queue) > 0 {
			curr := queue[0]
			queue = queue[1:]
			if finalizedWrapKeys[curr] {
				return true
			}
			info := graph[curr]
			if info == nil {
				continue
			}
			for _, next := range info.callees {
				if !visited[next] {
					visited[next] = true
					queue = append(queue, next)
				}
			}
		}
		return false
	}

	for _, id := range registered {
		dir := providerDirs[id]
		hasFinalizedLaunch := finalizedWrapByPkg[dir] || reachesFinalizedWrap(dir+".Start")
		if _, processless := processlessProviders[dir]; processless {
			assert.Falsef(t, hasFinalizedLaunch, "processlessProviders lists %s, which launches a process; remove the stale exemption", dir)
			continue
		}
		assert.Truef(t, hasFinalizedLaunch,
			"provider %v (%s) does not launch through a path that calls providerkit.FinalizeAgentEnv", id, dir)
	}
}
