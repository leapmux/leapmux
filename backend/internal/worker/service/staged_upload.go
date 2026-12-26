package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"sync"
	"time"

	"github.com/coder/quartz"
	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

const (
	maxStagedUploads         = 4
	stagedUploadIdleTimeout  = 60 * time.Second
	stagedUploadInitialBytes = 1024 * 1024
)

// stagedUploadManager collects one large request from several smaller ones. It
// holds the bytes in memory, limits the number of uploads, and discards an upload
// that stops. Each kind of request has its own manager, so an upload of one kind
// can neither take the slots of another kind nor commit as it.
type stagedUploadManager struct {
	// label specifies the kind of upload in the error messages.
	label   string
	mu      sync.Mutex
	uploads map[string]*stagedTransfer
}

// stagedUploadPrincipal is the caller that owns an upload. A direct caller owns it
// through its channel, so the upload ends with the channel. A local-control caller
// has no channel. It owns the upload through the launch of its tab, and the idle
// timeout ends an upload that the caller abandons.
type stagedUploadPrincipal struct {
	owner    userid.UserID
	lifetime *channel.ChannelLifetime
	launch   artifactLaunch
	launchID string
}

func stagedUploadPrincipalOf(caller channel.Caller, launch artifactLaunch) stagedUploadPrincipal {
	return stagedUploadPrincipal{
		owner: caller.UserID, lifetime: caller.ChannelLifetime, launch: launch, launchID: caller.ControlLaunchID,
	}
}

type stagedTransfer struct {
	id        string
	principal stagedUploadPrincipal
	// subject is what the first request declared about the content, such as the
	// message of a discovery. The commit compares it with the content.
	subject          string
	digest           [sha256.Size]byte
	expectedSize     uint64
	data             []byte
	committing       bool
	progress         uint64
	timer            *quartz.Timer
	stopCancellation func() bool
}

func (m *stagedUploadManager) retireLocked(upload *stagedTransfer) {
	if m.uploads[upload.id] != upload {
		return
	}
	delete(m.uploads, upload.id)
	upload.stopStaging()
}

func (u *stagedTransfer) stopStaging() {
	if u.timer != nil {
		u.timer.Stop()
		u.timer = nil
	}
	if u.stopCancellation != nil {
		u.stopCancellation()
		u.stopCancellation = nil
	}
}

func (m *stagedUploadManager) refreshLocked(upload *stagedTransfer, clock quartz.Clock) {
	if upload.timer != nil {
		upload.timer.Stop()
	}
	upload.progress++
	progress := upload.progress
	upload.timer = clock.AfterFunc(stagedUploadIdleTimeout, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if !upload.committing && upload.progress == progress {
			m.retireLocked(upload)
		}
	})
}

// authorizedUploadLocked finds an upload that belongs to the caller. A zero ID, a
// blank launch, or a different channel finds none.
func (m *stagedUploadManager) authorizedUploadLocked(caller channel.Caller, launch artifactLaunch, uploadID string) *stagedTransfer {
	upload := m.uploads[uploadID]
	if upload == nil || !upload.principal.owner.MatchesUser(caller.UserID) ||
		upload.principal.lifetime != caller.ChannelLifetime {
		return nil
	}
	if lifetime := upload.principal.lifetime; lifetime != nil {
		if lifetime.Context().Err() != nil {
			return nil
		}
		return upload
	}
	if !launch.valid() || upload.principal.launch != launch ||
		caller.ControlLaunchID == "" || upload.principal.launchID != caller.ControlLaunchID {
		return nil
	}
	return upload
}

