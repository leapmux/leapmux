package service

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

const (
	archiveCacheBytes   = 128 * 1024 * 1024
	archiveCacheEntries = 16
)

type artifactArchiveCache = byteCache[[]byte]

func newArtifactArchiveCache() *artifactArchiveCache {
	return newByteCache(archiveCacheBytes, archiveCacheEntries, func(archive []byte) int { return len(archive) })
}

// archiveEntry is one file or one empty directory of an archive.
type archiveEntry struct {
	name       string
	revisionID string
	snapshotID string
}

// archiveManifest lists the entries of a group archive in a fixed order. An entry
// path starts below the group, so the archive of a subgroup has no parent folders.
// Every directory reserves names for its direct files and subgroups in one
// case-folded namespace so a sanitized file name can never collide with a
// directory prefix and distinct subgroups never merge into one directory.
func archiveManifest(node *artifactGroupNode) []archiveEntry {
	var entries []archiveEntry
	var collect func(cur *artifactGroupNode, prefix string)
	collect = func(cur *artifactGroupNode, prefix string) {
		type childItem struct {
			sortKey  string
			rawName  string
			isGroup  bool
			group    *artifactGroupNode
			artifact db.ListArtifactFamiliesRow
		}
		items := make([]childItem, 0, len(cur.artifacts)+len(cur.groups))
		for _, row := range cur.artifacts {
			items = append(items, childItem{
				sortKey:  row.ArtifactFamily.GroupRelativePath,
				rawName:  baseName(row.ArtifactFamily.GroupRelativePath),
				artifact: row,
			})
		}
		for _, child := range cur.groups {
			items = append(items, childItem{
				sortKey: child.group.RelativePath + "/",
				rawName: baseName(child.group.RelativePath),
				isGroup: true,
				group:   child,
			})
		}
		slices.SortFunc(items, func(a, b childItem) int { return strings.Compare(a.sortKey, b.sortKey) })
		names := newArchiveNames()
		for _, item := range items {
			segment := names.reserveSegment(item.rawName, item.isGroup)
			entryPath := segment
			if prefix != "" {
				entryPath = prefix + "/" + segment
			}
			if item.isGroup {
				if len(item.group.groups) == 0 && len(item.group.artifacts) == 0 {
					entries = append(entries, archiveEntry{name: entryPath + "/"})
				} else {
					collect(item.group, entryPath)
				}
				continue
			}
			entries = append(entries, archiveEntry{
				name:       entryPath,
				revisionID: item.artifact.ArtifactRevision.ID,
				snapshotID: item.artifact.ArtifactRevision.SnapshotID,
			})
		}
	}
	collect(node, "")
	slices.SortFunc(entries, func(a, b archiveEntry) int { return strings.Compare(a.name, b.name) })
	return entries
}

