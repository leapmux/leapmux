package browser

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/util/atomicfile"
)

// A recording keeps the screencast frames of a session, each one that differs
// from the frame before it, under
// <DataDir>/browser/recordings/<tab_id>/<recording_id>/:
//   - frames.bin holds each frame as a big-endian 8-byte time in milliseconds,
//     a big-endian 4-byte length, and the JPEG bytes.
//   - index.bin holds the big-endian 8-byte offset of every frame in
//     frames.bin. The stop writes it; the start's load rebuilds it from
//     frames.bin when it is missing or does not match.
//   - meta.json holds who started the recording, the agent's tab, and the
//     start and the end times.
//
// One Worker-wide lock guards every recording and the quota's index of them.
// Each frame's append and its accounting run under it, and so does the one
// stop routine that every cause of a stop shares. No code waits under the lock
// for another recording's goroutine, so a user's frame can stop and evict an
// agent's recording in one step.

const (
	// defaultRecordingQuota is the room that the recordings of one Worker take
	// on disk together.
	defaultRecordingQuota int64 = 500_000_000

	recordingFramesFile = "frames.bin"
	recordingIndexFile  = "index.bin"
	recordingMetaFile   = "meta.json"

	// frameHeaderSize is a frame's 8-byte time and its 4-byte length.
	frameHeaderSize = 12
	// indexEntrySize is one frame's offset in index.bin.
	indexEntrySize = 8

	// defaultRecordingReadLimit and maxRecordingReadLimit are
	// ReadBrowserRecordingRequest.limit's default and maximum.
	defaultRecordingReadLimit = 30
	maxRecordingReadLimit     = 120
	// maxRecordingReadBytes stops a read before its response passes 8 MiB.
	maxRecordingReadBytes = 8 << 20
	// The starters that meta.json records.
	starterUser  = "user"
	starterAgent = "agent"
)

// The refusals and the status messages of recordings.
const (
	msgAlreadyRecording       = "this browser tab is recording already; stop it with `leapmux browser record stop`"
	msgNotRecording           = "this browser tab is not recording"
	msgUserStartedRecording   = "the user started this recording"
	msgRecordingQuota         = "The recording stopped: the recordings on this Worker take all of their %d MB. Close a browser tab that holds recordings to free room."
	msgRecordingEvicted       = "The recording stopped, and the Worker deleted it to make room for a recording that the user started."
	msgRecordingFrameTooLarge = "The recording stopped because a frame was too large to read."
	msgRecordingWriteFailed   = "The recording stopped: the Worker could not write it (%v)."
)

// recordingMeta is meta.json.
type recordingMeta struct {
	Starter     string `json:"starter"`
	AgentTabID  string `json:"agent_tab_id,omitempty"`
	StartUnixMs int64  `json:"start_unix_ms"`
	// EndUnixMs is 0 until the recording stops.
	EndUnixMs int64 `json:"end_unix_ms,omitempty"`
}

// recording is one recording of a tab, in progress or finished. Every field is
// guarded by the recorder's lock.
type recording struct {
	tabID, id, dir string
	byUser         bool
	agentTabID     string
	// start and end are Unix milliseconds; end is 0 while it runs.
	start, end int64
	// order breaks a tie between two recordings of one start time.
	order uint64
	// offsets holds the offset of each frame in frames.bin.
	offsets     []int64
	framesBytes int64 // The bytes of the complete frames that a read can access.
	// These sizes reflect the files, including bytes of any incomplete frame.
	framesFileBytes int64
	metaBytes       int64
	indexBytes      int64
	running         bool
	// A closed tab's remaining files still use quota after a failed cleanup.
	closedTab bool
	// readers counts the ReadBrowserRecording calls that read it; a read
	// recording is never evicted.
	readers int

	// The fields of a running recording: its open frames file, the hash of
	// its last frame, the session whose screencast feeds it, and the release
	// of its hold on that session.
	file     *os.File
	lastHash [sha256.Size]byte
	session  *Session
	release  func()
}

// size is what the recording takes on disk, its index included.
func (r *recording) size() int64 {
	return r.metaBytes + r.framesFileBytes + r.indexBytes
}

// quotaSize also includes the space the final index will need while recording.
func (r *recording) quotaSize() int64 {
	size := r.size()
	if r.running {
		size += int64(len(r.offsets)) * indexEntrySize
	}
	return size
}

