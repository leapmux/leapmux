package service

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
)

// groupUploadChunkHeadroom keeps room for the fields around the chunk when the
// channel sets the limit.
const groupUploadChunkHeadroom = 1024

func (svc *Service) stageArtifactGroupUpload(ctx context.Context, caller channel.Caller, req *leapmuxv1.StageArtifactGroupUploadRequest, sender channel.ResponseWriter) (*leapmuxv1.ArtifactGroupUploadProgress, error) {
	launch, err := svc.authorizeArtifactPublisher(caller)
	if err != nil {
		return nil, err
	}
	if err := verifyArtifactCallerWorkspace(ctx, svc.Queries, caller, launch); err != nil {
		return nil, err
	}
	uploads := &svc.groupUploads
	switch action := req.GetAction().(type) {
	case *leapmuxv1.StageArtifactGroupUploadRequest_Start:
		size := action.Start.GetSize()
		if size == 0 || size > contracts.MaxArtifactGroupBatchBytes {
			return nil, artifactInvalid(fmt.Sprintf("an artifact group upload must have between 1 and %d bytes", contracts.MaxArtifactGroupBatchBytes))
		}
		upload, err := uploads.start(ctx, svc.Clock, stagedUploadPrincipalOf(caller, launch), "", size, action.Start.GetSha256())
		if err != nil {
			return nil, err
		}
		return &leapmuxv1.ArtifactGroupUploadProgress{TransferId: upload.id}, nil
	case *leapmuxv1.StageArtifactGroupUploadRequest_Append:
		chunk := action.Append
		received, err := uploads.append(svc.Clock, caller, launch, chunk.GetTransferId(), chunk.GetOffset(), chunk.GetData(), maxGroupUploadChunk(sender))
		if err != nil {
			return nil, err
		}
		return &leapmuxv1.ArtifactGroupUploadProgress{TransferId: chunk.GetTransferId(), Received: received}, nil
	case *leapmuxv1.StageArtifactGroupUploadRequest_CancelTransferId:
		if err := uploads.cancel(caller, launch, action.CancelTransferId); err != nil {
			return nil, err
		}
		return &leapmuxv1.ArtifactGroupUploadProgress{TransferId: action.CancelTransferId}, nil
	default:
		return nil, artifactInvalid("select a group upload action")
	}
}

// maxGroupUploadChunk is the largest chunk that the caller can send. Local IPC has
// no negotiated limit, so max_message_size of the Worker must not restrict it.
func maxGroupUploadChunk(sender channel.ResponseWriter) int64 {
	if sender != nil {
		if budget := int64(sender.MaxPayloadBudget()); budget > 0 {
			return min(artifact.MaxGroupUploadChunkBytes, budget-groupUploadChunkHeadroom)
		}
	}
	return artifact.MaxGroupUploadChunkBytes
}

func (svc *Service) loadArtifactGroupBatch(caller channel.Caller, launch artifactLaunch, req *leapmuxv1.PublishArtifactGroupRequest) (*leapmuxv1.ArtifactGroupBatch, func(), error) {
	switch input := req.GetInput().(type) {
	case *leapmuxv1.PublishArtifactGroupRequest_Batch:
		if proto.Size(req) > artifact.MaxInlineGroupBatchBytes {
			return nil, nil, artifactInvalid("a large artifact group batch must use a staged transfer")
		}
		return input.Batch, func() {}, nil
	case *leapmuxv1.PublishArtifactGroupRequest_StagedTransferId:
		data, _, finish, err := svc.groupUploads.take(caller, launch, input.StagedTransferId)
		if err != nil {
			return nil, nil, err
		}
		var batch leapmuxv1.ArtifactGroupBatch
		if proto.Unmarshal(data, &batch) != nil {
			finish()
			return nil, nil, svc.groupUploads.mismatch()
		}
		return &batch, finish, nil
	default:
		return nil, nil, artifactInvalid("artifact group publication requires a direct or staged batch")
	}
}

// preparedGroupItem is one item of a batch. path is relative to the group that the
// batch changes. It is empty for an existing artifact whose path adoptArtifact selects.
type preparedGroupItem struct {
	path  string
	input *leapmuxv1.ArtifactGroupItemInput
	// publication holds the validated content. It is empty for an item that adopts
	// an existing artifact.
	publication preparedArtifactPublication
}

// label identifies the item in an error.
func (i *preparedGroupItem) label() string {
	return cmp.Or(i.path, "artifact "+i.input.GetExistingArtifactId())
}

// preparedSubgroup is one group that a batch needs below the group that it changes.
// input is nil when only the path of an item implies the group.
type preparedSubgroup struct {
	path  string
	input *leapmuxv1.ArtifactGroupSubgroupInput
}

// preparedGroupBatch is a batch after every check that needs no database.
type preparedGroupBatch struct {
	*leapmuxv1.ArtifactGroupBatch
	digest []byte
	// subgroups lists each parent before its children.
	subgroups []preparedSubgroup
	items     []preparedGroupItem
	// workingDir is the directory that the caller stated.
	workingDir string
}

func validateArtifactGroupBatchOptions(batch *leapmuxv1.ArtifactGroupBatch) error {
	switch {
	case batch.GetParentGroupId() != "" && batch.GetTargetGroupId() != "":
		return artifactInvalid("choose either a parent group for a new subgroup or a target group to revise")
	case batch.GetSubgroupPath() != "" && batch.GetParentGroupId() == "":
		return artifactInvalid("a subgroup path requires a parent artifact group")
	case batch.GetAllowEmpty() && batch.GetTargetGroupId() != "":
		return artifactInvalid("an empty batch cannot revise an artifact group")
	case batch.GetPruneMissing() && batch.GetTargetGroupId() == "":
		return artifactInvalid("only a revision of an artifact group can remove missing entries")
	case !batch.GetAllowEmpty() && len(batch.GetItems()) == 0 && len(batch.GetSubgroups()) == 0:
		return artifactInvalid("an artifact group needs at least one artifact or subgroup")
	case len(batch.GetItems()) > contracts.MaxArtifactGroupItems:
		return artifactInvalid(fmt.Sprintf("an artifact group holds at most %d artifacts", contracts.MaxArtifactGroupItems))
	case len(batch.GetSubgroups()) > contracts.MaxArtifactGroupSubgroups:
		return artifactInvalid(fmt.Sprintf("an artifact group holds at most %d subgroups", contracts.MaxArtifactGroupSubgroups))
	}
	if segment := batch.GetSubgroupPath(); segment != "" {
		if err := artifact.ValidateGroupSegment(segment); err != nil {
			return err
		}
	}
	if batch.GetTargetGroupId() != "" && batch.GetTitle() == "" {
		// A revision without a title keeps the title of the group.
		return artifact.ValidateMetadata("title", batch.GetSummary())
	}
	return artifact.ValidateMetadata(batch.GetTitle(), batch.GetSummary())
}

