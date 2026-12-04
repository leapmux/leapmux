package cmd

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/repopaths"
)

// browserRefHelp states the form of a <ref> argument.
const browserRefHelp = `A ref from a snapshot, such as "e5" or "@e5".`

// runBrowserInspect sends req to InspectBrowser under the deadline of
// browserReadBudget, with the tab and the page that the flags of inv address,
// and its --approval-timeout.
func runBrowserInspect(inv *cli.Invocation, req *leapmuxv1.InspectBrowserRequest) (*leapmuxv1.InspectBrowserResponse, error) {
	approvalTimeout, err := browserApprovalTimeout(inv)
	if err != nil {
		return nil, err
	}
	b, err := openBrowserCall(inv, browserLimit(browserReadBudget(approvalTimeout)))
	if err != nil {
		return nil, err
	}
	defer b.close()
	return b.inspect(req)
}

func newBrowserSnapshotLeaf() *cobra.Command {
	return browserLeaf(cli.Leaf{
		Use:   "snapshot",
		Short: "Print the page as a text outline, with a ref for each element to act on",
		Long: `Print the page as a text outline of its accessibility tree, with a ref
such as e5 for each element to act on.

A ref stays valid until its frame navigates; then run snapshot again. A
truncated snapshot ends with a line that says how to narrow it: --interactive
keeps the interactive elements, --ref limits it to a subtree, and --depth
limits its depth.`,
		QuietUnsupported: true,
		Examples: []cli.Example{
			{Command: "leapmux browser snapshot -i"},
			{Comment: "Print only the form that ref e12 starts.", Command: "leapmux browser snapshot --ref e12 --depth 3"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.BoolP("interactive", "i", false, "keep only the interactive elements and the named elements around them")
			fs.String("ref", "", "print only the subtree of this ref")
			fs.Int32("depth", 0, "maximum depth of the outline; 0 has no limit")
			fs.Int32("max-chars", 0, "maximum size of the outline in characters; 0 selects 20000, and the Worker allows at most 100000")
			addBrowserReadFlags(fs)
		},
		Run: func(inv *cli.Invocation) (any, error) {
			query := &leapmuxv1.BrowserSnapshotQuery{InteractiveOnly: boolFlag(inv, "interactive")}
			if inv.Changed("ref") {
				ref, err := parseBrowserRef(stringFlag(inv, "ref"))
				if err != nil {
					return nil, err
				}
				query.Ref = ref
			}
			var err error
			if query.Depth, err = nonNegativeIntFlag(inv, "depth"); err != nil {
				return nil, err
			}
			if query.MaxChars, err = nonNegativeIntFlag(inv, "max-chars"); err != nil {
				return nil, err
			}
			resp, err := runBrowserInspect(inv, &leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_Snapshot{Snapshot: query}})
			if err != nil {
				return nil, err
			}
			return browserSnapshotResult{
				Target:    browserTargetViewOf(resp.GetTarget()),
				Snapshot:  resp.GetSnapshot().GetText(),
				Truncated: resp.GetSnapshot().GetTruncated(),
				Hint:      resp.GetSnapshot().GetHint(),
			}, nil
		},
	})
}

func newBrowserFindLeaf() *cobra.Command {
	return browserLeaf(cli.Leaf{
		Use:   "find <text>",
		Short: "Find elements whose accessible name or text holds a text, with their refs",
		Args: map[string]string{
			"text": "A case-insensitive part of the accessible name or the text of the element.",
		},
		Examples: []cli.Example{
			{Command: `leapmux browser find "Sign in"`},
			{Comment: "Find only buttons.", Command: "leapmux browser find save --role button"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("role", "", "keep only the elements of this ARIA role, such as button or link")
			fs.Int32("limit", 0, "maximum number of elements; 0 selects 20, and the Worker allows at most 100")
			addBrowserReadFlags(fs)
		},
		Run: func(inv *cli.Invocation) (any, error) {
			text := strings.TrimSpace(inv.Arg("text"))
			if text == "" {
				return nil, cli.Usagef("the text is empty")
			}
			limit, err := nonNegativeIntFlag(inv, "limit")
			if err != nil {
				return nil, err
			}
			resp, err := runBrowserInspect(inv, &leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_Find{
				Find: &leapmuxv1.BrowserFindQuery{Text: text, Role: strings.TrimSpace(stringFlag(inv, "role")), Limit: limit},
			}})
			if err != nil {
				return nil, err
			}
			return browserFindResultOf(resp), nil
		},
	})
}

