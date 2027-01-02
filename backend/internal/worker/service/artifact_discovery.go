package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	"github.com/leapmux/leapmux/internal/worker/channel"
	workerdb "github.com/leapmux/leapmux/internal/worker/db"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/util/pathutil"
)

func writeArtifactDigestPart(h hash.Hash, data []byte) {
	_, _ = h.Write(binary.BigEndian.AppendUint32(nil, uint32(len(data))))
	_, _ = h.Write(data)
}

func artifactDiscoverySource(source leapmuxv1.MessageSource, kind leapmuxv1.AssembledMessageKind, completion leapmuxv1.MessageCompletion) bool {
	if source != leapmuxv1.MessageSource_MESSAGE_SOURCE_AGENT {
		return false
	}
	switch kind {
	case leapmuxv1.AssembledMessageKind_ASSEMBLED_MESSAGE_KIND_TEXT:
		return completion == leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_COMPLETE ||
			completion == leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_FINISHED
	case leapmuxv1.AssembledMessageKind_ASSEMBLED_MESSAGE_KIND_UNSPECIFIED:
		// Whole provider rows such as chart and image results can have no
		// assembler metadata. The browser's neutral extractor selects these.
		return completion == leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_UNSPECIFIED ||
			completion == leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_COMPLETE ||
			completion == leapmuxv1.MessageCompletion_MESSAGE_COMPLETION_FINISHED
	default:
		return false
	}
}

func artifactMessageFingerprint(
	content, supplement []byte, source leapmuxv1.MessageSource,
	kind leapmuxv1.AssembledMessageKind, completion leapmuxv1.MessageCompletion,
	contentCompression, supplementCompression leapmuxv1.ContentCompression,
) []byte {
	if !artifactDiscoverySource(source, kind, completion) {
		return nil
	}
	h := sha256.New()
	writeArtifactDigestPart(h, content)
	writeArtifactDigestPart(h, supplement)
	var tail [5 * 4]byte
	for index, value := range [...]uint32{
		uint32(source), uint32(kind), uint32(completion), uint32(contentCompression), uint32(supplementCompression),
	} {
		binary.BigEndian.PutUint32(tail[index*4:], value)
	}
	_, _ = h.Write(tail[:])
	return h.Sum(nil)
}

func storedArtifactFingerprint(row db.Message) []byte {
	return artifactMessageFingerprint(row.Content, row.SupplementalContent, row.Source,
		workerdb.StorageEnumValue(row.AssembledKind), workerdb.StorageEnumValue(row.Completion),
		row.ContentCompression, row.SupplementalContentCompression)
}

type discoveryCandidate struct {
	input      *leapmuxv1.DiscoveredArtifact
	locator    string
	document   artifact.Document
	snapshot   artifact.Snapshot
	diagnostic string
}

type discoveryDiagnostic struct {
	block *leapmuxv1.DiscoveredArtifactRevision
	text  string
}

// The stored locator adds a separator and a digest of the kind and source.
const maxArtifactBlockLocatorBytes = 115

var artifactBlockLocator = regexp.MustCompile(`^(md:v1:(0|[1-9][0-9]{0,8}):(0|[1-9][0-9]{0,8}):[1-9][0-9]{0,8}|chart:v1:0|image:v1:(0|[1-9][0-9]{0,8}))$`)

func validArtifactLocator(kind leapmuxv1.ArtifactKind, locator string) bool {
	if !artifactBlockLocator.MatchString(locator) {
		return false
	}
	switch kind {
	case leapmuxv1.ArtifactKind_ARTIFACT_KIND_CHART:
		return locator == "chart:v1:0"
	case leapmuxv1.ArtifactKind_ARTIFACT_KIND_IMAGE:
		return strings.HasPrefix(locator, "image:v1:")
	case leapmuxv1.ArtifactKind_ARTIFACT_KIND_MERMAID, leapmuxv1.ArtifactKind_ARTIFACT_KIND_CAROUSEL,
		leapmuxv1.ArtifactKind_ARTIFACT_KIND_TABLE, leapmuxv1.ArtifactKind_ARTIFACT_KIND_CSV, leapmuxv1.ArtifactKind_ARTIFACT_KIND_TSV:
		parts := strings.Split(locator, ":")
		if len(parts) != 5 {
			return false
		}
		start, _ := strconv.Atoi(parts[3])
		end, _ := strconv.Atoi(parts[4])
		return end > start
	default:
		return false
	}
}

