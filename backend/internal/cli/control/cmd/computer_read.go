package cmd

import (
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/types/known/emptypb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
)

// computerMaxFindLimit is the largest number of matches that one search returns.
const computerMaxFindLimit = 200

// runComputerInspect opens the addressed Computer tab, and sends one query to it. It
// returns the ID of the tab also when the query fails.
func runComputerInspect(inv *cli.Invocation, timeout time.Duration, req *leapmuxv1.InspectComputerRequest) (string, *leapmuxv1.InspectComputerResponse, error) {
	cc, err := openComputerCall(inv, computerLimit(timeout))
	if err != nil {
		return "", nil, err
	}
	defer cc.close()
	resp, err := cc.inspect(req)
	return cc.tabID, resp, err
}

// missingComputerResult answers a reply without the result of the query. An absent result
// never means an empty one.
func missingComputerResult(result string) error {
	return cli.Newf(cli.CodeInternal, "the companion did not return %s", result)
}

func newComputerSnapshotLeaf() *cobra.Command {
	return computerLeaf(cli.Leaf{
		Use:              "snapshot",
		Short:            "Print the accessibility tree of the Computer session with element refs",
		QuietUnsupported: true,
		Examples: []cli.Example{
			{Command: "leapmux computer snapshot"},
			{Command: "leapmux computer snapshot --display main"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addComputerTabFlag(fs)
			addComputerDisplayFlag(fs)
			fs.BoolP("interactive", "i", false, "list visible controls with common interactive roles")
			fs.String("within", "", "show this ref and its descendants in the focused window")
		},
		Run: func(inv *cli.Invocation) (any, error) {
			q := &leapmuxv1.ComputerRefsQuery{DisplayId: computerDisplayInput(inv), Interactive: boolFlag(inv, "interactive")}
			if inv.Changed("within") {
				ref, err := parseComputerRef(stringFlag(inv, "within"))
				if err != nil {
					return nil, err
				}
				q.Within = ref
			}
			tabID, resp, err := runComputerInspect(inv, defaultInnerRPCTimeout, &leapmuxv1.InspectComputerRequest{
				Query: &leapmuxv1.InspectComputerRequest_Snapshot{Snapshot: q},
			})
			if err != nil {
				return nil, err
			}
			snapshot := resp.GetSnapshot()
			if snapshot == nil {
				return nil, missingComputerResult("the elements")
			}
			return computerSnapshotResult{
				TabID:             tabID,
				SessionGeneration: resp.GetSessionGeneration(),
				Text:              snapshot.GetText(),
				Elements:          computerViews(snapshot.GetElements(), computerElementViewOf),
				Notice:            snapshot.GetNotice(),
			}, nil
		},
	})
}

func newComputerFindLeaf() *cobra.Command {
	return computerLeaf(cli.Leaf{
		Use:   "find [text]",
		Short: "Find accessibility elements by a text, by their role, or by both",
		Long: `Find accessibility elements by a text, by their role, or by both.

The search covers the focused window, also the elements for which a snapshot has no room.
It never finds the value of a password field.`,
		Args: map[string]string{
			"text": "A part of the name or of the value of an element. The case does not matter. Omit it to find each element with the --role.",
		},
		Examples: []cli.Example{
			{Command: `leapmux computer find "Run Tests"`},
			{Command: `leapmux computer find Save --role button`},
			{Command: `leapmux computer find --role link --limit 50`},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("role", "", `keep only elements with this accessibility role; "button" also matches "AXButton" and "push button"`)
			fs.Bool("offscreen", false, "include controls outside the viewport and reveal them on use if the application supports native scrolling")
			fs.Bool("context", false, "show the parent, position and matching text")
			fs.Duration("wait", 0, "wait for a matching element, at most 2m")
			fs.Int32("limit", 20, "maximum number of matching elements to return, at most 200")
			addComputerTabFlag(fs)
			addComputerDisplayFlag(fs)
		},
		Run: func(inv *cli.Invocation) (any, error) {
			var text string
			if inv.HasArg("text") {
				text = strings.TrimSpace(inv.Arg("text"))
			}
			role := strings.TrimSpace(stringFlag(inv, "role"))
			if text == "" && role == "" {
				return nil, cli.Usagef("give a text, a --role, or both")
			}
			limit, err := nonNegativeIntFlag(inv, "limit")
			if err != nil {
				return nil, err
			}

			q := &leapmuxv1.ComputerFindQuery{Offscreen: boolFlag(inv, "offscreen"), Context: boolFlag(inv, "context"), DisplayId: computerDisplayInput(inv), Text: text, Role: role, Limit: uint32(min(limit, computerMaxFindLimit))}
			var found *leapmuxv1.ComputerSnapshot
			var generation uint64
			var tabID string
			if inv.Changed("wait") {
				timeout, err := browserDurationFlag(inv, "wait", computerMaxWaitTimeout)
				if err != nil {
					return nil, err
				}
				cc, err := openComputerCall(inv, computerLimit(timeout+computerWaitMargin))
				if err != nil {
					return nil, err
				}
				defer cc.close()
				reply, err := cc.wait(&leapmuxv1.WaitForComputerRequest{TimeoutMs: uint32(timeout.Milliseconds()), Condition: &leapmuxv1.WaitForComputerRequest_Find{Find: q}})
				if err != nil {
					return nil, err
				}
				if !reply.GetMatched() {
					failure := cli.Newf(cli.CodeTimeout, "No matching element appeared within %s.", timeout)
					if reply.GetTruncated() {
						failure = failure.WithHint("The search is incomplete.")
					}
					return nil, failure
				}
				tabID, generation, found = cc.tabID, reply.GetSessionGeneration(), reply.GetFind()
			} else {
				id, resp, err := runComputerInspect(inv, defaultInnerRPCTimeout, &leapmuxv1.InspectComputerRequest{Query: &leapmuxv1.InspectComputerRequest_Find{Find: q}})
				if err != nil {
					return nil, err
				}
				tabID, generation, found = id, resp.GetSessionGeneration(), resp.GetFind()
			}
			if found == nil {
				return nil, missingComputerResult("the matching elements")
			}
			return computerFindResult{
				TabID:             tabID,
				SessionGeneration: generation,
				waited:            inv.Changed("wait"),
				context:           q.GetContext(),
				Query:             text,
				Elements:          computerViews(found.GetElements(), computerElementViewOf),
				Truncated:         found.GetTruncated(),
				Notice:            found.GetNotice(),
			}, nil
		},
	})
}

func newComputerReadLeaf() *cobra.Command {
	return computerLeaf(cli.Leaf{
		Use:              "read [ref]",
		Short:            "Read the accessibility properties and bounds of one element ref",
		QuietUnsupported: true,
		Args: map[string]string{
			"ref": `An element ref from snapshot, find, or ocr, such as "e1" or "@e1".`,
		},
		Examples: []cli.Example{
			{Command: "leapmux computer read e1"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addComputerTabFlag(fs)
			addComputerNameFlags(fs, "")
			fs.Bool("value", false, "print the readable value, including an empty value")
		},
		Run: func(inv *cli.Invocation) (any, error) {
			var ref string
			var err error
			if !inv.Changed("name") {
				ref, err = parseComputerRef(inv.Arg("ref"))
				if err != nil {
					return nil, err
				}
			}
			c, err := openComputerCall(inv, computerLimit(defaultInnerRPCTimeout))
			if err != nil {
				return nil, err
			}
			defer c.close()
			var gen uint64
			if inv.Changed("name") {
				resolved, generation, err := c.resolveTargets(inv, 0)
				if err != nil {
					return nil, err
				}
				ref, gen = resolved.Arg("ref"), generation
			}
			tabID := c.tabID
			resp, err := c.inspect(&leapmuxv1.InspectComputerRequest{ExpectedSessionGeneration: gen, Query: &leapmuxv1.InspectComputerRequest_Element{Element: ref}})
			if err != nil {
				if failure := cli.FromError(err); tabID != "" && failure.Code == cli.CodeNotFound {
					return nil, failure.WithHint(`take a new snapshot with "leapmux computer snapshot"`).
						WithHint("a ref of a snapshot or a find stays valid until the next snapshot or find, and a ref of an ocr until the next ocr")
				}
				return nil, err
			}
			element := resp.GetElement()
			if element == nil {
				return nil, missingComputerResult("the element")
			}
			return computerReadResult{
				ValueOnly:         boolFlag(inv, "value"),
				Available:         boolFlag(inv, "value") && !element.GetRedacted() && (element.GetValueAvailable() || element.GetValue() != ""),
				TabID:             tabID,
				SessionGeneration: resp.GetSessionGeneration(),
				Element:           computerElementViewOf(element),
			}, nil
		},
	})
}

func newComputerScreenshotLeaf() *cobra.Command {
	return computerLeaf(cli.Leaf{
		Use:   "screenshot",
		Short: "Capture a screenshot of the Computer session, save it to disk, and print its path and shot id",
		Examples: []cli.Example{
			{Command: "leapmux computer screenshot"},
			{Command: "leapmux computer screenshot --jpeg --out screen.jpg"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Bool("jpeg", false, "save a JPEG instead of a PNG")
			fs.String("out", "", "file path to write (default: a new file under .leapmux/tmp/computer/)")
			addComputerTabFlag(fs)
			addComputerDisplayFlag(fs)
		},
		Run: runComputerScreenshot,
	})
}

func runComputerScreenshot(inv *cli.Invocation) (any, error) {
	format, ext, still := "png", ".png", leapmuxv1.StillImageFormat_STILL_IMAGE_FORMAT_PNG
	if boolFlag(inv, "jpeg") {
		format, ext, still = "jpeg", ".jpg", leapmuxv1.StillImageFormat_STILL_IMAGE_FORMAT_JPEG
	}
	outPath := strings.TrimSpace(stringFlag(inv, "out"))
	if inv.Changed("out") && outPath == "" {
		return nil, cli.Usagef("--out is empty")
	}

	tabID, resp, err := runComputerInspect(inv, computerActionTimeout, &leapmuxv1.InspectComputerRequest{
		Query: &leapmuxv1.InspectComputerRequest_Screenshot{Screenshot: &leapmuxv1.ComputerScreenshotQuery{
			DisplayId: computerDisplayInput(inv), Format: still,
		}},
	})
	if err != nil {
		return nil, err
	}
	shot := resp.GetScreenshot()
	if len(shot.GetImage()) == 0 {
		return nil, missingComputerResult("a screenshot")
	}
	name := browserOutputName(tabID, time.Now())
	if id := browserFileSafe(shot.GetShotId()); id != "" {
		name += "-" + id
	}
	path, err := writeCommandOutput(inv, "computer", outPath, name, ext, shot.GetImage())
	if err != nil {
		return nil, err
	}
	return computerScreenshotResult{
		TabID:             tabID,
		SessionGeneration: resp.GetSessionGeneration(),
		ShotID:            shot.GetShotId(),
		DisplayID:         shot.GetDisplayId(),
		Path:              path,
		Format:            format,
		Width:             shot.GetWidth(),
		Height:            shot.GetHeight(),
		Bytes:             len(shot.GetImage()),
	}, nil
}

func newComputerOCRLeaf() *cobra.Command {
	return computerLeaf(cli.Leaf{
		Use:              "ocr",
		Short:            "Run on-device OCR on the current display of a Computer session",
		QuietUnsupported: true,
		Examples: []cli.Example{
			{Command: "leapmux computer ocr"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addComputerTabFlag(fs)
			addComputerDisplayFlag(fs)
			fs.String("region", "", "recognize only x,y,width,height in desktop coordinates")
			fs.Bool("plain", false, "print one line per block without refs, places or confidence scores")
		},
		Run: func(inv *cli.Invocation) (any, error) {
			var region *leapmuxv1.ComputerRect
			if inv.Changed("region") {
				var err error
				region, err = parseComputerRegion(stringFlag(inv, "region"))
				if err != nil {
					return nil, err
				}
			}
			tabID, resp, err := runComputerInspect(inv, computerActionTimeout, &leapmuxv1.InspectComputerRequest{
				Query: &leapmuxv1.InspectComputerRequest_Ocr{Ocr: &leapmuxv1.ComputerTextQuery{Region: region, DisplayId: computerDisplayInput(inv)}},
			})
			if err != nil {
				return nil, err
			}
			recognized := resp.GetOcr()
			if recognized == nil {
				return nil, missingComputerResult("the recognized text")
			}
			text := recognized.GetText()
			if boolFlag(inv, "plain") {
				lines := computerViews(recognized.GetBlocks(), (*leapmuxv1.ComputerTextBlock).GetText)
				text = strings.Join(lines, "\n")
			}
			return computerOCRResult{
				plain:             boolFlag(inv, "plain"),
				TabID:             tabID,
				SessionGeneration: resp.GetSessionGeneration(),
				Text:              text,
				Blocks:            computerViews(recognized.GetBlocks(), computerOCRBlockViewOf),
				Truncated:         recognized.GetTruncated(),
			}, nil
		},
	})
}

func newComputerAppsLeaf() *cobra.Command {
	return computerLeaf(cli.Leaf{
		Use:   "apps",
		Short: "List running applications visible to a Computer session",
		Examples: []cli.Example{
			{Command: "leapmux computer apps"},
		},
		Flags: addComputerTabFlag,
		Run: func(inv *cli.Invocation) (any, error) {
			tabID, resp, err := runComputerInspect(inv, defaultInnerRPCTimeout, &leapmuxv1.InspectComputerRequest{
				Query: &leapmuxv1.InspectComputerRequest_Apps{Apps: &emptypb.Empty{}},
			})
			if err != nil {
				return nil, err
			}
			if resp.GetApps() == nil {
				return nil, missingComputerResult("the applications")
			}
			return computerAppListResult{
				TabID:             tabID,
				SessionGeneration: resp.GetSessionGeneration(),
				Apps:              computerViews(resp.GetApps().GetApps(), computerAppViewOf),
			}, nil
		},
	})
}

func newComputerWindowsLeaf() *cobra.Command {
	return computerLeaf(cli.Leaf{
		Use:   "windows",
		Short: "List visible windows of a Computer session",
		Examples: []cli.Example{
			{Command: "leapmux computer windows"},
		},
		Flags: addComputerTabFlag,
		Run: func(inv *cli.Invocation) (any, error) {
			tabID, resp, err := runComputerInspect(inv, defaultInnerRPCTimeout, &leapmuxv1.InspectComputerRequest{
				Query: &leapmuxv1.InspectComputerRequest_Windows{Windows: &emptypb.Empty{}},
			})
			if err != nil {
				return nil, err
			}
			if resp.GetWindows() == nil {
				return nil, missingComputerResult("the windows")
			}
			return computerWindowListResult{
				TabID:             tabID,
				SessionGeneration: resp.GetSessionGeneration(),
				Windows:           computerViews(resp.GetWindows().GetWindows(), computerWindowViewOf),
			}, nil
		},
	})
}

func newComputerClipboardCommand() *cobra.Command {
	return cli.Group("clipboard", "Read or write the clipboard of a Computer session",
		computerLeaf(cli.Leaf{
			Use:              "read",
			Short:            "Read plain text from the Computer session clipboard",
			QuietUnsupported: true,
			Examples: []cli.Example{
				{Command: "leapmux computer clipboard read"},
			},
			Flags: addComputerTabFlag,
			Run: func(inv *cli.Invocation) (any, error) {
				tabID, resp, err := runComputerInspect(inv, defaultInnerRPCTimeout, &leapmuxv1.InspectComputerRequest{
					Query: &leapmuxv1.InspectComputerRequest_Clipboard{Clipboard: &emptypb.Empty{}},
				})
				if err != nil {
					return nil, err
				}
				if _, ok := resp.GetResult().(*leapmuxv1.InspectComputerResponse_Clipboard); !ok {
					return nil, missingComputerResult("the clipboard")
				}
				return computerClipboardReadResult{
					TabID:             tabID,
					SessionGeneration: resp.GetSessionGeneration(),
					Text:              resp.GetClipboard(),
				}, nil
			},
		}),
		newComputerClipboardWriteLeaf(),
	)
}

func newComputerPickLeaf() *cobra.Command {
	return computerLeaf(cli.Leaf{
		Use:   "pick <point>",
		Short: "Identify the element at <x>,<y>",
		Args:  map[string]string{"point": `Coordinates "<x>,<y>" of the desktop.`},
		Examples: []cli.Example{
			{Command: "leapmux computer pick 120,90"},
		},
		SignedArgs: true,
		Flags: func(fs *pflag.FlagSet) {
			addComputerTabFlag(fs)
			addComputerDisplayFlag(fs)
		},
		Run: func(inv *cli.Invocation) (any, error) {
			x, y, err := parseComputerPoint(inv.Arg("point"))
			if err != nil {
				return nil, err
			}
			cc, err := openComputerCall(inv, computerLimit(defaultInnerRPCTimeout))
			if err != nil {
				return nil, err
			}
			defer cc.close()
			var resp leapmuxv1.HitTestComputerElementResponse
			if err := cc.invoke(leapmuxv1connect.WorkerComputerServiceHitTestComputerElementProcedure, &leapmuxv1.HitTestComputerElementRequest{
				TabId:     cc.tabID,
				DisplayId: computerDisplayInput(inv),
				X:         x,
				Y:         y,
			}, &resp); err != nil {
				return nil, err
			}
			return computerPickResult{
				TabID: cc.tabID,
				Pick:  computerPickViewOf(resp.GetPick()),
			}, nil
		},
	})
}

func newComputerAuditLeaf() *cobra.Command {
	return computerLeaf(cli.Leaf{
		Use:   "audit",
		Short: "Print the Worker's redacted Computer Use audit log",
		Examples: []cli.Example{
			{Command: "leapmux computer audit"},
			{Command: "leapmux computer audit --tab 4cbb3f34 --limit 25"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Int32("limit", 50, "maximum number of audit entries to return")
			fs.Int64("before-seq", 0, "return entries with sequence number below this value")
			fs.String(computerTabFlag, "", `only the entries of this computer tab, and those that concern no tab: an id, a unique id prefix, "id:<id>", or "title:<title>" (default: every tab of the Worker)`)
			cli.SetFlagGroup(fs, computerTabFlag, computerTargetGroup)
		},
		Run: func(inv *cli.Invocation) (any, error) {
			limit, err := nonNegativeIntFlag(inv, "limit")
			if err != nil {
				return nil, err
			}
			beforeSeq, err := inv.Command.Flags().GetInt64("before-seq")
			if err != nil {
				return nil, cli.Wrap(cli.CodeUsage, err, "read --before-seq")
			}
			if beforeSeq < 0 {
				return nil, cli.Usagef("--before-seq must be 0 or more")
			}
			tab := computerTabInput(inv)
			if inv.Changed(computerTabFlag) && tab == "" {
				return nil, cli.Usagef("--%s is empty", computerTabFlag)
			}
			s, err := openSession(inv)
			if err != nil {
				return nil, err
			}
			defer s.Close()
			req := &leapmuxv1.ListComputerAuditLogRequest{Limit: limit, BeforeSeq: beforeSeq}
			var workerID string
			if tab != "" {
				target, err := s.resolveComputerTab(tab, resolve.Need{WorkerID: true})
				if err != nil {
					return nil, err
				}
				workerID, req.TabId = target.WorkerID, &target.ID
			} else if workerID, err = s.workerScope(); err != nil {
				return nil, err
			}
			var resp leapmuxv1.ListComputerAuditLogResponse
			if err := computerWorkerError(callInnerRPC(s.ctx, s.c, workerID, leapmuxv1connect.WorkerComputerServiceListComputerAuditLogProcedure, req, &resp)); err != nil {
				return nil, err
			}
			return computerAuditListOf(resp.GetEntries()), nil
		},
	})
}

func parseComputerRegion(raw string) (*leapmuxv1.ComputerRect, error) {
	parts := strings.Split(raw, ",")
	invalid := cli.Usagef("--region needs x,y,width,height with positive width and height")
	if len(parts) != 4 {
		return nil, invalid
	}
	var values [4]float64
	for i, p := range parts {
		n, err := parseComputerNumber(p)
		if err != nil || i >= 2 && n <= 0 {
			return nil, invalid
		}
		values[i] = n
	}
	return &leapmuxv1.ComputerRect{X: values[0], Y: values[1], Width: values[2], Height: values[3]}, nil
}