// browserReadLeafSpec declares one leaf of `get` or `is`.
type browserReadLeafSpec struct {
	use     string
	short   string
	field   leapmuxv1.BrowserReadField
	example string
}

// newBrowserReadLeaf builds a leaf that reads one field of an element, or the
// selected text of the page.
func newBrowserReadLeaf(spec browserReadLeafSpec) *cobra.Command {
	args := map[string]string{}
	specs := cli.ParseArgSpecs(spec.use)
	for _, arg := range specs {
		switch arg.Name {
		case "ref":
			args["ref"] = browserRefHelp
		case "name":
			args["name"] = "The name of the attribute, such as href."
		}
	}
	return browserLeaf(cli.Leaf{
		Use:              spec.use,
		Short:            spec.short,
		Args:             args,
		QuietUnsupported: true,
		Examples:         []cli.Example{{Command: spec.example}},
		Flags:            addBrowserReadFlags,
		Run: func(inv *cli.Invocation) (any, error) {
			query := &leapmuxv1.BrowserReadQuery{Field: spec.field}
			if _, ok := args["ref"]; ok {
				ref, err := parseBrowserRef(inv.Arg("ref"))
				if err != nil {
					return nil, err
				}
				query.Ref = ref
			}
			if _, ok := args["name"]; ok {
				query.Attribute = strings.TrimSpace(inv.Arg("name"))
				if query.Attribute == "" {
					return nil, cli.Usagef("the attribute name is empty")
				}
			}
			resp, err := runBrowserInspect(inv, &leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_Read{Read: query}})
			if err != nil {
				return nil, err
			}
			return browserReadResultOf(query, resp), nil
		},
	})
}

func newBrowserGetCommand() *cobra.Command {
	return cli.Group("get", "Read the text, the value, an attribute, or the box of an element, or the selected text",
		newBrowserReadLeaf(browserReadLeafSpec{"text <ref>", "Print the text of an element", leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_TEXT, "leapmux browser get text e5"}),
		newBrowserReadLeaf(browserReadLeafSpec{"value <ref>", "Print the value of a field", leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VALUE, "leapmux browser get value e3"}),
		newBrowserReadLeaf(browserReadLeafSpec{"attr <name> <ref>", "Print an attribute of an element", leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ATTRIBUTE, "leapmux browser get attr href e7"}),
		newBrowserReadLeaf(browserReadLeafSpec{"box <ref>", "Print the box of an element in CSS pixels of the viewport", leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_BOX, "leapmux browser get box e5"}),
		newBrowserReadLeaf(browserReadLeafSpec{"selection", "Print the text that the page selects", leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_SELECTION, "leapmux browser get selection"}),
	)
}

func newBrowserIsCommand() *cobra.Command {
	return cli.Group("is", "Print whether an element is visible, enabled, or checked",
		newBrowserReadLeaf(browserReadLeafSpec{"visible <ref>", "Print whether an element is visible", leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VISIBLE, "leapmux browser is visible e5"}),
		newBrowserReadLeaf(browserReadLeafSpec{"enabled <ref>", "Print whether an element is enabled", leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ENABLED, "leapmux browser is enabled e5"}),
		newBrowserReadLeaf(browserReadLeafSpec{"checked <ref>", "Print whether a checkbox or a radio button is checked", leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_CHECKED, "leapmux browser is checked e4"}),
	)
}