func (r *recording) info() *leapmuxv1.BrowserRecording {
	return &leapmuxv1.BrowserRecording{
		RecordingId: r.id,
		StartUnixMs: r.start,
		EndUnixMs:   r.end,
		FrameCount:  int32(min(len(r.offsets), math.MaxInt32)),
		Bytes:       r.size(),
	}
}

func (r *recording) meta() recordingMeta {
	meta := recordingMeta{Starter: starterAgent, AgentTabID: r.agentTabID, StartUnixMs: r.start, EndUnixMs: r.end}
	if r.byUser {
		meta.Starter = starterUser
	}
	return meta
}

// recorder owns the recordings of one Worker and their quota.
type recorder struct {
	m       *Manager
	dataDir string
	quota   int64

	removeAll func(string) error

	mu         sync.Mutex
	total      int64
	recordings map[string]map[string]*recording
	nextOrder  uint64
}

func newRecorder(m *Manager, dataDir string) *recorder {
	return &recorder{m: m, dataDir: dataDir, quota: defaultRecordingQuota, removeAll: os.RemoveAll, recordings: map[string]map[string]*recording{}}
}

// waitReady waits for the manager's start to load the recordings on disk.
func (r *recorder) waitReady(ctx context.Context) error {
	select {
	case <-r.m.sweepDone:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *recorder) addLocked(rec *recording) {
	r.nextOrder++
	rec.order = r.nextOrder
	byID := r.recordings[rec.tabID]
	if byID == nil {
		byID = map[string]*recording{}
		r.recordings[rec.tabID] = byID
	}
	byID[rec.id] = rec
	r.total += rec.quotaSize()
}

func (r *recorder) removeLocked(rec *recording) {
	byID := r.recordings[rec.tabID]
	if byID[rec.id] != rec {
		return
	}
	delete(byID, rec.id)
	if len(byID) == 0 {
		delete(r.recordings, rec.tabID)
	}
	r.total -= rec.quotaSize()
}

// start begins a recording of s that actor started, and makes it the
// session's recording. It writes meta.json before the first frame, and holds
// the session so that the idle stop never ends the recording.
func (r *recorder) start(ctx context.Context, s *Session, actor Actor) error {
	if err := r.waitReady(ctx); err != nil {
		return err
	}
	if r.dataDir == "" {
		return &UnavailableError{Reason: "this Worker has no data directory to keep recordings in"}
	}
	tabDir, err := TabDir(r.dataDir, TabDirRecordings, s.tabID)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s.mu.Lock()
	closed, busy := s.closed, s.recording != nil
	s.mu.Unlock()
	switch {
	case closed:
		return errSessionClosed
	case busy:
		return &RefusedError{Message: msgAlreadyRecording}
	}
	id, dir, err := newRecordingDir(tabDir)
	if err != nil {
		return err
	}
	rec := &recording{tabID: s.tabID, id: id, dir: dir, byUser: actor.User, start: r.m.clock.Now().UnixMilli(), running: true}
	if !actor.User {
		rec.agentTabID = actor.AgentTabID
	}
	metaBytes, err := writeRecordingMeta(dir, rec.meta())
	if err != nil {
		_ = os.RemoveAll(dir)
		return err
	}
	file, err := os.OpenFile(filepath.Join(dir, recordingFramesFile), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) // #nosec G304 -- dir comes from TabDir and ChildDir
	if err != nil {
		_ = os.RemoveAll(dir)
		return fmt.Errorf("create the recording's frames file: %w", err)
	}
	rec.metaBytes, rec.file, rec.session = metaBytes, file, s
	r.addLocked(rec)
	rec.release = r.m.Hold(s.tabID)
	s.mu.Lock()
	s.recording = rec
	if s.recordingStatus != "" && s.statusMessage == s.recordingStatus {
		s.statusMessage = ""
	}
	s.recordingStatus = ""
	s.mu.Unlock()
	return nil
}

// newRecordingDir creates the directory of a new recording under tabDir,
// with a new id. It never takes the directory of an existing recording: an
// id whose directory exists is drawn again.
func newRecordingDir(tabDir string) (string, string, error) {
	if err := os.MkdirAll(tabDir, 0o700); err != nil {
		return "", "", fmt.Errorf("create the tab's recordings directory: %w", err)
	}
	for {
		id := randomID()
		dir, err := ChildDir(tabDir, id)
		if err != nil {
			return "", "", err
		}
		err = os.Mkdir(dir, 0o700)
		if err == nil {
			return id, dir, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", "", fmt.Errorf("create the recording's directory: %w", err)
		}
	}
}

// stop stops the session's recording for actor. An agent may not stop a
// recording that the user started.
func (r *recorder) stop(s *Session, actor Actor) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	// s.recording changes only under both locks, so this lock alone reads it.
	rec := s.recording
	switch {
	case rec == nil:
		return &RefusedError{Message: msgNotRecording}
	case !actor.User && rec.byUser:
		return &RefusedError{Message: msgUserStartedRecording}
	}
	r.stopLocked(rec, "")
	return nil
}

