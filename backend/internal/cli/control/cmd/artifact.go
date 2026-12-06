package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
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

func newArtifactCommand() *cobra.Command {
	group := cli.Group("artifact", "Publish, download, and manage saved artifacts",
		newArtifactPublishCommand(), newArtifactReviseCommand(), newArtifactGetCommand(),
		newArtifactReportSchemaCommand(), newArtifactCloseViewCommand())
	group.Long = "Publish artifacts through the current agent tab's local control socket. Download an exact revision from an authorized source message or saved tab."
	return group
}

func newArtifactPublishCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use: "publish", Short: "Publish an artifact in the current agent turn", Mutates: true,
		Long: `Run this command during the active turn in a LeapMux agent tab. The command
uses the tab's local control socket and token. It rejects --hub, --ssh, and
--via-worker.

--kind defines how the Worker reads the source bytes. --format defines how
the command prints the publication receipt.`,
		Examples: []cli.Example{{Command: "leapmux artifact publish --kind csv --input timings.csv --request-id timings-1 --json"}},
		Flags: func(fs *pflag.FlagSet) {
			addArtifactPublicationFlags(fs)
			cli.MarkRequired(fs, "kind")
		},
		Run: func(inv *cli.Invocation) (any, error) { return publishArtifact(inv, nil) },
	})
}

func newArtifactReviseCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use: "revise <artifact>", Short: "Publish a revision from an exact base in the current agent turn", Mutates: true,
		Long: `Pass exactly one of --source-message and --source-tab to identify the base.
The Worker requires an exact source message from the current agent's
transcript on this local route. Use --source-tab to identify the exact base
when the current agent also has that revision in its transcript.

Run this command during the active turn in a LeapMux agent tab. The command
uses the tab's local control socket and token. It rejects --hub, --ssh, and
--via-worker.
--kind defines the source format and defaults to the base kind. --format
defines how the command prints the publication receipt.`,
		Examples: []cli.Example{{Command: "leapmux artifact revise a1 --base-revision r1 --source-message m1 --input report.json --request-id run-2 --json"}},
		Flags: func(fs *pflag.FlagSet) {
			addArtifactPublicationFlags(fs)
			fs.String("base-revision", "", "exact base revision ID")
			cli.MarkRequired(fs, "base-revision")
			cli.SetFlagGroup(fs, "base-revision", "Source")
			addArtifactSourceFlags(fs)
		},
		Run: func(inv *cli.Invocation) (any, error) {
			base, err := artifactCommandAddress(inv, "base-revision")
			if err != nil {
				return nil, err
			}
			return publishArtifact(inv, base)
		},
	})
}

func addArtifactPublicationFlags(fs *pflag.FlagSet) {
	fs.String("kind", "", "source format (required for publish, inherited for revise)")
	cli.SetEnum(fs, "kind", artifactKindTokens()...)
	fs.String("input", "", "read source bytes from this path, or use - for stdin")
	fs.String("request-id", "", "publication request ID to reuse for an exact retry")
	fs.String("title", "", "title for the artifact")
	fs.String("summary", "", "short description of the artifact")
	fs.String("file-name", "", "filename to suggest when downloading the source")
	fs.String("media-type", "", "media type of the source bytes")
	cli.MarkRequired(fs, "input")
	cli.MarkRequired(fs, "request-id")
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

func artifactCommandAddress(inv *cli.Invocation, revFlag string) (*leapmuxv1.ArtifactAddress, error) {
	message, tab := stringFlag(inv, "source-message"), stringFlag(inv, "source-tab")
	if (message == "") == (tab == "") || (inv.Changed("source-message") && inv.Changed("source-tab")) {
		return nil, cli.Usagef("specify exactly one of --source-message and --source-tab")
	}
	revision := stringFlag(inv, revFlag)
	if revision == "" || strings.TrimSpace(inv.Arg("artifact")) == "" {
		return nil, cli.Usagef("specify an artifact ID and --%s", revFlag)
	}
	source := &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_MessageId{MessageId: message}}
	if tab != "" {
		source.Reference = &leapmuxv1.ArtifactSource_TabId{TabId: tab}
	}
	return &leapmuxv1.ArtifactAddress{
		Ref: &leapmuxv1.ArtifactRef{ArtifactId: inv.Arg("artifact"), RevisionId: revision}, Source: source,
	}, nil
}