func newBrowserScreenshotLeaf() *cobra.Command {
	return browserLeaf(cli.Leaf{
		Use:   "screenshot [ref]",
		Short: "Save an image of the viewport, the whole page, or an element to a file",
		Long: `Save an image of the viewport, the whole page, or an element to a file, and
print its path.

Without --out, the file goes to .leapmux/tmp/browser/ under the top level of the
git repository of the current directory, or under the current directory
outside a repository. LeapMux adds .leapmux/tmp/ to .git/info/exclude.`,
		Args: map[string]string{
			"ref": "The element to clip the image to (default: the viewport). " + browserRefHelp,
		},
		Examples: []cli.Example{
			{Command: "leapmux browser screenshot"},
			{Comment: "Save the whole page as a JPEG to a chosen file.", Command: "leapmux browser screenshot --full-page --jpeg --out page.jpg"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Bool("full-page", false, "capture the whole page, not only the viewport")
			fs.Bool("jpeg", false, "save a JPEG instead of a PNG")
			fs.Int32("quality", 0, "JPEG quality from 1 to 100 (default: 80)")
			fs.Int32("max-width", 0, "scale the image down to at most this width in pixels; 0 selects 1568")
			fs.String("out", "", "file to write (default: a new file in .leapmux/tmp/browser/)")
			for _, name := range []string{"full-page", "jpeg", "quality", "max-width", "out"} {
				cli.SetFlagGroup(fs, name, "Image")
			}
			addBrowserReadFlags(fs)
		},
		Run: runBrowserScreenshot,
	})
}

func runBrowserScreenshot(inv *cli.Invocation) (any, error) {
	query := &leapmuxv1.BrowserScreenshotQuery{FullPage: boolFlag(inv, "full-page"), Format: leapmuxv1.BrowserImageFormat_BROWSER_IMAGE_FORMAT_PNG}
	if inv.HasArg("ref") {
		ref, err := parseBrowserRef(inv.Arg("ref"))
		if err != nil {
			return nil, err
		}
		if query.FullPage {
			return nil, cli.Usagef("--full-page captures the whole page, so it excludes a ref")
		}
		query.Ref = ref
	}
	if boolFlag(inv, "jpeg") {
		query.Format = leapmuxv1.BrowserImageFormat_BROWSER_IMAGE_FORMAT_JPEG
	}
	if inv.Changed("quality") {
		if query.Format != leapmuxv1.BrowserImageFormat_BROWSER_IMAGE_FORMAT_JPEG {
			return nil, cli.Usagef("--quality needs --jpeg")
		}
		quality, err := nonNegativeIntFlag(inv, "quality")
		if err != nil {
			return nil, err
		}
		if quality < 1 || quality > 100 {
			return nil, cli.Usagef("--quality must be from 1 to 100")
		}
		query.Quality = quality
	}
	var err error
	if query.MaxWidth, err = nonNegativeIntFlag(inv, "max-width"); err != nil {
		return nil, err
	}
	out := stringFlag(inv, "out")
	if inv.Changed("out") && strings.TrimSpace(out) == "" {
		return nil, cli.Usagef("--out is empty")
	}
	resp, err := runBrowserInspect(inv, &leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_Screenshot{Screenshot: query}})
	if err != nil {
		return nil, err
	}
	shot := resp.GetScreenshot()
	if len(shot.GetImage()) == 0 {
		return nil, cli.Newf(cli.CodeInternal, "the Worker returned no image")
	}
	target := browserTargetViewOf(resp.GetTarget())
	ext := browserImageExtension(shot.GetMimeType(), query.GetFormat())
	path, err := writeBrowserOutput(inv, out, browserOutputName(target.TabID, time.Now()), ext, shot.GetImage())
	if err != nil {
		return nil, err
	}
	return browserScreenshotResult{
		Target:   target,
		Path:     path,
		MimeType: shot.GetMimeType(),
		Width:    shot.GetWidth(),
		Height:   shot.GetHeight(),
		Bytes:    len(shot.GetImage()),
	}, nil
}

// browserImageExtension returns the file extension of an image: from its MIME
// type when the Worker states a known one, and from the requested format
// otherwise.
func browserImageExtension(mimeType string, format leapmuxv1.BrowserImageFormat) string {
	switch strings.ToLower(strings.TrimSpace(mimeType)) {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	}
	if format == leapmuxv1.BrowserImageFormat_BROWSER_IMAGE_FORMAT_JPEG {
		return ".jpg"
	}
	return ".png"
}

// browserOutputName returns the base name of a file that a browser command
// writes without a chosen path: the short tab id and the UTC time, such as
// "1a2b3c4d-20261203T104512.123Z".
func browserOutputName(tabID string, now time.Time) string {
	tab := cli.ShortID(tabID)
	if tab == "" {
		tab = "browser"
	}
	return tab + "-" + now.UTC().Format("20060102T150405.000Z")
}

// browserOutputDir returns the directory of the files that a browser command
// writes without a chosen path: .leapmux/tmp/browser under the top level of
// the git repository of the current directory, or under the current directory
// outside a repository.
func browserOutputDir() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", cli.Wrap(cli.CodeInternal, err, "read the current directory")
	}
	return repopaths.TmpDir(dir, "browser"), nil
}

