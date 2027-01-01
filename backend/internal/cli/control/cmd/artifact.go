package cmd

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/cli/control/resolve"
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/repopaths"
)

const artifactKindPrefix = "ARTIFACT_KIND_"

func artifactKindTokens() []string {
	values := leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED.Descriptor().Values()
	names := make([]string, 0, values.Len()-1)
	for i := 1; i < values.Len(); i++ {
		names = append(names, artifact.KindToken(leapmuxv1.ArtifactKind(values.Get(i).Number())))
	}
	return names
}

func parseArtifactKindToken(kindText string) (leapmuxv1.ArtifactKind, error) {
	value, ok := leapmuxv1.ArtifactKind_value[artifactKindPrefix+strings.ToUpper(strings.TrimSpace(kindText))]
	if !ok || value == 0 {
		return leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED, cli.Usagef("unsupported artifact kind %q", kindText)
	}
	return leapmuxv1.ArtifactKind(value), nil
}

func newArtifactCommand() *cobra.Command {
	group := cli.Group("artifact", "Publish, download, and manage saved artifacts",
		newArtifactPublishCommand(), newArtifactReviseCommand(), newArtifactGetCommand(),
		newArtifactListCommand(), newArtifactSearchCommand(), newArtifactHideCommand(), newArtifactCloseViewCommand(), newArtifactGroupCommand())
	group.Long = "Publish artifacts from an agent tab or a terminal tab, list, download, and hide them. Related artifacts can share an artifact group."
	return group
}

func newArtifactPublishCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use: "publish [file]", Short: "Publish an artifact from the current agent or terminal tab", Mutates: true,
		Long: `Publish a file as an artifact, which the user opens in a tab of its own.

Run this command in an agent tab during a turn, or in a terminal tab. The Quake
terminal cannot publish. The command acts as the tab that runs it, so it refuses
--hub, --ssh, and --via-worker.

Give the source as [file] or with --input. "-" as the path of --input reads from
a pipe. The file extension selects the kind. For a pipe or an unknown extension,
pass --kind.

--group puts the new artifact into an existing artifact group. To publish several
related files at once, run "leapmux artifact group publish".`,
		Examples: []cli.Example{
			{Command: "leapmux artifact publish plan.md --json"},
			{Command: "leapmux artifact publish --kind csv --input timings.csv --request-id timings-1 --json"},
			{Command: "leapmux artifact publish --group g1 --group-path checkout.png screenshot.png"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addArtifactPublicationFlags(fs)
			addSuppressCardFlag(fs, "publish without a card in the chat")
			cli.SetFlagGroup(fs, noCardFlag, "Publication")
			addArtifactGroupTargetFlags(fs, "", "Group")
		},
		Run: func(inv *cli.Invocation) (any, error) { return publishArtifact(inv, false) },
	})
}

func newArtifactReviseCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use: "revise <artifact> [file]", Short: "Publish a new revision of an existing artifact", Mutates: true,
		Long: `Publish a new revision of an artifact. Run this command where "leapmux artifact
publish" runs, and give the source in the same way.

The new revision becomes the next version of the same artifact, also when another
tab on this Worker published it. --fork creates a new artifact at version 1 instead, and the
result states its ID. A revision from a tab in an archived workspace cannot be the
base, with or without --fork. Run "leapmux artifact publish" in that case.

The new revision keeps the kind of the base revision, but not its title and its
summary. Without --base-revision, the base is the newest revision. With it, the
command fails when a newer revision exists. The command finds the artifact in
the Artifacts Library, unless --source-message or --source-tab gives another
place.`,
		Examples: []cli.Example{
			{Command: "leapmux artifact revise a1 updated-plan.md --json"},
			{Command: "leapmux artifact revise a1 --base-revision r1 --source-message m1 --input report.html --request-id run-2 --json"},
			{Comment: "Keep the original artifact, and publish the changed file as a new one.", Command: "leapmux artifact revise a1 --fork alternative-plan.md"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addArtifactPublicationFlags(fs)
			fs.Bool(forkFlag, false, "publish a new artifact that starts from this one, instead of its next version")
			cli.SetFlagGroup(fs, forkFlag, "Publication")
			fs.String("base-revision", "", "ID of the revision that the new one replaces (default: the newest revision)")
			cli.SetFlagGroup(fs, "base-revision", "Source")
			addArtifactSourceFlags(fs)
		},
		Run: func(inv *cli.Invocation) (any, error) { return publishArtifact(inv, true) },
	})
}

func addArtifactPublicationFlags(fs *pflag.FlagSet) {
	fs.String("kind", "", "source format (default: the file extension decides for publish, and the base revision for revise)")
	cli.SetEnum(fs, "kind", artifactKindTokens()...)
	fs.String("input", "", "path of the source, or \"-\" to read from standard input")
	fs.String("request-id", "", "an id of your choice that makes a retry safe: a second run with the same id and the same content publishes nothing new")
	fs.String("title", "", "title of the artifact (default: the \"# \" heading that a Markdown document starts with, or else the file name)")
	fs.String("summary", "", "short description of the artifact")
	fs.String("file-name", "", "file name that a download of the artifact suggests")
	fs.String("media-type", "", "media type of the source bytes")
	for _, flag := range []string{"kind", "input", "media-type"} {
		cli.SetFlagGroup(fs, flag, "Input")
	}
	for _, flag := range []string{"request-id", "title", "summary", "file-name"} {
		cli.SetFlagGroup(fs, flag, "Publication")
	}
}

const (
	forkFlag      = "fork"
	noCardFlag    = "no-card"
	groupFlag     = "group"
	groupPathFlag = "group-path"
)

func addSuppressCardFlag(fs *pflag.FlagSet, usage string) {
	fs.Bool(noCardFlag, false, usage)
}

// addArtifactGroupTargetFlags adds the flags that put a new artifact into a group.
// condition limits when a command accepts them, and is empty when it always does.
func addArtifactGroupTargetFlags(fs *pflag.FlagSet, condition, flagGroup string) {
	fs.String(groupFlag, "", "full ID of the artifact group that receives the new artifact"+condition)
	fs.String(groupPathFlag, "", "name of the new artifact inside --group (default: the file name)")
	cli.SetFlagGroup(fs, groupFlag, flagGroup)
	cli.SetFlagGroup(fs, groupPathFlag, flagGroup)
}