func publishArtifact(inv *cli.Invocation, base *leapmuxv1.ArtifactAddress) (any, error) {
	kindText := stringFlag(inv, "kind")
	kind := leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED
	if kindText != "" {
		value, ok := leapmuxv1.ArtifactKind_value[artifactKindPrefix+strings.ToUpper(kindText)]
		if !ok || value == 0 {
			return nil, cli.Usagef("unsupported artifact kind %q", kindText)
		}
		kind = leapmuxv1.ArtifactKind(value)
	} else if base == nil {
		return nil, cli.Usagef("specify --kind")
	}
	input, requestID := stringFlag(inv, "input"), stringFlag(inv, "request-id")
	if input == "" || strings.TrimSpace(requestID) == "" {
		return nil, cli.Usagef("specify --input and --request-id")
	}
	if explicitHub(inv.Command) != "" || inv.Changed("ssh") || inv.Changed(viaWorkerFlag) {
		return nil, cli.Usagef("artifact publication uses the current agent tab socket")
	}
	socket, token := os.Getenv(controlenv.SocketVariable), os.Getenv(controlenv.TokenVariable)
	if socket == "" || token == "" {
		return nil, cli.Newf(cli.CodeUnavailable, "artifact publication requires the current LeapMux agent tab's local control socket and token")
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
	if fileName == "" && input != "-" {
		fileName = filepath.Base(input)
	}
	ctx, cancel := rpcDeadline(inv.Context)
	defer cancel()
	var result leapmuxv1.ArtifactRevisionView
	if err := callInnerRPC(ctx, peer, "", leapmuxv1connect.WorkerArtifactServicePublishArtifactProcedure, &leapmuxv1.PublishArtifactRequest{
		Kind: kind, Source: data, RequestId: requestID, Base: base, FileName: fileName,
		MediaType: stringFlag(inv, "media-type"), Title: stringFlag(inv, "title"), Summary: stringFlag(inv, "summary"),
	}, &result); err != nil {
		return nil, err
	}
	revision := result.GetRevision()
	ref, origin := revision.GetRef(), result.GetOrigin()
	if ref.GetArtifactId() == "" || ref.GetRevisionId() == "" || origin.GetMessageId() == "" || revision.GetOrdinal() == 0 {
		return nil, errors.New("the Worker returned an incomplete publication receipt")
	}
	return artifactCLIReceipt{
		ArtifactID: ref.ArtifactId, RevisionID: ref.RevisionId, Revision: revision.Ordinal,
		MessageID: origin.GetMessageId(), Seq: strconv.FormatInt(origin.GetMessageSeq(), 10),
		Kind: artifactKindToken(revision.Kind), MediaType: revision.MediaType, SourceSize: revision.SourceSize,
	}, nil
}

type artifactCLIReceipt struct {
	ArtifactID string `json:"artifactId"`
	RevisionID string `json:"revisionId"`
	Revision   uint64 `json:"revision"`
	MessageID  string `json:"messageId"`
	Seq        string `json:"seq"`
	Kind       string `json:"kind"`
	MediaType  string `json:"mediaType"`
	SourceSize uint64 `json:"sourceSize"`
}

func (r artifactCLIReceipt) RenderText(w io.Writer) error {
	_, err := fmt.Fprintf(w, "%s · revision %d (%s) · message %s\n", r.ArtifactID, r.Revision, r.RevisionID, r.MessageID)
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
		Use: "get <artifact>", Short: "Download the original bytes of an exact artifact revision",
		Long: `Pass exactly one of --source-message and --source-tab. A read from an agent
tab requires an exact occurrence of the revision in that agent's transcript.
Use --source-tab to select the exact saved revision when the agent has that
occurrence. A direct owner session can use the saved tab to read any version
in its artifact family.

The command reads every page of the source before writing any bytes. A successful
--output path replaces that file. Use --output - for raw bytes on stdout.`,
		Examples: []cli.Example{{Command: "leapmux artifact get a1 --revision r1 --source-message m1 --output ci-report.json"}},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("revision", "", "exact revision ID")
			cli.MarkRequired(fs, "revision")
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
		var readErr error
		data, readErr = readArtifactTransfer(address, func(req *leapmuxv1.GetArtifactRequest) (*leapmuxv1.GetArtifactResponse, error) {
			var response leapmuxv1.GetArtifactResponse
			err := worker.Call(sess.ctx, leapmuxv1connect.WorkerArtifactServiceGetArtifactProcedure, req, &response)
			return &response, err
		})
		return readErr
	})
	if err != nil {
		return nil, err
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
