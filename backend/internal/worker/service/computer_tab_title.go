package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/computer"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// virtualDesktopPlace is the place of the first virtual desktop in the title of its tab.
const virtualDesktopPlace = "Virtual"

// computerTabTitle returns the title of a COMPUTER tab. place is empty until a physical
// desktop shows a display.
func computerTabTitle(workerName, place string) string {
	if place == "" {
		place = "Computer"
	}
	if workerName == "" {
		return place
	}
	return workerName + " · " + place
}

// nextVirtualDesktopPlace returns a place that no other COMPUTER tab of the user on this
// Worker has. Two virtual desktops differ in nothing else that a person can read. A tab
// keeps its number when another one closes. The number applies to the Worker and not to the
// workspace, because only the Hub knows that a tab moved to another workspace.
func nextVirtualDesktopPlace(ctx context.Context, q *db.Queries, userID userid.UserID) (string, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return "", errComputerClosed
	}
	rows, err := q.ListWorkerTabPayloadsByUserAndType(ctx, db.ListWorkerTabPayloadsByUserAndTypeParams{
		UserID: owner, TabType: int64(leapmuxv1.TabType_TAB_TYPE_COMPUTER),
	})
	if err != nil {
		return "", err
	}
	used := make(map[string]bool, len(rows))
	for _, row := range rows {
		// A row that no reader can decode shows no title.
		if payload, err := decodeTabPayload(row.Payload); err == nil {
			used[payload.GetComputer().GetPlace()] = true
		}
	}
	place := virtualDesktopPlace
	for number := 2; used[place]; number++ {
		place = fmt.Sprintf("%s %d", virtualDesktopPlace, number)
	}
	return place, nil
}

// changeComputerPayloadLocked changes the stored payload of a COMPUTER tab in one
// transaction. It returns the new payload, which the caller publishes, or nil when change
// reports that nothing changed. The caller holds the tab's lock.
func (svc *Service) changeComputerPayloadLocked(
	ctx context.Context, userID userid.UserID, tabID string,
	change func(*db.Queries, *leapmuxv1.ComputerTabPayload) (bool, error),
) (*leapmuxv1.TabPayload, error) {
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return nil, computerNotFound(tabID)
	}
	var updated *leapmuxv1.TabPayload
	err := svc.inTransaction(ctx, func(tx *sql.Tx) error {
		q := svc.Queries.WithTx(tx)
		row, err := q.GetWorkerTabPayload(ctx, db.GetWorkerTabPayloadParams{UserID: owner, TabID: tabID})
		if errors.Is(err, sql.ErrNoRows) {
			return errComputerClosed
		}
		if err != nil {
			return err
		}
		payload, err := decodeTabPayload(row.Payload)
		if err != nil {
			return err
		}
		if payload.GetComputer() == nil {
			return computerNotFound(tabID)
		}
		changed, err := change(q, payload.GetComputer())
		if err != nil || !changed {
			return err
		}
		blob, err := proto.Marshal(payload)
		if err != nil {
			return err
		}
		written, err := q.UpdateWorkerTabPayload(ctx, db.UpdateWorkerTabPayloadParams{Payload: blob, UserID: owner, TabID: tabID})
		if err == nil && written == 0 {
			err = errComputerClosed
		}
		updated = payload
		return err
	})
	if err != nil {
		return nil, err
	}
	return updated, nil
}

// computerDisplayShown is the manager's OnDisplay: it gives the tab the name of the display
// in its title. The row keeps the name, so the title stays when the session ends.
func (svc *Service) computerDisplayShown(display computer.ShownDisplay) {
	defer svc.computerTabs.lock(display.TabID)()
	payload, err := svc.changeComputerPayloadLocked(bgCtx(), display.UserID, display.TabID,
		func(_ *db.Queries, payload *leapmuxv1.ComputerTabPayload) (bool, error) {
			changed := payload.GetPlace() != display.Label
			payload.Place = display.Label
			return changed, nil
		})
	switch {
	case errors.Is(err, errComputerClosed): // The tab closed while the display changed.
	case err != nil:
		slog.Warn("computer: save the display for the title of a tab", "tab_id", display.TabID, "error", err)
	case payload != nil:
		svc.TabPayloads.publishRegistered(display.UserID, display.TabID, payload)
	}
}

// publishComputerTitles publishes each COMPUTER tab of the owner again, because its title
// holds the name of the Worker. It does not wait, because another call can hold the lock of
// a tab until the companion answers.
func (svc *Service) publishComputerTitles() {
	owner := svc.RegisteredBy()
	if owner.IsZero() || svc.TabPayloads == nil || !svc.beginCleanup() {
		return
	}
	go func() {
		defer svc.Cleanup.Done()
		tabIDs, err := svc.payloadTabIDsOfKind(bgCtx(), owner, leapmuxv1.TabType_TAB_TYPE_COMPUTER)
		if err != nil {
			slog.Warn("computer: list the tabs whose title changed", "error", err)
			return
		}
		for _, tabID := range tabIDs {
			svc.publishComputerTitle(owner, tabID)
		}
	}()
}

// publishComputerTitle reads the row under the tab's lock, so it never publishes a payload
// that another call replaces.
func (svc *Service) publishComputerTitle(owner userid.UserID, tabID string) {
	defer svc.computerTabs.lock(tabID)()
	payload, err := svc.TabPayloads.Get(bgCtx(), owner.String(), tabID)
	if errors.Is(err, ErrTabPayloadNotFound) {
		return // The tab closed after the list.
	}
	if err != nil {
		slog.Warn("computer: read a tab whose title changed", "tab_id", tabID, "error", err)
		return
	}
	svc.TabPayloads.publishRegistered(owner, tabID, payload)
}