func artifactGroupTarget(inv *cli.Invocation) (groupID, groupPath string, err error) {
	groupID, groupPath = strings.TrimSpace(stringFlag(inv, groupFlag)), stringFlag(inv, groupPathFlag)
	if inv.Changed(groupFlag) && groupID == "" {
		return "", "", cli.Usagef("--%s must not be empty", groupFlag)
	}
	if inv.Changed(groupPathFlag) {
		if groupID == "" {
			return "", "", cli.Usagef("--%s requires --%s", groupPathFlag, groupFlag)
		}
		if err := artifact.ValidateGroupSegment(groupPath); err != nil {
			return "", "", cli.Usagef("--%s: %v", groupPathFlag, err)
		}
	}
	return groupID, groupPath, nil
}

func addArtifactSourceFlags(fs *pflag.FlagSet) {
	fs.String("source-message", "", "find the artifact in the chat message with this full ID")
	fs.String("source-tab", "", "find the artifact in the artifact tab with this full ID")
	cli.SetFlagGroup(fs, "source-message", "Source")
	cli.SetFlagGroup(fs, "source-tab", "Source")
}

func resolveArtifactInputArg(inv *cli.Invocation) (string, error) {
	hasPositional := inv.HasArg("file")
	positional := inv.Arg("file")
	flagInput := stringFlag(inv, "input")
	hasFlag := inv.Changed("input")
	if hasPositional && hasFlag {
		return "", cli.Usagef("specify either a positional [file] or --input, not both")
	}
	if hasPositional {
		if strings.TrimSpace(positional) == "" {
			return "", cli.Usagef("specify a non-empty input path or --input -")
		}
		return positional, nil
	}
	if hasFlag {
		if strings.TrimSpace(flagInput) == "" {
			return "", cli.Usagef("specify a non-empty --input path or -")
		}
		return flagInput, nil
	}
	return "", cli.Usagef("specify a positional [file] or --input")
}

func artifactCommandSource(inv *cli.Invocation) (*leapmuxv1.ArtifactSource, error) {
	msgChanged, tabChanged := inv.Changed("source-message"), inv.Changed("source-tab")
	message, tab := stringFlag(inv, "source-message"), stringFlag(inv, "source-tab")
	if msgChanged && tabChanged {
		return nil, cli.Usagef("specify at most one of --source-message and --source-tab")
	}
	if msgChanged {
		if strings.TrimSpace(message) == "" {
			return nil, cli.Usagef("--source-message must not be empty")
		}
		return &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_MessageId{MessageId: message}}, nil
	}
	if tabChanged {
		if strings.TrimSpace(tab) == "" {
			return nil, cli.Usagef("--source-tab must not be empty")
		}
		return &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_TabId{TabId: tab}}, nil
	}
	return &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_Library{Library: true}}, nil
}

func artifactCommandAddress(inv *cli.Invocation, revFlag string) (*leapmuxv1.ArtifactAddress, error) {
	artifactID := strings.TrimSpace(inv.Arg("artifact"))
	if artifactID == "" {
		return nil, cli.Usagef("specify an artifact ID")
	}
	source, err := artifactCommandSource(inv)
	if err != nil {
		return nil, err
	}
	revision := strings.TrimSpace(stringFlag(inv, revFlag))
	if inv.Changed(revFlag) && revision == "" {
		return nil, cli.Usagef("--%s must not be empty", revFlag)
	}
	return &leapmuxv1.ArtifactAddress{
		Ref: &leapmuxv1.ArtifactRef{ArtifactId: artifactID, RevisionId: revision}, Source: source,
	}, nil
}

type artifactHintWrapper struct {
	err   error
	hints []string
}

var _ cli.HintProvider = (*artifactHintWrapper)(nil)

func (e *artifactHintWrapper) Error() string      { return e.err.Error() }
func (e *artifactHintWrapper) Unwrap() error      { return e.err }
func (e *artifactHintWrapper) CLIHints() []string { return e.hints }

func artifactHintError(inv *cli.Invocation, err error) error {
	if err == nil {
		return nil
	}
	var connectErr *connect.Error
	if !errors.As(err, &connectErr) {
		return err
	}
	switch connectErr.Code() {
	case connect.CodeAlreadyExists:
		if inv.Changed(requestIDFlag) {
			return withRequestIDHint(err, stringFlag(inv, requestIDFlag))
		}
		return err
	case connect.CodeNotFound, connect.CodeAborted:
		return &artifactHintWrapper{
			err:   err,
			hints: []string{`run "leapmux artifact list" to inspect current artifact and revision IDs`},
		}
	case connect.CodeFailedPrecondition, connect.CodePermissionDenied:
		return &artifactHintWrapper{
			err:   err,
			hints: []string{"run inside an active LeapMux agent tab or workspace terminal tab (quake terminals are not supported)"},
		}
	default:
		return err
	}
}

func artifactLibraryAddress(id string) *leapmuxv1.ArtifactAddress {
	return &leapmuxv1.ArtifactAddress{
		Ref:    &leapmuxv1.ArtifactRef{ArtifactId: id},
		Source: &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_Library{Library: true}},
	}
}

func resolveArtifactHeadRevision(call artifactCall, address *leapmuxv1.ArtifactAddress) (*leapmuxv1.ArtifactRevision, error) {
	var resp leapmuxv1.ListArtifactRevisionsResponse
	if err := call(leapmuxv1connect.WorkerArtifactServiceListArtifactRevisionsProcedure, &leapmuxv1.ListArtifactRevisionsRequest{
		Address: address, Limit: 1,
	}, &resp); err != nil {
		return nil, err
	}
	if len(resp.GetRevisions()) == 0 || resp.GetRevisions()[0].GetRevision().GetRef().GetRevisionId() == "" {
		return nil, connect.NewError(connect.CodeNotFound, "artifact has no revisions")
	}
	head := resp.GetRevisions()[0].GetRevision()
	if head.GetRef().GetArtifactId() != address.GetRef().GetArtifactId() {
		return nil, errors.New("the Worker returned a revision of another artifact")
	}
	return head, nil
}

const browserArtifactFlagGroup = "Artifact"

func addBrowserArtifactMetadataFlags(fs *pflag.FlagSet, condition string, leadFlags ...string) {
	fs.String("title", "", "title for the published artifact ("+condition+")")
	fs.String("summary", "", "short description for the published artifact ("+condition+")")
	fs.String(requestIDFlag, "", "publication request ID for idempotent retries ("+condition+")")
	fs.Bool(forkFlag, false, "with --revise, publish a new artifact that starts from that one, instead of its next version")
	addSuppressCardFlag(fs, "publish without a card in the chat ("+condition+")")
	addArtifactGroupTargetFlags(fs, " ("+condition+")", browserArtifactFlagGroup)
	for _, name := range append(leadFlags, "title", "summary", requestIDFlag, forkFlag, noCardFlag) {
		cli.SetFlagGroup(fs, name, browserArtifactFlagGroup)
	}
}