// stopLocked is the one stop routine of a recording, whatever the cause: a
// `record stop`, the tab's close, the Worker's shutdown, the quota, or a
// failed write. It closes the recording's files, marks it finished, writes its
// index and its end time, releases its hold, and lets the session end a
// screencast that ran only for it. A later frame of the recording is dropped.
// reason, when not empty, becomes the tab's status message.
func (r *recorder) stopLocked(rec *recording, reason string) {
	if !rec.running {
		return
	}
	before := rec.quotaSize()
	rec.running = false
	rec.end = r.m.clock.Now().UnixMilli()
	if err := rec.file.Close(); err != nil {
		slog.Warn("browser: close a recording's frames file", "dir", rec.dir, "error", err)
	}
	rec.file = nil
	if err := writeRecordingIndex(rec.dir, rec.offsets); err != nil {
		// The start's load rebuilds a missing index from frames.bin.
		slog.Warn("browser: write a recording's index", "dir", rec.dir, "error", err)
		rec.indexBytes = recordingFileSize(rec.dir, recordingIndexFile, rec.indexBytes)
	} else {
		rec.indexBytes = int64(len(rec.offsets)) * indexEntrySize
	}
	if n, err := writeRecordingMeta(rec.dir, rec.meta()); err != nil {
		slog.Warn("browser: write a recording's end time", "dir", rec.dir, "error", err)
	} else {
		rec.metaBytes = n
	}
	r.total += rec.quotaSize() - before
	if rec.release != nil {
		rec.release()
		rec.release = nil
	}
	s := rec.session
	rec.session = nil
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.recording == rec {
		s.recording = nil
	}
	if reason != "" {
		s.statusMessage = reason
		s.recordingStatus = reason
	}
	s.mu.Unlock()
	// The screencast and the subscribers are the session's: they run outside
	// the recorder's lock, which a frame of another session may wait for.
	go func() {
		s.changed()
		s.updateScreencast()
	}()
}

// append writes a frame of a running recording when its bytes differ from
// the frame before it, and makes room under the quota first. A frame of a
// recording that stopped is dropped.
func (r *recorder) append(rec *recording, jpeg []byte) {
	if len(jpeg) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !rec.running {
		return
	}
	at := r.m.clock.Now().UnixMilli()
	if recordingResponseOverhead+recordingFrameWireSize(len(rec.offsets), at, int64(len(jpeg))) > maxRecordingReadBytes {
		r.stopLocked(rec, msgRecordingFrameTooLarge)
		return
	}
	hash := sha256.Sum256(jpeg)
	if len(rec.offsets) > 0 && hash == rec.lastHash {
		return
	}
	need := int64(frameHeaderSize + len(jpeg) + indexEntrySize)
	if !r.makeRoomLocked(rec, need) {
		return
	}
	frame := make([]byte, frameHeaderSize+len(jpeg))
	binary.BigEndian.PutUint64(frame[0:8], uint64(at))
	binary.BigEndian.PutUint32(frame[8:12], uint32(len(jpeg)))
	copy(frame[frameHeaderSize:], jpeg)
	if _, err := rec.file.Write(frame); err != nil {
		// A frame that the disk took only in part would break the file.
		if truncateErr := rec.file.Truncate(rec.framesBytes); truncateErr != nil {
			slog.Warn("browser: remove a partial recording frame", "dir", rec.dir, "error", truncateErr)
			r.refreshDiskUsageLocked(rec)
		}
		r.stopLocked(rec, fmt.Sprintf(msgRecordingWriteFailed, err))
		return
	}
	rec.offsets = append(rec.offsets, rec.framesBytes)
	rec.framesBytes += int64(len(frame))
	rec.framesFileBytes = rec.framesBytes
	rec.lastHash = hash
	r.total += need
}

