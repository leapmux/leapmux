package service

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/computer"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"google.golang.org/protobuf/proto"
)

type stagedBrowserDoc struct {
	docID     string
	mediaType string
	data      []byte
}

func randomOfflineDocID() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate offline document id: %w", err)
	}
	return "d" + hex.EncodeToString(raw[:]), nil
}

func (svc *Service) resolveOfflineBrowserDocument(ctx context.Context, caller channel.Caller, doc *leapmuxv1.BrowserArtifactDocument) (*stagedBrowserDoc, string, error) {
	if doc == nil {
		return nil, "", nil
	}
	if svc.DataDir == "" {
		return nil, "", browserRefusal(codes.Unavailable, "this Worker has no data directory to stage offline documents")
	}
	inlineMediaType, err := validateOfflineBrowserDocument(doc)
	if err != nil {
		return nil, "", err
	}
	var (
		data      []byte
		mediaType = inlineMediaType
		title     = doc.GetTitle()
	)
	switch src := doc.GetSource().(type) {
	case *leapmuxv1.BrowserArtifactDocument_Address:
		decoded, rev, err := svc.readDirectUserArtifactBytes(
			ctx, caller, src.Address, contracts.MaxArtifactSourceBytes,
			func(snap db.ArtifactSnapshot) error {
				switch snap.Kind {
				case leapmuxv1.ArtifactKind_ARTIFACT_KIND_HTML:
					mediaType = "text/html; charset=utf-8"
					return nil
				case leapmuxv1.ArtifactKind_ARTIFACT_KIND_SVG:
					mediaType = "image/svg+xml"
					return nil
				default:
					return browserRefusal(codes.InvalidArgument, "only HTML and SVG artifacts can open in an offline browser tab")
				}
			},
		)
		if err != nil {
			return nil, "", err
		}
		data = decoded
		if title == "" {
			title = rev.GetTitle()
		}
	case *leapmuxv1.BrowserArtifactDocument_Inline:
		data = src.Inline.GetContent()
	}

	docID, err := randomOfflineDocID()
	if err != nil {
		return nil, "", err
	}
	return &stagedBrowserDoc{
		docID:     docID,
		mediaType: mediaType,
		data:      data,
	}, title, nil
}

// handleRegisterTabPayload is the RPC entry of RegisterTabPayload. It checks
// the request and the caller, stamps the owner of a BROWSER or COMPUTER
// payload, and hands the rest to registerTabPayloadCreation.
//
// Recovery after a restart calls registerTabPayloadCreation, never this
// entry: the stored request already holds the owner, and a recovered caller
// carries no SourceTabID, so the checks that depend on the transport would
// refuse a creation that they already admitted.
func (svc *Service) handleRegisterTabPayload(ctx context.Context, caller channel.Caller, r *leapmuxv1.RegisterTabPayloadRequest, sender channel.ResponseWriter) {
	kind, err := tabPayloadType(r.GetPayload())
	if err != nil {
		sendInvalidArgument(sender, err.Error())
		return
	}
	if !callerReadsTabType(caller, kind) ||
		tabcreation.IsArtifactViewerTabType(kind) && !canWriteArtifactViewer(caller) {
		sendPermissionDenied(sender, "scope required for this tab kind")
		return
	}
	if r.GetCheckoutPinId() != "" && kind != leapmuxv1.TabType_TAB_TYPE_BROWSER {
		sendInvalidArgument(sender, "only a Browser payload accepts a checkout pin")
		return
	}
	if kind == leapmuxv1.TabType_TAB_TYPE_PREVIOUS_ATTEMPT && r.GetPayload().GetPreviousAttempt().GetAgentId() == r.GetCreation().GetTabId() {
		sendInvalidArgument(sender, "the viewer needs its own tab ID")
		return
	}
	if kind == leapmuxv1.TabType_TAB_TYPE_BROWSER {
		if err := svc.authorizeBrowserPayload(caller, r.GetPayload()); err != nil {
			sendBrowserError(sender, err)
			return
		}
		r = withBrowserOwner(caller, r)
	}
	if kind == leapmuxv1.TabType_TAB_TYPE_COMPUTER {
		if err := svc.authorizeComputerPayload(caller, r.GetPayload()); err != nil {
			sendComputerError(sender, err)
			return
		}
		r = svc.withComputerOwner(caller, r)
	}
	svc.registerTabPayloadCreation(ctx, caller, r, kind, sender)
}