// browserOutputAttempts limits the names that writeBrowserOutput tries when
// the files of the same millisecond already exist.
const browserOutputAttempts = 100

// writeBrowserOutput writes data to a file and returns its absolute path. A
// non-empty chosen path is the file, replaced when it exists. Otherwise the
// file is a new one in browserOutputDir, named base followed by ext, or by a
// number and ext when that name exists; an existing file is never replaced.
//
// A page can show what only a signed-in user may read, so the file is readable
// by its owner only. When the file lies under .leapmux/tmp of a git
// repository, LeapMux adds .leapmux/tmp/ to .git/info/exclude.
func writeBrowserOutput(inv *cli.Invocation, chosen, base, ext string, data []byte) (string, error) {
	path, err := placeBrowserOutput(chosen, base, ext, data)
	if err != nil {
		return "", err
	}
	excludeBrowserOutput(inv, path)
	return path, nil
}

// writeBrowserStream writes what write writes to a file, and returns the
// absolute path of the file, with the rules of writeBrowserOutput. It never
// holds the whole content in memory, so it suits a file of any size. An error
// of write returns as it is, so a refusal of the Worker keeps its code.
func writeBrowserStream(inv *cli.Invocation, chosen, base, ext string, write func(io.Writer) error) (string, error) {
	path, err := placeBrowserStream(chosen, base, ext, write)
	if err != nil {
		return "", err
	}
	excludeBrowserOutput(inv, path)
	return path, nil
}

// excludeBrowserOutput adds .leapmux/tmp/ to .git/info/exclude when path lies
// under .leapmux/tmp of a git repository.
func excludeBrowserOutput(inv *cli.Invocation, path string) {
	if err := repopaths.EnsureTmpExcludedIfInside(path); err != nil {
		// The file exists, so the command succeeded; only the exclude
		// failed, and git may list the file.
		_ = inv.Printer.Notice("warning: add .leapmux/tmp/ to .git/info/exclude: %v", err)
	}
}

// placeBrowserOutput writes data as writeBrowserOutput states and returns the
// absolute path of the file.
func placeBrowserOutput(chosen, base, ext string, data []byte) (string, error) {
	if chosen != "" {
		path, err := chosenBrowserOutput(chosen)
		if err != nil {
			return "", err
		}
		if err := atomicfile.WriteFile(path, data, 0o600); err != nil {
			return "", cli.Wrap(cli.CodeInternal, err, "write "+path)
		}
		return path, nil
	}
	return placeInBrowserOutputDir(base, ext, func(path string) error {
		return atomicfile.CreateFileDurable(path, data, 0o600)
	})
}

// placeBrowserStream writes what write writes as writeBrowserStream states and
// returns the absolute path of the file. The file appears only complete: write
// fills a temporary file, which replaces the destination when write succeeds.
func placeBrowserStream(chosen, base, ext string, write func(io.Writer) error) (string, error) {
	var writeErr error
	stream := func(path string) error {
		return atomicfile.WriteStream(path, 0o600, func(w io.Writer) error {
			writeErr = write(w)
			return writeErr
		})
	}
	var path string
	var err error
	if chosen != "" {
		if path, err = chosenBrowserOutput(chosen); err == nil {
			if streamErr := stream(path); streamErr != nil {
				err = cli.Wrap(cli.CodeInternal, streamErr, "write "+path)
			}
		}
	} else {
		path, err = placeInBrowserOutputDir(base, ext, func(path string) error {
			// The empty file reserves the name, so no other writer takes it;
			// the complete file then replaces it.
			reserved, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 -- the name is built in browserOutputDir
			if err != nil {
				return err
			}
			if err := reserved.Close(); err != nil {
				_ = os.Remove(path)
				return err
			}
			if err := stream(path); err != nil {
				_ = os.Remove(path)
				return err
			}
			return nil
		})
	}
	if writeErr != nil {
		return "", writeErr
	}
	if err != nil {
		return "", err
	}
	return path, nil
}

// chosenBrowserOutput returns the absolute path of the file that --out or
// --out-dir chose, and creates its directory.
func chosenBrowserOutput(chosen string) (string, error) {
	path, err := filepath.Abs(chosen)
	if err != nil {
		return "", cli.Wrap(cli.CodeUsage, err, "resolve --out")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", cli.Wrap(cli.CodeInternal, err, "create the directory of "+path)
	}
	return path, nil
}

