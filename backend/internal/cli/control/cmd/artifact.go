package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"

	"connectrpc.com/connect/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	"github.com/leapmux/leapmux/internal/worker/controlenv"
	"github.com/leapmux/leapmux/util/atomicfile"
)

const artifactKindPrefix = "ARTIFACT_KIND_"

func artifactKindToken(kind leapmuxv1.ArtifactKind) string {
	return strings.ToLower(strings.TrimPrefix(kind.String(), artifactKindPrefix))
}

func artifactKindTokens() []string {
	values := leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED.Descriptor().Values()
	names := make([]string, 0, values.Len()-1)
	for i := 1; i < values.Len(); i++ {
		names = append(names, artifactKindToken(leapmuxv1.ArtifactKind(values.Get(i).Number())))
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
		newArtifactListCommand(), newArtifactHideCommand(),
		newArtifactReportSchemaCommand(), newArtifactCloseViewCommand())
	group.Long = "Publish artifacts through an active agent tab or workspace terminal tab's local control socket, list or hide library artifacts, and download revisions."
	return group
}

func newArtifactPublishCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use: "publish [file]", Short: "Publish an artifact from the current agent or terminal tab", Mutates: true,
		Long: `Run this command during an active turn in a LeapMux agent tab or inside a
workspace terminal tab (quake terminals are not supported). The command uses the
tab's local control socket and token and rejects --hub, --ssh, and --via-worker.

Pass either a positional [file] path or --input (use --input - for stdin).
--kind is inferred from common file extensions when omitted and required for
stdin or unknown extensions. --request-id is auto-generated when omitted.`,
		Examples: []cli.Example{
			{Command: "leapmux artifact publish plan.md --json"},
			{Command: "leapmux artifact publish --kind csv --input timings.csv --request-id timings-1 --json"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addArtifactPublicationFlags(fs)
		},
		Run: func(inv *cli.Invocation) (any, error) { return publishArtifact(inv, false) },
	})
}

func newArtifactReviseCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use: "revise <artifact> [file]", Short: "Publish a new revision of an existing artifact", Mutates: true,
		Long: `Publish a new revision from an active agent turn or workspace terminal tab.
Omit --source-message and --source-tab to address the artifact through the
Worker's Artifacts Library. Omit --base-revision to resolve the current head
revision automatically before publishing.

Pass either a positional [file] path or --input (use --input - for stdin).
--kind defaults to the base kind and --request-id is auto-generated when omitted.`,
		Examples: []cli.Example{
			{Command: "leapmux artifact revise a1 updated-plan.md --json"},
			{Command: "leapmux artifact revise a1 --base-revision r1 --source-message m1 --input report.json --request-id run-2 --json"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addArtifactPublicationFlags(fs)
			fs.String("base-revision", "", "exact base revision ID (defaults to current head)")
			cli.SetFlagGroup(fs, "base-revision", "Source")
			addArtifactSourceFlags(fs)
		},
		Run: func(inv *cli.Invocation) (any, error) { return publishArtifact(inv, true) },
	})
}

func addArtifactPublicationFlags(fs *pflag.FlagSet) {
	fs.String("kind", "", "source format (inferred from file extension on publish, inherited on revise)")
	cli.SetEnum(fs, "kind", artifactKindTokens()...)
	fs.String("input", "", "read source bytes from this path, or use - for stdin")
	fs.String("request-id", "", "publication request ID to reuse for an exact retry (auto-generated when omitted)")
	fs.String("title", "", "title for the artifact")
	fs.String("summary", "", "short description of the artifact")
	fs.String("file-name", "", "filename to suggest when downloading the source")
	fs.String("media-type", "", "media type of the source bytes")
	for _, flag := range []string{"kind", "input", "media-type"} {
		cli.SetFlagGroup(fs, flag, "Input")
	}
	for _, flag := range []string{"request-id", "title", "summary", "file-name"} {
		cli.SetFlagGroup(fs, flag, "Publication")
	}
}

