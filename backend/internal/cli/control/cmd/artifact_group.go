package cmd

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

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
	"github.com/leapmux/leapmux/util/atomicfile"
	"github.com/leapmux/leapmux/util/repopaths"
	"github.com/leapmux/leapmux/util/termsanitize"
)

// artifactCall sends one RPC with a deadline of its own, so that a transfer of many
// calls is not limited by the deadline of one call.
type artifactCall func(method string, req, resp proto.Message) error

const groupArgumentHelp = `The full ID of an artifact group, as "leapmux artifact group list" prints it.`

func newArtifactGroupCommand() *cobra.Command {
	group := cli.Group("group", "Publish and manage groups of related artifacts",
		newArtifactGroupPublishCommand(), newArtifactGroupReviseCommand(), newArtifactGroupCreateCommand(),
		newArtifactGroupGetCommand(), newArtifactGroupListCommand(), newArtifactGroupHideCommand())
	group.Long = `Publish related files as one artifact group. A group is a folder in the Artifacts
Library: it holds artifacts and subgroups, and each artifact keeps its own
versions.`
	return group
}

func newArtifactGroupPublishCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use: "publish [path...]", Short: "Publish a directory or several files as one artifact group", Mutates: true,
		Args: map[string]string{"path": "A directory or a file to publish."},
		Long: `Publish files as one artifact group. The chat shows one card for the whole group.

Run this command where "leapmux artifact publish" runs. It refuses --hub, --ssh,
and --via-worker.

The content of a single directory goes directly into the group. Each directory
inside it becomes a subgroup. With several paths, each file goes into the group
under its own name, and each directory becomes a subgroup.

The command skips ".git" and every entry that --exclude matches. It refuses a
symbolic link that leaves the directory. The file extension selects the kind of
each artifact, and a file of an unknown kind stays a plain file.

--manifest reads a JSON file instead of paths. It lists "items" and nested
"subgroups". An item has a "file", which is relative to the manifest, or an
"existingArtifactId", which moves an artifact of the library into the group. The
optional fields of an item are "path", "kind", "title", "summary", "mediaType",
and "fileName".`,
		Examples: []cli.Example{
			{Command: `leapmux artifact group publish --title "Checkout verification" ./results`},
			{Command: `leapmux artifact group publish --title "Release notes" notes.md screenshots --exclude "*.tmp" --json`},
			{Command: "leapmux artifact group publish --manifest group.json --request-id checkout-1 --json"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addGroupInputFlags(fs)
			addGroupPlacementFlags(fs)
			addGroupPublicationFlags(fs, "title of the group (default: the name of the only directory)")
		},
		Run: runArtifactGroupPublish,
	})
}

func newArtifactGroupReviseCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use: "revise <group> [path...]", Short: "Publish new versions of the artifacts in a group", Mutates: true,
		Args: map[string]string{"group": groupArgumentHelp, "path": "A directory or a file to publish."},
		Long: `Compare files with an artifact group, and publish what changed. Give the files as
"leapmux artifact group publish" takes them.

The command matches each file with the artifact at the same path in the group. A
file with new content becomes the next version of that artifact. A file at a new
path becomes a new artifact. An unchanged file publishes nothing.

An artifact that the input does not list stays in the group. With --prune, the
command removes it from the group. An open tab and a chat card can still show a
removed artifact.

Without paths and without --manifest, the command changes only the title or the
summary of the group.`,
		Examples: []cli.Example{
			{Command: "leapmux artifact group revise g1 ./results"},
			{Command: "leapmux artifact group revise g1 ./results --prune --request-id run-2 --json"},
			{Command: `leapmux artifact group revise g1 --title "Final results"`},
		},
		Flags: func(fs *pflag.FlagSet) {
			addGroupInputFlags(fs)
			fs.Bool("prune", false, "remove the artifacts and the subgroups that the input does not list")
			cli.SetFlagGroup(fs, "prune", "Input")
			addGroupPublicationFlags(fs, "new title of the group")
		},
		Run: runArtifactGroupRevise,
	})
}

func newArtifactGroupCreateCommand() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use: "create", Short: "Create an empty artifact group or an empty subgroup", Mutates: true,
		Long: `Create an empty artifact group. Add artifacts to it later with the --group flag of
"leapmux artifact publish", or with "leapmux artifact group revise".

With --parent, the new group is a subgroup of an existing group. Run this command
where "leapmux artifact publish" runs. It refuses --hub, --ssh, and
--via-worker.`,
		Examples: []cli.Example{
			{Command: `leapmux artifact group create --title "Nightly results"`},
			{Command: `leapmux artifact group create --title "Mobile" --parent g1 --path mobile --json`},
		},
		Flags: func(fs *pflag.FlagSet) {
			addGroupPlacementFlags(fs)
			addGroupPublicationFlags(fs, "title of the group")
			cli.MarkRequired(fs, "title")
		},
		Run: func(inv *cli.Invocation) (any, error) {
			batch := &leapmuxv1.ArtifactGroupBatch{AllowEmpty: true}
			if err := applyGroupPlacement(inv, batch); err != nil {
				return nil, err
			}
			return publishArtifactGroupBatch(inv, batch, "artifact group create")
		},
	})
}