func (svc *Service) prepareArtifactGroupBatch(caller channel.Caller, batch *leapmuxv1.ArtifactGroupBatch) (*preparedGroupBatch, error) {
	if err := validateArtifactRequestID(batch.GetRequestId()); err != nil {
		return nil, err
	}
	if err := validateArtifactGroupBatchOptions(batch); err != nil {
		return nil, err
	}
	encoded, err := proto.MarshalOptions{Deterministic: true}.Marshal(batch)
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(encoded)
	prepared := &preparedGroupBatch{ArtifactGroupBatch: batch, digest: digest[:]}
	if prepared.workingDir, err = svc.canonicalizeOptionalArtifactPath(batch.GetWorkingDir()); err != nil {
		return nil, err
	}
	if err := prepared.collectPaths(); err != nil {
		return nil, err
	}
	for i := range prepared.items {
		item := &prepared.items[i]
		if item.input.GetExistingArtifactId() != "" {
			err = validateAdoptedGroupItem(item.input)
		} else {
			item.publication, err = svc.prepareArtifactGroupItem(caller, item.path, item.input, item.input.GetKind())
		}
		if err != nil {
			return nil, artifactGroupItemError(item, err)
		}
	}
	return prepared, nil
}

// artifactGroupItemError adds the label of the item to a refused input, because one
// batch holds many items.
func artifactGroupItemError(item *preparedGroupItem, err error) error {
	var input *artifact.InputError
	var status *rpcStatusError
	switch {
	case errors.As(err, &input):
		return artifactInvalid(fmt.Sprintf("%s: %s", item.label(), input.Error()))
	case errors.As(err, &status) && status.code == codes.InvalidArgument:
		return artifactInvalid(fmt.Sprintf("%s: %s", item.label(), status.message))
	default:
		return err
	}
}

// collectPaths validates every path of the batch and derives the groups that the
// items need. An artifact and a group never share a path, and no artifact lies
// above another entry, because an archive cannot hold a file and a directory with
// one name.
func (b *preparedGroupBatch) collectPaths() error {
	groups := map[string]int{}
	addGroup := func(groupPath string, input *leapmuxv1.ArtifactGroupSubgroupInput) error {
		segments := strings.Split(groupPath, "/")
		for length := 1; length <= len(segments); length++ {
			ancestor := strings.Join(segments[:length], "/")
			if _, exists := groups[ancestor]; !exists {
				groups[ancestor] = len(b.subgroups)
				b.subgroups = append(b.subgroups, preparedSubgroup{path: ancestor})
			}
		}
		if input == nil {
			return nil
		}
		subgroup := &b.subgroups[groups[groupPath]]
		if subgroup.input != nil {
			return artifactInvalid(fmt.Sprintf("the batch repeats the subgroup %q", groupPath))
		}
		subgroup.input = input
		return nil
	}
	for _, input := range b.GetSubgroups() {
		if err := artifact.ValidateGroupPath(input.GetRelativePath()); err != nil {
			return err
		}
		if err := addGroup(input.GetRelativePath(), input); err != nil {
			return err
		}
	}
	seen, adopted := map[string]struct{}{}, map[string]struct{}{}
	for _, input := range b.GetItems() {
		itemPath, existing := input.GetRelativePath(), input.GetExistingArtifactId()
		b.items = append(b.items, preparedGroupItem{path: itemPath, input: input})
		if existing != "" {
			if _, repeated := adopted[existing]; repeated {
				return artifactInvalid(fmt.Sprintf("the batch adds the existing artifact %s twice", existing))
			}
			adopted[existing] = struct{}{}
			if itemPath == "" {
				continue
			}
		}
		if err := artifact.ValidateGroupPath(itemPath); err != nil {
			return err
		}
		if _, repeated := seen[itemPath]; repeated {
			return artifactInvalid(fmt.Sprintf("the batch repeats the path %q", itemPath))
		}
		seen[itemPath] = struct{}{}
		if directory := path.Dir(itemPath); directory != "." {
			if err := addGroup(directory, nil); err != nil {
				return err
			}
		}
	}
	for itemPath := range seen {
		if _, exists := groups[itemPath]; exists {
			return artifactInvalid(fmt.Sprintf("%q is both an artifact and a subgroup", itemPath))
		}
	}
	return nil
}

// validateAdoptedGroupItem refuses content and metadata next to an existing artifact,
// which keeps its own versions.
func validateAdoptedGroupItem(input *leapmuxv1.ArtifactGroupItemInput) error {
	if len(input.GetSource()) > 0 || input.GetBrowserProvenance() != nil {
		return artifactInvalid("an existing artifact cannot be combined with a new source")
	}
	if input.GetTitle() != "" || input.GetSummary() != "" || input.GetMediaType() != "" ||
		input.GetFileName() != "" || input.GetSourcePath() != "" {
		return artifactInvalid("an existing artifact keeps its own title, summary, and file information")
	}
	return nil
}

// prepareArtifactGroupItem validates the content of one item as the given kind. An
// unspecified kind comes from the name of the item, and content that does not match
// that name is a plain file.
func (svc *Service) prepareArtifactGroupItem(caller channel.Caller, itemPath string, input *leapmuxv1.ArtifactGroupItemInput, kind leapmuxv1.ArtifactKind) (preparedArtifactPublication, error) {
	sourcePath, err := svc.canonicalizeOptionalArtifactPath(input.GetSourcePath())
	if err != nil {
		return preparedArtifactPublication{}, err
	}
	provenance, err := svc.parseOptionalBrowserProvenance(caller, input.GetBrowserProvenance())
	if err != nil {
		return preparedArtifactPublication{}, err
	}
	fileName := input.GetFileName()
	if fileName == "" {
		fileName = path.Base(itemPath)
	}
	if kind == leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED {
		kind, _ = artifact.InferValidatedKind(fileName, input.GetSource(), fileName)
	}
	title := input.GetTitle()
	if title == "" {
		title = truncateUTF8Runes(path.Base(itemPath), contracts.MaxArtifactTitleChars)
	}
	return buildArtifactPublicationPayload(artifactPublicationInput{
		source: input.GetSource(), kind: kind, mediaType: input.GetMediaType(), fileName: fileName,
		title: title, summary: input.GetSummary(), canonicalSourcePath: sourcePath, provenance: provenance,
	}, kind, "", &leapmuxv1.PublishArtifactRequest{})
}

// publishedArtifactGroup is the result of one group publication.
type publishedArtifactGroup struct {
	response    *leapmuxv1.PublishArtifactGroupResponse
	rootGroupID string
	artifactIDs []string
	write       *messageWrite
	messageSeq  int64
	committed   bool
}