// sendPayloadCreationError maps tab payload preparation and persistence errors
// to RPC status codes, keeping ErrInvalidTabPayload as InvalidArgument, a Computer
// refusal with its reason, and delegating artifact and browser errors to
// sendArtifactOrBrowserError.
func sendPayloadCreationError(sender channel.ResponseWriter, err error) {
	if errors.Is(err, errAutomationGone) || errors.Is(err, errAttemptUnavailable) {
		sendNotFoundError(sender, err.Error())
		return
	}
	if errors.Is(err, ErrInvalidTabPayload) {
		sendInvalidArgument(sender, err.Error())
		return
	}
	if refusal, ok := errors.AsType[*computer.DomainError](err); ok {
		sendComputerError(sender, refusal)
		return
	}
	sendArtifactOrBrowserError(sender, err, rpcErrorFallback{
		canceled: "tab payload registration cancelled",
		timedOut: "tab payload registration timed out",
		internal: "failed to register tab payload",
	})
}

// registerTabPayloadCreation runs a payload tab's creation from an admitted
// request: the RPC entry's, or the stored one that recovery resumes.
func (svc *Service) registerTabPayloadCreation(ctx context.Context, caller channel.Caller, r *leapmuxv1.RegisterTabPayloadRequest, kind leapmuxv1.TabType, sender channel.ResponseWriter) {
	svc.coordinateCreation(ctx, caller, r, r.GetCreation(), kind, sender, func(op *creationOperation, writer channel.ResponseWriter) { svc.preparePayloadCreation(op, writer) })
}
func (svc *Service) preparePayloadCreation(op *creationOperation, sender channel.ResponseWriter) {
	if op.record == nil {
		request := op.request.(*leapmuxv1.RegisterTabPayloadRequest)
		stored := proto.CloneOf(request.GetPayload())
		pin, err := svc.verifyCheckoutPin(op.coordinator.ctx, op.caller.UserID, request.GetCheckoutPinId(), stored.WorkingDir)
		if err != nil {
			sendCreationRefused(sender, err.Error())
			return
		}
		var stagedDoc *stagedBrowserDoc
		if payload := stored.GetBrowser(); payload != nil {
			if svc.refuseBrowsersDisabled(sender) {
				return
			}
			if doc := payload.GetInitialDocument(); doc != nil {
				if err := svc.Browsers.WaitReady(op.coordinator.ctx); err != nil {
					sendBrowserError(sender, err)
					return
				}
				resolvedDoc, docTitle, err := svc.resolveOfflineBrowserDocument(op.coordinator.ctx, op.caller, doc)
				if err != nil {
					sendPayloadCreationError(sender, err)
					return
				}
				stagedDoc = resolvedDoc
				payload.Url = browser.DocumentURL(stagedDoc.docID)
				payload.Offline = true
				payload.InitialDocument = nil
				if payload.Title == "" && docTitle != "" {
					payload.Title = docTitle
				}
			}
			payload.Revision = 1
		}
		if payload := stored.GetComputer(); payload != nil {
			if err := svc.checkComputerCreation(op.coordinator.ctx, payload); err != nil {
				sendComputerError(sender, err)
				return
			}
		}
		if pin != nil {
			// A trailing space can identify a different directory. The ordinary
			// payload resolver trims spaces when it supplies a default.
			stored.WorkingDir = pin.Path
		} else {
			stored.WorkingDir, err = resolveTabPayloadWorkingDir(stored)
			if err != nil {
				sendInvalidArgument(sender, err.Error())
				return
			}
		}
		if !tabcreation.TabTypeParticipatesInGit(op.publication.GetTabType()) {
			err = svc.persistPayloadCreation(op, stored, stagedDoc)
		} else {
			var release func()
			release, err = svc.worktreeLifecycle.admit(stored.WorkingDir, tabPayloadLinkDir(stored))
			if err != nil {
				sendCreationRefused(sender, err.Error())
				return
			}
			if err := pin.verify(op.coordinator.ctx); err != nil {
				release()
				sendCreationRefused(sender, err.Error())
				return
			}
			err = svc.persistPayloadCreation(op, stored, stagedDoc)
			release()
		}
		if err != nil {
			sendPayloadCreationError(sender, err)
			return
		}
		if svc.afterPayloadPersistenceFn != nil {
			svc.afterPayloadPersistenceFn(op.coordinator.ctx)
		}
	}
	publication, err := op.publish()
	if err != nil {
		sendCreationError(sender, err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.RegisterTabPayloadResponse{Publication: publication})
}

var errAttemptUnavailable = errors.New("the previous attempt is unavailable")

// Check the target in the transaction that creates its viewer. A later
// deletion can leave the viewer open, but it cannot redirect the viewer.
func (svc *Service) checkViewerTarget(ctx context.Context, q *db.Queries, op *creationOperation, payload *leapmuxv1.TabPayload) error {
	if automation := payload.GetAutomation(); automation != nil {
		row, err := svc.shownAutomation(ctx, q, automation.GetAutomationId())
		if err != nil {
			return err
		}
		if row.OwnerUserID != op.key().owner || row.WorkspaceState != workspaceReady ||
			row.WorkspaceID != op.publication.GetCreation().GetPlacement().GetWorkspaceId() {
			return errAutomationGone
		}
	}
	if attempt := payload.GetPreviousAttempt(); attempt != nil {
		row, err := q.GetAgentByID(ctx, attempt.GetAgentId())
		if err == nil {
			err = svc.requireHistoricalFailoverAttempt(ctx, q, op.caller.UserID, row)
		}
		if errors.Is(err, sql.ErrNoRows) {
			return errAttemptUnavailable
		}
		return err
	}
	return nil
}

// persistPayloadCreation orders registration before cancellation can revoke the payload.
func (svc *Service) persistPayloadCreation(op *creationOperation, stored *leapmuxv1.TabPayload, stagedDoc *stagedBrowserDoc) error {
	// Authorize the source that the caller gave. The stored payload refers to the pin
	// of the new tab instead, because the first source can close before the tab does.
	origin, groupOrigin := proto.CloneOf(stored.GetArtifact()), proto.CloneOf(stored.GetArtifactGroup())
	if viewer := stored.GetArtifact(); viewer != nil {
		viewer.Source = artifactTabSource(op.key().tabID)
	}
	if viewer := stored.GetArtifactGroup(); viewer != nil {
		viewer.Source = &leapmuxv1.ArtifactGroupSource{Reference: &leapmuxv1.ArtifactGroupSource_TabId{TabId: op.key().tabID}}
	}
	var (
		err           error
		tmpDir        string
		tabDir        string
		finalDocDir   string
		createdTabDir bool
		renamed       bool
	)
	if stagedDoc != nil {
		tabDir, err = browser.TabDir(svc.DataDir, browser.TabDirDocuments, op.key().tabID)
		if err != nil {
			return err
		}
		finalDocDir, err = browser.ChildDir(tabDir, stagedDoc.docID)
		if err != nil {
			return err
		}
		docsRoot := filepath.Join(svc.DataDir, "browser", string(browser.TabDirDocuments))
		if err := os.MkdirAll(docsRoot, 0o700); err != nil {
			return fmt.Errorf("create browser documents root: %w", err)
		}
		// Prefix "stage-" satisfies tabcreation.ValidTabID so startup
		// removeDeadTabDirs sweeps any crash-leaked staging directory.
		tmpDir, err = os.MkdirTemp(docsRoot, "stage-")
		if err != nil {
			return fmt.Errorf("create offline document staging dir: %w", err)
		}
		if err := browser.StageDocument(tmpDir, stagedDoc.mediaType, stagedDoc.data); err != nil {
			_ = os.RemoveAll(tmpDir)
			return err
		}
	}

	unlock := op.coordinator.lock(op.key())
	defer unlock()
	if stored.GetBrowser() != nil {
		defer svc.browserTabs.lock(op.key().tabID)()
		if svc.beforeBrowserBindingWriteFn != nil {
			svc.beforeBrowserBindingWriteFn(op.key().tabID)
		}
	}
	if stored.GetComputer() != nil {
		defer svc.computerTabs.lock(op.key().tabID)()
	}
	err = op.persistLocked(&payloadCreationRuntime{}, func(ctx context.Context, q *db.Queries, _ *sql.Tx) error {
		if err := svc.checkViewerTarget(ctx, q, op, stored); err != nil {
			return err
		}
		if browserPayload := stored.GetBrowser(); browserPayload != nil {
			if err := reserveBrowserProfile(ctx, q, op.key().owner, op.key().tabID, browserPayload.GetProfileId()); err != nil {
				return err
			}
			if err := svc.checkBrowserBinding(ctx, q, op.caller.UserID, "bound_agent_id", browserPayload.GetBoundAgentId()); err != nil {
				return err
			}
			if err := svc.checkBrowserBinding(ctx, q, op.caller.UserID, "owner_tab_id", browserPayload.GetOwnerTabId()); err != nil {
				return err
			}
		}
		if computerPayload := stored.GetComputer(); computerPayload != nil {
			if err := svc.checkComputerBinding(ctx, q, op.caller.UserID, computerPayload.GetBoundAgentId()); err != nil {
				return err
			}
			if err := svc.checkComputerOwner(ctx, q, op.caller.UserID, computerPayload.GetOwnerTabId()); err != nil {
				return err
			}
			if computerPayload.GetMode() == leapmuxv1.ComputerSessionMode_COMPUTER_SESSION_MODE_VIRTUAL {
				place, err := nextVirtualDesktopPlace(ctx, q, op.caller.UserID)
				if err != nil {
					return err
				}
				computerPayload.Place = place
			}
		}
		if origin != nil {
			if err := svc.authorizeArtifactViewerCreation(ctx, q, op.caller, origin); err != nil {
				return err
			}
		}
		if groupOrigin != nil {
			if err := svc.authorizeArtifactGroupViewerCreation(ctx, q, op.caller, groupOrigin); err != nil {
				return err
			}
		}
		tabType := op.publication.GetTabType()
		sqlWorkingDir := stored.WorkingDir
		if !tabcreation.TabTypeParticipatesInGit(tabType) {
			sqlWorkingDir = ""
		}
		blob, err := proto.Marshal(stored)
		if err != nil {
			return err
		}
		if err := q.InsertWorkerTabPayload(ctx, db.InsertWorkerTabPayloadParams{UserID: op.key().owner, TabID: op.key().tabID, TabType: int64(tabType), Payload: blob, WorkingDir: sqlWorkingDir}); err != nil {
			return err
		}
		if stagedDoc != nil {
			if err := os.MkdirAll(tabDir, 0o700); err != nil {
				return fmt.Errorf("create offline tab document dir: %w", err)
			}
			createdTabDir = true
			if err := os.Rename(tmpDir, finalDocDir); err != nil {
				return fmt.Errorf("move staged offline document: %w", err)
			}
			renamed = true
		}
		if origin != nil {
			return q.BindArtifactTab(ctx, db.BindArtifactTabParams{
				UserID: op.key().owner, TabID: op.key().tabID, RevisionID: origin.GetRef().GetRevisionId(),
			})
		}
		if groupOrigin != nil {
			return q.BindArtifactGroupTab(ctx, db.BindArtifactGroupTabParams{
				UserID: op.key().owner, TabID: op.key().tabID, GroupID: groupOrigin.GetRef().GetGroupId(),
			})
		}
		if tabcreation.TabTypeParticipatesInGit(tabType) {
			svc.TabPayloads.linkTabToWorktreeUsing(ctx, q, op.key().owner, tabPayloadLinkDir(stored), tabType, op.key().tabID)
		}
		return nil
	})
	if err != nil {
		if stagedDoc != nil {
			if renamed {
				_ = os.RemoveAll(finalDocDir)
			} else if tmpDir != "" {
				_ = os.RemoveAll(tmpDir)
			}
			if createdTabDir {
				_ = os.Remove(tabDir)
			}
		}
		if stored.GetBrowser() != nil && sqlitedb.IsUniqueConstraint(err) {
			return browserRefusal(codes.FailedPrecondition, "the browser tab ID is already in use on this Worker")
		}
		if stored.GetComputer() != nil && sqlitedb.IsUniqueConstraint(err) {
			return computerRefusal(codes.FailedPrecondition, noComputerReason, "the Computer tab ID is already in use on this Worker")
		}
		return err
	}
	svc.TabPayloads.publishRegistered(op.caller.UserID, op.key().tabID, stored)
	if stored.GetBrowser().GetProfileId() != "" {
		svc.publishBrowserProfilesChanged(op.caller.UserID)
	}
	return nil
}