func addGroupInputFlags(fs *pflag.FlagSet) {
	fs.String("manifest", "", "path of a JSON manifest that lists the artifacts, or \"-\" for standard input")
	fs.StringSlice("exclude", nil, "skip each file and directory that matches this pattern, such as \"*.log\" (repeatable or comma-separated)")
	cli.SetFlagGroup(fs, "manifest", "Input")
	cli.SetFlagGroup(fs, "exclude", "Input")
}

func addGroupPlacementFlags(fs *pflag.FlagSet) {
	addParentGroupFlag(fs, "full ID of the group that contains the new group")
	fs.String("path", "", "name of the new group inside --parent (default: the title)")
	cli.SetFlagGroup(fs, "parent", "Group")
	cli.SetFlagGroup(fs, "path", "Group")
}

// addParentGroupFlag adds the --parent of a group command. The other commands select an
// agent or a tab with --parent, so the annotation keeps their completion away.
func addParentGroupFlag(fs *pflag.FlagSet, usage string) {
	fs.String("parent", "", usage)
	if err := fs.SetAnnotation("parent", noTargetCompletion, []string{"true"}); err != nil {
		panic(fmt.Sprintf("annotate --parent: %v", err))
	}
}

func addGroupPublicationFlags(fs *pflag.FlagSet, titleUsage string) {
	fs.String("title", "", titleUsage)
	fs.String("summary", "", "short description of the group")
	addSuppressCardFlag(fs, "publish without a card in the chat")
	fs.String(requestIDFlag, "", "an id of your choice that makes a retry safe: a second run with the same id and the same content publishes nothing new")
	for _, flag := range []string{"title", "summary", noCardFlag, requestIDFlag} {
		cli.SetFlagGroup(fs, flag, "Publication")
	}
}

func applyGroupPlacement(inv *cli.Invocation, batch *leapmuxv1.ArtifactGroupBatch) error {
	batch.ParentGroupId, batch.SubgroupPath = strings.TrimSpace(stringFlag(inv, "parent")), stringFlag(inv, "path")
	if inv.Changed("path") {
		if batch.ParentGroupId == "" {
			return cli.Usagef("--path requires --parent")
		}
		if err := artifact.ValidateGroupSegment(batch.SubgroupPath); err != nil {
			return cli.Usagef("--path: %v", err)
		}
	}
	return nil
}

func runArtifactGroupPublish(inv *cli.Invocation) (any, error) {
	batch := &leapmuxv1.ArtifactGroupBatch{}
	if err := applyGroupPlacement(inv, batch); err != nil {
		return nil, err
	}
	input, err := collectGroupInput(inv, inv.Variadic("path"))
	if err != nil {
		return nil, err
	}
	input.apply(batch)
	batch.Title = cmp.Or(batch.Title, input.directoryName)
	return publishArtifactGroupBatch(inv, batch, "artifact group publish")
}

func runArtifactGroupRevise(inv *cli.Invocation) (any, error) {
	groupID, paths := strings.TrimSpace(inv.Arg("group")), inv.Variadic("path")
	if len(paths) == 0 && !inv.Changed("manifest") {
		return updateArtifactGroupMetadata(inv, groupID)
	}
	input, err := collectGroupInput(inv, paths)
	if err != nil {
		return nil, err
	}
	batch := &leapmuxv1.ArtifactGroupBatch{TargetGroupId: groupID, PruneMissing: boolFlag(inv, "prune")}
	input.apply(batch)
	return publishArtifactGroupBatch(inv, batch, "artifact group revise")
}

// updateArtifactGroupMetadata changes the title or the summary. The RPC replaces
// both, so the command first reads the value that the caller did not give.
func updateArtifactGroupMetadata(inv *cli.Invocation, groupID string) (any, error) {
	if !inv.Changed("title") && !inv.Changed("summary") {
		return nil, cli.Usagef("specify the paths to publish, --manifest, --title, or --summary")
	}
	for _, flag := range []string{"prune", "exclude", noCardFlag, requestIDFlag} {
		if inv.Changed(flag) {
			return nil, cli.Usagef("--%s requires paths or --manifest", flag)
		}
	}
	peer, err := openLocalArtifactPublisher(inv)
	if err != nil {
		return nil, err
	}
	call := localArtifactCall(inv, peer)
	var tree leapmuxv1.GetArtifactGroupTreeResponse
	if err := call(leapmuxv1connect.WorkerArtifactServiceGetArtifactGroupTreeProcedure, &leapmuxv1.GetArtifactGroupTreeRequest{
		Address: &leapmuxv1.ArtifactGroupAddress{Ref: &leapmuxv1.ArtifactGroupRef{GroupId: groupID}, Source: artifactGroupLibrarySource()}, MaxDepth: 1,
	}, &tree); err != nil {
		return nil, artifactGroupHintError(inv, err)
	}
	request := &leapmuxv1.UpdateArtifactGroupRequest{GroupId: groupID, Title: tree.GetGroup().GetTitle(), Summary: tree.GetGroup().GetSummary()}
	if inv.Changed("title") {
		request.Title = stringFlag(inv, "title")
	}
	if inv.Changed("summary") {
		request.Summary = stringFlag(inv, "summary")
	}
	var summary leapmuxv1.ArtifactGroupSummary
	if err := call(leapmuxv1connect.WorkerArtifactServiceUpdateArtifactGroupProcedure, request, &summary); err != nil {
		return nil, artifactGroupHintError(inv, err)
	}
	return groupReceiptOf(&leapmuxv1.PublishArtifactGroupResponse{Group: &summary}, nil)
}