func (svc *Service) publishArtifactGroup(ctx context.Context, caller channel.Caller, req *leapmuxv1.PublishArtifactGroupRequest, sender channel.ResponseWriter) (*leapmuxv1.PublishArtifactGroupResponse, error) {
	launch, err := svc.authorizeArtifactPublisher(caller)
	if err != nil {
		return nil, err
	}
	rawBatch, finish, err := svc.loadArtifactGroupBatch(caller, launch, req)
	if err != nil {
		return nil, err
	}
	defer finish()
	batch, err := svc.prepareArtifactGroupBatch(caller, rawBatch)
	if err != nil {
		return nil, err
	}
	publication := artifactGroupPublication{svc: svc, caller: caller, batch: batch, budget: svc.payloadBudget(sender)}
	result, err := publication.run(ctx, launch)
	if err != nil {
		return nil, err
	}
	if result.committed {
		svc.PrivateEvents.PublishArtifactRevisionsChanged(caller.UserID, result.rootGroupID, result.artifactIDs...)
		if launch.agentID != "" {
			svc.Watchers.DrainAgentEvents(caller.SourceTabID)
		}
	}
	return result.response, nil
}

// artifactGroupPublication commits one batch for one class of caller.
type artifactGroupPublication struct {
	svc    *Service
	caller channel.Caller
	batch  *preparedGroupBatch
	scope  string
	budget int64
}

func (p *artifactGroupPublication) run(ctx context.Context, launch artifactLaunch) (publishedArtifactGroup, error) {
	svc, caller := p.svc, p.caller
	switch {
	case launch.agentID != "":
		p.scope = "agent:" + launch.agentID
	case launch.terminalID != "":
		p.scope = "terminal:" + launch.terminalID
	default:
		p.scope = "user:" + caller.UserID.String()
	}
	var turn *providerTurnAdmission
	if launch.agentID != "" {
		turn = svc.Output.captureArtifactTurn(caller.SourceTabID)
	}
	// A repeated request replays before the checks of the turn, because the first
	// request can have been the last one of its turn.
	if replay, err := p.replay(ctx, svc.Queries); err != nil || replay != nil {
		return publishedArtifactGroup{response: replay}, err
	}
	var result publishedArtifactGroup
	switch {
	case launch.agentID != "":
		if turn == nil {
			return publishedArtifactGroup{}, artifactTurnEnded()
		}
		err := svc.runAgentPublication(caller, turn, func(current artifactLaunch) error {
			var err error
			result, err = p.commit(ctx, agentArtifactPersistMode(current, p.batch.GetSuppressCard()), turn, func(q *db.Queries) (string, error) {
				if err := verifyAgentPublication(ctx, q, caller, turn); err != nil {
					return "", err
				}
				row, err := openArtifactAgent(ctx, q, caller.SourceTabID)
				return row.WorkingDir, err
			})
			return err
		}, func() {
			if result.write != nil {
				svc.Output.publishMessageWrite(*result.write, result.messageSeq)
			}
		})
		return result, err
	case launch.terminalID != "":
		err := svc.runTerminalPublication(caller, launch.terminalID, func(current artifactLaunch) error {
			var err error
			result, err = p.commit(ctx, terminalArtifactPersistMode(current), nil, func(q *db.Queries) (string, error) {
				row, err := openArtifactTerminal(ctx, q, current.terminalID)
				return row.WorkingDir, err
			})
			return err
		})
		return result, err
	default:
		return p.commit(ctx, artifactPersistMode{retainedInLibrary: 1}, nil, func(*db.Queries) (string, error) {
			// The owner or the scopes can change after the admission.
			_, err := svc.authorizeArtifactPublisher(caller)
			return "", err
		})
	}
}