func observedArtifactLocator(input *leapmuxv1.DiscoveredArtifact) string {
	h := sha256.New()
	_, _ = h.Write(binary.BigEndian.AppendUint32(nil, uint32(input.GetKind())))
	_, _ = h.Write(input.GetSource())
	return input.GetBlockLocator() + "@" + hex.EncodeToString(h.Sum(nil))
}

func prepareArtifactDiscovery(batch *leapmuxv1.ArtifactDiscoveryBatch) ([]discoveryCandidate, error) {
	blocks := batch.GetBlocks()
	if batch.GetMessageId() == "" || len(batch.GetMessageSha256()) != sha256.Size || len(blocks) == 0 ||
		len(blocks) > contracts.MaxArtifactBatch {
		return nil, artifactInvalid("artifact discovery requires a source message, fingerprint, and valid block count")
	}
	var totalBytes int
	for _, block := range blocks {
		totalBytes += len(block.GetSource()) + len(block.GetMarkdownPreview())
		if totalBytes > contracts.MaxArtifactSourceBytes {
			return nil, artifactInvalid("artifact discovery source exceeds the total size limit")
		}
	}

	seen := make(map[string]struct{}, len(blocks))
	prepared := make([]discoveryCandidate, 0, len(blocks))
	for _, block := range blocks {
		locator := block.GetBlockLocator()
		if _, duplicate := seen[locator]; duplicate {
			return nil, artifactInvalid("artifact discovery repeats a block locator")
		}
		seen[locator] = struct{}{}
		candidate := discoveryCandidate{input: block}
		switch {
		case len(locator) > maxArtifactBlockLocatorBytes || !validArtifactLocator(block.GetKind(), locator):
			candidate.diagnostic = "unsupported artifact block locator"
		default:
			doc, err := artifact.ValidateSource(block.GetKind(), block.GetSource(), block.GetMediaType(), block.GetFileName())
			if err == nil {
				err = artifact.ValidateMetadata(block.GetTitle(), "")
			}
			if err == nil {
				err = artifact.ValidateMarkdownPreview(block.GetKind(), block.GetMarkdownPreview())
			}
			if err != nil {
				candidate.diagnostic = err.Error()
			} else {
				if markdown := block.GetMarkdownPreview(); markdown != "" {
					preview, err := artifact.EncodeSnapshot([]byte(markdown))
					if err != nil {
						return nil, err
					}
					doc.MarkdownPreview = &preview
				}
				snapshot, err := artifact.EncodeSnapshot(block.GetSource())
				if err != nil {
					return nil, err
				}
				candidate.locator = observedArtifactLocator(block)
				candidate.document, candidate.snapshot = doc, snapshot
			}
		}
		prepared = append(prepared, candidate)
	}
	return prepared, nil
}

