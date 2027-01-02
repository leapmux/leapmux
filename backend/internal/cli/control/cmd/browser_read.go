package cmd

import (
	"bytes"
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

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/repopaths"
)

// browserRefHelp states the form of a <ref> argument.
const browserRefHelp = `A ref from a snapshot, such as "e5" or "@e5".`

// runBrowserInspect reads the tab and page that the invocation selects.
func runBrowserInspect(inv *cli.Invocation, req *leapmuxv1.InspectBrowserRequest) (*leapmuxv1.InspectBrowserResponse, error) {
	b, err := openBrowserCall(inv, browserLimit(defaultInnerRPCTimeout))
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
			addBrowserTargetFlags(fs)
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
			addBrowserTargetFlags(fs)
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
		Flags:            addBrowserTargetFlags,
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
			fs.String("viewports", "", "comma-separated WxH viewports to capture as a responsive matrix report (with --publish or --revise; e.g. 1440x900,390x844)")
			for _, name := range []string{"full-page", "jpeg", "quality", "max-width", "out", "viewports"} {
				cli.SetFlagGroup(fs, name, "Image")
			}
			addBrowserArtifactPublishFlags(fs)
			addBrowserTargetFlags(fs)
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
	pubOpts, err := parseBrowserArtifactPublishOpts(inv, "browser screenshot")
	if err != nil {
		return nil, err
	}
	viewportsRaw := strings.TrimSpace(stringFlag(inv, "viewports"))
	if inv.Changed("viewports") {
		if !pubOpts.enabled {
			return nil, cli.Usagef("--viewports requires --publish or --revise")
		}
		if inv.HasArg("ref") {
			return nil, cli.Usagef("--viewports captures the viewport or full page, so it excludes a ref")
		}
		if inv.Changed("out") {
			return nil, cli.Usagef("--viewports publishes a report artifact and does not take --out")
		}
		if inv.Changed("max-width") {
			return nil, cli.Usagef("--viewports sets each viewport width explicitly and does not take --max-width")
		}
		viewports, parseErr := parseBrowserViewportsFlag(viewportsRaw)
		if parseErr != nil {
			return nil, parseErr
		}
		matrixFormat := leapmuxv1.BrowserImageFormat_BROWSER_IMAGE_FORMAT_UNSPECIFIED
		if boolFlag(inv, "jpeg") {
			matrixFormat = leapmuxv1.BrowserImageFormat_BROWSER_IMAGE_FORMAT_JPEG
		}
		b, openErr := openBrowserCall(inv, browserLimit(browserActionTimeout))
		if openErr != nil {
			return nil, openErr
		}
		defer b.close()
		matrixQuery := &leapmuxv1.BrowserViewportMatrixQuery{
			Viewports: viewports,
			FullPage:  query.GetFullPage(),
			Format:    matrixFormat,
			Quality:   query.GetQuality(),
		}
		pub, pubErr := publishBrowserCaptureOrInline(
			inv, b, pubOpts,
			&leapmuxv1.ArtifactBrowserCapture{
				Target:  b.target,
				Capture: &leapmuxv1.ArtifactBrowserCapture_ViewportMatrix{ViewportMatrix: matrixQuery},
			},
			false,
			func() (browserInlineCapture, error) {
				var resp leapmuxv1.CaptureBrowserViewportMatrixResponse
				if err := b.invoke(leapmuxv1connect.WorkerBrowserServiceCaptureBrowserViewportMatrixProcedure, &leapmuxv1.CaptureBrowserViewportMatrixRequest{
					Target: b.target,
					Query:  matrixQuery,
				}, &resp); err != nil {
					return browserInlineCapture{}, err
				}
				if len(resp.GetReportMarkdown()) == 0 {
					return browserInlineCapture{}, cli.Newf(cli.CodeInternal, "the Worker returned an empty viewport matrix report")
				}
				target := resp.GetTarget()
				return browserInlineCapture{
					data:      resp.GetReportMarkdown(),
					kind:      leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
					mediaType: "text/markdown",
					fileName:  "viewport-matrix.md",
					title:     cmp.Or(resp.GetDefaultTitle(), "Responsive views"),
					summary:   resp.GetDefaultSummary(),
					target:    target,
					provenance: &leapmuxv1.ArtifactBrowserProvenance{
						CaptureKind:    leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_VIEWPORT_MATRIX,
						TabId:          cmp.Or(target.GetTabId(), b.target.GetTabId()),
						PageId:         target.GetPageId(),
						SanitizedUrl:   target.GetUrl(),
						PageTitle:      target.GetTitle(),
						ViewportWidth:  resp.GetViewportWidth(),
						ViewportHeight: resp.GetViewportHeight(),
					},
				}, nil
			},
		)
		if pubErr != nil {
			return nil, pubErr
		}
		receipt := pub.receipt
		return browserReportResult{Target: pub.target, Artifact: receipt}, nil
	}
	if pubOpts.enabled {
		b, err := openBrowserCall(inv, browserLimit(browserActionTimeout))
		if err != nil {
			return nil, err
		}
		defer b.close()
		pub, err := publishBrowserCaptureOrInline(
			inv, b, pubOpts,
			&leapmuxv1.ArtifactBrowserCapture{
				Target:  b.target,
				Capture: &leapmuxv1.ArtifactBrowserCapture_Screenshot{Screenshot: query},
			},
			out != "",
			func() (browserInlineCapture, error) {
				remoteQuery := artifact.ClampBrowserScreenshotQuery(query)
				resp, err := b.inspect(&leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_Screenshot{Screenshot: remoteQuery}})
				if err != nil {
					return browserInlineCapture{}, err
				}
				shot := resp.GetScreenshot()
				if len(shot.GetImage()) == 0 {
					return browserInlineCapture{}, cli.Newf(cli.CodeInternal, "the Worker returned no image")
				}
				ext := browserImageExtension(shot.GetMimeType(), query.GetFormat())
				target := resp.GetTarget()
				title := strings.TrimSpace(strings.ReplaceAll(target.GetTitle(), "\x00", ""))
				if title == "" {
					title = "Browser screenshot"
				}
				sanitizedURL := browser.SanitizeProvenanceURL(target.GetUrl())
				return browserInlineCapture{
					data:      shot.GetImage(),
					kind:      leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE,
					mediaType: shot.GetMimeType(),
					fileName:  "screenshot" + ext,
					title:     title,
					summary:   artifact.DefaultScreenshotSummary(sanitizedURL, shot.GetWidth(), shot.GetHeight()),
					target:    target,
					width:     shot.GetWidth(),
					height:    shot.GetHeight(),
					provenance: &leapmuxv1.ArtifactBrowserProvenance{
						CaptureKind:  leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_SCREENSHOT,
						TabId:        cmp.Or(target.GetTabId(), b.target.GetTabId()),
						PageId:       target.GetPageId(),
						SanitizedUrl: target.GetUrl(),
						PageTitle:    target.GetTitle(),
						ImageWidth:   shot.GetWidth(),
						ImageHeight:  shot.GetHeight(),
					},
				}, nil
			},
		)
		if err != nil {
			return nil, err
		}
		writtenPath := ""
		if out != "" {
			ext := browserImageExtension(pub.receipt.MediaType, query.GetFormat())
			writtenPath, err = writeBrowserOutput(inv, out, browserOutputName(pub.target.TabID, time.Now()), ext, pub.bytes)
			if err != nil {
				return nil, err
			}
		}
		receipt := pub.receipt
		return browserScreenshotResult{
			Target:   pub.target,
			Path:     writtenPath,
			MimeType: receipt.MediaType,
			Width:    pub.width,
			Height:   pub.height,
			Bytes:    int(receipt.SourceSize),
			Artifact: &receipt,
		}, nil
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
// writes without a chosen path: tmp/browser in the LeapMux directory of the
// current directory, which is .leapmux under the top level of its git
// repository, or under the current directory outside a repository.
func browserOutputDir() (string, error) { return commandOutputDir("browser") }

// commandOutputDir returns the directory of the files that a command of group
// writes without a chosen path: tmp/<group> in the LeapMux directory of the
// current directory.
func commandOutputDir(group string) (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", cli.Wrap(cli.CodeInternal, err, "read the current directory")
	}
	root, ok := repopaths.Dir(dir)
	if !ok {
		return "", cli.Wrap(cli.CodeInternal, fmt.Errorf("%s is not a directory", dir), "find the LeapMux directory")
	}
	return filepath.Join(root, repopaths.CategoryTmp, group), nil
}