// placeInBrowserOutputDir writes a new file in browserOutputDir with place,
// and returns its absolute path. It tries the name base followed by ext, then
// base, a number, and ext, while place reports that the name exists, so it
// never replaces a file.
func placeInBrowserOutputDir(base, ext string, place func(path string) error) (string, error) {
	dir, err := browserOutputDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", cli.Wrap(cli.CodeInternal, err, "create "+dir)
	}
	for n := 1; n <= browserOutputAttempts; n++ {
		name := base + ext
		if n > 1 {
			name = fmt.Sprintf("%s-%d%s", base, n, ext)
		}
		path := filepath.Join(dir, name)
		err := place(path)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", cli.Wrap(cli.CodeInternal, err, "write "+path)
		}
		return path, nil
	}
	return "", cli.Newf(cli.CodeInternal, "%d files named %s already exist in %s", browserOutputAttempts, base+"*"+ext, dir)
}

func newBrowserConsoleLeaf() *cobra.Command {
	levels := enumTokens(leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_UNSPECIFIED)
	return browserLeaf(cli.Leaf{
		Use:              "console",
		Short:            "Print the console messages of the page that you have not read yet",
		QuietUnsupported: true,
		Examples: []cli.Example{
			{Command: "leapmux browser console"},
			{Comment: "Print every error, the ones already read included.", Command: "leapmux browser console --level error --all"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("level", "", "skip the messages below this level")
			cli.SetEnum(fs, "level", levels...)
			fs.Bool("all", false, "print the messages already read too")
			fs.Int32("limit", 0, "maximum number of messages; 0 selects 100, and the Worker allows at most 500")
			addBrowserReadFlags(fs)
		},
		Run: func(inv *cli.Invocation) (any, error) {
			query := &leapmuxv1.BrowserConsoleQuery{IncludeRead: boolFlag(inv, "all")}
			if raw := stringFlag(inv, "level"); raw != "" {
				level, ok := parseEnumToken(leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_UNSPECIFIED, raw)
				if !ok {
					return nil, cli.Usagef("--level must be one of %s; got %q", strings.Join(levels, ", "), raw)
				}
				query.MinLevel = leapmuxv1.BrowserConsoleLevel(level)
			}
			var err error
			if query.Limit, err = nonNegativeIntFlag(inv, "limit"); err != nil {
				return nil, err
			}
			resp, err := runBrowserInspect(inv, &leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_Console{Console: query}})
			if err != nil {
				return nil, err
			}
			return browserConsoleResultOf(resp), nil
		},
	})
}

func newBrowserNetworkCommand() *cobra.Command {
	return cli.Group("network", "List the requests of the page, and show one with its headers and bodies",
		browserLeaf(cli.Leaf{
			Use:   "list",
			Short: "List the requests of the page that you have not read yet",
			Examples: []cli.Example{
				{Command: "leapmux browser network list"},
				{Comment: "List the failed requests to an API.", Command: "leapmux browser network list --url /api/ --failed --all"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.String("url", "", "keep only the requests whose URL holds this text")
				fs.Bool("failed", false, "keep only the requests that failed")
				fs.Bool("all", false, "list the requests already read too")
				fs.Int32("limit", 0, "maximum number of requests; 0 selects 100, and the Worker allows at most 1000")
				addBrowserReadFlags(fs)
			},
			Run: func(inv *cli.Invocation) (any, error) {
				limit, err := nonNegativeIntFlag(inv, "limit")
				if err != nil {
					return nil, err
				}
				resp, err := runBrowserInspect(inv, &leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_NetworkList{
					NetworkList: &leapmuxv1.BrowserNetworkListQuery{
						UrlContains: stringFlag(inv, "url"),
						FailedOnly:  boolFlag(inv, "failed"),
						IncludeRead: boolFlag(inv, "all"),
						Limit:       limit,
					},
				}})
				if err != nil {
					return nil, err
				}
				return browserNetworkListResultOf(resp), nil
			},
		}),
		browserLeaf(cli.Leaf{
			Use:   "show <request-id>",
			Short: "Show one request with its headers, and save its bodies to files",
			Long: `Show one request with its headers, and with --bodies save its bodies to files.

The values of Cookie, Set-Cookie, Authorization, and Proxy-Authorization read
"[redacted]". Without --out-dir, the bodies go to .leapmux/tmp/browser/ as
screenshot states.`,
			QuietUnsupported: true,
			Args: map[string]string{
				"request-id": `The id of a request, from "leapmux browser network list".`,
			},
			Examples: []cli.Example{
				{Command: "leapmux browser network show 1234.56 --bodies"},
			},
			Flags: func(fs *pflag.FlagSet) {
				fs.Bool("bodies", false, "save the request body and the response body to files")
				fs.Int32("max-body-bytes", 0, "maximum size of each body in bytes; 0 selects 65536, and the Worker allows at most 4194304")
				fs.String("out-dir", "", "directory of the body files (default: .leapmux/tmp/browser/)")
				for _, name := range []string{"bodies", "max-body-bytes", "out-dir"} {
					cli.SetFlagGroup(fs, name, "Bodies")
				}
				addBrowserReadFlags(fs)
			},
			Run: runBrowserNetworkShow,
		}),
	)
}

