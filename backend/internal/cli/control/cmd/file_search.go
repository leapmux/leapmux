package cmd

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/util/termsanitize"
)

func newFileSearchCommand() *cobra.Command {
	return withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use:     "search <pattern> [path]",
		Aliases: []string{"grep"},
		Short:   "Search text files in a directory on a Worker over E2EE",
		Long: `Search text files under [path] (default: the working directory of this tab)
directly on the Worker over E2EE. Respects .gitignore by default and skips
binary files automatically.`,
		Examples: []cli.Example{
			{Command: `leapmux file search "NewLeaf" /path/to/repo/backend/internal/cli`},
			{Command: `leapmux file search "TODO|FIXME" --regex --glob "**/*.go" -i`},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("glob", "", `restrict matches to paths matching this glob (such as "**/*.go")`)
			fs.Bool("no-ignore", false, "do not skip files excluded by .gitignore")
			fs.Bool("hidden", false, "search hidden dotfiles and dot-directories")
			addWorkerFlag(fs)
			for _, name := range []string{"glob", "no-ignore", "hidden", "worker"} {
				cli.SetFlagGroup(fs, name, "Scope")
			}

			fs.Bool("regex", false, "treat <pattern> as an RE2 regular expression")
			fs.BoolP("ignore-case", "i", false, "match case-insensitively")
			fs.Bool("exhaustive", false, "bypass scan limits for thorough search")
			fs.IntP("limit", "n", 100, "maximum number of matching lines to return (max 1000)")
			for _, name := range []string{"regex", "ignore-case", "exhaustive", "limit"} {
				cli.SetFlagGroup(fs, name, "Match")
			}

			fs.IntP("context", "C", 0, "number of surrounding context lines to include")
			fs.BoolP("files-with-matches", "l", false, "print only matching file paths")
			for _, name := range []string{"context", "files-with-matches"} {
				cli.SetFlagGroup(fs, name, "Output")
			}
		},
		Run: runFileSearch,
	}), commandSshPolicy{ambientWorker: true, temporary: temporarySshAllow})
}

func newFileGlobCommand() *cobra.Command {
	return withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use:     "glob <pattern> [path]",
		Aliases: []string{"find"},
		Short:   "List files matching a glob pattern on a Worker over E2EE",
		Long: `List relative file paths under [path] (default: the working directory of this
tab) matching <pattern> (supports *, ?, [...], and ** multi-directory globs).`,
		Examples: []cli.Example{
			{Command: `leapmux file glob "**/*.go"`},
			{Command: `leapmux file glob "*.proto" /path/to/repo/proto/leapmux/v1`},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.IntP("limit", "n", 200, "maximum number of paths to return (max 2000)")
			addWorkerFlag(fs)
		},
		Run: runFileGlob,
	}), commandSshPolicy{ambientWorker: true, temporary: temporarySshAllow})
}

type fileSearchMatch struct {
	Path          string   `json:"path" table:"PATH"`
	Line          int32    `json:"line" table:"LINE"`
	Text          string   `json:"text" table:"MATCH"`
	ContextBefore []string `json:"context_before,omitempty"`
	ContextAfter  []string `json:"context_after,omitempty"`
}

type fileSearchResult struct {
	Path             string            `json:"path"`
	Hits             []fileSearchMatch `json:"matches"`
	Files            []string          `json:"files,omitempty"`
	Truncated        bool              `json:"truncated"`
	filesWithMatches bool
}