// replay returns the response of an earlier request with the same ID, or nil.
func (p *artifactGroupPublication) replay(ctx context.Context, q *db.Queries) (*leapmuxv1.PublishArtifactGroupResponse, error) {
	receipt, err := q.GetArtifactGroupPublicationReceipt(ctx, db.GetArtifactGroupPublicationReceiptParams{
		CallerScope: p.scope, RequestID: p.batch.GetRequestId(),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(receipt.RequestSha256, p.batch.digest) {
		return nil, &rpcStatusError{code: codes.AlreadyExists, message: "the request ID already identifies a different publication"}
	}
	var response leapmuxv1.PublishArtifactGroupResponse
	if err := proto.Unmarshal(receipt.ResponseProto, &response); err != nil {
		return nil, fmt.Errorf("decode the receipt of an artifact group publication: %w", err)
	}
	budgetPublishArtifactGroupResponse(&response, p.budget)
	return &response, nil
}

// budgetPublishArtifactGroupResponse removes items from the end until the response
// fits the channel. The batch is already committed when the response leaves, so it
// must never fail for its size.
func budgetPublishArtifactGroupResponse(response *leapmuxv1.PublishArtifactGroupResponse, budget int64) {
	for int64(proto.Size(response)) > budget && len(response.GetItems()) > 0 {
		response.ItemsTruncated = true
		// Halve a large excess first, so that a small budget needs few passes.
		keep := len(response.Items) - 1
		if int64(proto.Size(response)) > 2*budget {
			keep = len(response.Items) / 2
		}
		response.Items = response.Items[:keep]
	}
}

func (p *artifactGroupPublication) commit(ctx context.Context, mode artifactPersistMode, turn *providerTurnAdmission, verify func(*db.Queries) (string, error)) (publishedArtifactGroup, error) {
	svc := p.svc
	tx, err := svc.DB.BeginTx(ctx, nil)
	if err != nil {
		return publishedArtifactGroup{}, err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)
	if replay, err := p.replay(ctx, q); err != nil || replay != nil {
		return publishedArtifactGroup{response: replay}, err
	}
	tabDir, err := verify(q)
	if err != nil {
		return publishedArtifactGroup{}, err
	}
	workingDir := p.batch.workingDir
	if workingDir == "" && tabDir != "" {
		workingDir = pathutil.CanonicalizeAbsent(tabDir)
	}
	change := artifactGroupChange{
		svc: svc, q: q, caller: p.caller, direct: isDirectArtifactCaller(p.caller), mode: mode,
		workingDir: workingDir, now: sqltime.NewSQLiteTime(svc.Clock.Now()), batch: p.batch,
	}
	if err := change.apply(ctx); err != nil {
		return publishedArtifactGroup{}, err
	}
	result, err := p.present(ctx, q, &change, turn)
	if err != nil {
		return publishedArtifactGroup{}, err
	}
	if err := tx.Commit(); err != nil {
		return publishedArtifactGroup{}, err
	}
	result.committed = true
	return result, nil
}

// present writes the chat card and the receipt, and builds the response, from the
// rows that the transaction holds. All three show only what the caller can see.
func (p *artifactGroupPublication) present(ctx context.Context, q *db.Queries, change *artifactGroupChange, turn *providerTurnAdmission) (publishedArtifactGroup, error) {
	owner := p.caller.UserID
	group, err := loadArtifactGroup(ctx, q, owner, change.base.ID)
	if err != nil {
		return publishedArtifactGroup{}, err
	}
	view := artifactGroupView{direct: change.direct}
	node, err := loadArtifactGroupTree(ctx, q, owner, group, view)
	if err != nil {
		return publishedArtifactGroup{}, err
	}
	result := publishedArtifactGroup{rootGroupID: group.RootGroupID, artifactIDs: change.changedArtifacts}
	source := artifactGroupLibrarySource()
	messageID := sql.NullString{}
	if change.mode.emitAgentMessage {
		write, seq, err := p.writeCard(ctx, q, change, node, turn)
		if err != nil {
			return publishedArtifactGroup{}, err
		}
		result.write, result.messageSeq = &write, seq
		messageID = sql.NullString{String: write.params.ID, Valid: true}
		source = &leapmuxv1.ArtifactGroupSource{Reference: &leapmuxv1.ArtifactGroupSource_MessageId{MessageId: write.params.ID}}
	}
	presenter, err := newArtifactGroupPresenter(ctx, q, owner, view, source, node)
	if err != nil {
		return publishedArtifactGroup{}, err
	}
	visible := map[string]db.ListArtifactFamiliesRow{}
	for _, row := range node.leaves() {
		visible[row.ArtifactFamily.ID] = row
	}
	response := &leapmuxv1.PublishArtifactGroupResponse{
		Group: presenter.summary(node), CreatedCount: change.created, RevisedCount: change.revised, UnchangedCount: change.unchanged,
	}
	basePrefix := ""
	if change.base.RelativePath != "" {
		basePrefix = change.base.RelativePath + "/"
	}
	for _, artifactID := range change.itemArtifacts {
		if row, ok := visible[artifactID]; ok {
			response.Items = append(response.Items, &leapmuxv1.PublishedArtifactGroupItem{
				RelativePath: strings.TrimPrefix(row.ArtifactFamily.GroupRelativePath, basePrefix),
				View:         presenter.artifact(row).GetLatest(),
			})
		}
	}
	budgetPublishArtifactGroupResponse(response, p.budget)
	encoded, err := proto.Marshal(response)
	if err != nil {
		return publishedArtifactGroup{}, err
	}
	if err := q.CreateArtifactGroupPublicationReceipt(ctx, db.CreateArtifactGroupPublicationReceiptParams{
		CallerScope: p.scope, RequestID: p.batch.GetRequestId(), RequestSha256: p.batch.digest,
		AgentID: sql.NullString{String: change.mode.authorAgentID, Valid: change.mode.authorAgentID != ""},
		GroupID: group.ID, MessageID: messageID, ResponseProto: encoded,
	}); err != nil {
		return publishedArtifactGroup{}, err
	}
	result.response = response
	return result, nil
}

type artifactGroupPublicationEnvelope struct {
	Publication artifactGroupCard `json:"artifactGroupPublication"`
}

type artifactGroupCard struct {
	GroupID          string                   `json:"groupId"`
	Title            string                   `json:"title"`
	Summary          string                   `json:"summary"`
	ItemCount        uint32                   `json:"itemCount"`
	SubgroupCount    uint32                   `json:"subgroupCount"`
	TotalSize        uint64                   `json:"totalSize"`
	KindCounts       []artifactGroupCardKind  `json:"kindCounts"`
	PreviewItems     []artifactGroupCardEntry `json:"previewItems"`
	PreviewTruncated bool                     `json:"previewTruncated,omitempty"`
	MediaPreviews    []artifactGroupCardEntry `json:"mediaPreviews"`
}

type artifactGroupCardKind struct {
	Kind  string `json:"kind"`
	Count uint32 `json:"count"`
}

// artifactGroupCardEntry is one row or one thumbnail of the card. A row of a group
// states groupId and itemCount, and every other entry states an exact revision.
type artifactGroupCardEntry struct {
	RelativePath string `json:"relativePath"`
	Title        string `json:"title"`
	Kind         string `json:"kind,omitempty"`
	IsGroup      bool   `json:"isGroup"`
	ItemCount    uint32 `json:"itemCount,omitempty"`
	GroupID      string `json:"groupId,omitempty"`
	ArtifactID   string `json:"artifactId,omitempty"`
	RevisionID   string `json:"revisionId,omitempty"`
	Ordinal      int64  `json:"ordinal,omitempty"`
}

func cardEntryOf(row db.ListArtifactFamiliesRow) artifactGroupCardEntry {
	return artifactGroupCardEntry{
		RelativePath: row.ArtifactFamily.GroupRelativePath, Title: row.ArtifactRevision.Title, Kind: artifact.KindToken(row.Kind),
		ArtifactID: row.ArtifactFamily.ID, RevisionID: row.ArtifactRevision.ID, Ordinal: row.ArtifactRevision.Ordinal,
	}
}

func buildArtifactGroupCard(node *artifactGroupNode) artifactGroupCard {
	group := node.group
	stats := node.stats()
	card := artifactGroupCard{
		GroupID: group.ID, Title: group.Title, Summary: group.Summary,
		ItemCount: stats.itemCount, SubgroupCount: stats.subgroupCount, TotalSize: stats.totalSize,
		KindCounts: []artifactGroupCardKind{}, PreviewItems: []artifactGroupCardEntry{}, MediaPreviews: []artifactGroupCardEntry{},
	}
	for _, count := range stats.kindCounts {
		card.KindCounts = append(card.KindCounts, artifactGroupCardKind{Kind: artifact.KindToken(count.GetKind()), Count: count.GetCount()})
	}
	for _, row := range node.artifacts {
		card.PreviewItems = append(card.PreviewItems, cardEntryOf(row))
	}
	for _, child := range node.groups {
		card.PreviewItems = append(card.PreviewItems, artifactGroupCardEntry{
			RelativePath: child.group.RelativePath, Title: child.group.Title, IsGroup: true,
			GroupID: child.group.ID, ItemCount: child.stats().itemCount,
		})
	}
	card.PreviewTruncated = len(card.PreviewItems) > contracts.MaxArtifactGroupPreviewItems
	card.PreviewItems = card.PreviewItems[:min(len(card.PreviewItems), contracts.MaxArtifactGroupPreviewItems)]
	for _, row := range node.leaves() {
		if len(card.MediaPreviews) == contracts.MaxArtifactGroupThumbnailStrip {
			break
		}
		if row.Kind == leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE || row.Kind == leapmuxv1.ArtifactKind_ARTIFACT_KIND_SVG {
			card.MediaPreviews = append(card.MediaPreviews, cardEntryOf(row))
		}
	}
	return card
}

// writeCard stores the chat message of the group. The message refers to the group
// and to each revision that the card shows, so the card stays readable after a
// later revision removes an entry from the group.
func (p *artifactGroupPublication) writeCard(ctx context.Context, q *db.Queries, change *artifactGroupChange, node *artifactGroupNode, turn *providerTurnAdmission) (messageWrite, int64, error) {
	card := buildArtifactGroupCard(node)
	content, err := json.Marshal(artifactGroupPublicationEnvelope{Publication: card})
	if err != nil {
		return messageWrite{}, 0, err
	}
	agentRow, err := openArtifactAgent(ctx, q, change.mode.authorAgentID)
	if err != nil {
		return messageWrite{}, 0, err
	}
	write := p.svc.Output.prepareMessageWithSpanLines(agentRow.ID, agentRow.AgentProvider,
		leapmuxv1.MessageSource_MESSAGE_SOURCE_LEAPMUX,
		agent.MessageContent{Original: content, AgentSessionID: turn.session.id},
		agent.SpanInfo{}, 0, 0, "[]")
	seq, err := createMessageRow(ctx, q, write.params)
	if err != nil {
		return messageWrite{}, 0, err
	}
	if err := q.BindArtifactGroupMessage(ctx, db.BindArtifactGroupMessageParams{
		MessageID: write.params.ID, BlockLocator: "published", GroupID: node.group.ID,
	}); err != nil {
		return messageWrite{}, 0, err
	}
	bound := map[string]struct{}{}
	bind := func(locator string, entries []artifactGroupCardEntry) error {
		for i, entry := range entries {
			if _, exists := bound[entry.RevisionID]; exists || entry.RevisionID == "" {
				continue
			}
			bound[entry.RevisionID] = struct{}{}
			if err := q.BindArtifactMessage(ctx, db.BindArtifactMessageParams{
				MessageID: write.params.ID, BlockLocator: locator + strconv.Itoa(i), RevisionID: entry.RevisionID,
			}); err != nil {
				return err
			}
		}
		return nil
	}
	if err := errors.Join(bind("group-preview:", card.PreviewItems), bind("group-media:", card.MediaPreviews)); err != nil {
		return messageWrite{}, 0, err
	}
	return write, seq, nil
}

// artifactGroupChange applies one batch inside a transaction. A failed step leaves
// no trace, because the caller then discards the transaction.
type artifactGroupChange struct {
	svc        *Service
	q          *db.Queries
	caller     channel.Caller
	direct     bool
	mode       artifactPersistMode
	workingDir string
	now        sqltime.SQLiteTime
	batch      *preparedGroupBatch

	// base is the group that the batch creates or revises.
	base db.ArtifactGroup
	// groups and artifacts hold every entry of the tree by its path below the root.
	groups    map[string]db.ArtifactGroup
	artifacts map[string]db.ListArtifactFamiliesRow
	nextOrder map[string]int64
	// batchPaths holds the paths that the batch states, and the paths that adoptArtifact
	// selected for its other items.
	batchPaths map[string]struct{}

	created, revised, unchanged uint32
	// bumpedPaths lists each group path whose row or direct children changed
	// without inserting a new artifact revision.
	bumpedPaths map[string]struct{}
	// adoptedRetained tells that the library kept an adopted artifact before.
	adoptedRetained  bool
	itemArtifacts    []string
	changedArtifacts []string
}

func (c *artifactGroupChange) markUpdated(groupPath string) {
	if c.bumpedPaths == nil {
		c.bumpedPaths = map[string]struct{}{}
	}
	c.bumpedPaths[groupPath] = struct{}{}
}

func parentGroupPath(entryPath string) string {
	directory := path.Dir(entryPath)
	if directory == "." {
		return ""
	}
	return directory
}

func (c *artifactGroupChange) apply(ctx context.Context) error {
	ownerID, ok := userid.OwnerFilter(c.caller.UserID)
	if !ok {
		return errArtifactAccess
	}
	c.groups, c.artifacts, c.nextOrder = map[string]db.ArtifactGroup{}, map[string]db.ListArtifactFamiliesRow{}, map[string]int64{}
	if err := c.resolveBase(ctx); err != nil {
		return err
	}
	if c.batch.GetPruneMissing() {
		if err := c.prune(ctx); err != nil {
			return err
		}
	}
	for _, subgroup := range c.batch.subgroups {
		if err := c.applySubgroup(ctx, subgroup); err != nil {
			return err
		}
	}
	c.batchPaths = make(map[string]struct{}, len(c.batch.items))
	for _, item := range c.batch.items {
		if item.path != "" {
			c.batchPaths[joinArtifactGroupPath(c.base.RelativePath, item.path)] = struct{}{}
		}
	}
	for i := range c.batch.items {
		item := &c.batch.items[i]
		if err := c.applyItem(ctx, item); err != nil {
			return artifactGroupItemError(item, err)
		}
	}
	usage, err := loadArtifactGroupUsage(ctx, c.q, c.caller.UserID, c.base.RootGroupID)
	if err != nil {
		return err
	}
	if err := usage.check(); err != nil {
		return err
	}
	if c.mode.retainedInLibrary == 1 || c.adoptedRetained {
		if err := c.q.MarkArtifactGroupRetainedInLibrary(ctx, db.MarkArtifactGroupRetainedInLibraryParams{
			OwnerUserID: ownerID, RootGroupID: c.base.RootGroupID,
		}); err != nil {
			return err
		}
	}
	if err := unhideArtifactGroupsAt(ctx, c.q, c.caller.UserID, c.base.RootGroupID, c.base.RelativePath); err != nil {
		return err
	}
	for _, bumpedPath := range sortedKeys(c.bumpedPaths) {
		if err := c.q.BumpArtifactGroupUpdatedAt(ctx, db.BumpArtifactGroupUpdatedAtParams{
			OwnerUserID: ownerID, RootGroupID: c.base.RootGroupID, Path: bumpedPath, UpdatedAt: c.now,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (c *artifactGroupChange) resolveBase(ctx context.Context) error {
	switch {
	case c.batch.GetTargetGroupId() != "":
		target, err := loadWritableArtifactGroup(ctx, c.q, c.caller, c.batch.GetTargetGroupId())
		if err != nil {
			return err
		}
		if err := c.loadTree(ctx, target.RootGroupID); err != nil {
			return err
		}
		c.base, err = c.updateMetadata(ctx, target, c.batch.GetTitle(), c.batch.GetSummary())
		return err
	case c.batch.GetParentGroupId() != "":
		parent, err := loadWritableArtifactGroup(ctx, c.q, c.caller, c.batch.GetParentGroupId())
		if err != nil {
			return err
		}
		if err := c.loadTree(ctx, parent.RootGroupID); err != nil {
			return err
		}
		segment := c.batch.GetSubgroupPath()
		if segment == "" {
			segment = artifact.GroupSegmentFromName(c.batch.GetTitle())
		}
		groupPath := joinArtifactGroupPath(parent.RelativePath, segment)
		if err := c.checkPathFree(groupPath); err != nil {
			return err
		}
		c.base, err = c.createGroup(ctx, parent, groupPath, c.batch.GetTitle(), c.batch.GetSummary())
		return err
	default:
		var err error
		c.base, err = c.createGroup(ctx, db.ArtifactGroup{}, "", c.batch.GetTitle(), c.batch.GetSummary())
		return err
	}
}

func (c *artifactGroupChange) loadTree(ctx context.Context, rootGroupID string) error {
	// Read hidden and archived entries too. They keep their paths, and each step
	// decides itself what the caller can change.
	forest, err := loadArtifactGroupForest(ctx, c.q, c.caller.UserID, []string{rootGroupID}, artifactGroupView{direct: true, includeHidden: true}, "")
	if err != nil {
		return err
	}
	root := forest[rootGroupID]
	if root == nil {
		return errArtifactNotFound
	}
	root.walk(func(node *artifactGroupNode) {
		c.groups[node.group.RelativePath] = node.group
		for _, row := range node.artifacts {
			c.artifacts[row.ArtifactFamily.GroupRelativePath] = row
		}
	})
	return nil
}

func (c *artifactGroupChange) checkPathFree(entryPath string) error {
	if err := artifact.ValidateGroupPath(entryPath); err != nil {
		return err
	}
	if c.hasEntry(entryPath) {
		return artifactInvalid(fmt.Sprintf("the group already has an entry at %q", entryPath))
	}
	return nil
}

func (c *artifactGroupChange) hasEntry(entryPath string) bool {
	_, group := c.groups[entryPath]
	_, item := c.artifacts[entryPath]
	return group || item
}

// selectPath returns a free path directly inside the changed group for an existing artifact.
// A taken name gets a number, such as "screenshot-2.png", because every screenshot of a
// browser has the same file name.
func (c *artifactGroupChange) selectPath(fileName, title string) string {
	name := artifactGroupSegment(fileName, title)
	extension := ""
	if fileName != "" {
		// A title has no extension. A point in it can belong to a number, as in "Plan 1.5".
		extension = path.Ext(name)
	}
	stem := strings.TrimSuffix(name, extension)
	for number := 2; ; number++ {
		entryPath := joinArtifactGroupPath(c.base.RelativePath, name)
		if _, listed := c.batchPaths[entryPath]; !listed && !c.hasEntry(entryPath) {
			c.batchPaths[entryPath] = struct{}{}
			return entryPath
		}
		name = fmt.Sprintf("%s-%d%s", stem, number, extension)
	}
}

func (c *artifactGroupChange) reserveOrder(ctx context.Context, parentID string) (int64, error) {
	ownerID, ok := userid.OwnerFilter(c.caller.UserID)
	if !ok {
		return 0, errArtifactAccess
	}
	next, known := c.nextOrder[parentID]
	if !known {
		var err error
		next, err = c.q.NextArtifactGroupSortOrder(ctx, db.NextArtifactGroupSortOrderParams{OwnerUserID: ownerID, GroupID: parentID})
		if err != nil {
			return 0, err
		}
	}
	c.nextOrder[parentID] = next + 1
	return next, nil
}

// createGroup creates a root group when parent is the zero value.
func (c *artifactGroupChange) createGroup(ctx context.Context, parent db.ArtifactGroup, groupPath, title, summary string) (db.ArtifactGroup, error) {
	ownerID, ok := userid.OwnerFilter(c.caller.UserID)
	if !ok {
		return db.ArtifactGroup{}, errArtifactAccess
	}
	if title == "" {
		title = truncateUTF8Runes(path.Base(groupPath), contracts.MaxArtifactTitleChars)
	}
	if err := artifact.ValidateMetadata(title, summary); err != nil {
		return db.ArtifactGroup{}, err
	}
	groupID := id.Generate()
	params := db.CreateArtifactGroupParams{
		ID: groupID, OwnerUserID: ownerID, RootGroupID: groupID, Title: title, Summary: summary,
		AuthorAgentID: c.mode.authorAgentID, AuthorTerminalID: c.mode.authorTerminalID, WorkingDir: c.workingDir, CreatedAt: c.now,
	}
	if parent.ID != "" {
		params.Depth = parent.Depth + 1
		if params.Depth > contracts.MaxArtifactGroupDepth {
			return db.ArtifactGroup{}, artifactInvalid(fmt.Sprintf("artifact groups nest at most %d levels deep", contracts.MaxArtifactGroupDepth))
		}
		params.ParentGroupID = sql.NullString{String: parent.ID, Valid: true}
		params.RootGroupID, params.RelativePath = parent.RootGroupID, groupPath
		order, err := c.reserveOrder(ctx, parent.ID)
		if err != nil {
			return db.ArtifactGroup{}, err
		}
		params.SortOrder = order
	}
	if err := c.q.CreateArtifactGroup(ctx, params); err != nil {
		return db.ArtifactGroup{}, err
	}
	group, err := loadArtifactGroup(ctx, c.q, c.caller.UserID, groupID)
	if err != nil {
		return db.ArtifactGroup{}, err
	}
	c.groups[group.RelativePath] = group
	c.markUpdated(group.RelativePath)
	return group, nil
}

// updateMetadata changes the title and the summary that the batch states. An empty
// value keeps the current one.
func (c *artifactGroupChange) updateMetadata(ctx context.Context, group db.ArtifactGroup, title, summary string) (db.ArtifactGroup, error) {
	if title == "" {
		title = group.Title
	}
	if summary == "" {
		summary = group.Summary
	}
	if title == group.Title && summary == group.Summary {
		return group, nil
	}
	if err := updateArtifactGroupMetadata(ctx, c.q, c.caller.UserID, group.ID, title, summary, c.now); err != nil {
		return db.ArtifactGroup{}, err
	}
	group.Title, group.Summary = title, summary
	c.markUpdated(group.RelativePath)
	return group, nil
}

func (c *artifactGroupChange) applySubgroup(ctx context.Context, subgroup preparedSubgroup) error {
	ownerID, ok := userid.OwnerFilter(c.caller.UserID)
	if !ok {
		return errArtifactAccess
	}
	groupPath := joinArtifactGroupPath(c.base.RelativePath, subgroup.path)
	existing, exists := c.groups[groupPath]
	if !exists {
		if err := c.checkPathFree(groupPath); err != nil {
			return err
		}
		_, err := c.createGroup(ctx, c.parentOf(groupPath), groupPath, subgroup.input.GetTitle(), subgroup.input.GetSummary())
		return err
	}
	if !c.direct {
		// Another contributor can keep the target group active while this subgroup
		// belongs to an archived workspace alone.
		if err := verifyArtifactGroupNotArchived(ctx, c.q, c.caller.UserID, existing.ID); err != nil {
			return err
		}
	}
	if existing.HiddenFromLibraryAt.Valid {
		if _, err := c.q.UnhideArtifactGroup(ctx, db.UnhideArtifactGroupParams{OwnerUserID: ownerID, ID: existing.ID}); err != nil {
			return err
		}
		c.markUpdated(existing.RelativePath)
	}
	_, err := c.updateMetadata(ctx, existing, subgroup.input.GetTitle(), subgroup.input.GetSummary())
	return err
}

// parentOf returns the group that directly contains a path. The batch lists each
// group before the entries below it, so the group always exists.
func (c *artifactGroupChange) parentOf(entryPath string) db.ArtifactGroup {
	directory := path.Dir(entryPath)
	if directory == "." {
		directory = ""
	}
	return c.groups[directory]
}

func (c *artifactGroupChange) applyItem(ctx context.Context, item *preparedGroupItem) error {
	if item.input.GetExistingArtifactId() != "" {
		return c.adoptArtifact(ctx, item)
	}
	itemPath := joinArtifactGroupPath(c.base.RelativePath, item.path)
	if existing, exists := c.artifacts[itemPath]; exists {
		return c.reviseArtifact(ctx, item, existing)
	}
	if err := c.checkPathFree(itemPath); err != nil {
		return err
	}
	return c.createArtifact(ctx, item, itemPath)
}

func (c *artifactGroupChange) createArtifact(ctx context.Context, item *preparedGroupItem, itemPath string) error {
	ownerID, ok := userid.OwnerFilter(c.caller.UserID)
	if !ok {
		return errArtifactAccess
	}
	parent := c.parentOf(itemPath)
	order, err := c.reserveOrder(ctx, parent.ID)
	if err != nil {
		return err
	}
	artifactID := item.publication.envelope.ArtifactID
	if err := c.q.CreateArtifactFamily(ctx, db.CreateArtifactFamilyParams{
		ID: artifactID, OwnerUserID: ownerID,
		AuthorAgentID: c.mode.authorAgentID, AuthorTerminalID: c.mode.authorTerminalID,
		SourcePath: item.publication.sourcePath, WorkingDir: c.workingDir, CreatedAt: c.now,
		ParentGroupID: sql.NullString{String: parent.ID, Valid: true}, RootGroupID: parent.RootGroupID,
		GroupRelativePath: itemPath, GroupSortOrder: order,
	}); err != nil {
		return err
	}
	if err := c.appendRevision(ctx, item, artifactID); err != nil {
		return err
	}
	c.created++
	return nil
}

func (c *artifactGroupChange) appendRevision(ctx context.Context, item *preparedGroupItem, artifactID string) error {
	item.publication.workingDir = c.workingDir
	if _, err := writeArtifactSnapshotAndRevision(ctx, c.q, item.publication, artifactID, c.mode, c.now); err != nil {
		return err
	}
	c.itemArtifacts = append(c.itemArtifacts, artifactID)
	c.changedArtifacts = append(c.changedArtifacts, artifactID)
	return nil
}

// reviseArtifact appends the next version of an artifact, or leaves it alone when
// neither its content nor its metadata differs.
func (c *artifactGroupChange) reviseArtifact(ctx context.Context, item *preparedGroupItem, existing db.ListArtifactFamiliesRow) error {
	ownerID, ok := userid.OwnerFilter(c.caller.UserID)
	if !ok {
		return errArtifactAccess
	}
	head := existing.ArtifactRevision
	if !c.direct {
		// Check the origin first. A difference in kind or content would otherwise
		// tell the caller something about an archived version.
		if err := verifyArtifactRevisionNotArchived(ctx, c.q, head); err != nil {
			return err
		}
	}
	input := item.input
	if input.GetKind() == leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED && item.publication.kind != existing.Kind {
		// The name suggests a different kind than the artifact has. The artifact
		// decides when the batch states none.
		publication, err := c.svc.prepareArtifactGroupItem(c.caller, item.path, input, existing.Kind)
		if err != nil {
			return err
		}
		item.publication = publication
	}
	if item.publication.kind != existing.Kind {
		return artifactInvalid("a revision must preserve the artifact kind")
	}
	envelope := &item.publication.envelope
	// An omitted value keeps the one of the current version.
	if input.GetTitle() == "" {
		envelope.Title = head.Title
	}
	if input.GetSummary() == "" {
		envelope.Summary = head.Summary
	}
	if input.GetFileName() == "" {
		envelope.FileName, item.publication.document.FileName = existing.FileName, existing.FileName
	}
	if existing.ArtifactFamily.HiddenFromLibraryAt.Valid {
		if _, err := c.q.UnhideArtifactFamily(ctx, db.UnhideArtifactFamilyParams{OwnerUserID: ownerID, ID: existing.ArtifactFamily.ID}); err != nil {
			return err
		}
		c.markUpdated(parentGroupPath(existing.ArtifactFamily.GroupRelativePath))
		c.changedArtifacts = append(c.changedArtifacts, existing.ArtifactFamily.ID)
	}
	same, err := c.sameAsHead(ctx, item, existing)
	if err != nil {
		return err
	}
	if same {
		c.unchanged++
		c.itemArtifacts = append(c.itemArtifacts, existing.ArtifactFamily.ID)
		return nil
	}
	c.revised++
	return c.appendRevision(ctx, item, existing.ArtifactFamily.ID)
}

func (c *artifactGroupChange) sameAsHead(ctx context.Context, item *preparedGroupItem, existing db.ListArtifactFamiliesRow) (bool, error) {
	envelope, snapshot := item.publication.envelope, item.publication.snapshot
	// Do not compare sourcePath here: `leapmux artifact group revise` populates
	// sourcePath with the caller's checkout path, so comparing it would create
	// spurious revisions for unchanged files when revising from another worktree.
	if envelope.Title != existing.ArtifactRevision.Title || envelope.Summary != existing.ArtifactRevision.Summary ||
		envelope.MediaType != existing.MediaType || envelope.FileName != existing.FileName ||
		int64(snapshot.UncompressedSize) != existing.UncompressedSize {
		return false, nil
	}
	existingProv := artifactProvenanceFromColumns(artifactProvenanceColumns{
		captureKind:              existing.CaptureKind,
		browserTabID:             existing.BrowserTabID,
		pageID:                   existing.PageID,
		sanitizedURL:             existing.SanitizedUrl,
		pageTitle:                existing.PageTitle,
		viewportWidth:            existing.ViewportWidth,
		viewportHeight:           existing.ViewportHeight,
		elementLabel:             existing.ElementLabel,
		capturedAtUnixMs:         existing.CapturedAtUnixMs,
		imageWidth:               existing.ImageWidth,
		imageHeight:              existing.ImageHeight,
		computerCaptureKind:      existing.ComputerCaptureKind,
		computerTabID:            existing.ComputerTabID,
		displayID:                existing.DisplayID,
		appName:                  existing.AppName,
		windowTitle:              existing.WindowTitle,
		computerElementLabel:     existing.ComputerElementLabel,
		computerCapturedAtUnixMs: existing.ComputerCapturedAtUnixMs,
		computerImageWidth:       existing.ComputerImageWidth,
		computerImageHeight:      existing.ComputerImageHeight,
	})
	if !proto.Equal(existingProv, item.publication.provenance) {
		return false, nil
	}
	stored, err := c.q.GetArtifactSnapshotSource(ctx, existing.ArtifactRevision.SnapshotID)
	if err != nil {
		return false, artifactNotFoundOrErr(err)
	}
	if stored.ContentCompression == snapshot.Compression && bytes.Equal(stored.Source, snapshot.Source) {
		return true, nil
	}
	// Another version of the encoder can store the same content in other bytes.
	current, err := artifact.DecodeSnapshot(artifact.Snapshot{
		Source: stored.Source, Compression: stored.ContentCompression, UncompressedSize: int(stored.UncompressedSize),
	})
	if err != nil {
		return false, err
	}
	return bytes.Equal(current, item.input.GetSource()), nil
}

// adoptArtifact moves a standalone artifact with all of its versions into the group. It
// selects the path when the item states none.
func (c *artifactGroupChange) adoptArtifact(ctx context.Context, item *preparedGroupItem) error {
	ownerID, ok := userid.OwnerFilter(c.caller.UserID)
	if !ok {
		return errArtifactAccess
	}
	family, err := c.q.GetArtifactFamilyOwner(ctx, db.GetArtifactFamilyOwnerParams{OwnerUserID: ownerID, ID: item.input.GetExistingArtifactId()})
	if err != nil {
		return artifactNotFoundOrErr(err)
	}
	head, err := c.q.GetArtifactRevisionMetadata(ctx, db.GetArtifactRevisionMetadataParams{OwnerUserID: ownerID, ID: family.LatestRevisionID})
	if err != nil {
		return artifactNotFoundOrErr(err)
	}
	if !c.direct {
		if err := verifyArtifactFamilyNotArchived(ctx, c.q, family); err != nil {
			return err
		}
		if err := verifyArtifactRevisionNotArchived(ctx, c.q, head.ArtifactRevision); err != nil {
			return err
		}
	}
	if family.ParentGroupID.Valid {
		return artifactInvalid("the existing artifact already belongs to a group")
	}
	if kind := item.input.GetKind(); kind != leapmuxv1.ArtifactKind_ARTIFACT_KIND_UNSPECIFIED && kind != head.Kind {
		return artifactInvalid("the existing artifact has a different kind")
	}
	itemPath := joinArtifactGroupPath(c.base.RelativePath, item.path)
	if item.path == "" {
		itemPath = c.selectPath(head.FileName, head.ArtifactRevision.Title)
	}
	if err := c.checkPathFree(itemPath); err != nil {
		return err
	}
	parent := c.parentOf(itemPath)
	order, err := c.reserveOrder(ctx, parent.ID)
	if err != nil {
		return err
	}
	attached, err := c.q.AttachArtifactFamilyToGroup(ctx, db.AttachArtifactFamilyToGroupParams{
		OwnerUserID: ownerID, ID: family.ID, ParentGroupID: sql.NullString{String: parent.ID, Valid: true},
		RootGroupID: parent.RootGroupID, GroupRelativePath: itemPath, GroupSortOrder: order,
	})
	if err != nil {
		return err
	}
	if attached != 1 {
		return errArtifactPrecondition
	}
	c.created++
	c.markUpdated(parent.RelativePath)
	c.adoptedRetained = c.adoptedRetained || family.RetainedInLibrary == 1
	c.itemArtifacts = append(c.itemArtifacts, family.ID)
	c.changedArtifacts = append(c.changedArtifacts, family.ID)
	return nil
}

// prune removes the entries below the target group that the batch does not list. It
// runs before the batch adds entries, so a file can take the place of a directory.
// It deletes no artifact: a removed artifact becomes a hidden standalone one, which
// an open tab and a saved chat card can still read until the retention sweep.
func (c *artifactGroupChange) prune(ctx context.Context) error {
	ownerID, ok := userid.OwnerFilter(c.caller.UserID)
	if !ok {
		return errArtifactAccess
	}
	hiddenAt := sqltime.NewSQLiteNullTime(&c.now.Time)
	wanted := map[string]struct{}{}
	for _, item := range c.batch.items {
		if item.path != "" {
			wanted[joinArtifactGroupPath(c.base.RelativePath, item.path)] = struct{}{}
		}
	}
	for _, itemPath := range sortedKeys(c.artifacts) {
		row := c.artifacts[itemPath]
		if _, keep := wanted[itemPath]; keep || !artifact.GroupPathContains(c.base.RelativePath, itemPath) {
			continue
		}
		if !c.direct {
			switch err := verifyArtifactFamilyNotArchived(ctx, c.q, row.ArtifactFamily); {
			case errors.Is(err, errArtifactAccess):
				// Only archived tabs wrote it. The caller cannot see it, so it stays.
				continue
			case err != nil:
				return err
			}
			if err := verifyArtifactRevisionNotArchived(ctx, c.q, row.ArtifactRevision); err != nil {
				return err
			}
		}
		if _, err := c.q.DetachArtifactFamilyFromGroup(ctx, db.DetachArtifactFamilyFromGroupParams{
			HiddenAt: hiddenAt, OwnerUserID: ownerID, ID: row.ArtifactFamily.ID,
		}); err != nil {
			return err
		}
		delete(c.artifacts, itemPath)
		c.markUpdated(parentGroupPath(itemPath))
		c.changedArtifacts = append(c.changedArtifacts, row.ArtifactFamily.ID)
	}
	return c.pruneSubgroups(ctx, hiddenAt)
}

func (c *artifactGroupChange) pruneSubgroups(ctx context.Context, hiddenAt sqltime.SQLiteNullTime) error {
	ownerID, ok := userid.OwnerFilter(c.caller.UserID)
	if !ok {
		return errArtifactAccess
	}
	wanted := map[string]struct{}{}
	for _, subgroup := range c.batch.subgroups {
		wanted[joinArtifactGroupPath(c.base.RelativePath, subgroup.path)] = struct{}{}
	}
	paths := sortedKeys(c.groups)
	// Visit the deepest group first, so that a parent can become empty.
	slices.SortStableFunc(paths, func(a, b string) int { return int(c.groups[b].Depth - c.groups[a].Depth) })
	for _, groupPath := range paths {
		group := c.groups[groupPath]
		if _, keep := wanted[groupPath]; keep || !artifact.GroupPathContains(c.base.RelativePath, groupPath) || !c.isEmpty(groupPath) {
			continue
		}
		if !c.direct {
			archived, err := isRevisionOriginArchived(ctx, c.q, group.AuthorAgentID, group.AuthorTerminalID)
			if err != nil {
				return err
			}
			if archived {
				continue
			}
		}
		deleted, err := c.q.DeleteUnpinnedEmptySubgroup(ctx, db.DeleteUnpinnedEmptySubgroupParams{OwnerUserID: ownerID, ID: group.ID})
		if err != nil {
			return err
		}
		if deleted == 0 {
			if _, err := c.q.DetachArtifactGroupToHiddenRoot(ctx, db.DetachArtifactGroupToHiddenRootParams{
				HiddenAt: hiddenAt, OwnerUserID: ownerID, ID: group.ID,
			}); err != nil {
				return err
			}
		}
		delete(c.groups, groupPath)
		c.markUpdated(parentGroupPath(groupPath))
	}
	return nil
}

func (c *artifactGroupChange) isEmpty(groupPath string) bool {
	for entryPath := range c.artifacts {
		if artifact.GroupPathContains(groupPath, entryPath) {
			return false
		}
	}
	for entryPath := range c.groups {
		if artifact.GroupPathContains(groupPath, entryPath) {
			return false
		}
	}
	return true
}

func sortedKeys[V any](entries map[string]V) []string {
	keys := make([]string, 0, len(entries))
	for key := range entries {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