// browserArtifactMetadataFlags lists the flags of addBrowserArtifactMetadataFlags,
// which have an effect only when the command publishes.
var browserArtifactMetadataFlags = []string{"title", "summary", requestIDFlag, forkFlag, noCardFlag, groupFlag, groupPathFlag}

func addBrowserArtifactPublishFlags(fs *pflag.FlagSet) {
	fs.Bool("publish", false, "publish the capture as an artifact instead of writing a scratch file")
	fs.String("revise", "", "publish the capture as a new revision of this artifact ID")
	addBrowserArtifactMetadataFlags(fs, "with --publish or --revise", "publish", "revise")
}

func addBrowserPickArtifactPublishFlags(fs *pflag.FlagSet) {
	fs.String("publish-crop", "", "publish the image crop of this pick ID as an artifact")
	fs.String("revise", "", "publish the crop as a new revision of this artifact ID (with --publish-crop)")
	addBrowserArtifactMetadataFlags(fs, "with --publish-crop", "publish-crop", "revise")
}

type browserArtifactPublishOpts struct {
	enabled   bool
	reviseID  string
	title     string
	summary   string
	requestID string
	fork      bool
	noCard    bool
	groupID   string
	groupPath string
}

func finalizeBrowserPublishOpts(inv *cli.Invocation, reviseID, scope string) (browserArtifactPublishOpts, error) {
	reqID := strings.TrimSpace(stringFlag(inv, requestIDFlag))
	if inv.Changed(requestIDFlag) && reqID == "" {
		return browserArtifactPublishOpts{}, cli.Usagef("--request-id must not be empty")
	}
	if reqID == "" {
		reqID = requestScopedID("", scope)
	}
	groupID, groupPath, err := artifactGroupTarget(inv)
	if err != nil {
		return browserArtifactPublishOpts{}, err
	}
	fork := boolFlag(inv, forkFlag)
	if fork && reviseID == "" {
		return browserArtifactPublishOpts{}, cli.Usagef("--%s requires --revise", forkFlag)
	}
	if groupID != "" && reviseID != "" && !fork {
		return browserArtifactPublishOpts{}, cli.Usagef("--%s cannot be combined with --revise, because a revision stays where the artifact is; add --%s", groupFlag, forkFlag)
	}
	return browserArtifactPublishOpts{
		enabled:   true,
		reviseID:  reviseID,
		title:     stringFlag(inv, "title"),
		summary:   stringFlag(inv, "summary"),
		requestID: reqID,
		fork:      fork,
		noCard:    boolFlag(inv, noCardFlag),
		groupID:   groupID,
		groupPath: groupPath,
	}, nil
}

func parseBrowserArtifactPublishOpts(inv *cli.Invocation, scope string) (browserArtifactPublishOpts, error) {
	publish := inv.Command.Flags().Lookup("publish") != nil && boolFlag(inv, "publish")
	reviseChanged := inv.Changed("revise")
	reviseID := strings.TrimSpace(stringFlag(inv, "revise"))
	if reviseChanged && reviseID == "" {
		return browserArtifactPublishOpts{}, cli.Usagef("--revise must not be empty")
	}
	if publish && reviseChanged {
		return browserArtifactPublishOpts{}, cli.Usagef("specify either --publish or --revise, not both")
	}
	enabled := publish || reviseID != ""
	for _, name := range browserArtifactMetadataFlags {
		if inv.Changed(name) && !enabled {
			return browserArtifactPublishOpts{}, cli.Usagef("--%s requires --publish or --revise", name)
		}
	}
	if !enabled {
		return browserArtifactPublishOpts{}, nil
	}
	return finalizeBrowserPublishOpts(inv, reviseID, scope)
}

func parseBrowserPickPublishOpts(inv *cli.Invocation) (string, browserArtifactPublishOpts, error) {
	pickID := strings.TrimSpace(stringFlag(inv, "publish-crop"))
	if inv.Changed("publish-crop") && pickID == "" {
		return "", browserArtifactPublishOpts{}, cli.Usagef("--publish-crop must not be empty")
	}
	reviseChanged := inv.Changed("revise")
	reviseID := strings.TrimSpace(stringFlag(inv, "revise"))
	if reviseChanged && reviseID == "" {
		return "", browserArtifactPublishOpts{}, cli.Usagef("--revise must not be empty")
	}
	enabled := pickID != ""
	for _, name := range append([]string{"revise"}, browserArtifactMetadataFlags...) {
		if inv.Changed(name) && !enabled {
			return "", browserArtifactPublishOpts{}, cli.Usagef("--%s requires --publish-crop", name)
		}
	}
	if !enabled {
		return "", browserArtifactPublishOpts{}, nil
	}
	opts, err := finalizeBrowserPublishOpts(inv, reviseID, "browser picks publish-crop")
	if err != nil {
		return "", browserArtifactPublishOpts{}, err
	}
	return pickID, opts, nil
}

type browserInlineCapture struct {
	data             []byte
	kind             leapmuxv1.ArtifactKind
	fallbackToBinary bool
	mediaType        string
	fileName         string
	title            string
	summary          string
	target           *leapmuxv1.BrowserTargetInfo
	width            int32
	height           int32
	provenance       *leapmuxv1.ArtifactBrowserProvenance
}

type browserArtifactPublishResult struct {
	receipt artifactCLIReceipt
	view    *leapmuxv1.ArtifactRevisionView
	bytes   []byte
	target  browserTargetView
	width   int32
	height  int32
}

func isLocalBrowserWorker(b *browserCall) bool {
	if b.workerID == "" || (b.target.GetTabId() == "" && !b.s.hasExplicitWorker()) {
		return true
	}
	localWorkerID := strings.TrimSpace(os.Getenv(controlenv.WorkerIDVariable))
	if localWorkerID != "" {
		return b.workerID == localWorkerID
	}
	if selfTabID := strings.TrimSpace(os.Getenv(controlenv.TabIDVariable)); selfTabID != "" {
		if selfTab, err := b.s.resolveTab(resolve.KindTab, "id:"+selfTabID, resolve.Need{WorkerID: true}); err == nil && selfTab.WorkerID != "" {
			return b.workerID == selfTab.WorkerID
		}
	}
	return false
}

func openLocalArtifactPublisher(inv *cli.Invocation) (*control.WorkerIPCClient, error) {
	if explicitHub(inv.Command) != "" || inv.Changed("ssh") || inv.Changed(viaWorkerFlag) {
		return nil, cli.Usagef("artifact publication uses the current tab's local control socket")
	}
	socket, token := os.Getenv(controlenv.SocketVariable), os.Getenv(controlenv.TokenVariable)
	if socket == "" || token == "" {
		return nil, cli.Newf(cli.CodeUnavailable, "artifact publication requires a LeapMux agent or workspace terminal tab's local control socket and token (quake terminals are not supported)")
	}
	peer, err := control.NewLocalClient(socket, token)
	if err != nil {
		return nil, err
	}
	configurePeer(peer, inv)
	return peer, nil
}