// archiveEtag identifies the content of an archive. It covers the visibility of the
// caller, so an archive of the owner never answers a caller that must not see
// archived work.
func archiveEtag(entries []archiveEntry, direct bool) string {
	h := sha256.New()
	visibility := "active-only"
	if direct {
		visibility = "direct"
	}
	writeArtifactDigestPart(h, []byte(visibility))
	for _, entry := range entries {
		writeArtifactDigestPart(h, []byte(entry.name))
		writeArtifactDigestPart(h, []byte(entry.revisionID))
		writeArtifactDigestPart(h, []byte(entry.snapshotID))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (svc *Service) getArtifactGroupArchive(ctx context.Context, caller channel.Caller, req *leapmuxv1.GetArtifactGroupArchiveRequest, sender channel.ResponseWriter) (*leapmuxv1.GetArtifactGroupArchiveResponse, error) {
	launch := svc.artifactLaunch(caller)
	tx, err := svc.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)
	group, err := svc.authorizeArtifactGroupAddress(ctx, q, caller, req.GetAddress(), launch, false)
	if err != nil {
		return nil, err
	}
	direct := isDirectArtifactCaller(caller)
	node, err := loadArtifactGroupTree(ctx, q, caller.UserID, group, artifactGroupView{direct: direct})
	if err != nil {
		return nil, err
	}
	var total int64
	for _, row := range node.leaves() {
		total += row.UncompressedSize
	}
	if total > contracts.MaxArtifactGroupTotalBytes {
		return nil, artifactInvalid(fmt.Sprintf("an artifact group archive holds at most %d bytes", contracts.MaxArtifactGroupTotalBytes))
	}
	entries := archiveManifest(node)
	etag := archiveEtag(entries, direct)
	if expected := req.GetExpectedArchiveEtag(); expected != "" && expected != etag {
		return nil, &rpcStatusError{code: codes.Aborted, message: "the artifact group changed during the download"}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	// Build the archive after the transaction ends, because Deflate compression
	// and singleflight waits must hold no read transaction open. Each entry
	// reads its immutable content-addressed snapshot by ID.
	archive, err := svc.archiveCache.load(ctx, group.ID+"@"+etag, func() ([]byte, error) {
		return buildArtifactArchive(ctx, svc.Queries, entries)
	})
	if err != nil {
		return nil, err
	}
	return archiveChunk(archiveFileName(group.Title), etag, archive, req.GetOffset(), req.GetLimit(), svc.payloadBudget(sender))
}

func archiveChunk(fileName, etag string, archive []byte, offset uint64, limit uint32, budget int64) (*leapmuxv1.GetArtifactGroupArchiveResponse, error) {
	total := uint64(len(archive))
	if offset > total {
		return nil, artifactInvalid("archive read offset exceeds the archive length")
	}
	response := &leapmuxv1.GetArtifactGroupArchiveResponse{FileName: fileName, TotalSize: total, ArchiveEtag: etag}
	count, err := chunkLength(total-offset, limit, budget-int64(proto.Size(response)))
	if err != nil {
		return nil, err
	}
	response.Chunk = archive[offset : offset+count]
	return response, nil
}

// buildArtifactArchive writes a ZIP file whose bytes depend on the entries only. The
// pages of one download can come from two builds, so every header is fixed.
func buildArtifactArchive(ctx context.Context, q *db.Queries, entries []archiveEntry) ([]byte, error) {
	var out bytes.Buffer
	writer := zip.NewWriter(&out)
	for _, entry := range entries {
		header := &zip.FileHeader{Name: entry.name, Method: zip.Deflate, Modified: time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)}
		header.SetMode(0o644)
		if entry.revisionID == "" {
			header.Method = zip.Store
			header.SetMode(fs.ModeDir | 0o755)
		}
		file, err := writer.CreateHeader(header)
		if err != nil {
			return nil, err
		}
		if entry.revisionID == "" {
			continue
		}
		data, err := readArchiveEntry(ctx, q, entry)
		if err != nil {
			return nil, err
		}
		if _, err := file.Write(data); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func readArchiveEntry(ctx context.Context, q *db.Queries, entry archiveEntry) ([]byte, error) {
	row, err := q.GetArtifactSnapshotSource(ctx, entry.snapshotID)
	if err != nil {
		return nil, artifactNotFoundOrErr(err)
	}
	return artifact.DecodeSnapshot(artifact.Snapshot{
		Source: row.Source, Compression: row.ContentCompression, UncompressedSize: int(row.UncompressedSize),
	})
}

// archiveNames gives every child of one directory a name that is safe on each
// system and unique without regard to letter case.
type archiveNames struct {
	taken map[string]struct{}
}

func newArchiveNames() *archiveNames { return &archiveNames{taken: map[string]struct{}{}} }

func (n *archiveNames) reserveSegment(segment string, directory bool) string {
	safe := sanitizeArchiveSegment(segment)
	extension := path.Ext(safe)
	if directory || extension == safe {
		extension = ""
	}
	candidate := safe
	for number := 2; ; number++ {
		key := strings.ToLower(candidate)
		if _, exists := n.taken[key]; !exists {
			n.taken[key] = struct{}{}
			return candidate
		}
		candidate = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(safe, extension), number, extension)
	}
}

// sanitizeArchiveSegment replaces the characters that Windows refuses in a name, and
// a dot or a space at the end, which Windows removes.
func sanitizeArchiveSegment(segment string) string {
	safe := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || strings.ContainsRune(`<>:"|?*\/`, r) {
			return '_'
		}
		return r
	}, segment)
	if trimmed := strings.TrimRight(safe, " ."); trimmed != safe {
		safe = trimmed + "_"
	}
	if safe == "" {
		return "_"
	}
	return safe
}

func archiveFileName(title string) string {
	return sanitizeArchiveSegment(artifact.GroupSegmentFromName(title)) + ".zip"
}