func runBrowserNetworkShow(inv *cli.Invocation) (any, error) {
	requestID := strings.TrimSpace(inv.Arg("request-id"))
	if requestID == "" {
		return nil, cli.Usagef("the request id is empty")
	}
	bodies := boolFlag(inv, "bodies")
	for _, name := range []string{"max-body-bytes", "out-dir"} {
		if inv.Changed(name) && !bodies {
			return nil, cli.Usagef("--%s needs --bodies", name)
		}
	}
	outDir := stringFlag(inv, "out-dir")
	if inv.Changed("out-dir") && strings.TrimSpace(outDir) == "" {
		return nil, cli.Usagef("--out-dir is empty")
	}
	maxBody, err := nonNegativeIntFlag(inv, "max-body-bytes")
	if err != nil {
		return nil, err
	}
	resp, err := runBrowserInspect(inv, &leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_NetworkGet{
		NetworkGet: &leapmuxv1.BrowserNetworkGetQuery{RequestId: requestID, IncludeBodies: bodies, MaxBodyBytes: maxBody},
	}})
	if err != nil {
		return nil, err
	}
	result := browserNetworkShowResultOf(resp)
	got := resp.GetNetworkGet()
	base := browserOutputName(result.Target.TabID, time.Now()) + "-" + browserFileSafe(requestID)
	for _, body := range []struct {
		data []byte
		kind string
		path *string
	}{
		{got.GetRequestBody(), "request", &result.RequestBodyPath},
		{got.GetResponseBody(), "response", &result.ResponseBodyPath},
	} {
		if len(body.data) == 0 {
			continue
		}
		chosen := ""
		if outDir != "" {
			chosen = filepath.Join(outDir, base+"-"+body.kind+".body")
		}
		path, err := writeBrowserOutput(inv, chosen, base+"-"+body.kind, ".body", body.data)
		if err != nil {
			return nil, err
		}
		*body.path = path
	}
	return result, nil
}

func newBrowserPicksLeaf() *cobra.Command {
	return browserLeaf(cli.Leaf{
		Use:   "picks",
		Short: "Print the elements that the user picked in a browser tab",
		Long: `Print the elements that the user picked in a browser tab.

When the user turns on Select element in a browser tab and clicks an element,
the browser tab records a pick, and the user can send it to an agent with a
note. That message holds a leapmux-browser-pick block. picks prints the same
block for each pick of the browser tab, sent or not: the element's ref, its
locator, its source file when the page exposes one, and more. The ref stays
valid in that browser tab until its frame navigates.

picks prints the picks that you have not read yet; --all prints the picks
already read too. The browser tab keeps its last 50 picks. With --save-crops,
picks saves the image of each element to .leapmux/tmp/browser/, as screenshot
does, and prints its path.

To print the text that the page selects, run "leapmux browser get selection".`,
		Examples: []cli.Example{
			{Command: "leapmux browser picks"},
			{Comment: "Print at most three picks, the ones already read included, and save the image of each element.", Command: "leapmux browser picks --all --limit 3 --save-crops"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Bool("all", false, "print the picks already read too")
			fs.Int32("limit", 0, "maximum number of picks; 0 selects 10, and the Worker allows at most 50")
			fs.Bool("save-crops", false, "save the image of each element to a new file in .leapmux/tmp/browser/ and print its path")
			addBrowserTabReadFlags(fs)
		},
		Run: runBrowserPicks,
	})
}

// runBrowserPicks reads the picks of a browser tab and, with
// --save-crops, saves the image of each picked element.
func runBrowserPicks(inv *cli.Invocation) (any, error) {
	query := &leapmuxv1.BrowserPicksQuery{IncludeRead: boolFlag(inv, "all")}
	var err error
	if query.Limit, err = nonNegativeIntFlag(inv, "limit"); err != nil {
		return nil, err
	}
	resp, err := runBrowserInspect(inv, &leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_Picks{Picks: query}})
	if err != nil {
		return nil, err
	}
	result := browserPicksResultOf(resp, query.GetIncludeRead())
	if !boolFlag(inv, "save-crops") {
		return result, nil
	}
	now := time.Now()
	for i, pick := range resp.GetPicks().GetPicks() {
		crop := pick.GetCropPng()
		if len(crop) == 0 {
			continue
		}
		path, err := writeBrowserOutput(inv, "", browserPickCropName(result.Target.TabID, pick.GetRef(), now), ".png", crop)
		if err != nil {
			// The Worker already counts these picks as read, so a new run
			// without --all would not print them.
			return nil, cli.FromError(err).WithHint("the browser tab keeps its picks; run the command again with --all to print them")
		}
		result.Picks[i].CropPath = path
	}
	return result, nil
}