func artifactCLIReceiptFromView(view *leapmuxv1.ArtifactRevisionView) (artifactCLIReceipt, error) {
	revision := view.GetRevision()
	ref, origin := revision.GetRef(), view.GetOrigin()
	if ref.GetArtifactId() == "" || ref.GetRevisionId() == "" || revision.GetOrdinal() == 0 {
		return artifactCLIReceipt{}, errors.New("the Worker returned an incomplete publication receipt")
	}
	receipt := artifactCLIReceipt{
		ArtifactID: ref.ArtifactId,
		RevisionID: ref.RevisionId,
		Revision:   revision.Ordinal,
		Kind:       artifact.KindToken(revision.Kind),
		MediaType:  revision.MediaType,
		SourceSize: revision.SourceSize,
	}
	if origin != nil && origin.GetMessageId() != "" {
		receipt.MessageID = origin.GetMessageId()
		receipt.Seq = strconv.FormatInt(origin.GetMessageSeq(), 10)
	}
	return receipt, nil
}

// publishBrowserCaptureOrInline publishes a browser capture either via the
// zero-copy Worker-local PublishArtifact(browser_capture) path (when the
// browser runs on the calling tab's local Worker) or via a two-hop fallback
// (fetching bytes from the remote browser Worker and publishing inline to the
// calling tab's local socket).
func publishBrowserCaptureOrInline(
	inv *cli.Invocation,
	b *browserCall,
	opts browserArtifactPublishOpts,
	localCapture *leapmuxv1.ArtifactBrowserCapture,
	wantBytes bool,
	fetchRemote func() (browserInlineCapture, error),
) (browserArtifactPublishResult, error) {
	peer, ok := b.s.c.(*control.WorkerIPCClient)
	if !ok {
		return browserArtifactPublishResult{}, cli.Newf(cli.CodeUnavailable, "artifact publication requires a LeapMux agent or workspace terminal tab's local control socket and token (quake terminals are not supported)")
	}

	ctx, cancel := browserLimit(browserActionTimeout)(inv.Context)
	defer cancel()

	var base *leapmuxv1.ArtifactAddress
	title := opts.title
	if opts.reviseID != "" {
		base = artifactLibraryAddress(opts.reviseID)
		head, headErr := resolveArtifactHeadRevision(func(method string, req, resp proto.Message) error {
			return callInnerRPC(ctx, peer, "", method, req, resp)
		}, base)
		if headErr != nil {
			return browserArtifactPublishResult{}, artifactHintError(inv, headErr)
		}
		base.Ref.RevisionId = head.GetRef().GetRevisionId()
		if title == "" {
			title = head.GetTitle()
		}
	}

	var (
		pubReq = &leapmuxv1.PublishArtifactRequest{
			RequestId:         opts.requestID,
			Title:             title,
			Summary:           opts.summary,
			Base:              base,
			Fork:              opts.fork,
			SuppressCard:      opts.noCard,
			ParentGroupId:     opts.groupID,
			GroupRelativePath: opts.groupPath,
		}
		remoteData       []byte
		remoteTarget     *leapmuxv1.BrowserTargetInfo
		remoteWidth      int32
		remoteHeight     int32
		fallbackToBinary bool
	)
	if isLocalBrowserWorker(b) {
		pubReq.BrowserCapture = localCapture
	} else {
		remote, fetchErr := fetchRemote()
		if fetchErr != nil {
			return browserArtifactPublishResult{}, fetchErr
		}
		remoteData = remote.data
		remoteTarget = remote.target
		remoteWidth = remote.width
		remoteHeight = remote.height
		pubReq.Source = remote.data
		pubReq.MediaType = remote.mediaType
		pubReq.FileName = remote.fileName
		pubReq.BrowserProvenance = remote.provenance
		if base == nil {
			pubReq.Kind = remote.kind
			fallbackToBinary = remote.fallbackToBinary && remote.kind != leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY
		}
		if pubReq.Title == "" {
			pubReq.Title = remote.title
		}
		if pubReq.Summary == "" {
			pubReq.Summary = remote.summary
		}
	}

	var result leapmuxv1.ArtifactRevisionView
	err := callInnerRPC(ctx, peer, "", leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, pubReq, &result, untimedIPCLane)
	if err != nil && fallbackToBinary && connect.CodeOf(err) == connect.CodeInvalidArgument {
		var rpcErr *channelwire.RPCError
		if !errors.As(err, &rpcErr) || rpcErr.Domain != leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER {
			pubReq.Kind = leapmuxv1.ArtifactKind_ARTIFACT_KIND_BINARY
			pubReq.MediaType = ""
			result = leapmuxv1.ArtifactRevisionView{}
			err = callInnerRPC(ctx, peer, "", leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, pubReq, &result, untimedIPCLane)
		}
	}
	if err != nil {
		var rpcErr *channelwire.RPCError
		if errors.As(err, &rpcErr) && rpcErr.Domain == leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER {
			return browserArtifactPublishResult{}, browserWorkerError(err)
		}
		return browserArtifactPublishResult{}, artifactHintError(inv, err)
	}
	receipt, err := artifactCLIReceiptFromView(&result)
	if err != nil {
		return browserArtifactPublishResult{}, err
	}
	suggestArtifactGroup(inv, &result)
	revision := result.GetRevision()
	ref := revision.GetRef()

	out := browserArtifactPublishResult{
		receipt: receipt,
		view:    &result,
		width:   remoteWidth,
		height:  remoteHeight,
	}
	if prov := revision.GetProvenance().GetBrowser(); prov != nil {
		out.target = browserTargetView{
			TabID:  prov.GetTabId(),
			PageID: prov.GetPageId(),
			URL:    prov.GetSanitizedUrl(),
			Title:  prov.GetPageTitle(),
		}
		if out.width == 0 && prov.GetImageWidth() > 0 {
			out.width = prov.GetImageWidth()
		}
		if out.height == 0 && prov.GetImageHeight() > 0 {
			out.height = prov.GetImageHeight()
		}
	} else if remoteTarget != nil {
		out.target = browserTargetViewOf(remoteTarget)
	} else {
		out.target = browserTargetView{TabID: b.target.GetTabId(), PageID: b.target.GetPageId()}
	}

	if wantBytes {
		if len(remoteData) > 0 {
			out.bytes = remoteData
		} else {
			addr := &leapmuxv1.ArtifactAddress{Ref: ref, Source: result.GetSource()}
			if addr.GetSource() == nil {
				addr.Source = &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_Library{Library: true}}
			}
			fetched, readErr := readArtifactTransfer(addr, func(req *leapmuxv1.GetArtifactRequest) (*leapmuxv1.GetArtifactResponse, error) {
				var resp leapmuxv1.GetArtifactResponse
				err := callInnerRPC(ctx, peer, "", leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure, req, &resp)
				return &resp, err
			})
			if readErr != nil {
				return browserArtifactPublishResult{}, artifactHintError(inv, readErr)
			}
			out.bytes = fetched
		}
		if len(out.bytes) > 0 && (out.width == 0 || out.height == 0) {
			if cfg, _, decErr := image.DecodeConfig(bytes.NewReader(out.bytes)); decErr == nil &&
				cfg.Width > 0 && cfg.Width <= math.MaxInt32 &&
				cfg.Height > 0 && cfg.Height <= math.MaxInt32 {
				out.width = int32(cfg.Width)
				out.height = int32(cfg.Height)
			}
		}
	}
	return out, nil
}