func (svc *Service) discoverArtifacts(ctx context.Context, caller channel.Caller, req *leapmuxv1.DiscoverArtifactsRequest, sender channel.ResponseWriter) (*leapmuxv1.DiscoverArtifactsResponse, error) {
	if !isDirectArtifactCaller(caller) {
		return nil, errArtifactAccess
	}
	batch, finish, err := svc.loadDiscoveryBatch(caller, req)
	if err != nil {
		return nil, err
	}
	defer finish()
	prepared, err := prepareArtifactDiscovery(batch)
	if err != nil {
		return nil, err
	}
	if svc.beforeArtifactDiscoveryWriteFn != nil {
		svc.beforeArtifactDiscoveryWriteFn()
	}
	tx, err := svc.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)
	if !isDirectArtifactCaller(caller) || !caller.UserID.MatchesUser(svc.RegisteredBy()) {
		return nil, errArtifactAccess
	}
	message, err := artifactDiscoveryMessage(ctx, q, batch.GetMessageId(), batch.GetMessageSha256())
	if err != nil {
		return nil, err
	}
	originalMessageID, originalAgentID := message.ID, message.AgentID
	if message.ArtifactOriginalMessageID != "" {
		originalMessageID, originalAgentID = message.ArtifactOriginalMessageID, message.ArtifactOriginalAgentID
	}
	rows, err := q.ListOwnedArtifactOccurrences(ctx, db.ListOwnedArtifactOccurrencesParams{
		OriginalMessageID: originalMessageID, OriginalAgentID: originalAgentID,
	})
	if err != nil {
		return nil, err
	}
	matches := make([]string, 0, len(rows))
	for _, row := range rows {
		if bytes.Equal(storedArtifactFingerprint(row), batch.GetMessageSha256()) {
			matches = append(matches, row.ID)
		}
	}

	response := &leapmuxv1.DiscoverArtifactsResponse{}
	var diagnostics []discoveryDiagnostic
	var createdFamilyIDs []string
	var workingDir string
	if agentRow, err := q.GetAgentByID(ctx, originalAgentID); err == nil && agentRow.WorkingDir != "" {
		workingDir = pathutil.CanonicalizeAbsent(agentRow.WorkingDir)
	}
	now := sqltime.NewSQLiteTime(svc.Clock.Now())
	for _, candidate := range prepared {
		result := &leapmuxv1.DiscoveredArtifactRevision{}
		if locator := candidate.input.GetBlockLocator(); len(locator) <= maxArtifactBlockLocatorBytes {
			result.BlockLocator = locator
		}
		// Results keep input order even when a locator is too long to return.
		if candidate.diagnostic != "" {
			result.Result = &leapmuxv1.DiscoveredArtifactRevision_Diagnostic{}
			diagnostics = append(diagnostics, discoveryDiagnostic{block: result, text: candidate.diagnostic})
		} else {
			meta, created, err := persistArtifactObservation(ctx, q, caller, originalMessageID, originalAgentID,
				workingDir, message, matches, batch.GetMessageSha256(), candidate, now)
			if err != nil {
				return nil, err
			}
			if created {
				createdFamilyIDs = append(createdFamilyIDs, meta.GetRevision().GetRef().GetArtifactId())
			}
			result.Result = &leapmuxv1.DiscoveredArtifactRevision_View{View: meta}
		}
		response.Blocks = append(response.Blocks, result)
	}
	if err := fitArtifactDiscoveryDiagnostics(response, diagnostics, svc.payloadBudget(sender)); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	svc.PrivateEvents.PublishArtifactRevisionsChanged(caller.UserID, "", createdFamilyIDs...)
	return response, nil
}

// fitArtifactDiscoveryDiagnostics reserves the encoded sizes of all revisions
// before sharing the remaining response bytes among invalid candidates.
func fitArtifactDiscoveryDiagnostics(response *leapmuxv1.DiscoverArtifactsResponse, diagnostics []discoveryDiagnostic, budget int64) error {
	remaining := budget - int64(proto.Size(response))
	if remaining < 0 {
		return &rpcStatusError{code: codes.ResourceExhausted, message: "discovery results exceed the channel budget"}
	}
	for i, diagnostic := range diagnostics {
		block := diagnostic.block
		message := strings.ToValidUTF8(diagnostic.text, "�")
		emptySize := proto.Size(block)
		extraSize := func(length int) int64 {
			// Both the diagnostic and its enclosing block use length prefixes.
			change := protowire.SizeBytes(length) - protowire.SizeBytes(0)
			return int64(protowire.SizeBytes(emptySize+change) - protowire.SizeBytes(emptySize))
		}
		share := remaining / int64(len(diagnostics)-i)
		length := sort.Search(len(message)+1, func(length int) bool { return extraSize(length) > share }) - 1
		for length < len(message) && !utf8.RuneStart(message[length]) {
			length--
		}
		block.Result = &leapmuxv1.DiscoveredArtifactRevision_Diagnostic{Diagnostic: message[:length]}
		remaining -= extraSize(length)
	}
	return nil
}

func artifactDiscoveryMessage(ctx context.Context, q *db.Queries, messageID string, fingerprint []byte) (db.Message, error) {
	message, err := q.GetArtifactDiscoveryMessage(ctx, messageID)
	if errors.Is(err, sql.ErrNoRows) {
		return db.Message{}, errArtifactAccess
	}
	if err != nil {
		return db.Message{}, err
	}
	if !bytes.Equal(storedArtifactFingerprint(message), fingerprint) {
		return db.Message{}, errArtifactAccess
	}
	return message, nil
}