// browserPickCropName returns the base name of the file that holds the image
// of a picked element: the name that browserOutputName gives, then "pick" and
// the ref, so the name tells which element the image shows. Two picks of one
// element share a ref, so placeBrowserOutput numbers the second file.
func browserPickCropName(tabID, ref string, now time.Time) string {
	name := browserOutputName(tabID, now) + "-pick"
	if ref != "" {
		name += "-" + browserFileSafe(ref)
	}
	return name
}

// browserFileSafe returns s with every byte outside ASCII letters, digits,
// ".", "_", and "-" replaced with "_", for a part of a file name that the
// Worker or a page chose.
func browserFileSafe(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			return r
		}
		return '_'
	}, s)
}

func newBrowserLogLeaf() *cobra.Command {
	return browserLeaf(cli.Leaf{
		Use:   "log",
		Short: "Print the activity log of a browser tab: what each agent did in it",
		Long: `Print the activity log of a browser tab, oldest first: each action that an
agent ran in the tab, with its time, the agent, the verb, the site, the
element, and the result, a refusal included. The browser tab keeps its newest
1000 entries until it closes, and the user sees the same log in the tab.`,
		QuietUnsupported: true,
		Examples: []cli.Example{
			{Command: "leapmux browser log"},
			{Comment: "Print the newest 10 entries.", Command: "leapmux browser log --limit 10"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Int32("limit", 0, "maximum number of entries, the newest ones; 0 selects 50, and the Worker allows at most 1000")
			addBrowserTabReadFlags(fs)
		},
		Run: func(inv *cli.Invocation) (any, error) {
			limit, err := nonNegativeIntFlag(inv, "limit")
			if err != nil {
				return nil, err
			}
			resp, err := runBrowserInspect(inv, &leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_Activity{
				Activity: &leapmuxv1.BrowserActivityQuery{Limit: limit},
			}})
			if err != nil {
				return nil, err
			}
			return browserActivityResultOf(resp), nil
		},
	})
}