func localArtifactCall(inv *cli.Invocation, peer *control.WorkerIPCClient) artifactCall {
	return func(method string, req, resp proto.Message) error {
		ctx, cancel := rpcDeadline(inv.Context)
		defer cancel()
		return callInnerRPC(ctx, peer, "", method, req, resp)
	}
}

func artifactGroupLibrarySource() *leapmuxv1.ArtifactGroupSource {
	return &leapmuxv1.ArtifactGroupSource{Reference: &leapmuxv1.ArtifactGroupSource_Library{Library: true}}
}

// artifactGroupHintError is artifactHintError for a command that takes a group.
func artifactGroupHintError(inv *cli.Invocation, err error) error {
	if connect.CodeOf(err) == connect.CodeNotFound {
		return &artifactHintWrapper{err: err, hints: []string{`run "leapmux artifact group list" to see the IDs of the groups`}}
	}
	return artifactHintError(inv, err)
}

// publishArtifactGroupBatch completes the batch with the publication flags, which take
// priority over a manifest, and sends it.
func publishArtifactGroupBatch(inv *cli.Invocation, batch *leapmuxv1.ArtifactGroupBatch, scope string) (any, error) {
	if inv.Changed("title") {
		batch.Title = stringFlag(inv, "title")
	}
	if inv.Changed("summary") {
		batch.Summary = stringFlag(inv, "summary")
	}
	if batch.TargetGroupId == "" && strings.TrimSpace(batch.Title) == "" {
		return nil, cli.Usagef("specify --title for the group")
	}
	batch.SuppressCard = boolFlag(inv, noCardFlag)
	batch.RequestId = strings.TrimSpace(stringFlag(inv, requestIDFlag))
	if inv.Changed(requestIDFlag) && batch.RequestId == "" {
		return nil, cli.Usagef("--request-id must not be empty")
	}
	if batch.RequestId == "" {
		batch.RequestId = requestScopedID("", scope)
	}
	if proto.Size(batch) > contracts.MaxArtifactGroupBatchBytes {
		return nil, groupBatchTooLarge()
	}
	peer, err := openLocalArtifactPublisher(inv)
	if err != nil {
		return nil, err
	}
	call := localArtifactCall(inv, peer)
	request := &leapmuxv1.PublishArtifactGroupRequest{Input: &leapmuxv1.PublishArtifactGroupRequest_Batch{Batch: batch}}
	if proto.Size(request) > artifact.MaxInlineGroupBatchBytes {
		transferID, err := stageArtifactGroupBatch(inv.Context, call, batch, func(ctx context.Context, req *leapmuxv1.StageArtifactGroupUploadRequest) {
			_ = callInnerRPC(ctx, peer, "", leapmuxv1connect.WorkerArtifactServiceStageArtifactGroupUploadProcedure, req, &leapmuxv1.ArtifactGroupUploadProgress{})
		})
		if err != nil {
			return nil, artifactGroupHintError(inv, err)
		}
		request.Input = &leapmuxv1.PublishArtifactGroupRequest_StagedTransferId{StagedTransferId: transferID}
	}
	var response leapmuxv1.PublishArtifactGroupResponse
	if err := call(leapmuxv1connect.WorkerArtifactServicePublishArtifactGroupProcedure, request, &response); err != nil {
		return nil, artifactGroupHintError(inv, err)
	}
	return groupReceiptOf(&response, batch.GetItems())
}

// stageArtifactGroupBatch uploads a large batch in chunks. When a chunk fails, it
// cancels the transfer, because the Worker accepts only a few at a time.
func stageArtifactGroupBatch(ctx context.Context, call artifactCall, batch *leapmuxv1.ArtifactGroupBatch, cancelTransfer func(context.Context, *leapmuxv1.StageArtifactGroupUploadRequest)) (_ string, err error) {
	const stage = leapmuxv1connect.WorkerArtifactServiceStageArtifactGroupUploadProcedure
	data, err := proto.Marshal(batch)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(data)
	var started leapmuxv1.ArtifactGroupUploadProgress
	if err := call(stage, &leapmuxv1.StageArtifactGroupUploadRequest{Action: &leapmuxv1.StageArtifactGroupUploadRequest_Start{
		Start: &leapmuxv1.StartArtifactGroupUpload{Size: uint64(len(data)), Sha256: digest[:]},
	}}, &started); err != nil {
		return "", err
	}
	transferID := started.GetTransferId()
	if transferID == "" {
		return "", errors.New("the Worker returned no transfer ID")
	}
	defer func() {
		if err == nil {
			return
		}
		end, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()
		cancelTransfer(end, &leapmuxv1.StageArtifactGroupUploadRequest{Action: &leapmuxv1.StageArtifactGroupUploadRequest_CancelTransferId{CancelTransferId: transferID}})
	}()
	for offset := 0; offset < len(data); {
		end := min(offset+artifact.MaxGroupUploadChunkBytes, len(data))
		var progress leapmuxv1.ArtifactGroupUploadProgress
		if err := call(stage, &leapmuxv1.StageArtifactGroupUploadRequest{Action: &leapmuxv1.StageArtifactGroupUploadRequest_Append{
			Append: &leapmuxv1.AppendArtifactGroupUpload{TransferId: transferID, Offset: uint64(offset), Data: data[offset:end]},
		}}, &progress); err != nil {
			return "", err
		}
		if progress.GetReceived() != uint64(end) {
			return "", errors.New("the Worker returned an invalid upload position")
		}
		offset = end
	}
	return transferID, nil
}