// start reserves a slot for size bytes with the given digest. The caller already
// authorized the principal and checked the size against its own limit.
func (m *stagedUploadManager) start(ctx context.Context, clock quartz.Clock, principal stagedUploadPrincipal, subject string, size uint64, digest []byte) (*stagedTransfer, error) {
	if len(digest) != sha256.Size {
		return nil, artifactInvalid(fmt.Sprintf("%s requires a SHA-256 digest", m.label))
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil || (principal.lifetime == nil && !principal.launch.valid()) {
		return nil, errArtifactAccess
	}
	if len(m.uploads) >= maxStagedUploads {
		return nil, &rpcStatusError{code: codes.ResourceExhausted, message: fmt.Sprintf("too many %s transfers", m.label)}
	}
	upload := &stagedTransfer{
		id: id.Generate(), principal: principal, subject: subject,
		digest: [sha256.Size]byte(digest), expectedSize: size,
		// The declared size reserves no memory until the data arrives.
		data: make([]byte, 0, min(size, stagedUploadInitialBytes)),
	}
	if principal.lifetime != nil {
		upload.stopCancellation = context.AfterFunc(principal.lifetime.Context(), func() {
			m.mu.Lock()
			defer m.mu.Unlock()
			if !upload.committing {
				m.retireLocked(upload)
			}
		})
	}
	if m.uploads == nil {
		m.uploads = make(map[string]*stagedTransfer)
	}
	m.uploads[upload.id] = upload
	m.refreshLocked(upload, clock)
	return upload, nil
}

// append adds one chunk and returns the number of bytes that the upload holds. A
// repeated chunk with the same bytes succeeds, so a caller can retry after a lost
// response.
func (m *stagedUploadManager) append(clock quartz.Clock, caller channel.Caller, launch artifactLaunch, uploadID string, offset uint64, data []byte, maxChunk int64) (uint64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	upload, err := m.openUploadLocked(caller, launch, uploadID)
	if err != nil {
		return 0, err
	}
	received := uint64(len(upload.data))
	if len(data) == 0 || int64(len(data)) > maxChunk || offset > received || uint64(len(data)) > upload.expectedSize-offset {
		return 0, artifactInvalid(fmt.Sprintf("invalid %s chunk length or offset", m.label))
	}
	end := offset + uint64(len(data))
	if offset == received {
		upload.data = append(upload.data, data...)
		m.refreshLocked(upload, clock)
	} else if end > received || !bytes.Equal(upload.data[offset:end], data) {
		return 0, artifactInvalid(fmt.Sprintf("%s chunk overlaps different data", m.label))
	}
	return uint64(len(upload.data)), nil
}

func (m *stagedUploadManager) cancel(caller channel.Caller, launch artifactLaunch, uploadID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	upload, err := m.openUploadLocked(caller, launch, uploadID)
	if err != nil {
		return err
	}
	m.retireLocked(upload)
	return nil
}

func (m *stagedUploadManager) openUploadLocked(caller channel.Caller, launch artifactLaunch, uploadID string) (*stagedTransfer, error) {
	upload := m.authorizedUploadLocked(caller, launch, uploadID)
	if upload == nil {
		return nil, errArtifactAccess
	}
	if upload.committing {
		return nil, artifactInvalid(m.label + " is already committing")
	}
	return upload, nil
}

// take hands the complete bytes to a commit. The commit owns them and keeps the
// slot until it calls finish, so neither the idle timeout nor the end of the
// channel can release the slot during the commit.
func (m *stagedUploadManager) take(caller channel.Caller, launch artifactLaunch, uploadID string) (data []byte, subject string, finish func(), err error) {
	m.mu.Lock()
	upload := m.authorizedUploadLocked(caller, launch, uploadID)
	if upload == nil {
		m.mu.Unlock()
		return nil, "", nil, errArtifactAccess
	}
	if upload.committing || uint64(len(upload.data)) != upload.expectedSize {
		m.mu.Unlock()
		return nil, "", nil, artifactInvalid(m.label + " transfer is incomplete or already committing")
	}
	upload.committing = true
	upload.stopStaging()
	data = upload.data
	upload.data = nil
	m.mu.Unlock()

	finish = func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.retireLocked(upload)
	}
	if sha256.Sum256(data) != upload.digest {
		finish()
		return nil, "", nil, m.mismatch()
	}
	return data, upload.subject, finish, nil
}

// mismatch refuses bytes that are not what the first request declared.
func (m *stagedUploadManager) mismatch() error {
	return artifactInvalid(m.label + " transfer does not match its source or digest")
}