func addArtifactSourceFlags(fs *pflag.FlagSet) {
	fs.String("source-message", "", "exact source message ID")
	fs.String("source-tab", "", "exact saved artifact tab ID")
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

func artifactHintError(inv *cli.Invocation, err error, kind leapmuxv1.ArtifactKind) error {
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
	case connect.CodeInvalidArgument:
		if kind == leapmuxv1.ArtifactKind_ARTIFACT_KIND_REPORT || kind == leapmuxv1.ArtifactKind_ARTIFACT_KIND_CHART {
			return &artifactHintWrapper{
				err:   err,
				hints: []string{`run "leapmux artifact report-schema" to inspect the required JSON schema`},
			}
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

func resolveArtifactHead(
	ctx context.Context,
	call func(ctx context.Context, method string, req, resp proto.Message) error,
	artifactID string,
	source *leapmuxv1.ArtifactSource,
) (string, error) {
	if source.GetMessageId() != "" || source.GetTabId() != "" {
		// Message/tab revision history requires a known revision ID; fall back to
		// library source when resolving the head without an explicit revision ID.
		source = &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_Library{Library: true}}
	}
	var resp leapmuxv1.ListArtifactRevisionsResponse
	if err := call(ctx, leapmuxv1connect.WorkerArtifactServiceListArtifactRevisionsProcedure, &leapmuxv1.ListArtifactRevisionsRequest{
		Address: &leapmuxv1.ArtifactAddress{
			Ref:    &leapmuxv1.ArtifactRef{ArtifactId: artifactID},
			Source: source,
		},
		Limit: 1,
	}, &resp); err != nil {
		return "", err
	}
	if len(resp.GetRevisions()) == 0 || resp.GetRevisions()[0].GetRevision().GetRef().GetRevisionId() == "" {
		return "", connect.NewError(connect.CodeNotFound, "artifact has no revisions")
	}
	return resp.GetRevisions()[0].GetRevision().GetRef().GetRevisionId(), nil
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
		headID, headErr := resolveArtifactHead(ctx, func(ctx context.Context, method string, req, resp proto.Message) error {
			return callInnerRPC(ctx, peer, "", method, req, resp)
		}, base.GetRef().GetArtifactId(), base.GetSource())
		if headErr != nil {
			return nil, artifactHintError(inv, headErr, kind)
		}
		base.Ref.RevisionId = headID
	}
	var result leapmuxv1.ArtifactRevisionView
	if err := callInnerRPC(ctx, peer, "", leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
		Kind: kind, Source: data, RequestId: requestID, Base: base, FileName: fileName,
		MediaType: stringFlag(inv, "media-type"), Title: stringFlag(inv, "title"), Summary: stringFlag(inv, "summary"),
		SourcePath: sourcePath,
	}, &result); err != nil {
		return nil, artifactHintError(inv, err, kind)
	}
	revision := result.GetRevision()
	ref, origin := revision.GetRef(), result.GetOrigin()
	if ref.GetArtifactId() == "" || ref.GetRevisionId() == "" || revision.GetOrdinal() == 0 {
		return nil, errors.New("the Worker returned an incomplete publication receipt")
	}
	receipt := artifactCLIReceipt{
		ArtifactID: ref.ArtifactId, RevisionID: ref.RevisionId, Revision: revision.Ordinal,
		Kind: artifactKindToken(revision.Kind), MediaType: revision.MediaType, SourceSize: revision.SourceSize,
	}
	if origin != nil && origin.GetMessageId() != "" {
		receipt.MessageID = origin.GetMessageId()
		receipt.Seq = strconv.FormatInt(origin.GetMessageSeq(), 10)
	}
	return receipt, nil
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

func (r artifactCLIReceipt) RenderText(w io.Writer) error {
	if r.MessageID != "" {
		_, err := fmt.Fprintf(w, "%s · revision %d (%s) · message %s\n", r.ArtifactID, r.Revision, r.RevisionID, r.MessageID)
		return err
	}
	_, err := fmt.Fprintf(w, "%s · revision %d (%s)\n", r.ArtifactID, r.Revision, r.RevisionID)
	return err
}

func (r artifactCLIReceipt) QuietLines() []string { return []string{r.ArtifactID} }

func readArtifactInput(stdin io.Reader, path string) (data []byte, err error) {
	input := stdin
	if path != "-" {
		file, openErr := os.Open(path)
		if openErr != nil {
			return nil, fmt.Errorf("open artifact input: %w", openErr)
		}
		defer func() {
			if closeErr := file.Close(); closeErr != nil && err == nil {
				data = nil
				err = fmt.Errorf("close artifact input: %w", closeErr)
			}
		}()
		input = file
	}
	data, err = io.ReadAll(io.LimitReader(input, contracts.MaxArtifactSourceBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read artifact input: %w", err)
	}
	if len(data) == 0 || len(data) > contracts.MaxArtifactSourceBytes {
		return nil, cli.Usagef("artifact input must contain between 1 and %d bytes", contracts.MaxArtifactSourceBytes)
	}
	return data, nil
}

func newArtifactGetCommand() *cobra.Command {
	return withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use: "get <artifact>", Short: "Download the original bytes of an artifact revision",
		Long: `Download the original bytes of an artifact. Omit --revision to resolve and
download the latest head revision. Omit --source-message and --source-tab to
address the artifact through the Worker's Artifacts Library.

The command reads every page of the source before writing any bytes. A successful
--output path replaces that file. Use --output - for raw bytes on stdout.`,
		Examples: []cli.Example{
			{Command: "leapmux artifact get a1 --output report.md"},
			{Command: "leapmux artifact get a1 --revision r1 --source-message m1 --output ci-report.json"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("revision", "", "exact revision ID (defaults to current head)")
			fs.String("output", "-", "replace this file after verifying the bytes, or use - for stdout")
			addArtifactSourceFlags(fs)
			addWorkerFlag(fs)
		},
		Run: runArtifactGet,
	}), commandSshPolicy{ambientWorker: true})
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
	sess, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer sess.Close()
	workerID, err := sess.resolveWorkerTarget(workerTargetScope)
	if err != nil {
		return nil, err
	}
	var data []byte
	err = withWorkerChannel(sess.ctx, sess.c, workerID, func(worker workerCall) error {
		if address.GetRef().GetRevisionId() == "" {
			headID, headErr := resolveArtifactHead(sess.ctx, worker.Call, address.GetRef().GetArtifactId(), address.GetSource())
			if headErr != nil {
				return headErr
			}
			address.Ref.RevisionId = headID
		}
		var readErr error
		data, readErr = readArtifactTransfer(address, func(req *leapmuxv1.GetArtifactRequest) (*leapmuxv1.GetArtifactResponse, error) {
			var response leapmuxv1.GetArtifactResponse
			err := worker.Call(sess.ctx, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure, req, &response)
			return &response, err
		})
		return readErr
	})
	if err != nil {
		return nil, artifactHintError(inv, err, leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED)
	}
	if err := sess.ctx.Err(); err != nil {
		return nil, err
	}
	if out != "-" {
		return nil, atomicfile.WriteFile(out, data, 0o600)
	}
	written, err := inv.Printer.Out.Write(data)
	if err == nil && written != len(data) {
		err = io.ErrShortWrite
	}
	return nil, err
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
	return withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use: "list", Short: "List artifacts in the Worker's Artifacts Library",
		Long: "List non-hidden artifacts on the target Worker. Use --all to include soft-hidden artifacts, --kind to filter by kind, and --query to search titles, summaries, filenames, and paths.",
		Examples: []cli.Example{
			{Command: "leapmux artifact list"},
			{Command: "leapmux artifact list --kind markdown,svg --query design --json"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.StringSlice("kind", nil, "filter by artifact kind (repeatable or comma-separated)")
			cli.SetEnum(fs, "kind", artifactKindTokens()...)
			fs.String("query", "", "case-insensitive substring search across title, summary, filename, and path")
			fs.Uint32("limit", 50, "maximum number of artifacts to return (1-100)")
			fs.String("cursor", "", "pagination cursor from a previous list call")
			fs.Bool("all", false, "include artifacts soft-hidden from the Artifacts Library")
			addWorkerFlag(fs)
		},
		Run: runArtifactList,
	}), commandSshPolicy{ambientWorker: true})
}