type artifactCLIGroupItem struct {
	Path       string `json:"path"`
	ArtifactID string `json:"artifactId"`
	RevisionID string `json:"revisionId"`
	Revision   uint64 `json:"revision"`
	Kind       string `json:"kind"`
}

type artifactCLIGroupReceipt struct {
	GroupID       string                 `json:"groupId"`
	Title         string                 `json:"title"`
	ItemCount     uint32                 `json:"itemCount"`
	SubgroupCount uint32                 `json:"subgroupCount"`
	Created       uint32                 `json:"created"`
	Revised       uint32                 `json:"revised"`
	Unchanged     uint32                 `json:"unchanged"`
	MessageID     string                 `json:"messageId,omitempty"`
	Seq           string                 `json:"seq,omitempty"`
	Items         []artifactCLIGroupItem `json:"items,omitempty"`
	// ItemsTruncated tells that Items lists only the first artifacts of the batch.
	ItemsTruncated bool `json:"itemsTruncated,omitempty"`
}

func groupReceiptOf(response *leapmuxv1.PublishArtifactGroupResponse, inputs []*leapmuxv1.ArtifactGroupItemInput) (artifactCLIGroupReceipt, error) {
	group := response.GetGroup()
	if group.GetGroupId() == "" || len(response.GetItems()) > len(inputs) {
		return artifactCLIGroupReceipt{}, errors.New("the Worker returned an incomplete publication receipt")
	}
	receipt := artifactCLIGroupReceipt{
		GroupID: group.GetGroupId(), Title: group.GetTitle(), ItemCount: group.GetItemCount(), SubgroupCount: group.GetSubgroupCount(),
		Created: response.GetCreatedCount(), Revised: response.GetRevisedCount(), Unchanged: response.GetUnchangedCount(),
		ItemsTruncated: response.GetItemsTruncated(),
	}
	if messageID := group.GetSource().GetMessageId(); messageID != "" {
		receipt.MessageID, receipt.Seq = messageID, strconv.FormatInt(group.GetOrigin().GetMessageSeq(), 10)
	}
	// The Worker lists the items in the order of the batch, and shortens the list
	// from the end.
	for i, view := range response.GetItems() {
		revision := view.GetRevision()
		receipt.Items = append(receipt.Items, artifactCLIGroupItem{
			Path: inputs[i].GetRelativePath(), ArtifactID: revision.GetRef().GetArtifactId(), RevisionID: revision.GetRef().GetRevisionId(),
			Revision: revision.GetOrdinal(), Kind: artifact.KindToken(revision.GetKind()),
		})
	}
	return receipt, nil
}

func (r artifactCLIGroupReceipt) RenderText(w io.Writer) error {
	line := fmt.Sprintf("%s · %s · %s", r.GroupID, termsanitize.SingleLine(r.Title), groupCounts(r.ItemCount, r.SubgroupCount))
	if r.Created+r.Revised+r.Unchanged > 0 {
		line += fmt.Sprintf(" (%d new, %d revised, %d unchanged)", r.Created, r.Revised, r.Unchanged)
	}
	if r.MessageID != "" {
		line += " · message " + r.MessageID
	}
	_, err := fmt.Fprintln(w, line)
	return err
}

func (r artifactCLIGroupReceipt) QuietLines() []string { return []string{r.GroupID} }

func groupCounts(items, subgroups uint32) string {
	counts := countNoun(items, "artifact")
	if subgroups > 0 {
		counts += " in " + countNoun(subgroups, "subgroup")
	}
	return counts
}

func countNoun(count uint32, noun string) string {
	if count == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", count, noun)
}