// makeRoomLocked makes room for need more bytes of rec under the quota, by
// the rule of Design → Trust and evidence, and reports whether the frame
// fits. When everything that the rule may free still cannot make room, only
// rec stops, and nothing is evicted.
func (r *recorder) makeRoomLocked(rec *recording, need int64) bool {
	if r.total+need <= r.quota {
		return true
	}
	candidates := r.evictionOrderLocked(rec)
	var freeable int64
	for _, c := range candidates {
		freeable += c.quotaSize()
	}
	if r.total-freeable+need > r.quota {
		r.stopLocked(rec, fmt.Sprintf(msgRecordingQuota, r.quota/1_000_000))
		return false
	}
	for _, c := range candidates {
		if r.total+need <= r.quota {
			break
		}
		r.evictLocked(c)
	}
	if r.total+need > r.quota {
		// A removal failed; the frame still does not fit.
		r.stopLocked(rec, fmt.Sprintf(msgRecordingQuota, r.quota/1_000_000))
		return false
	}
	return true
}

// evictionOrderLocked lists the recordings that a frame of rec may evict, in
// the order of eviction. An agent's recording may evict only the agents'
// finished recordings, oldest first, so it never costs a user's. A user's
// recording evicts the agents' finished recordings, oldest first, then the
// agents' recordings in progress, largest first, then the users' finished
// recordings, oldest first. No list holds rec itself, a recording that a read
// holds, or a user's recording in progress.
func (r *recorder) evictionOrderLocked(rec *recording) []*recording {
	var agentsFinished, agentsRunning, usersFinished []*recording
	for _, byID := range r.recordings {
		for _, c := range byID {
			if c == rec || c.readers > 0 {
				continue
			}
			switch {
			case !c.byUser && !c.running:
				agentsFinished = append(agentsFinished, c)
			case !c.byUser:
				agentsRunning = append(agentsRunning, c)
			case !c.running:
				usersFinished = append(usersFinished, c)
			}
		}
	}
	oldestFirst := func(list []*recording) {
		sort.Slice(list, func(i, j int) bool {
			if list[i].start != list[j].start {
				return list[i].start < list[j].start
			}
			return list[i].order < list[j].order
		})
	}
	oldestFirst(agentsFinished)
	oldestFirst(usersFinished)
	sort.Slice(agentsRunning, func(i, j int) bool {
		if a, b := agentsRunning[i].quotaSize(), agentsRunning[j].quotaSize(); a != b {
			return a > b
		}
		return agentsRunning[i].order < agentsRunning[j].order
	})
	if !rec.byUser {
		return agentsFinished
	}
	out := make([]*recording, 0, len(agentsFinished)+len(agentsRunning)+len(usersFinished))
	out = append(out, agentsFinished...)
	out = append(out, agentsRunning...)
	return append(out, usersFinished...)
}

// evictLocked stops a recording when it runs, then deletes it. A recording
// whose files the Worker cannot remove stays in the index, so the index keeps
// matching the disk.
func (r *recorder) evictLocked(rec *recording) {
	r.stopLocked(rec, msgRecordingEvicted)
	if err := r.removeAll(rec.dir); err != nil {
		slog.Warn("browser: delete a recording to make room", "dir", rec.dir, "error", err)
		r.refreshDiskUsageLocked(rec)
		return
	}
	r.removeLocked(rec)
}

// stopSession ends capture before the browser session releases its resources.
func (r *recorder) stopSession(s *Session) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s.recording != nil {
		r.stopLocked(s.recording, "")
	}
}

// forgetTab stops a closed tab's recording and deletes every recording of
// the tab, whether or not a session was registered for it.
func (r *recorder) forgetTab(tabID string) {
	<-r.m.sweepDone
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rec := range r.recordings[tabID] {
		r.stopLocked(rec, "")
		rec.closedTab = true
	}
	if r.dataDir == "" {
		return
	}
	dir, err := TabDir(r.dataDir, TabDirRecordings, tabID)
	if err != nil {
		return
	}
	if err := r.removeAll(dir); err != nil {
		// The next start's sweep removes what remains: the tab has no row.
		slog.Warn("browser: delete a closed tab's recordings", "dir", dir, "error", err)
		for _, rec := range r.recordings[tabID] {
			if _, err := os.Lstat(rec.dir); errors.Is(err, os.ErrNotExist) {
				r.removeLocked(rec)
			} else {
				r.refreshDiskUsageLocked(rec)
			}
		}
		return
	}
	for _, rec := range r.recordings[tabID] {
		r.removeLocked(rec)
	}
}