func (r fileSearchResult) RenderText(w io.Writer) error {
	if r.filesWithMatches {
		for _, f := range r.Files {
			if _, err := fmt.Fprintln(w, termsanitize.SingleLine(f)); err != nil {
				return err
			}
		}
		return nil
	}
	for _, m := range r.Hits {
		for _, b := range m.ContextBefore {
			if _, err := fmt.Fprintf(w, "%s- %s\n", termsanitize.SingleLine(m.Path), termsanitize.SingleLine(b)); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintf(w, "%s:%d:%s\n", termsanitize.SingleLine(m.Path), m.Line, termsanitize.SingleLine(m.Text)); err != nil {
			return err
		}
		for _, a := range m.ContextAfter {
			if _, err := fmt.Fprintf(w, "%s- %s\n", termsanitize.SingleLine(m.Path), termsanitize.SingleLine(a)); err != nil {
				return err
			}
		}
	}
	if r.Truncated {
		if _, err := fmt.Fprintf(w, "(truncated at %d matches; pass --limit to show more)\n", len(r.Hits)); err != nil {
			return err
		}
	}
	return nil
}

func (r fileSearchResult) QuietLines() []string {
	if r.filesWithMatches {
		return r.Files
	}
	out := make([]string, 0, len(r.Hits))
	for _, m := range r.Hits {
		out = append(out, fmt.Sprintf("%s:%d", m.Path, m.Line))
	}
	return out
}

func runFileSearch(inv *cli.Invocation) (any, error) {
	pattern := inv.Arg("pattern")
	if pattern == "" {
		return nil, cli.Usagef("pattern is empty")
	}
	if err := checkOptionalPathArg(inv); err != nil {
		return nil, err
	}
	limit, err := inv.Command.Flags().GetInt("limit")
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 1000 {
		return nil, cli.Usagef("--limit must be between 1 and 1000")
	}
	ctxLines, err := inv.Command.Flags().GetInt("context")
	if err != nil {
		return nil, err
	}
	if ctxLines < 0 {
		return nil, cli.Usagef("--context must not be negative")
	}
	s, workerID, err := openWorkerSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	path, err := s.resolveFileDirArg(inv, workerID)
	if err != nil {
		return nil, err
	}

	var globs []string
	if g := strings.TrimSpace(stringFlag(inv, "glob")); g != "" {
		globs = []string{g}
	}
	caseMode := leapmuxv1.SearchCaseMode_SEARCH_CASE_MODE_SENSITIVE
	if boolFlag(inv, "ignore-case") {
		caseMode = leapmuxv1.SearchCaseMode_SEARCH_CASE_MODE_INSENSITIVE
	}

	regexMode := boolFlag(inv, "regex")
	queryMode := leapmuxv1.SearchQueryMode_SEARCH_QUERY_MODE_LITERAL
	if regexMode {
		queryMode = leapmuxv1.SearchQueryMode_SEARCH_QUERY_MODE_REGEX
	}
	req := &leapmuxv1.SearchCodeRequest{
		Common: &leapmuxv1.SearchCommonQuery{
			RawQuery:     pattern,
			QueryMode:    queryMode,
			CaseMode:     caseMode,
			Sort:         leapmuxv1.SearchSort_SEARCH_SORT_SOURCE,
			Limit:        uint32(limit),
			ContextLines: uint32(ctxLines),
			Exhaustive:   boolFlag(inv, "exhaustive"),
		},
		Roots:         []string{path},
		Glob:          globs,
		IncludeHidden: boolFlag(inv, "hidden"),
		NoIgnore:      boolFlag(inv, "no-ignore"),
	}

	out := collectWorkerSearch(s.ctx, s.c, workerID, leapmuxv1connect.WorkerSearchServiceSearchCodeProcedure, req, nil)
	if out.err != nil {
		return nil, out.err
	}

	filesOnly := boolFlag(inv, "files-with-matches")
	matches := make([]fileSearchMatch, 0, len(out.hits))
	var files []string
	for _, h := range out.hits {
		code := h.GetCode()
		var lineText strings.Builder
		for _, seg := range h.GetSnippet() {
			lineText.WriteString(seg.GetText())
		}
		relPath := code.GetRelPath()
		if relPath == "" {
			relPath = h.GetTitle()
		}
		if filesOnly && !slices.Contains(files, relPath) {
			files = append(files, relPath)
		}
		matches = append(matches, fileSearchMatch{
			Path:          relPath,
			Line:          int32(h.GetLocator().GetLine()),
			Text:          lineText.String(),
			ContextBefore: code.GetContextBefore(),
			ContextAfter:  code.GetContextAfter(),
		})
	}
	truncated := out.end != nil && out.end.GetHasMore()
	return fileSearchResult{
		Path:             path,
		Hits:             matches,
		Files:            files,
		Truncated:        truncated,
		filesWithMatches: filesOnly,
	}, nil
}

type fileGlobResult struct {
	Path      string   `json:"path"`
	Paths     []string `json:"paths"`
	Truncated bool     `json:"truncated"`
}

func (r fileGlobResult) RenderText(w io.Writer) error {
	for _, p := range r.Paths {
		if _, err := fmt.Fprintln(w, termsanitize.SingleLine(p)); err != nil {
			return err
		}
	}
	if r.Truncated {
		if _, err := fmt.Fprintf(w, "(truncated at %d paths; pass --limit to show more)\n", len(r.Paths)); err != nil {
			return err
		}
	}
	return nil
}

func (r fileGlobResult) QuietLines() []string {
	return r.Paths
}

func runFileGlob(inv *cli.Invocation) (any, error) {
	pattern := inv.Arg("pattern")
	if pattern == "" {
		return nil, cli.Usagef("pattern is empty")
	}
	if err := checkOptionalPathArg(inv); err != nil {
		return nil, err
	}
	limit, err := inv.Command.Flags().GetInt("limit")
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 2000 {
		return nil, cli.Usagef("--limit must be between 1 and 2000")
	}
	s, workerID, err := openWorkerSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	path, err := s.resolveFileDirArg(inv, workerID)
	if err != nil {
		return nil, err
	}
	var resp leapmuxv1.GlobFilesResponse
	if err := callInnerRPC(s.ctx, s.c, workerID, leapmuxv1connect.WorkerFileServiceGlobFilesProcedure, &leapmuxv1.GlobFilesRequest{
		Path:    path,
		Pattern: pattern,
		Limit:   clampInt32(limit),
	}, &resp); err != nil {
		return nil, err
	}
	paths := resp.GetPaths()
	if paths == nil {
		paths = []string{}
	}
	return fileGlobResult{
		Path:      path,
		Paths:     paths,
		Truncated: resp.GetTruncated(),
	}, nil
}