func newArtifactGroupGetCommand() *cobra.Command {
	return withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use: "get <group>", Short: "Show the content of an artifact group, or download it as a ZIP file",
		Args: map[string]string{"group": groupArgumentHelp},
		Long: `Show the artifacts and the subgroups of an artifact group.

With --output, the command downloads the group as a ZIP file instead. The file
holds the newest version of each artifact in the folders of the group. "-" writes
the ZIP file to standard output, also with --json. The command writes nothing
until the download is complete.

The command finds the group in the Artifacts Library, unless --source-message or
--source-tab gives another place.`,
		Examples: []cli.Example{
			{Command: "leapmux artifact group get g1"},
			{Command: "leapmux artifact group get g1 --output results.zip"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.String("output", "", "ZIP file to write, or \"-\" for standard output")
			fs.String("source-message", "", "find the group in the chat message with this full ID")
			fs.String("source-tab", "", "find the group in the artifact group tab with this full ID")
			cli.SetFlagGroup(fs, "source-message", "Source")
			cli.SetFlagGroup(fs, "source-tab", "Source")
			addWorkerFlag(fs)
		},
		Run: runArtifactGroupGet,
	}), commandSshPolicy{ambientWorker: true})
}

// withArtifactGroupWorker runs fn on one channel to the selected Worker. The session
// has no deadline, because an archive takes many calls and each call has its own.
func withArtifactGroupWorker(inv *cli.Invocation, fn func(call artifactCall) error) error {
	sess, err := openStreamSession(inv)
	if err != nil {
		return err
	}
	defer sess.Close()
	workerID, err := sess.workerScope()
	if err != nil {
		return err
	}
	if err := withWorkerChannel(sess.ctx, sess.c, workerID, func(worker workerCall) error {
		return fn(func(method string, req, resp proto.Message) error {
			ctx, cancel := rpcDeadline(sess.ctx)
			defer cancel()
			return worker.Call(ctx, method, req, resp)
		})
	}); err != nil {
		return err
	}
	return sess.ctx.Err()
}

func artifactGroupCommandAddress(inv *cli.Invocation) (*leapmuxv1.ArtifactGroupAddress, error) {
	source, err := artifactCommandSource(inv)
	if err != nil {
		return nil, err
	}
	groupSource := artifactGroupLibrarySource()
	switch reference := source.GetReference().(type) {
	case *leapmuxv1.ArtifactSource_MessageId:
		groupSource.Reference = &leapmuxv1.ArtifactGroupSource_MessageId{MessageId: reference.MessageId}
	case *leapmuxv1.ArtifactSource_TabId:
		groupSource.Reference = &leapmuxv1.ArtifactGroupSource_TabId{TabId: reference.TabId}
	}
	return &leapmuxv1.ArtifactGroupAddress{
		Ref: &leapmuxv1.ArtifactGroupRef{GroupId: strings.TrimSpace(inv.Arg("group"))}, Source: groupSource,
	}, nil
}

func runArtifactGroupGet(inv *cli.Invocation) (any, error) {
	address, err := artifactGroupCommandAddress(inv)
	if err != nil {
		return nil, err
	}
	output := stringFlag(inv, "output")
	if inv.Changed("output") {
		if output == "" {
			return nil, cli.Usagef("--output must be a path or -")
		}
		return nil, downloadArtifactGroup(inv, address, output)
	}
	var tree artifactCLIGroupTree
	if err := withArtifactGroupWorker(inv, func(call artifactCall) error {
		var err error
		tree, err = readArtifactGroupTree(call, address)
		return err
	}); err != nil {
		return nil, artifactGroupHintError(inv, err)
	}
	if tree.Truncated {
		if err := inv.Printer.Notice("warning: the group has more entries than one reply of the Worker can hold; the list is incomplete"); err != nil {
			return nil, err
		}
	}
	return tree, nil
}

func downloadArtifactGroup(inv *cli.Invocation, address *leapmuxv1.ArtifactGroupAddress, output string) error {
	var archive []byte
	if err := withArtifactGroupWorker(inv, func(call artifactCall) error {
		fetch := func(req *leapmuxv1.GetArtifactGroupArchiveRequest) (*leapmuxv1.GetArtifactGroupArchiveResponse, error) {
			var response leapmuxv1.GetArtifactGroupArchiveResponse
			err := call(leapmuxv1connect.WorkerArtifactServiceGetArtifactGroupArchiveProcedure, req, &response)
			return &response, err
		}
		var err error
		archive, err = readArtifactGroupArchive(address, fetch)
		if connect.CodeOf(err) == connect.CodeAborted {
			// A revision during the download changes the archive. Start again once.
			archive, err = readArtifactGroupArchive(address, fetch)
		}
		if connect.CodeOf(err) == connect.CodeAborted {
			return cli.Newf(cli.CodeConflict, "artifact group changed during download; try again")
		}
		return err
	}); err != nil {
		return artifactGroupHintError(inv, err)
	}
	if output != "-" {
		// Best effort, as for every CLI writer: a file under an excluded
		// category of the LeapMux directory stays out of `git status`.
		_ = repopaths.EnsureExcludedIfInside(output)
		return atomicfile.WriteFile(output, archive, 0o600)
	}
	written, err := inv.Printer.Out.Write(archive)
	if err == nil && written != len(archive) {
		err = io.ErrShortWrite
	}
	return err
}