// refreshDiskUsageLocked accounts for files that a failed operation may have
// written in part or only partly removed. Keep the last size of a file the
// Worker cannot stat, so a permission error cannot release its quota.
func (r *recorder) refreshDiskUsageLocked(rec *recording) {
	before := rec.quotaSize()
	rec.framesFileBytes = recordingFileSize(rec.dir, recordingFramesFile, rec.framesFileBytes)
	rec.metaBytes = recordingFileSize(rec.dir, recordingMetaFile, rec.metaBytes)
	rec.indexBytes = recordingFileSize(rec.dir, recordingIndexFile, rec.indexBytes)
	r.total += rec.quotaSize() - before
}

func recordingFileSize(dir, name string, previous int64) int64 {
	info, err := os.Lstat(filepath.Join(dir, name))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return 0
	case err != nil:
		return previous
	case !info.Mode().IsRegular():
		return 0
	default:
		return info.Size()
	}
}

// stopAll stops every recording in progress, for the Worker's shutdown.
func (r *recorder) stopAll() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, byID := range r.recordings {
		for _, rec := range byID {
			r.stopLocked(rec, "")
		}
	}
}

// list returns a tab's recordings, oldest first.
func (r *recorder) list(ctx context.Context, tabID string) ([]*leapmuxv1.BrowserRecording, error) {
	if err := r.waitReady(ctx); err != nil {
		return nil, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	recs := make([]*recording, 0, len(r.recordings[tabID]))
	for _, rec := range r.recordings[tabID] {
		if !rec.closedTab {
			recs = append(recs, rec)
		}
	}
	sort.Slice(recs, func(i, j int) bool {
		if recs[i].start != recs[j].start {
			return recs[i].start < recs[j].start
		}
		return recs[i].order < recs[j].order
	})
	out := make([]*leapmuxv1.BrowserRecording, 0, len(recs))
	for _, rec := range recs {
		out = append(out, rec.info())
	}
	return out, nil
}

// recordingRead is what a read takes from a recording under the lock: the
// offsets that it reads, and how far frames.bin is valid.
type recordingRead struct {
	rec         *recording
	path        string
	offsets     []int64
	framesBytes int64
	frameCount  int
}

// acquireRead registers a read of a tab's recording, so that no eviction
// removes it while the read runs, and takes the offsets of the frames from
// from on, at most limit of them. The recording is looked up only among the
// tab's own.
func (r *recorder) acquireRead(tabID, id string, from, limit int) (*recordingRead, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec := r.recordings[tabID][id]
	if rec == nil || rec.closedTab {
		return nil, &NotFoundError{Message: fmt.Sprintf("this browser tab has no recording %s; list them with `leapmux browser record list`", id)}
	}
	rec.readers++
	read := &recordingRead{rec: rec, path: filepath.Join(rec.dir, recordingFramesFile), framesBytes: rec.framesBytes, frameCount: len(rec.offsets)}
	if from < len(rec.offsets) {
		end := min(len(rec.offsets), from+limit)
		read.offsets = append([]int64(nil), rec.offsets[from:end]...)
	}
	return read, nil
}

func (r *recorder) releaseRead(read *recordingRead) {
	r.mu.Lock()
	read.rec.readers--
	r.mu.Unlock()
}

// read returns up to limit frames of a tab's recording and stops before
// the serialized response passes 8 MiB.
func (r *recorder) read(ctx context.Context, tabID string, req *leapmuxv1.ReadBrowserRecordingRequest) (*leapmuxv1.ReadBrowserRecordingResponse, error) {
	id := req.GetRecordingId()
	if !tabcreation.ValidTabID(id) {
		return nil, &ArgumentError{Message: fmt.Sprintf("%q is not a recording id", id)}
	}
	if req.GetFromIndex() < 0 {
		return nil, &ArgumentError{Message: "from_index must not be negative"}
	}
	limit, err := limitOf(req.GetLimit(), defaultRecordingReadLimit, maxRecordingReadLimit, "the frame limit")
	if err != nil {
		return nil, err
	}
	if err := r.waitReady(ctx); err != nil {
		return nil, err
	}
	from := int(req.GetFromIndex())
	read, err := r.acquireRead(tabID, id, from, limit)
	if err != nil {
		return nil, err
	}
	defer r.releaseRead(read)
	out := &leapmuxv1.ReadBrowserRecordingResponse{}
	if len(read.offsets) > 0 {
		if err := read.frames(out, from); err != nil {
			return nil, err
		}
	}
	next := from + len(out.Frames)
	out.End = next >= read.frameCount
	out.NextIndex = int32(min(next, math.MaxInt32))
	return out, nil
}

// frames reads the frames of read into out, from index from on.
func (read *recordingRead) frames(out *leapmuxv1.ReadBrowserRecordingResponse, from int) error {
	f, err := os.Open(read.path)
	if err != nil {
		return fmt.Errorf("open the recording: %w", err)
	}
	defer func() { _ = f.Close() }()
	size := recordingResponseOverhead
	var header [frameHeaderSize]byte
	for i, offset := range read.offsets {
		if _, err := f.ReadAt(header[:], offset); err != nil {
			return fmt.Errorf("read frame %d of the recording: %w", from+i, err)
		}
		at := int64(binary.BigEndian.Uint64(header[0:8]))
		length := int64(binary.BigEndian.Uint32(header[8:12]))
		if offset+frameHeaderSize+length > read.framesBytes {
			return fmt.Errorf("frame %d of the recording is damaged", from+i)
		}
		index := from + i
		frameSize := recordingFrameWireSize(index, at, length)
		if recordingResponseOverhead+frameSize > maxRecordingReadBytes {
			if len(out.Frames) > 0 {
				break
			}
			return fmt.Errorf("frame %d of the recording is too large to read", index)
		}
		if size+frameSize > maxRecordingReadBytes {
			break
		}
		jpeg := make([]byte, length)
		if _, err := f.ReadAt(jpeg, offset+frameHeaderSize); err != nil {
			return fmt.Errorf("read frame %d of the recording: %w", from+i, err)
		}
		out.Frames = append(out.Frames, &leapmuxv1.BrowserRecordedFrame{Index: int32(index), TimeUnixMs: at, Jpeg: jpeg})
		size += frameSize
	}
	return nil
}

// Reserve enough bytes for end and next_index at any position in the recording.
var recordingResponseOverhead = proto.Size(&leapmuxv1.ReadBrowserRecordingResponse{End: true, NextIndex: math.MaxInt32})

func recordingFrameWireSize(index int, at, jpegBytes int64) int {
	if jpegBytes > maxRecordingReadBytes {
		return maxRecordingReadBytes + 1
	}
	size := proto.Size(&leapmuxv1.BrowserRecordedFrame{Index: int32(index), TimeUnixMs: at})
	if jpegBytes > 0 {
		size += protowire.SizeTag(3) + protowire.SizeBytes(int(jpegBytes)) // BrowserRecordedFrame.jpeg
	}
	return protowire.SizeTag(1) + protowire.SizeBytes(size) // ReadBrowserRecordingResponse.frames
}

// ---- The start's load --------------------------------------------------------

// load adds every recording on disk to the quota's index, after the start's
// sweep: its size from its files, and its starter from meta.json. A recording
// whose meta.json cannot be read counts as a user's, so a lost starter never
// exposes a user's recording to an agent's frame.
func (r *recorder) load() {
	if r.dataDir == "" {
		return
	}
	root := filepath.Join(r.dataDir, "browser", string(TabDirRecordings))
	tabs, err := os.ReadDir(root)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("browser: list the recordings", "dir", root, "error", err)
		}
		return
	}
	var loaded []*recording
	for _, tab := range tabs {
		if !tab.IsDir() || !tabcreation.ValidTabID(tab.Name()) {
			continue
		}
		tabDir := filepath.Join(root, tab.Name())
		ids, err := os.ReadDir(tabDir)
		if err != nil {
			slog.Warn("browser: list a tab's recordings", "dir", tabDir, "error", err)
			continue
		}
		for _, id := range ids {
			if !id.IsDir() || !tabcreation.ValidTabID(id.Name()) {
				continue
			}
			rec, err := loadRecording(filepath.Join(tabDir, id.Name()), tab.Name(), id.Name())
			if err != nil {
				slog.Warn("browser: load a recording", "dir", filepath.Join(tabDir, id.Name()), "error", err)
				continue
			}
			loaded = append(loaded, rec)
		}
	}
	sort.Slice(loaded, func(i, j int) bool {
		if loaded[i].start != loaded[j].start {
			return loaded[i].start < loaded[j].start
		}
		return loaded[i].dir < loaded[j].dir
	})
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, rec := range loaded {
		r.addLocked(rec)
	}
}