type artifactCLIListEntry struct {
	ArtifactID    string `json:"artifactId"`
	RevisionID    string `json:"revisionId"`
	Revision      uint64 `json:"revision"`
	RevisionCount uint64 `json:"revisionCount"`
	Kind          string `json:"kind"`
	Title         string `json:"title"`
	Summary       string `json:"summary,omitempty"`
	SourceSize    uint64 `json:"sourceSize"`
	UpdatedAt     string `json:"updatedAt"`
	SourcePath    string `json:"sourcePath,omitempty"`
	Hidden        bool   `json:"hidden,omitempty"`
}

type artifactCLIListResult struct {
	Artifacts  []artifactCLIListEntry `json:"artifacts"`
	NextCursor string                 `json:"nextCursor,omitempty"`
}

func (r artifactCLIListResult) RenderText(w io.Writer) error {
	if len(r.Artifacts) == 0 {
		_, err := fmt.Fprintln(w, "No artifacts found.")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, "ID\tKIND\tVER\tSIZE\tTITLE"); err != nil {
		return err
	}
	for _, item := range r.Artifacts {
		title := item.Title
		if item.Hidden {
			title += " [hidden]"
		}
		if _, err := fmt.Fprintf(tw, "%s\t%s\tv%d\t%d B\t%s\n", item.ArtifactID, item.Kind, item.Revision, item.SourceSize, title); err != nil {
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
		lines = append(lines, item.ArtifactID)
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
	req := &leapmuxv1.ListArtifactsRequest{
		Kinds:         kinds,
		Query:         stringFlag(inv, "query"),
		Limit:         limit,
		Cursor:        stringFlag(inv, "cursor"),
		IncludeHidden: includeHidden,
	}
	sess, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer sess.Close()
	workerID, err := sess.resolveWorkerTarget(workerTargetScope)
	if err != nil {
		return nil, err
	}
	var resp leapmuxv1.ListArtifactsResponse
	err = withWorkerChannel(sess.ctx, sess.c, workerID, func(worker workerCall) error {
		return worker.Call(sess.ctx, leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure, req, &resp)
	})
	if err != nil {
		return nil, artifactHintError(inv, err, leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED)
	}
	out := artifactCLIListResult{
		Artifacts:  make([]artifactCLIListEntry, 0, len(resp.GetArtifacts())),
		NextCursor: resp.GetNextCursor(),
	}
	for _, item := range resp.GetArtifacts() {
		rev := item.GetLatest().GetRevision()
		out.Artifacts = append(out.Artifacts, artifactCLIListEntry{
			ArtifactID:    rev.GetRef().GetArtifactId(),
			RevisionID:    rev.GetRef().GetRevisionId(),
			Revision:      rev.GetOrdinal(),
			RevisionCount: item.GetRevisionCount(),
			Kind:          artifactKindToken(rev.GetKind()),
			Title:         rev.GetTitle(),
			Summary:       rev.GetSummary(),
			SourceSize:    rev.GetSourceSize(),
			UpdatedAt:     rev.GetCreatedAt(),
			SourcePath:    item.GetSourcePath(),
			Hidden:        item.GetHidden(),
		})
	}
	return out, nil
}

func newArtifactHideCommand() *cobra.Command {
	return withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use: "hide <artifact>", Short: "Soft-hide an artifact from the Artifacts Library", Mutates: true,
		Long: "Soft-hide an artifact from the Artifacts Library without deleting its stored bytes or breaking existing chat links. Pass --undo to restore it to the library.",
		Examples: []cli.Example{
			{Command: "leapmux artifact hide a1"},
			{Command: "leapmux artifact hide a1 --undo"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Bool("undo", false, "restore a hidden artifact to the Artifacts Library")
			addWorkerFlag(fs)
		},
		Run: runArtifactHide,
	}), commandSshPolicy{ambientWorker: true})
}