func persistArtifactObservation(
	ctx context.Context, q *db.Queries, caller channel.Caller,
	originalMessageID, originalAgentID, workingDir string, message db.Message, matches []string,
	fingerprint []byte, candidate discoveryCandidate, now sqltime.SQLiteTime,
) (*leapmuxv1.ArtifactRevisionView, bool, error) {
	ownerID, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		return nil, false, errArtifactAccess
	}
	lookup := db.GetArtifactDiscoveryIdentityParams{OriginalMessageID: originalMessageID, BlockLocator: candidate.locator}
	identity, err := q.GetArtifactDiscoveryIdentity(ctx, lookup)
	var row db.GetArtifactRevisionMetadataRow
	created := false
	switch {
	case err == nil:
		row, err = q.GetArtifactRevisionMetadata(ctx, db.GetArtifactRevisionMetadataParams{OwnerUserID: ownerID, ID: identity.RevisionID})
		if err != nil {
			return nil, false, err
		}
		if row.Kind != candidate.input.GetKind() || row.UncompressedSize != int64(candidate.snapshot.UncompressedSize) {
			return nil, false, errors.New("discovery identity does not match its snapshot")
		}
	case errors.Is(err, sql.ErrNoRows):
		row, err = createArtifactObservation(ctx, q, caller.UserID, originalMessageID, originalAgentID, workingDir, candidate, now)
		if err != nil {
			return nil, false, err
		}
		created = true
	default:
		return nil, false, err
	}
	for _, messageID := range matches {
		if err := q.BindArtifactMessage(ctx, db.BindArtifactMessageParams{
			MessageID: messageID, BlockLocator: candidate.locator, RevisionID: row.ArtifactRevision.ID,
			ObservedMessageSha256: fingerprint,
		}); err != nil {
			return nil, false, err
		}
	}
	return artifactMessageView(row, isDirectArtifactCaller(caller), message.AgentID, message.ID, message.Seq), created, nil
}

func createArtifactObservation(
	ctx context.Context, q *db.Queries, owner userid.UserID, originalMessageID, originalAgentID, workingDir string,
	candidate discoveryCandidate, now sqltime.SQLiteTime,
) (db.GetArtifactRevisionMetadataRow, error) {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return db.GetArtifactRevisionMetadataRow{}, errArtifactAccess
	}
	familyID, revisionID, snapshotID := id.Generate(), id.Generate(), id.Generate()
	family := db.CreateArtifactFamilyParams{
		ID: familyID, OwnerUserID: ownerID, AuthorAgentID: originalAgentID,
		WorkingDir: workingDir, CreatedAt: now,
	}
	if err := q.CreateArtifactFamily(ctx, family); err != nil {
		return db.GetArtifactRevisionMetadataRow{}, err
	}
	if err := createArtifactSnapshot(ctx, q, snapshotID, candidate.input.GetKind(), candidate.document, candidate.snapshot); err != nil {
		return db.GetArtifactRevisionMetadataRow{}, err
	}
	if _, err := q.AppendArtifactRevision(ctx, db.AppendArtifactRevisionParams{
		ID: revisionID, ArtifactID: familyID, SnapshotID: snapshotID, Title: candidate.input.GetTitle(),
		AuthorAgentID: originalAgentID, WorkingDir: workingDir, CreatedAt: now,
	}); err != nil {
		return db.GetArtifactRevisionMetadataRow{}, err
	}
	if err := q.CreateArtifactDiscoveryIdentity(ctx, db.CreateArtifactDiscoveryIdentityParams{
		OriginalMessageID: originalMessageID, BlockLocator: candidate.locator, RevisionID: revisionID,
	}); err != nil {
		return db.GetArtifactRevisionMetadataRow{}, err
	}
	return q.GetArtifactRevisionMetadata(ctx, db.GetArtifactRevisionMetadataParams{OwnerUserID: ownerID, ID: revisionID})
}

func artifactMessageSource(messageID string) *leapmuxv1.ArtifactSource {
	return &leapmuxv1.ArtifactSource{Reference: &leapmuxv1.ArtifactSource_MessageId{MessageId: messageID}}
}