// readArtifactGroupArchive reads one archive completely. Every chunk must belong to
// the archive of the first chunk.
func readArtifactGroupArchive(address *leapmuxv1.ArtifactGroupAddress, fetch func(*leapmuxv1.GetArtifactGroupArchiveRequest) (*leapmuxv1.GetArtifactGroupArchiveResponse, error)) ([]byte, error) {
	var data []byte
	var etag string
	var total uint64
	for {
		response, err := fetch(&leapmuxv1.GetArtifactGroupArchiveRequest{Address: address, Offset: uint64(len(data)), ExpectedArchiveEtag: etag})
		if err != nil {
			return nil, err
		}
		if etag == "" {
			etag, total = response.GetArchiveEtag(), response.GetTotalSize()
		}
		received := uint64(len(data) + len(response.GetChunk()))
		if etag == "" || response.GetArchiveEtag() != etag || response.GetTotalSize() != total ||
			len(response.GetChunk()) == 0 || received > total {
			return nil, errors.New("the Worker returned an invalid archive range")
		}
		data = append(data, response.GetChunk()...)
		if received == total {
			return data, nil
		}
	}
}

type artifactCLIGroupNode struct {
	Path       string                 `json:"path"`
	Title      string                 `json:"title"`
	Kind       string                 `json:"kind"`
	ArtifactID string                 `json:"artifactId,omitempty"`
	RevisionID string                 `json:"revisionId,omitempty"`
	Revision   uint64                 `json:"revision,omitempty"`
	SourceSize uint64                 `json:"sourceSize"`
	GroupID    string                 `json:"groupId,omitempty"`
	ItemCount  uint32                 `json:"itemCount,omitempty"`
	Children   []artifactCLIGroupNode `json:"children,omitempty"`
}

type artifactCLIGroupTree struct {
	GroupID       string                 `json:"groupId"`
	Title         string                 `json:"title"`
	Summary       string                 `json:"summary,omitempty"`
	ItemCount     uint32                 `json:"itemCount"`
	SubgroupCount uint32                 `json:"subgroupCount"`
	TotalSize     uint64                 `json:"totalSize"`
	UpdatedAt     string                 `json:"updatedAt"`
	Entries       []artifactCLIGroupNode `json:"entries"`
	// Truncated tells that the Worker could not list every direct child of a group.
	Truncated bool `json:"truncated,omitempty"`
}

const groupKindToken = "group"

func (n artifactCLIGroupNode) name() string {
	if at := strings.LastIndexByte(n.Path, '/'); at >= 0 {
		return n.Path[at+1:]
	}
	return n.Path
}

func (r artifactCLIGroupTree) RenderText(w io.Writer) error {
	var b strings.Builder
	fmt.Fprintf(&b, "%s · %s · %s · %d B\n", r.GroupID, termsanitize.SingleLine(r.Title), groupCounts(r.ItemCount, r.SubgroupCount), r.TotalSize)
	var write func(entries []artifactCLIGroupNode, indent string)
	write = func(entries []artifactCLIGroupNode, indent string) {
		for _, entry := range entries {
			name := termsanitize.SingleLine(entry.name())
			if entry.GroupID != "" {
				fmt.Fprintf(&b, "%s%s/  %s  %s\n", indent, name, countNoun(entry.ItemCount, "artifact"), entry.GroupID)
				write(entry.Children, indent+"  ")
				continue
			}
			fmt.Fprintf(&b, "%s%s  %s  v%d  %d B  %s\n", indent, name, entry.Kind, entry.Revision, entry.SourceSize, entry.ArtifactID)
		}
	}
	write(r.Entries, "  ")
	_, err := io.WriteString(w, b.String())
	return err
}

func (r artifactCLIGroupTree) QuietLines() []string {
	var ids []string
	var visit func(entries []artifactCLIGroupNode)
	visit = func(entries []artifactCLIGroupNode) {
		for _, entry := range entries {
			if entry.GroupID == "" {
				ids = append(ids, entry.ArtifactID)
			}
			visit(entry.Children)
		}
	}
	visit(r.Entries)
	return ids
}

// readArtifactGroupTree reads a complete tree. When the reply leaves out levels to
// fit, it loads each subgroup without children by itself, once.
func readArtifactGroupTree(call artifactCall, address *leapmuxv1.ArtifactGroupAddress) (artifactCLIGroupTree, error) {
	fetch := func(groupID string, depth uint32) (*leapmuxv1.GetArtifactGroupTreeResponse, error) {
		var response leapmuxv1.GetArtifactGroupTreeResponse
		err := call(leapmuxv1connect.WorkerArtifactServiceGetArtifactGroupTreeProcedure, &leapmuxv1.GetArtifactGroupTreeRequest{
			Address:  &leapmuxv1.ArtifactGroupAddress{Ref: &leapmuxv1.ArtifactGroupRef{GroupId: groupID}, Source: address.GetSource()},
			MaxDepth: depth,
		}, &response)
		return &response, err
	}
	root, err := fetch(address.GetRef().GetGroupId(), 0)
	if err != nil {
		return artifactCLIGroupTree{}, err
	}
	incomplete := losesDirectChildren(root)
	if root.GetTruncated() {
		visited := map[string]struct{}{root.GetGroup().GetGroupId(): {}}
		pending := unloadedSubgroups(root.GetNodes())
		for len(pending) > 0 {
			node := pending[0]
			pending = pending[1:]
			groupID := node.GetGroup().GetGroupId()
			if _, seen := visited[groupID]; seen {
				continue
			}
			visited[groupID] = struct{}{}
			response, err := fetch(groupID, 1)
			if err != nil {
				return artifactCLIGroupTree{}, err
			}
			node.Children = response.GetNodes()
			incomplete = incomplete || losesDirectChildren(response)
			pending = append(pending, unloadedSubgroups(node.Children)...)
		}
	}
	group := root.GetGroup()
	return artifactCLIGroupTree{
		GroupID: group.GetGroupId(), Title: group.GetTitle(), Summary: group.GetSummary(), ItemCount: group.GetItemCount(),
		SubgroupCount: group.GetSubgroupCount(), TotalSize: group.GetTotalSize(), UpdatedAt: group.GetUpdatedAt(),
		Entries: groupNodesOf(root.GetNodes()), Truncated: incomplete,
	}, nil
}