func publishArtifact(inv *cli.Invocation, isRevise bool) (any, error) {
	input, err := resolveArtifactInputArg(inv)
	if err != nil {
		return nil, err
	}
	var base *leapmuxv1.ArtifactAddress
	if isRevise {
		base, err = artifactCommandAddress(inv, "base-revision")
		if err != nil {
			return nil, err
		}
	}
	var groupID, groupPath string
	if !isRevise {
		groupID, groupPath, err = artifactGroupTarget(inv)
		if err != nil {
			return nil, err
		}
	}
	kindText := stringFlag(inv, "kind")
	kind := leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED
	if kindText != "" {
		kind, err = parseArtifactKindToken(kindText)
		if err != nil {
			return nil, err
		}
	} else if !isRevise {
		if input == "-" {
			return nil, cli.Usagef("specify --kind when reading from stdin")
		}
		inferred, ok := artifact.InferKindFromPath(input)
		if !ok {
			return nil, cli.Usagef("cannot infer --kind from %q; specify --kind explicitly", filepath.Base(input))
		}
		kind = inferred
	}
	requestID := strings.TrimSpace(stringFlag(inv, requestIDFlag))
	if inv.Changed(requestIDFlag) && requestID == "" {
		return nil, cli.Usagef("--request-id must not be empty")
	}
	if requestID == "" {
		scope := "artifact publish"
		if isRevise {
			scope = "artifact revise"
		}
		requestID = requestScopedID("", scope)
	}
	peer, err := openLocalArtifactPublisher(inv)
	if err != nil {
		return nil, err
	}
	data, err := readArtifactInput(inv.Stdin, input)
	if err != nil {
		return nil, err
	}
	fileName := stringFlag(inv, "file-name")
	sourcePath := ""
	if input != "-" {
		if fileName == "" {
			fileName = filepath.Base(input)
		}
		if abs, absErr := filepath.Abs(input); absErr == nil {
			sourcePath = abs
		}
	}
	ctx, cancel := rpcDeadline(inv.Context)
	defer cancel()
	if base != nil && base.GetRef().GetRevisionId() == "" {
		head, headErr := resolveArtifactHeadRevision(func(method string, req, resp proto.Message) error {
			return callInnerRPC(ctx, peer, "", method, req, resp)
		}, base)
		if headErr != nil {
			return nil, artifactHintError(inv, headErr)
		}
		base.Ref.RevisionId = head.GetRef().GetRevisionId()
	}
	var result leapmuxv1.ArtifactRevisionView
	if err := callInnerRPC(ctx, peer, "", leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
		Kind: kind, Source: data, RequestId: requestID, Base: base, FileName: fileName,
		MediaType: stringFlag(inv, "media-type"), Title: stringFlag(inv, "title"), Summary: stringFlag(inv, "summary"),
		SourcePath: sourcePath, Fork: isRevise && boolFlag(inv, forkFlag), SuppressCard: !isRevise && boolFlag(inv, noCardFlag),
		ParentGroupId: groupID, GroupRelativePath: groupPath,
	}, &result); err != nil {
		return nil, artifactHintError(inv, err)
	}
	receipt, err := artifactCLIReceiptFromView(&result)
	if err != nil {
		return nil, err
	}
	suggestArtifactGroup(inv, &result)
	return receipt, nil
}

// suggestArtifactGroup prints one command that groups the artifacts that this tab published one by
// one. It writes to stderr, so a script still reads only the receipt on stdout.
func suggestArtifactGroup(inv *cli.Invocation, view *leapmuxv1.ArtifactRevisionView) {
	others := view.GetUngroupedArtifactIds()
	if len(others) == 0 {
		return
	}
	ids := append(slices.Clone(others), view.GetRevision().GetRef().GetArtifactId())
	_ = inv.Printer.Notice(`hint: the %d newest artifacts that this tab published outside a group are still separate. When they belong together, move them into one artifact group: leapmux artifact group publish --title "<title>" --artifact %s`,
		len(ids), strings.Join(ids, " --artifact "))
}

type artifactCLIReceipt struct {
	ArtifactID string `json:"artifactId"`
	RevisionID string `json:"revisionId"`
	Revision   uint64 `json:"revision"`
	MessageID  string `json:"messageId,omitempty"`
	Seq        string `json:"seq,omitempty"`
	Kind       string `json:"kind"`
	MediaType  string `json:"mediaType"`
	SourceSize uint64 `json:"sourceSize"`
}

func (r artifactCLIReceipt) summary() string {
	if r.MessageID != "" {
		return fmt.Sprintf("%s · revision %d (%s) · message %s", r.ArtifactID, r.Revision, r.RevisionID, r.MessageID)
	}
	return fmt.Sprintf("%s · revision %d (%s)", r.ArtifactID, r.Revision, r.RevisionID)
}

func (r artifactCLIReceipt) RenderText(w io.Writer) error {
	_, err := fmt.Fprintln(w, r.summary())
	return err
}

func (r artifactCLIReceipt) QuietLines() []string { return []string{r.ArtifactID} }