func createArtifactSnapshot(ctx context.Context, q *db.Queries, snapshotID string, kind leapmuxv1.ArtifactKind, doc artifact.Document, snapshot artifact.Snapshot) error {
	params := db.CreateArtifactSnapshotParams{
		ID: snapshotID, Kind: kind, SchemaVersion: artifact.SchemaVersion, MediaType: doc.MediaType, FileName: doc.FileName,
		Source: snapshot.Source, ContentCompression: snapshot.Compression,
		UncompressedSize:           int64(snapshot.UncompressedSize),
		MarkdownPreviewCompression: leapmuxv1.ContentCompression_CONTENT_COMPRESSION_NONE,
	}
	if preview := doc.MarkdownPreview; preview != nil {
		params.MarkdownPreview = preview.Source
		params.MarkdownPreviewCompression = preview.Compression
		params.MarkdownPreviewSize = int64(preview.UncompressedSize)
	}
	return q.CreateArtifactSnapshot(ctx, params)
}

const maxListMessageArtifactsBatch = 100

func (svc *Service) listMessageArtifacts(ctx context.Context, caller channel.Caller, req *leapmuxv1.ListMessageArtifactsRequest, sender channel.ResponseWriter) (*leapmuxv1.ListMessageArtifactsResponse, error) {
	ownerID, ok := userid.OwnerFilter(caller.UserID)
	if !ok || !isDirectArtifactCaller(caller) || !caller.UserID.MatchesUser(svc.RegisteredBy()) {
		return nil, errArtifactAccess
	}
	ids := deduplicateNonEmpty(req.GetMessageIds())
	if len(ids) > maxListMessageArtifactsBatch {
		return nil, artifactInvalid("too many message IDs in artifact lookup")
	}
	if len(ids) == 0 {
		return &leapmuxv1.ListMessageArtifactsResponse{}, nil
	}
	tx, err := svc.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)
	rows, err := q.ListSavedMessageArtifacts(ctx, db.ListSavedMessageArtifactsParams{
		OwnerUserID: ownerID,
		MessageIds:  ids,
	})
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	response := &leapmuxv1.ListMessageArtifactsResponse{}
	budget := svc.payloadBudget(sender)
	var used int64
	for _, row := range rows {
		if len(row.ObservedMessageSha256) > 0 && !bytes.Equal(row.ObservedMessageSha256, storedArtifactFingerprint(row.Message)) {
			continue
		}
		rawLocator, _, hasDigest := strings.Cut(row.BlockLocator, "@")
		if !hasDigest || !validArtifactLocator(row.Kind, rawLocator) {
			continue
		}
		meta := db.GetArtifactRevisionMetadataRow{
			ArtifactRevision:         row.ArtifactRevision,
			ArtifactFamily:           row.ArtifactFamily,
			Kind:                     row.Kind,
			SchemaVersion:            row.SchemaVersion,
			MediaType:                row.MediaType,
			FileName:                 row.FileName,
			UncompressedSize:         row.UncompressedSize,
			CaptureKind:              row.CaptureKind,
			BrowserTabID:             row.BrowserTabID,
			PageID:                   row.PageID,
			SanitizedUrl:             row.SanitizedUrl,
			PageTitle:                row.PageTitle,
			ViewportWidth:            row.ViewportWidth,
			ViewportHeight:           row.ViewportHeight,
			ElementLabel:             row.ElementLabel,
			CapturedAtUnixMs:         row.CapturedAtUnixMs,
			ImageWidth:               row.ImageWidth,
			ImageHeight:              row.ImageHeight,
			ComputerCaptureKind:      row.ComputerCaptureKind,
			ComputerTabID:            row.ComputerTabID,
			DisplayID:                row.DisplayID,
			AppName:                  row.AppName,
			WindowTitle:              row.WindowTitle,
			ComputerElementLabel:     row.ComputerElementLabel,
			ComputerCapturedAtUnixMs: row.ComputerCapturedAtUnixMs,
			ComputerImageWidth:       row.ComputerImageWidth,
			ComputerImageHeight:      row.ComputerImageHeight,
		}
		entry := &leapmuxv1.MessageArtifactEntry{
			MessageId:    row.MessageID,
			BlockLocator: rawLocator,
			View:         artifactMessageView(meta, isDirectArtifactCaller(caller), row.Message.AgentID, row.Message.ID, row.Message.Seq),
		}
		size := int64(protowire.SizeTag(1) + protowire.SizeBytes(proto.Size(entry)))
		// Reserve 2 bytes for the `truncated = true` bool field when budget is hit.
		if used+size+2 > budget {
			response.Truncated = true
			break
		}
		response.Entries = append(response.Entries, entry)
		used += size
	}
	return response, nil
}