// unloadedSubgroups returns the subgroups that list no child although they have some.
func unloadedSubgroups(nodes []*leapmuxv1.ArtifactGroupNode) []*leapmuxv1.ArtifactGroupNode {
	var unloaded []*leapmuxv1.ArtifactGroupNode
	for _, node := range nodes {
		group := node.GetGroup()
		if group == nil {
			continue
		}
		if len(node.GetChildren()) == 0 && (group.GetItemCount() > 0 || group.GetSubgroupCount() > 0) {
			unloaded = append(unloaded, node)
			continue
		}
		unloaded = append(unloaded, unloadedSubgroups(node.GetChildren())...)
	}
	return unloaded
}

// losesDirectChildren tells whether the reply could not list every direct child of
// its group. The totals of the listed children are then smaller than the totals of
// the group.
func losesDirectChildren(response *leapmuxv1.GetArtifactGroupTreeResponse) bool {
	if !response.GetTruncated() {
		return false
	}
	var items, subgroups uint32
	for _, node := range response.GetNodes() {
		if group := node.GetGroup(); group != nil {
			items += group.GetItemCount()
			subgroups += 1 + group.GetSubgroupCount()
			continue
		}
		items++
	}
	return items < response.GetGroup().GetItemCount() || subgroups < response.GetGroup().GetSubgroupCount()
}

func groupNodesOf(nodes []*leapmuxv1.ArtifactGroupNode) []artifactCLIGroupNode {
	out := make([]artifactCLIGroupNode, 0, len(nodes))
	for _, node := range nodes {
		if group := node.GetGroup(); group != nil {
			out = append(out, artifactCLIGroupNode{
				Path: node.GetRelativePath(), Title: group.GetTitle(), Kind: groupKindToken, GroupID: group.GetGroupId(),
				ItemCount: group.GetItemCount(), SourceSize: group.GetTotalSize(), Children: groupNodesOf(node.GetChildren()),
			})
			continue
		}
		revision := node.GetArtifact().GetLatest().GetRevision()
		out = append(out, artifactCLIGroupNode{
			Path: node.GetRelativePath(), Title: revision.GetTitle(), Kind: artifact.KindToken(revision.GetKind()),
			ArtifactID: revision.GetRef().GetArtifactId(), RevisionID: revision.GetRef().GetRevisionId(),
			Revision: revision.GetOrdinal(), SourceSize: revision.GetSourceSize(),
		})
	}
	return out
}

func newArtifactGroupListCommand() *cobra.Command {
	return withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use: "list", Short: "List the artifact groups in the Artifacts Library of a Worker",
		Long: `List the artifact groups in the Artifacts Library of a Worker. To see standalone
artifacts too, run "leapmux artifact list".

With --parent, the command lists what is directly inside one group: its artifacts
and its subgroups.`,
		Examples: []cli.Example{
			{Command: "leapmux artifact group list"},
			{Command: "leapmux artifact group list --parent g1 --json"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addParentGroupFlag(fs, "full ID of the group whose content to list")
			fs.String("query", "", "keep only the groups that hold this text in the title, the summary, or the name of an entry, in any letter case")
			fs.Uint32("limit", 50, "maximum number of groups to return (1-100)")
			fs.String("cursor", "", "pagination cursor from a previous list call")
			fs.Bool("all", false, "also list what \"leapmux artifact group hide\" removed from the library")
			addWorkerFlag(fs)
		},
		Run: runArtifactGroupList,
	}), commandSshPolicy{ambientWorker: true})
}