func newBrowserDownloadsLeaf() *cobra.Command {
	return browserLeaf(cli.Leaf{
		Use:   "downloads",
		Short: "List the downloads of a browser tab, and save one to a file",
		Long: `List the files that the pages of a browser tab downloaded, oldest first, and
with --save, save one of them to a file and print its path.

The Worker keeps the downloads of a browser tab until the tab closes. Without
--out, --save writes a new file to .leapmux/tmp/browser/, as screenshot does. A
download in progress cannot be saved yet; --save then exits with code 5.`,
		Examples: []cli.Example{
			{Command: "leapmux browser downloads"},
			{Comment: "Save a download to a chosen file.", Command: "leapmux browser downloads --save k3j9x2m4p8q1w7z5 --out report.pdf"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("save", "", "save the download with this id to a file, and print its path")
			fs.String("out", "", "file to write with --save (default: a new file in .leapmux/tmp/browser/)")
			for _, name := range []string{"save", "out"} {
				cli.SetFlagGroup(fs, name, "Save")
			}
			addBrowserTabReadFlags(fs)
		},
		Run: runBrowserDownloads,
	})
}

// runBrowserDownloads lists the downloads of a browser tab, and with --save
// copies one of them from the Worker to a file.
func runBrowserDownloads(inv *cli.Invocation) (any, error) {
	downloadID := strings.TrimSpace(stringFlag(inv, "save"))
	out := stringFlag(inv, "out")
	switch {
	case inv.Changed("save") && downloadID == "":
		return nil, cli.Usagef("--save is empty")
	case inv.Changed("out") && !inv.Changed("save"):
		return nil, cli.Usagef("--out needs --save")
	case inv.Changed("out") && strings.TrimSpace(out) == "":
		return nil, cli.Usagef("--out is empty")
	}
	approvalTimeout, err := browserApprovalTimeout(inv)
	if err != nil {
		return nil, err
	}
	b, err := openBrowserCall(inv, browserLimit(browserReadBudget(approvalTimeout)))
	if err != nil {
		return nil, err
	}
	defer b.close()
	resp, err := b.inspect(&leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_Downloads{
		Downloads: &leapmuxv1.BrowserDownloadsQuery{},
	}})
	if err != nil {
		return nil, err
	}
	list := browserDownloadListOf(resp)
	if downloadID == "" {
		return list, nil
	}
	download, found := list.find(downloadID)
	if !found {
		return nil, cli.Newf(cli.CodeNotFound, "this browser tab has no download %q", downloadID).
			WithHint(`list the downloads with "leapmux browser downloads"`)
	}
	// The reads address the tab that the list reached by its id, so they
	// cannot read another browser tab that became the default in the meantime.
	tabID := cmp.Or(resp.GetTarget().GetTabId(), b.target.GetTabId())
	base, ext := browserDownloadOutputName(tabID, download.FileName, time.Now())
	var written int64
	path, err := writeBrowserStream(inv, out, base, ext, func(w io.Writer) error {
		var copyErr error
		written, copyErr = b.copyDownload(w, tabID, downloadID)
		return copyErr
	})
	if err != nil {
		return nil, err
	}
	return browserDownloadSaveResult{Target: list.Target, Download: download, Path: path, Bytes: written}, nil
}

// copyDownload copies a completed download of the browser tab tabID from the
// Worker to w, in chunks, and returns the number of bytes that it copied.
func (b *browserCall) copyDownload(w io.Writer, tabID, downloadID string) (int64, error) {
	var copied int64
	for {
		chunk, err := b.readDownload(&leapmuxv1.ReadBrowserDownloadRequest{TabId: tabID, DownloadId: downloadID, Offset: copied, ApprovalTimeoutMs: b.approvalTimeoutMs()})
		if err != nil {
			return copied, err
		}
		n, err := w.Write(chunk.GetData())
		copied += int64(n)
		if err != nil {
			return copied, cli.Wrap(cli.CodeInternal, err, "write the download")
		}
		if chunk.GetEnd() {
			return copied, nil
		}
		if len(chunk.GetData()) == 0 {
			// A read that returns nothing and is not the end would repeat
			// forever.
			return copied, cli.Newf(cli.CodeInternal, "the Worker returned no data at offset %d before the end of the download", copied)
		}
	}
}

// readDownload reads one chunk of a download of the browser tab. Each chunk
// gets the deadline of browserReadBudget from the invocation's context, not
// the session's: a large download takes many chunks, and the session's
// deadline covers only the list before them.
func (b *browserCall) readDownload(req *leapmuxv1.ReadBrowserDownloadRequest) (*leapmuxv1.ReadBrowserDownloadResponse, error) {
	ctx, cancel := browserLimit(browserReadBudget(cmp.Or(b.approvalTimeout, browserDefaultApprovalTimeout)))(b.s.inv.Context)
	defer cancel()
	var resp leapmuxv1.ReadBrowserDownloadResponse
	if err := b.invokeIn(ctx, leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure, req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// browserDownloadOutputName returns the base name and the extension of the
// file that `downloads --save` writes without --out: the name that
// browserOutputName gives, then the name of the download, so the file tells
// which download it holds. The Worker gives a download a base name, with no
// separator.
func browserDownloadOutputName(tabID, fileName string, now time.Time) (string, string) {
	ext := filepath.Ext(fileName)
	base := browserOutputName(tabID, now)
	if stem := strings.TrimSuffix(fileName, ext); stem != "" {
		base += "-" + browserFileSafe(stem)
	}
	return base, browserFileSafe(ext)
}