// loadRecording reads a finished recording's directory. A missing or
// damaged index is rebuilt from frames.bin, whose torn last frame, the trace
// of a crash, is cut off.
func loadRecording(dir, tabID, id string) (*recording, error) {
	rec := &recording{tabID: tabID, id: id, dir: dir, byUser: true}
	meta, metaBytes, err := readRecordingMeta(dir)
	rec.metaBytes = metaBytes
	if err == nil {
		rec.byUser = meta.Starter != starterAgent
		if !rec.byUser {
			rec.agentTabID = meta.AgentTabID
		}
		rec.start, rec.end = meta.StartUnixMs, meta.EndUnixMs
	} else {
		rec.metaBytes = recordingFileSize(dir, recordingMetaFile, metaBytes)
		slog.Warn("browser: a recording's meta.json cannot be read; it counts as the user's", "dir", dir, "error", err)
		if info, statErr := os.Stat(dir); statErr == nil {
			rec.start = info.ModTime().UnixMilli()
		}
	}
	framesPath := filepath.Join(dir, recordingFramesFile)
	f, err := os.OpenFile(framesPath, os.O_RDWR, 0) // #nosec G304 -- dir comes from the recordings directory and passes ValidTabID
	if errors.Is(err, os.ErrNotExist) {
		if rec.end == 0 {
			rec.end = rec.start
		}
		return rec, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	offsets, valid, lastTime, ok := readRecordingIndex(dir, f, info.Size())
	if !ok {
		offsets, valid, lastTime, err = scanFrames(f, info.Size())
		if err != nil {
			return nil, err
		}
		if valid < info.Size() {
			if err := f.Truncate(valid); err != nil {
				return nil, fmt.Errorf("cut the torn last frame: %w", err)
			}
		}
		if err := writeRecordingIndex(dir, offsets); err != nil {
			slog.Warn("browser: rewrite a recording's index", "dir", dir, "error", err)
		}
	}
	rec.offsets, rec.framesBytes, rec.framesFileBytes = offsets, valid, valid
	rec.indexBytes = recordingFileSize(dir, recordingIndexFile, 0)
	if rec.end == 0 {
		rec.end = max(lastTime, rec.start)
	}
	return rec, nil
}

// readRecordingIndex reads index.bin and checks it against frames.bin: the
// offsets start at 0 and rise, and the last frame ends where the file ends.
// ok is false for a missing or damaged index.
func readRecordingIndex(dir string, frames io.ReaderAt, size int64) (offsets []int64, valid, lastTime int64, ok bool) {
	raw, err := os.ReadFile(filepath.Join(dir, recordingIndexFile)) // #nosec G304 -- dir comes from the recordings directory
	if err != nil || len(raw)%indexEntrySize != 0 {
		return nil, 0, 0, false
	}
	offsets = make([]int64, 0, len(raw)/indexEntrySize)
	for i := 0; i < len(raw); i += indexEntrySize {
		offset := int64(binary.BigEndian.Uint64(raw[i : i+indexEntrySize]))
		if offset < 0 || (len(offsets) == 0 && offset != 0) || (len(offsets) > 0 && offset <= offsets[len(offsets)-1]) {
			return nil, 0, 0, false
		}
		offsets = append(offsets, offset)
	}
	if len(offsets) == 0 {
		return offsets, 0, 0, size == 0
	}
	at, length, err := readFrameHeader(frames, offsets[len(offsets)-1])
	if err != nil || offsets[len(offsets)-1]+frameHeaderSize+length != size {
		return nil, 0, 0, false
	}
	return offsets, size, at, true
}

// scanFrames walks frames.bin from its start, and returns the offset of
// each whole frame, where the whole frames end, and the time of the last one.
func scanFrames(frames io.ReaderAt, size int64) (offsets []int64, valid, lastTime int64, err error) {
	for valid+frameHeaderSize <= size {
		at, length, err := readFrameHeader(frames, valid)
		if err != nil {
			return nil, 0, 0, err
		}
		if valid+frameHeaderSize+length > size {
			break
		}
		offsets = append(offsets, valid)
		valid += frameHeaderSize + length
		lastTime = at
	}
	return offsets, valid, lastTime, nil
}

func readFrameHeader(frames io.ReaderAt, offset int64) (at, length int64, err error) {
	var header [frameHeaderSize]byte
	if _, err := frames.ReadAt(header[:], offset); err != nil {
		return 0, 0, err
	}
	return int64(binary.BigEndian.Uint64(header[0:8])), int64(binary.BigEndian.Uint32(header[8:12])), nil
}

func writeRecordingIndex(dir string, offsets []int64) error {
	raw := make([]byte, len(offsets)*indexEntrySize)
	for i, offset := range offsets {
		binary.BigEndian.PutUint64(raw[i*indexEntrySize:], uint64(offset))
	}
	return atomicfile.WriteFile(filepath.Join(dir, recordingIndexFile), raw, 0o600)
}

// writeRecordingMeta writes meta.json and returns its size.
func writeRecordingMeta(dir string, meta recordingMeta) (int64, error) {
	raw, err := json.Marshal(meta)
	if err != nil {
		return 0, err
	}
	if err := atomicfile.WriteFile(filepath.Join(dir, recordingMetaFile), raw, 0o600); err != nil {
		return 0, fmt.Errorf("write the recording's meta.json: %w", err)
	}
	return int64(len(raw)), nil
}

// readRecordingMeta reads meta.json, and its size even when it does not
// parse, since a damaged file still takes room.
func readRecordingMeta(dir string) (recordingMeta, int64, error) {
	raw, err := os.ReadFile(filepath.Join(dir, recordingMetaFile)) // #nosec G304 -- dir comes from the recordings directory
	if err != nil {
		return recordingMeta{}, 0, err
	}
	var meta recordingMeta
	if err := json.Unmarshal(raw, &meta); err != nil {
		return recordingMeta{}, int64(len(raw)), err
	}
	switch meta.Starter {
	case starterUser, starterAgent:
	default:
		return recordingMeta{}, int64(len(raw)), fmt.Errorf("unknown starter %q", meta.Starter)
	}
	return meta, int64(len(raw)), nil
}

// ---- The session's side --------------------------------------------------------

// record runs the `record` action: start or stop the session's recording. It
// is exempt from the controller rule (controllerExempt): a user may record an
// agent's work, and an agent may record its own.
func (s *Session) record(ctx context.Context, actor Actor, a *leapmuxv1.BrowserRecordAction) (*leapmuxv1.ActOnBrowserResponse, error) {
	switch a.GetOperation() {
	case leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_START:
		// The frames come from the screencast of an open page.
		if err := s.EnsureOpen(ctx); err != nil {
			return nil, err
		}
		if err := s.m.recorder.start(ctx, s, actor); err != nil {
			return nil, err
		}
		s.changed()
		s.updateScreencast()
	case leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_STOP:
		if err := s.m.recorder.stop(s, actor); err != nil {
			return nil, err
		}
	default:
		return nil, &ArgumentError{Message: "the record operation is missing: start or stop"}
	}
	return &leapmuxv1.ActOnBrowserResponse{Target: s.activeTargetInfo(), Effects: &leapmuxv1.BrowserEffects{}}, nil
}

// activeTargetInfo is the tab and its active page, for an action that needs
// no page; a session with no page gives the tab alone.
func (s *Session) activeTargetInfo() *leapmuxv1.BrowserTargetInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	info := &leapmuxv1.BrowserTargetInfo{TabId: s.tabID, PageId: s.active}
	if p := s.pages[s.active]; p != nil {
		info.Url, info.Title = p.url, p.title
	}
	return info
}

// UserIsRecording reports whether a recording that the user started runs in
// the session: an agent may not close the tab meanwhile.
func (s *Session) UserIsRecording() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	// The recorder writes rec.byUser before it publishes rec under this lock,
	// and never changes it after.
	return s.recording != nil && s.recording.byUser
}

// Recordings lists the session's recordings, oldest first.
func (s *Session) Recordings(ctx context.Context) (*leapmuxv1.BrowserRecordingsResult, error) {
	recordings, err := s.m.recorder.list(ctx, s.tabID)
	if err != nil {
		return nil, err
	}
	return &leapmuxv1.BrowserRecordingsResult{Recordings: recordings}, nil
}

// ReadRecording reads frames of one of the session's recordings. It looks the
// recording up only among the tab's own.
func (s *Session) ReadRecording(ctx context.Context, req *leapmuxv1.ReadBrowserRecordingRequest) (*leapmuxv1.ReadBrowserRecordingResponse, error) {
	return s.m.recorder.read(ctx, s.tabID, req)
}