func runArtifactGroupList(inv *cli.Invocation) (any, error) {
	includeHidden := boolFlag(inv, "all")
	parent := strings.TrimSpace(stringFlag(inv, "parent"))
	if parent != "" {
		for _, flag := range []string{"query", "limit", "cursor"} {
			if inv.Changed(flag) {
				return nil, cli.Usagef("--%s cannot be combined with --parent", flag)
			}
		}
		return listArtifactGroupChildren(inv, parent, includeHidden)
	}
	limit, _ := inv.Command.Flags().GetUint32("limit")
	if limit < 1 || limit > 100 {
		return nil, cli.Usagef("--limit must be between 1 and 100")
	}
	result := artifactCLIListResult{Artifacts: []artifactCLIListEntry{}, NextCursor: stringFlag(inv, "cursor"), empty: "No artifact groups found."}
	if err := withArtifactGroupWorker(inv, func(call artifactCall) error {
		// A page mixes groups with standalone artifacts, so read on until enough
		// groups arrive. A page never holds more rows than the command still needs,
		// so the cursor of the last page continues exactly after the last group.
		for {
			var page leapmuxv1.ListArtifactsResponse
			if err := call(leapmuxv1connect.WorkerArtifactServiceListArtifactsProcedure, &leapmuxv1.ListArtifactsRequest{
				IncludeGroups: true, IncludeHidden: includeHidden, Query: stringFlag(inv, "query"),
				Cursor: result.NextCursor, Limit: limit - uint32(len(result.Artifacts)),
			}, &page); err != nil {
				return err
			}
			for _, entry := range page.GetEntries() {
				if group := entry.GetGroup(); group != nil {
					result.Artifacts = append(result.Artifacts, listEntryOfGroup(group))
				}
			}
			result.NextCursor = page.GetNextCursor()
			if result.NextCursor == "" || uint32(len(result.Artifacts)) >= limit {
				return nil
			}
		}
	}); err != nil {
		return nil, artifactGroupHintError(inv, err)
	}
	return result, nil
}

func listArtifactGroupChildren(inv *cli.Invocation, parent string, includeHidden bool) (any, error) {
	var response leapmuxv1.GetArtifactGroupTreeResponse
	if err := withArtifactGroupWorker(inv, func(call artifactCall) error {
		return call(leapmuxv1connect.WorkerArtifactServiceGetArtifactGroupTreeProcedure, &leapmuxv1.GetArtifactGroupTreeRequest{
			Address:       &leapmuxv1.ArtifactGroupAddress{Ref: &leapmuxv1.ArtifactGroupRef{GroupId: parent}, Source: artifactGroupLibrarySource()},
			IncludeHidden: includeHidden, MaxDepth: 1,
		}, &response)
	}); err != nil {
		return nil, artifactGroupHintError(inv, err)
	}
	if losesDirectChildren(&response) {
		if err := inv.Printer.Notice("warning: the group has more entries than one reply of the Worker can hold; the list is incomplete"); err != nil {
			return nil, err
		}
	}
	result := artifactCLIListResult{Artifacts: []artifactCLIListEntry{}, empty: "The group is empty."}
	for _, node := range response.GetNodes() {
		if group := node.GetGroup(); group != nil {
			result.Artifacts = append(result.Artifacts, listEntryOfGroup(group))
			continue
		}
		result.Artifacts = append(result.Artifacts, listEntryOfArtifact(node.GetArtifact()))
	}
	return result, nil
}

func newArtifactGroupHideCommand() *cobra.Command {
	return withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use: "hide <group>", Short: "Take an artifact group out of the Artifacts Library", Mutates: true,
		Args: map[string]string{"group": groupArgumentHelp},
		Long: "Take an artifact group, with everything in it, out of the Artifacts Library. The cards in chats still open it. --undo puts it back into the library.",
		Examples: []cli.Example{
			{Command: "leapmux artifact group hide g1"},
			{Command: "leapmux artifact group hide g1 --undo"},
		},
		Flags: func(fs *pflag.FlagSet) {
			fs.Bool("undo", false, "restore a hidden group to the Artifacts Library")
			addWorkerFlag(fs)
		},
		Run: runArtifactGroupHide,
	}), commandSshPolicy{ambientWorker: true})
}

type artifactCLIGroupHideResult struct {
	GroupID string `json:"groupId"`
	Hidden  bool   `json:"hidden"`
}

func (r artifactCLIGroupHideResult) RenderText(w io.Writer) error {
	return renderLibraryVisibility(w, r.GroupID, r.Hidden)
}

func (r artifactCLIGroupHideResult) QuietLines() []string { return []string{r.GroupID} }

func runArtifactGroupHide(inv *cli.Invocation) (any, error) {
	groupID, undo := strings.TrimSpace(inv.Arg("group")), boolFlag(inv, "undo")
	if err := withArtifactGroupWorker(inv, func(call artifactCall) error {
		if undo {
			return call(leapmuxv1connect.WorkerArtifactServiceUnhideArtifactGroupProcedure,
				&leapmuxv1.UnhideArtifactGroupRequest{GroupId: groupID}, &leapmuxv1.UnhideArtifactGroupResponse{})
		}
		return call(leapmuxv1connect.WorkerArtifactServiceHideArtifactGroupProcedure,
			&leapmuxv1.HideArtifactGroupRequest{GroupId: groupID}, &leapmuxv1.HideArtifactGroupResponse{})
	}); err != nil {
		return nil, artifactGroupHintError(inv, err)
	}
	return artifactCLIGroupHideResult{GroupID: groupID, Hidden: !undo}, nil
}