func readArtifactInput(stdin io.Reader, path string) ([]byte, error) {
	var data []byte
	var err error
	if path == "-" {
		data, err = regularfile.ReadAll(stdin, contracts.MaxArtifactSourceBytes)
	} else {
		data, err = regularfile.Read(path, contracts.MaxArtifactSourceBytes)
	}
	switch {
	case errors.Is(err, regularfile.ErrNotRegular):
		return nil, cli.Usagef("%s is not a regular file", path)
	case errors.Is(err, regularfile.ErrTooLarge):
		return nil, cli.Usagef("artifact input must contain between 1 and %d bytes", contracts.MaxArtifactSourceBytes)
	case err != nil:
		return nil, fmt.Errorf("read artifact input: %w", err)
	case len(data) == 0:
		return nil, cli.Usagef("artifact input must contain between 1 and %d bytes", contracts.MaxArtifactSourceBytes)
	}
	return data, nil
}

func writeArtifactOutput(out io.Writer, destination string, data []byte) error {
	if destination != "-" {
		// Best effort, as for every CLI writer: a file under an excluded
		// category of the LeapMux directory stays out of `git status`.
		_ = repopaths.EnsureExcludedIfInside(destination)
		return atomicfile.WriteFile(destination, data, 0o600)
	}
	written, err := out.Write(data)
	if err == nil && written != len(data) {
		err = io.ErrShortWrite
	}
	return err
}

func newArtifactGetCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use: "get <artifact>", Short: "Download the original bytes of an artifact revision",
		Long: `Download the original bytes of an artifact, by default of its newest revision.

--output saves them to a file, and replaces a file that exists there. Without
it, the command writes the raw bytes to standard output, also with --json. To
see the details of an artifact, run "leapmux artifact list --json".

The command searches all online Workers by default. It looks in the Artifacts
Library unless --source-message or --source-tab gives another place.`,
		Examples: []cli.Example{
			{Command: "leapmux artifact get a1 --output report.md"},
			{Command: "leapmux artifact get a1 --worker name:build-box --output report.md"},
			{Command: "leapmux artifact get a1 --revision r1 --source-message m1 --output ci-report.html"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("revision", "", "full ID of the revision (default: the newest one)")
			fs.String("output", "-", "file to write, or \"-\" for standard output")
			addArtifactSourceFlags(fs)
			addWorkerFilterFlag(fs)
		},
		Run: runArtifactGet,
	})
}

func runArtifactGet(inv *cli.Invocation) (any, error) {
	address, err := artifactCommandAddress(inv, "revision")
	if err != nil {
		return nil, err
	}
	out := stringFlag(inv, "output")
	if out == "" {
		return nil, cli.Usagef("--output must be a path or -")
	}
	var data []byte
	if err := withArtifactWorker(inv, address, func(call artifactCall) error {
		if address.GetRef().GetRevisionId() == "" {
			head, headErr := resolveArtifactHeadRevision(call, address)
			if headErr != nil {
				return headErr
			}
			address.Ref.RevisionId = head.GetRef().GetRevisionId()
		}
		var readErr error
		data, readErr = readArtifactTransfer(address, func(req *leapmuxv1.GetArtifactRequest) (*leapmuxv1.GetArtifactResponse, error) {
			var response leapmuxv1.GetArtifactResponse
			err := call(leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure, req, &response)
			return &response, err
		})
		return readErr
	}); err != nil {
		return nil, err
	}
	return nil, writeArtifactOutput(inv.Printer.Out, out, data)
}

func readArtifactTransfer(address *leapmuxv1.ArtifactAddress, fetch func(*leapmuxv1.GetArtifactRequest) (*leapmuxv1.GetArtifactResponse, error)) ([]byte, error) {
	var data []byte
	var metadata *leapmuxv1.ArtifactRevision
	for {
		r, err := fetch(&leapmuxv1.GetArtifactRequest{
			Address: address, Representation: leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE,
			Offset: uint64(len(data)), Limit: contracts.MaxArtifactSourceBytes,
		})
		if err != nil {
			return nil, err
		}
		total, chunk := r.GetTotalSize(), r.GetChunk()
		view := r.GetView()
		revision := view.GetRevision()
		if total == 0 || total > contracts.MaxArtifactSourceBytes || total < uint64(len(data)) ||
			len(chunk) == 0 || uint64(len(chunk)) > total-uint64(len(data)) ||
			!proto.Equal(revision.GetRef(), address.GetRef()) || !proto.Equal(view.GetSource(), address.GetSource()) ||
			revision.GetSourceSize() != total ||
			r.GetRepresentation() != leapmuxv1.ArtifactRepresentation_ARTIFACT_REPRESENTATION_SOURCE {
			return nil, errors.New("the Worker returned an invalid artifact range")
		}
		if metadata == nil {
			metadata = proto.CloneOf(revision)
			data = make([]byte, 0, int(total))
		} else if !proto.Equal(metadata, revision) {
			return nil, errors.New("the artifact changed during download")
		}
		data = append(data, chunk...)
		if uint64(len(data)) == total {
			return data, nil
		}
	}
}

func newArtifactListCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use: "list", Short: "List artifacts across online Workers",
		Long: `List artifacts from all online Workers, newest first. An artifact group takes one
row, whose KIND states the number of artifacts in it. "leapmux artifact group get"
shows its content. --flat lists every artifact instead, and no group.`,
		Examples: []cli.Example{
			{Command: "leapmux artifact list"},
			{Command: "leapmux artifact list --kind markdown,svg --query design --json"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.StringSlice("kind", nil, "filter by artifact kind; comma-separated kinds also work")
			cli.SetEnum(fs, "kind", artifactKindTokens()...)
			fs.String("query", "", "keep only the artifacts whose title, summary, file name, or path holds this text, in any letter case")
			fs.Uint32("limit", 50, "maximum number of artifacts to return (1-100)")
			fs.String("cursor", "", "pagination cursor from a previous list call")
			fs.Bool("all", false, "also list the artifacts that \"leapmux artifact hide\" removed from the library")
			fs.Bool("flat", false, "list each artifact of a group in a row of its own, and no groups")
			addWorkerFilterFlag(fs)
		},
		Run: runArtifactList,
	})
}

// artifactCLIListEntry is one row of the library: an artifact, or a group, which has
// a GroupID instead of an artifact and a revision.
type artifactCLIListEntry struct {
	WorkerID      string `json:"workerId"`
	ArtifactID    string `json:"artifactId,omitempty"`
	RevisionID    string `json:"revisionId,omitempty"`
	Revision      uint64 `json:"revision,omitempty"`
	RevisionCount uint64 `json:"revisionCount,omitempty"`
	GroupID       string `json:"groupId,omitempty"`
	ItemCount     uint32 `json:"itemCount,omitempty"`
	SubgroupCount uint32 `json:"subgroupCount,omitempty"`
	Kind          string `json:"kind"`
	Title         string `json:"title"`
	Summary       string `json:"summary,omitempty"`
	SourceSize    uint64 `json:"sourceSize"`
	UpdatedAt     string `json:"updatedAt"`
	SourcePath    string `json:"sourcePath,omitempty"`
	Hidden        bool   `json:"hidden,omitempty"`
	workerHasMore bool
}