type artifactCLIHideResult struct {
	ArtifactID string `json:"artifactId"`
	Hidden     bool   `json:"hidden"`
}

func (r artifactCLIHideResult) RenderText(w io.Writer) error {
	if r.Hidden {
		_, err := fmt.Fprintf(w, "Hidden %s from the Artifacts Library.\n", r.ArtifactID)
		return err
	}
	_, err := fmt.Fprintf(w, "Restored %s to the Artifacts Library.\n", r.ArtifactID)
	return err
}

func (r artifactCLIHideResult) QuietLines() []string { return []string{r.ArtifactID} }

func runArtifactHide(inv *cli.Invocation) (any, error) {
	artifactID := strings.TrimSpace(inv.Arg("artifact"))
	if artifactID == "" {
		return nil, cli.Usagef("specify an artifact ID")
	}
	undo, _ := inv.Command.Flags().GetBool("undo")
	sess, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer sess.Close()
	workerID, err := sess.resolveWorkerTarget(workerTargetScope)
	if err != nil {
		return nil, err
	}
	err = withWorkerChannel(sess.ctx, sess.c, workerID, func(worker workerCall) error {
		if undo {
			var resp leapmuxv1.UnhideArtifactResponse
			return worker.Call(sess.ctx, leapmuxv1connect.WorkerArtifactServiceUnhideArtifactProcedure,
				&leapmuxv1.UnhideArtifactRequest{ArtifactId: artifactID}, &resp)
		}
		var resp leapmuxv1.HideArtifactResponse
		return worker.Call(sess.ctx, leapmuxv1connect.WorkerArtifactServiceHideArtifactProcedure,
			&leapmuxv1.HideArtifactRequest{ArtifactId: artifactID}, &resp)
	})
	if err != nil {
		return nil, artifactHintError(inv, err, leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED)
	}
	return artifactCLIHideResult{ArtifactID: artifactID, Hidden: !undo}, nil
}

func newArtifactCloseViewCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use: "close-view", Short: "Close a saved artifact tab by exact Worker and tab IDs", Mutates: true, Destructive: true,
		Long:     "Close the saved tab through a direct Hub session. The command rejects --ssh and --via-worker.",
		Examples: []cli.Example{{Command: "leapmux artifact close-view --worker-id w1 --tab-id t1"}},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("worker-id", "", "exact Worker ID from the artifact viewer")
			fs.String("tab-id", "", "exact artifact tab ID from the viewer")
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
			client := leapmuxv1connect.NewUserCRDTClient(peer.ConnectClient())
			_, err = client.CloseArtifactViewer(ctx, &leapmuxv1.CloseArtifactViewerRequest{WorkerId: worker, TabId: tab})
			return nil, withHubVersion(ctx, peer, err)
		},
	})
}