// browserOutputAttempts limits the names that placeNewFile tries when
// the files of the same millisecond already exist.
const browserOutputAttempts = 100

// writeBrowserOutput writes data to a file with the rules of writeCommandOutput
// and returns its absolute path.
func writeBrowserOutput(inv *cli.Invocation, chosen, base, ext string, data []byte) (string, error) {
	return writeCommandOutput(inv, "browser", chosen, base, ext, data)
}

// writeCommandOutput writes data to a file and returns its absolute path. A
// non-empty chosen path is the file, replaced when it exists. Otherwise the
// file is a new one in commandOutputDir(group), named base followed by ext, or
// by a number and ext when that name exists; an existing file is never replaced.
//
// A page or a desktop can show what only a signed-in user may read, so the file
// is readable by its owner only. When the file lies under .leapmux/tmp of a git
// repository, LeapMux adds the excluded categories of .leapmux, tmp among
// them, to .git/info/exclude.
func writeCommandOutput(inv *cli.Invocation, group, chosen, base, ext string, data []byte) (string, error) {
	path, err := placeCommandOutput(group, chosen, base, ext, data)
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

// excludeBrowserOutput adds the excluded categories of .leapmux to
// .git/info/exclude when path lies under one of them in a git repository.
func excludeBrowserOutput(inv *cli.Invocation, path string) {
	if err := repopaths.EnsureExcludedIfInside(path); err != nil {
		// The file exists, so the command succeeded; only the exclude
		// failed, and git may list the file.
		_ = inv.Printer.Notice("warning: add the .leapmux directories to .git/info/exclude: %v", err)
	}
}

// placeBrowserOutput writes data as writeBrowserOutput states and returns the
// absolute path of the file.
func placeBrowserOutput(chosen, base, ext string, data []byte) (string, error) {
	return placeCommandOutput("browser", chosen, base, ext, data)
}

// placeCommandOutput writes data as writeCommandOutput states and returns the
// absolute path of the file.
func placeCommandOutput(group, chosen, base, ext string, data []byte) (string, error) {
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
	dir, err := commandOutputDir(group)
	if err != nil {
		return "", err
	}
	return placeNewFile(dir, base, ext, func(path string) error {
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

// placeInBrowserOutputDir writes a new file in browserOutputDir with
// placeNewFile.
func placeInBrowserOutputDir(base, ext string, place func(path string) error) (string, error) {
	dir, err := browserOutputDir()
	if err != nil {
		return "", err
	}
	return placeNewFile(dir, base, ext, place)
}

// placeNewFile writes a new file in dir with place, and returns its absolute
// path. It creates dir when it is absent. It tries the name base followed by
// ext, then base, a number, and ext, while place reports that the name exists,
// so it never replaces a file.
func placeNewFile(dir, base, ext string, place func(path string) error) (string, error) {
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

func parseBrowserConsoleLevelFlag(inv *cli.Invocation, flagName string, levels []string) (leapmuxv1.BrowserConsoleLevel, error) {
	if !inv.Changed(flagName) {
		return leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_UNSPECIFIED, nil
	}
	raw := stringFlag(inv, flagName)
	if raw == "" {
		return leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_UNSPECIFIED, nil
	}
	level, ok := parseEnumToken(leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_UNSPECIFIED, raw)
	if !ok {
		return leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_UNSPECIFIED, cli.Usagef("--%s must be one of %s", flagName, strings.Join(levels, ", "))
	}
	return leapmuxv1.BrowserConsoleLevel(level), nil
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
			addBrowserTargetFlags(fs)
		},
		Run: func(inv *cli.Invocation) (any, error) {
			query := &leapmuxv1.BrowserConsoleQuery{IncludeRead: boolFlag(inv, "all")}
			var err error
			if query.MinLevel, err = parseBrowserConsoleLevelFlag(inv, "level", levels); err != nil {
				return nil, err
			}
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
	cmd := browserLeaf(cli.Leaf{
		Use:   "network",
		Short: "List the requests of the page that you have not read yet",
		Examples: []cli.Example{
			{Command: "leapmux browser network"},
			{Comment: "List the failed requests to an API.", Command: "leapmux browser network --url /api/ --failed --all"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("url", "", "keep only the requests whose URL holds this text")
			fs.Bool("failed", false, "keep only the requests that failed")
			fs.Bool("all", false, "list the requests already read too")
			fs.Int32("limit", 0, "maximum number of requests; 0 selects 100, and the Worker allows at most 1000")
			addBrowserTargetFlags(fs)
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
	})
	cmd.AddCommand(browserLeaf(cli.Leaf{
		Use:   "show <request-id>",
		Short: "Show one request with its headers, and save its bodies to files",
		Long: `Show one request with its headers, and with --bodies save its bodies to files.

The values of Cookie, Set-Cookie, Authorization, and Proxy-Authorization read
"[redacted]". Without --out-dir, the bodies go to .leapmux/tmp/browser/ as
screenshot states.`,
		QuietUnsupported: true,
		Args: map[string]string{
			"request-id": `The id of a request, from "leapmux browser network".`,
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
			addBrowserTargetFlags(fs)
		},
		Run: runBrowserNetworkShow,
	}))
	return cmd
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
	excluded := false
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
		path, err := placeBrowserOutput(chosen, base+"-"+body.kind, ".body", body.data)
		if err != nil {
			return nil, err
		}
		if !excluded {
			excludeBrowserOutput(inv, path)
			excluded = true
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
			addBrowserPickArtifactPublishFlags(fs)
			addBrowserTabFlag(fs)
		},
		Run: runBrowserPicks,
	})
}

// runBrowserPicks reads the picks of a browser tab and, with
// --save-crops, saves the image of each picked element.
func runBrowserPicks(inv *cli.Invocation) (any, error) {
	publishPickID, pubOpts, err := parseBrowserPickPublishOpts(inv)
	if err != nil {
		return nil, err
	}
	if pubOpts.enabled {
		for _, conflict := range []string{"all", "limit", "save-crops"} {
			if inv.Changed(conflict) {
				return nil, cli.Usagef("--%s cannot be combined with --publish-crop", conflict)
			}
		}
		b, err := openBrowserCall(inv, browserLimit(browserActionTimeout))
		if err != nil {
			return nil, err
		}
		defer b.close()
		pub, err := publishBrowserCaptureOrInline(
			inv, b, pubOpts,
			&leapmuxv1.ArtifactBrowserCapture{
				Target:  b.target,
				Capture: &leapmuxv1.ArtifactBrowserCapture_PickId{PickId: publishPickID},
			},
			false,
			func() (browserInlineCapture, error) {
				resp, err := b.inspect(&leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_Picks{
					Picks: &leapmuxv1.BrowserPicksQuery{PickId: publishPickID},
				}})
				if err != nil {
					return browserInlineCapture{}, err
				}
				for _, p := range resp.GetPicks().GetPicks() {
					if p.GetPickId() != publishPickID {
						continue
					}
					if len(p.GetCropPng()) == 0 {
						return browserInlineCapture{}, cli.Newf(cli.CodeNotFound, "pick %q has no image crop", publishPickID)
					}
					title := strings.TrimSpace(strings.ReplaceAll(p.GetRole()+" "+p.GetName(), "\x00", ""))
					if title == "" {
						title = "Picked element"
					}
					return browserInlineCapture{
						data:      p.GetCropPng(),
						kind:      leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE,
						mediaType: "image/png",
						fileName:  fmt.Sprintf("pick-%s.png", p.GetPickId()),
						title:     title,
						target:    resp.GetTarget(),
						provenance: &leapmuxv1.ArtifactBrowserProvenance{
							CaptureKind:      leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_PICK_CROP,
							TabId:            cmp.Or(resp.GetTarget().GetTabId(), b.target.GetTabId()),
							PageId:           cmp.Or(p.GetPageId(), resp.GetTarget().GetPageId()),
							SanitizedUrl:     cmp.Or(p.GetUrl(), resp.GetTarget().GetUrl()),
							ElementLabel:     title,
							CapturedAtUnixMs: p.GetTimeUnixMs(),
						},
					}, nil
				}
				return browserInlineCapture{}, cli.Newf(cli.CodeNotFound, "this browser tab has no pick %q", publishPickID)
			},
		)
		if err != nil {
			return nil, err
		}
		receipt := pub.receipt
		return browserPicksResult{
			Target:   pub.target,
			Picks:    []browserPickView{},
			Artifact: &receipt,
		}, nil
	}
	query := &leapmuxv1.BrowserPicksQuery{IncludeRead: boolFlag(inv, "all")}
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
	excluded := false
	for i, pick := range resp.GetPicks().GetPicks() {
		crop := pick.GetCropPng()
		if len(crop) == 0 {
			continue
		}
		path, err := placeBrowserOutput("", browserPickCropName(result.Target.TabID, pick.GetRef(), now), ".png", crop)
		if err != nil {
			// The Worker already counts these picks as read, so a new run
			// without --all would not print them.
			return nil, cli.FromError(err).WithHint("the browser tab keeps its picks; run the command again with --all to print them")
		}
		if !excluded {
			excludeBrowserOutput(inv, path)
			excluded = true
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
			addBrowserTabFlag(fs)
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
			addBrowserArtifactPublishFlags(fs)
			addBrowserTabFlag(fs)
		},
		Run: runBrowserDownloads,
	})
}

// runBrowserDownloads lists the downloads of a browser tab, and with --save
// copies one of them from the Worker to a file or publishes it to Artifacts.
func runBrowserDownloads(inv *cli.Invocation) (any, error) {
	downloadID := strings.TrimSpace(stringFlag(inv, "save"))
	out := stringFlag(inv, "out")
	pubOpts, err := parseBrowserArtifactPublishOpts(inv, "browser downloads")
	if err != nil {
		return nil, err
	}
	switch {
	case inv.Changed("save") && downloadID == "":
		return nil, cli.Usagef("--save is empty")
	case inv.Changed("out") && !inv.Changed("save"):
		return nil, cli.Usagef("--out needs --save")
	case inv.Changed("out") && strings.TrimSpace(out) == "":
		return nil, cli.Usagef("--out is empty")
	case pubOpts.enabled && !inv.Changed("save"):
		return nil, cli.Usagef("--publish and --revise need --save <download-id>")
	}
	b, err := openBrowserCall(inv, browserLimit(defaultInnerRPCTimeout))
	if err != nil {
		return nil, err
	}
	defer b.close()
	if pubOpts.enabled {
		var remoteDownload browserDownloadView
		pub, err := publishBrowserCaptureOrInline(
			inv, b, pubOpts,
			&leapmuxv1.ArtifactBrowserCapture{
				Target:  b.target,
				Capture: &leapmuxv1.ArtifactBrowserCapture_DownloadId{DownloadId: downloadID},
			},
			out != "",
			func() (browserInlineCapture, error) {
				resp, err := b.inspect(&leapmuxv1.InspectBrowserRequest{Query: &leapmuxv1.InspectBrowserRequest_Downloads{
					Downloads: &leapmuxv1.BrowserDownloadsQuery{},
				}})
				if err != nil {
					return browserInlineCapture{}, err
				}
				list := browserDownloadListOf(resp)
				download, found := list.find(downloadID)
				if !found {
					return browserInlineCapture{}, cli.Newf(cli.CodeNotFound, "this browser tab has no download %q", downloadID).
						WithHint(`list the downloads with "leapmux browser downloads"`)
				}
				remoteDownload = download
				tabID := cmp.Or(resp.GetTarget().GetTabId(), b.target.GetTabId())
				var buf bytes.Buffer
				lw := &limitedWriter{w: &buf, max: contracts.MaxArtifactSourceBytes}
				n, err := b.copyDownload(lw, tabID, downloadID)
				if err != nil {
					if errors.Is(err, errDownloadExceedsArtifactLimit) {
						return browserInlineCapture{}, cli.Newf(cli.CodeBrowserRefused, "download exceeds the %d-byte artifact limit", contracts.MaxArtifactSourceBytes)
					}
					return browserInlineCapture{}, err
				}
				if n == 0 {
					return browserInlineCapture{}, cli.Newf(cli.CodeBrowserRefused, "the download is empty")
				}
				kind := leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY
				fallbackToBinary := false
				if inferred, ok := artifact.InferKindFromPath(download.FileName); ok && inferred != leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY {
					kind = inferred
					fallbackToBinary = true
				}
				return browserInlineCapture{
					data:             buf.Bytes(),
					kind:             kind,
					fallbackToBinary: fallbackToBinary,
					fileName:         download.FileName,
					title:            cmp.Or(download.FileName, "Downloaded file"),
					target:           resp.GetTarget(),
					provenance: &leapmuxv1.ArtifactBrowserProvenance{
						CaptureKind:  leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_DOWNLOAD,
						TabId:        tabID,
						SanitizedUrl: download.URL,
					},
				}, nil
			},
		)
		if err != nil {
			return nil, err
		}
		if remoteDownload.DownloadID == "" {
			remoteDownload = browserDownloadView{
				DownloadID: downloadID,
				FileName:   pub.view.GetRevision().GetFileName(),
				Bytes:      int64(pub.receipt.SourceSize),
				Complete:   true,
			}
		}
		writtenPath := ""
		if out != "" {
			base, ext := browserDownloadOutputName(pub.target.TabID, remoteDownload.FileName, time.Now())
			writtenPath, err = writeBrowserOutput(inv, out, base, ext, pub.bytes)
			if err != nil {
				return nil, err
			}
		}
		receipt := pub.receipt
		return browserDownloadSaveResult{
			Target:   pub.target,
			Download: remoteDownload,
			Path:     writtenPath,
			Bytes:    int64(receipt.SourceSize),
			Artifact: &receipt,
		}, nil
	}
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
		chunk, err := b.readDownload(&leapmuxv1.ReadBrowserDownloadRequest{TabId: tabID, DownloadId: downloadID, Offset: copied})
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
// gets its own deadline from the invocation's context. The session deadline
// covers only the list before them.
func (b *browserCall) readDownload(req *leapmuxv1.ReadBrowserDownloadRequest) (*leapmuxv1.ReadBrowserDownloadResponse, error) {
	ctx, cancel := browserLimit(defaultInnerRPCTimeout)(b.s.inv.Context)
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

func parseBrowserViewportsFlag(raw string) ([]*leapmuxv1.BrowserViewport, error) {
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	if len(parts) > artifact.MaxBrowserViewportMatrixCount {
		return nil, cli.Usagef("--viewports accepts at most %d viewports", artifact.MaxBrowserViewportMatrixCount)
	}
	out := make([]*leapmuxv1.BrowserViewport, 0, len(parts))
	for _, part := range parts {
		w, h, err := parseBrowserViewportSize(part)
		if err != nil {
			return nil, err
		}
		out = append(out, &leapmuxv1.BrowserViewport{Width: w, Height: h, DeviceScaleFactor: 1})
	}
	return out, nil
}

func newBrowserReportLeaf() *cobra.Command {
	levels := enumTokens(leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_UNSPECIFIED)
	return browserLeaf(cli.Leaf{
		Use:     "report",
		Short:   "Publish a diagnostic snapshot report (screenshot, console, network, activity) as an artifact",
		Mutates: true,
		Long: `Capture a self-contained diagnostic Markdown report from the browser tab:
summary metrics, an optional screenshot, and Console, Network
(sanitized metadata only), and Activity tables without advancing console or
network read cursors.

Pass --publish to create a new Markdown artifact or --revise <artifactId> to add
a new revision of an existing Markdown artifact.`,
		Examples: []cli.Example{
			{Command: "leapmux browser report --publish"},
			{Comment: "Include only failed network requests and errors with a full-page screenshot.", Command: "leapmux browser report --publish --full-page --failed-only --min-console-level error"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Bool("no-screenshot", false, "omit the page screenshot from the diagnostic report")
			fs.Bool("full-page", false, "capture a full-page screenshot instead of the viewport")
			fs.Bool("failed-only", false, "include only failed network requests (status >= 400 or network error)")
			fs.String("min-console-level", "", "minimum console level to include")
			cli.SetEnum(fs, "min-console-level", levels...)
			for _, name := range []string{"no-screenshot", "full-page", "failed-only", "min-console-level"} {
				cli.SetFlagGroup(fs, name, "Report")
			}
			addBrowserArtifactPublishFlags(fs)
			addBrowserTargetFlags(fs)
		},
		Run: func(inv *cli.Invocation) (any, error) {
			return runBrowserReport(inv, levels)
		},
	})
}

func runBrowserReport(inv *cli.Invocation, levels []string) (any, error) {
	pubOpts, err := parseBrowserArtifactPublishOpts(inv, "browser report")
	if err != nil {
		return nil, err
	}
	if !pubOpts.enabled {
		return nil, cli.Usagef("specify --publish or --revise <artifact-id>")
	}
	if boolFlag(inv, "no-screenshot") && boolFlag(inv, "full-page") {
		return nil, cli.Usagef("--no-screenshot excludes --full-page")
	}
	minLevel, err := parseBrowserConsoleLevelFlag(inv, "min-console-level", levels)
	if err != nil {
		return nil, err
	}
	b, err := openBrowserCall(inv, browserLimit(browserActionTimeout))
	if err != nil {
		return nil, err
	}
	defer b.close()
	diagQuery := &leapmuxv1.BrowserDiagnosticReportQuery{
		IncludeScreenshot:  !boolFlag(inv, "no-screenshot"),
		FullPageScreenshot: boolFlag(inv, "full-page"),
		MinConsoleLevel:    minLevel,
		FailedNetworkOnly:  boolFlag(inv, "failed-only"),
	}
	pub, err := publishBrowserCaptureOrInline(
		inv, b, pubOpts,
		&leapmuxv1.ArtifactBrowserCapture{
			Target:  b.target,
			Capture: &leapmuxv1.ArtifactBrowserCapture_DiagnosticReport{DiagnosticReport: diagQuery},
		},
		false,
		func() (browserInlineCapture, error) {
			var resp leapmuxv1.CaptureBrowserReportResponse
			if err := b.invoke(leapmuxv1connect.WorkerBrowserServiceCaptureBrowserReportProcedure, &leapmuxv1.CaptureBrowserReportRequest{
				Target: b.target,
				Query:  diagQuery,
			}, &resp); err != nil {
				return browserInlineCapture{}, err
			}
			if len(resp.GetReportMarkdown()) == 0 {
				return browserInlineCapture{}, cli.Newf(cli.CodeInternal, "the Worker returned an empty diagnostic report")
			}
			target := resp.GetTarget()
			return browserInlineCapture{
				data:      resp.GetReportMarkdown(),
				kind:      leapmuxv1.ArtifactKind_ARTIFACT_KIND_MARKDOWN,
				mediaType: "text/markdown",
				fileName:  "diagnostic-report.md",
				title:     cmp.Or(resp.GetDefaultTitle(), "Browser diagnostic report"),
				summary:   resp.GetDefaultSummary(),
				target:    target,
				provenance: &leapmuxv1.ArtifactBrowserProvenance{
					CaptureKind:    leapmuxv1.ArtifactBrowserCaptureKind_ARTIFACT_BROWSER_CAPTURE_KIND_DIAGNOSTIC_REPORT,
					TabId:          cmp.Or(target.GetTabId(), b.target.GetTabId()),
					PageId:         target.GetPageId(),
					SanitizedUrl:   target.GetUrl(),
					PageTitle:      target.GetTitle(),
					ViewportWidth:  resp.GetViewportWidth(),
					ViewportHeight: resp.GetViewportHeight(),
				},
			}, nil
		},
	)
	if err != nil {
		return nil, err
	}
	return browserReportResult{Target: pub.target, Artifact: pub.receipt}, nil
}

var errDownloadExceedsArtifactLimit = errors.New("download exceeds artifact source limit")

type limitedWriter struct {
	w       io.Writer
	max     int64
	written int64
}

func (lw *limitedWriter) Write(p []byte) (int, error) {
	if lw.written+int64(len(p)) > lw.max {
		return 0, errDownloadExceedsArtifactLimit
	}
	n, err := lw.w.Write(p)
	lw.written += int64(n)
	return n, err
}