// A library entry and a child of a group both hold one artifact or one group.
type artifactListItem interface {
	GetGroup() *leapmuxv1.ArtifactGroupSummary
	GetArtifact() *leapmuxv1.ArtifactSummary
}

func artifactListEntry(workerID string, entry artifactListItem) artifactCLIListEntry {
	if group := entry.GetGroup(); group != nil {
		return artifactCLIListEntry{
			WorkerID:      workerID,
			GroupID:       group.GetGroupId(),
			ItemCount:     group.GetItemCount(),
			SubgroupCount: group.GetSubgroupCount(),
			Kind:          groupKindToken,
			Title:         group.GetTitle(),
			Summary:       group.GetSummary(),
			SourceSize:    group.GetTotalSize(),
			UpdatedAt:     group.GetUpdatedAt(),
			Hidden:        group.GetHidden(),
		}
	}
	item := entry.GetArtifact()
	rev := item.GetLatest().GetRevision()
	return artifactCLIListEntry{
		WorkerID:      workerID,
		ArtifactID:    rev.GetRef().GetArtifactId(),
		RevisionID:    rev.GetRef().GetRevisionId(),
		Revision:      rev.GetOrdinal(),
		RevisionCount: item.GetRevisionCount(),
		Kind:          artifact.KindToken(rev.GetKind()),
		Title:         rev.GetTitle(),
		Summary:       rev.GetSummary(),
		SourceSize:    rev.GetSourceSize(),
		UpdatedAt:     rev.GetCreatedAt(),
		SourcePath:    item.GetSourcePath(),
		Hidden:        item.GetHidden(),
	}
}

func (e artifactCLIListEntry) id() string {
	if e.GroupID != "" {
		return e.GroupID
	}
	return e.ArtifactID
}

type artifactCLIListResult struct {
	Artifacts  []artifactCLIListEntry `json:"artifacts"`
	NextCursor string                 `json:"nextCursor,omitempty"`
	// empty is the text for a list without rows. Each list command supplies its own text.
	empty string
}

func (r artifactCLIListResult) RenderText(w io.Writer) error {
	if len(r.Artifacts) == 0 {
		_, err := fmt.Fprintln(w, r.empty)
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "ID\tWORKER\tKIND\tVER\tSIZE\tTITLE"); err != nil {
		return err
	}
	for _, item := range r.Artifacts {
		title := item.Title
		if item.Hidden {
			title += " [hidden]"
		}
		kind, version := item.Kind, fmt.Sprintf("v%d", item.Revision)
		if item.GroupID != "" {
			kind, version = fmt.Sprintf("%s (%d)", item.Kind, item.ItemCount), "—"
		}
		if _, err := fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d B\t%s\n", item.id(), cli.ShortID(item.WorkerID), kind, version, item.SourceSize, title); err != nil {
			return err
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if r.NextCursor != "" {
		_, err := fmt.Fprintf(w, "next cursor: %s\n", r.NextCursor)
		return err
	}
	return nil
}

func (r artifactCLIListResult) QuietLines() []string {
	lines := make([]string, 0, len(r.Artifacts))
	for _, item := range r.Artifacts {
		lines = append(lines, item.id())
	}
	return lines
}

func runArtifactList(inv *cli.Invocation) (any, error) {
	kindValues, _ := inv.Command.Flags().GetStringSlice("kind")
	kinds := make([]leapmuxv1.ArtifactKind, 0, len(kindValues))
	for _, raw := range kindValues {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		k, err := parseArtifactKindToken(raw)
		if err != nil {
			return nil, err
		}
		kinds = append(kinds, k)
	}
	limit, _ := inv.Command.Flags().GetUint32("limit")
	includeHidden, _ := inv.Command.Flags().GetBool("all")
	mode := leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_ALL
	if boolFlag(inv, "flat") {
		mode = leapmuxv1.ArtifactListMode_ARTIFACT_LIST_MODE_ARTIFACTS_ONLY
	}
	req := &leapmuxv1.ListArtifactsRequest{
		Kinds:         kinds,
		Query:         stringFlag(inv, "query"),
		Limit:         limit,
		Cursor:        stringFlag(inv, "cursor"),
		IncludeHidden: includeHidden,
		Mode:          mode,
	}
	result, err := listArtifactCatalog(inv, req, "No artifacts found.")
	return result, artifactHintError(inv, err)
}

func newArtifactHideCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use: "hide <artifact>", Short: "Take an artifact out of the Artifacts Library", Mutates: true,
		Long: "Take an artifact out of the Artifacts Library. The cards in chats still open it. --undo puts it back into the library.",
		Examples: []cli.Example{
			{Command: "leapmux artifact hide a1"},
			{Command: "leapmux artifact hide a1 --undo"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Bool("undo", false, "restore a hidden artifact to the Artifacts Library")
			addWorkerFilterFlag(fs)
		},
		Run: runArtifactHide,
	})
}

type artifactCLIHideResult struct {
	ArtifactID string `json:"artifactId"`
	Hidden     bool   `json:"hidden"`
}

func (r artifactCLIHideResult) RenderText(w io.Writer) error {
	return renderLibraryVisibility(w, r.ArtifactID, r.Hidden)
}

func renderLibraryVisibility(w io.Writer, id string, hidden bool) error {
	format := "Restored %s to the Artifacts Library.\n"
	if hidden {
		format = "Hidden %s from the Artifacts Library.\n"
	}
	_, err := fmt.Fprintf(w, format, id)
	return err
}

func (r artifactCLIHideResult) QuietLines() []string { return []string{r.ArtifactID} }

func runArtifactHide(inv *cli.Invocation) (any, error) {
	artifactID := strings.TrimSpace(inv.Arg("artifact"))
	if artifactID == "" {
		return nil, cli.Usagef("specify an artifact ID")
	}
	address := artifactLibraryAddress(artifactID)
	undo, _ := inv.Command.Flags().GetBool("undo")
	if err := withArtifactWorker(inv, address, func(call artifactCall) error {
		if undo {
			var resp leapmuxv1.UnhideArtifactResponse
			return call(leapmuxv1connect.WorkerArtifactServiceUnhideArtifactProcedure,
				&leapmuxv1.UnhideArtifactRequest{ArtifactId: artifactID}, &resp)
		}
		var resp leapmuxv1.HideArtifactResponse
		return call(leapmuxv1connect.WorkerArtifactServiceHideArtifactProcedure,
			&leapmuxv1.HideArtifactRequest{ArtifactId: artifactID}, &resp)
	}); err != nil {
		return nil, err
	}
	return artifactCLIHideResult{ArtifactID: artifactID, Hidden: !undo}, nil
}

func newArtifactCloseViewCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use: "close-view", Short: "Close an artifact tab, by the full IDs of its Worker and its tab", Mutates: true, Destructive: true,
		Long:     "Close one artifact tab. The command needs your own sign-in (\"leapmux auth login\"), also inside a tab in LeapMux, and it refuses --ssh and --via-worker.",
		Examples: []cli.Example{{Command: "leapmux artifact close-view --worker-id w1 --tab-id t1"}},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("worker-id", "", "full ID of the Worker that holds the artifact")
			fs.String("tab-id", "", "full ID of the artifact tab, as \"leapmux tab list --json\" prints it")
			cli.MarkRequired(fs, "worker-id")
			cli.MarkRequired(fs, "tab-id")
		},
		Run: func(inv *cli.Invocation) (any, error) {
			worker, tab := stringFlag(inv, "worker-id"), stringFlag(inv, "tab-id")
			if strings.TrimSpace(worker) == "" || strings.TrimSpace(tab) == "" {
				return nil, cli.Usagef("specify both --worker-id and --tab-id")
			}
			if inv.Changed("ssh") || inv.Changed(viaWorkerFlag) {
				return nil, cli.Usagef("artifact close-view uses a direct Hub session")
			}
			hubURL, err := hubURLFor(inv.Command)
			if err != nil {
				return nil, err
			}
			peer, err := control.NewClientForHub(hubURL)
			if err != nil {
				return nil, err
			}
			configurePeer(peer, inv)
			ctx, cancel := rpcDeadline(inv.Context)
			defer cancel()
			client := leapmuxv1connect.NewLayoutServiceClient(peer.ConnectClient())
			_, err = client.CloseArtifactViewer(ctx, &leapmuxv1.CloseArtifactViewerRequest{WorkerId: worker, TabId: tab})
			return nil, withHubVersion(ctx, peer, err)
		},
	})
}

func newArtifactSearchCommand() *cobra.Command {
	return withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use:   "search <query>",
		Short: "Search saved artifacts and artifact groups across Workers over E2EE",
		Long:  "Full-text search across artifact titles, summaries, rendered content, and optional raw source or historical revisions.",
		Examples: []cli.Example{
			{Command: `leapmux artifact search "architecture"`},
			{Command: `leapmux artifact search "latency" --versions all --kind chart,markdown`},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.StringSlice("kind", nil, "filter by artifact kind; comma-separated kinds also work")
			cli.SetEnum(fs, "kind", artifactKindTokens()...)
			fs.String("versions", "latest", "which revisions to search")
			cli.SetEnum(fs, "versions", "latest", "all")
			fs.Bool("include-hidden", false, "include artifacts hidden from the library")
			fs.Bool("include-archived", false, "include artifacts from archived workspaces")
			fs.Bool("search-source", false, "also search raw HTML/SVG/JSON source text")
			fs.IntP("limit", "n", 50, "maximum number of hits to return")
			addWorkerFilterFlag(fs)
		},
		Run: runArtifactSearch,
	}), commandSshPolicy{temporary: temporarySshAllow})
}

func runArtifactSearch(inv *cli.Invocation) (any, error) {
	q := strings.TrimSpace(inv.Arg("query"))
	if q == "" {
		return nil, cli.Usagef("query is required")
	}
	limit, err := inv.Command.Flags().GetInt("limit")
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		return nil, cli.Usagef("--limit must be between 1 and 500")
	}
	s, err := openStreamSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	workers, offlineWorkers, err := resolveSearchWorkersWithOffline(s)
	if err != nil {
		return nil, err
	}
	var offlineWarnings []string
	for _, wid := range offlineWorkers {
		offlineWarnings = append(offlineWarnings, fmt.Sprintf("worker %s: offline", wid))
	}
	kindsFlag, _ := inv.Command.Flags().GetStringSlice("kind")
	allVersions := strings.EqualFold(stringFlag(inv, "versions"), "all")

	fanRes := executeDomainFanout(s.ctx, s.c, searchFanoutSpec{
		domain:    leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT,
		procedure: leapmuxv1connect.WorkerSearchServiceSearchArtifactsProcedure,
		workerIDs: workers,
		sortMode:  leapmuxv1.SearchSort_SEARCH_SORT_BEST,
		limit:     limit,
		baseCommon: &leapmuxv1.SearchCommonQuery{
			RawQuery: q,
			Sort:     leapmuxv1.SearchSort_SEARCH_SORT_BEST,
			Limit:    uint32(limit),
		},
		buildRequest: func(_ string, common *leapmuxv1.SearchCommonQuery) proto.Message {
			return &leapmuxv1.SearchArtifactsRequest{
				Common:          common,
				Kinds:           parseArtifactKindsFlag(kindsFlag),
				AllVersions:     allVersions,
				IncludeHidden:   boolFlag(inv, "include-hidden"),
				IncludeArchived: boolFlag(inv, "include-archived"),
				SearchSource:    boolFlag(inv, "search-source"),
			}
		},
	})
	if len(fanRes.failures) > 0 && fanRes.succeeded == 0 {
		return nil, selectSearchFailure(fanRes.failures)
	}
	hits := make([]searchHitJSON, 0, len(fanRes.hits))
	for _, h := range fanRes.hits {
		hits = append(hits, toSearchHitJSON(h))
	}
	var colorMode cli.ColorMode
	if inv.Printer != nil {
		colorMode = inv.Printer.Color
	}
	allWarnings := append(append([]string(nil), offlineWarnings...), fanRes.warnings...)
	failedWorkers := make([]string, 0, len(fanRes.failures))
	for _, f := range fanRes.failures {
		failedWorkers = append(failedWorkers, f.workerID)
	}
	slices.Sort(failedWorkers)
	covComplete := fanRes.complete && len(fanRes.failures) == 0 && len(offlineWorkers) == 0
	return unifiedSearchResult{
		Query: q,
		Hits:  hits,
		Coverage: searchCoverageJSON{
			Complete:         covComplete,
			WorkersQueried:   fanRes.queried,
			WorkersSucceeded: fanRes.succeeded,
			WorkersFailed:    len(fanRes.failures),
			OfflineWorkers:   offlineWorkers,
			FailedWorkers:    failedWorkers,
			Warnings:         allWarnings,
		},
		Complete:   covComplete,
		More:       fanRes.hasMore,
		NextCursor: fanRes.nextCursor,
		colorMode:  colorMode,
	}, nil
}
