package service

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/memory"
	"github.com/leapmux/leapmux/internal/util/sqltime"
	"github.com/leapmux/leapmux/internal/worker/automation"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// An agent changes and deletes each Automation at once, also one that the user made. So Needs Attention shows each change by
// an agent until the user dismisses it, with the version before the change. An agent can neither dismiss nor hide an entry.

const (
	newsCreated = leapmuxv1.AutomationNews_AUTOMATION_NEWS_CREATED
	newsChanged = leapmuxv1.AutomationNews_AUTOMATION_NEWS_CHANGED
	newsDeleted = leapmuxv1.AutomationNews_AUTOMATION_NEWS_DELETED
)

// newestVersionsShown is how many of the newest earlier versions GetAutomation gives beside the oldest one.
const newestVersionsShown = 19

const (
	versionsPageDefault = 20
	versionsPageMax     = 100
)

// storedVersion is a version of an Automation: its values and its state.
type storedVersion struct {
	spec []byte
	// isPaused belongs to a deleted one also, because a restore gives the pause back.
	isPaused, isDeleted bool
}

func versionOf(row *db.Automation) storedVersion {
	return storedVersion{
		spec: row.Spec, isPaused: row.PauseReason != nil && *row.PauseReason != pausedByArchive,
		isDeleted: row.WorkspaceState == workspaceDeleting || row.WorkspaceState == workspaceDeleted,
	}
}

func (v storedVersion) decode() (automation.Version, error) {
	version := automation.Version{Spec: &leapmuxv1.AutomationSpec{}, State: automation.StateActive}
	switch {
	case v.isDeleted:
		version.State = automation.StateDeleted
	case v.isPaused:
		version.State = automation.StatePaused
	}
	if err := proto.Unmarshal(v.spec, version.Spec); err != nil {
		return version, fmt.Errorf("decode a version of an Automation: %w", err)
	}
	return version, nil
}

// differencesOf returns what differs between two versions. roleName is as for automation.Differences.
func (svc *Service) differencesOf(before, after storedVersion, roleName func(roleID string) string) ([]automation.Difference, error) {
	old, err := before.decode()
	if err != nil {
		return nil, err
	}
	next, err := after.decode()
	if err != nil {
		return nil, err
	}
	return automation.Differences(old, next, svc.Agents.Registry(), roleName), nil
}

// setNews gives an Automation its entry after a change by an agent, and keeps the version before it. The entry shows again,
// also when the user hid it. A change that nobody could show, such as another order of the events, gives no entry.
func (svc *Service) setNews(ctx context.Context, q *db.Queries, actor *leapmuxv1.AgentActor, before, after *db.Automation) error {
	old, next := versionOf(before), versionOf(after)
	// This stands in a transaction, so it does not read the names of the roles.
	differences, err := svc.differencesOf(old, next, func(roleID string) string { return roleID })
	if err != nil || len(differences) == 0 {
		return err
	}
	by, err := encodeAgentActor(actor)
	if err != nil {
		return fmt.Errorf("encode the agent behind a change: %w", err)
	}
	if err := q.KeepReplacedAutomationSpec(ctx, db.KeepReplacedAutomationSpecParams{
		AutomationID: after.ID, Spec: old.spec, WasPaused: old.isPaused, WasDeleted: old.isDeleted,
		NextSpec: next.spec, NextPaused: next.isPaused, NextDeleted: next.isDeleted,
		ReplacedBy: by, ReplacedAt: sqltime.NewSQLiteTime(svc.Clock.Now()),
	}); err != nil {
		return fmt.Errorf("keep the version before a change: %w", err)
	}
	news := newsChanged
	if next.isDeleted {
		news = newsDeleted
	}
	if err := q.SetAutomationNews(ctx, db.SetAutomationNewsParams{ID: after.ID, News: &news, NewsBy: by}); err != nil {
		return fmt.Errorf("store the news of a change: %w", err)
	}
	return deleteSnooze(ctx, q, after.ID, newsEntry)
}

// endNews ends the entry of an Automation with its earlier versions, because the user decided.
func endNews(ctx context.Context, q *db.Queries, automationID string) error {
	if err := q.ClearAutomationNews(ctx, automationID); err != nil {
		return fmt.Errorf("end the news: %w", err)
	}
	if err := q.DeleteReplacedAutomationSpecs(ctx, automationID); err != nil {
		return fmt.Errorf("delete the earlier versions: %w", err)
	}
	return deleteSnooze(ctx, q, automationID, newsEntry)
}

// deleteRows is the last write of a deletion. After one by an agent, it leaves only the entry: the row and its earlier
// versions.
func deleteRows(ctx context.Context, q *db.Queries, automationID string) error {
	row, err := q.GetAutomation(ctx, automationID)
	if err != nil {
		return fmt.Errorf("read the Automation: %w", err)
	}
	if row.News == nil {
		return q.DeleteAutomation(ctx, automationID)
	}
	for _, step := range []func(context.Context, string) error{q.DeleteAutomationRuns, q.DeleteAutomationEvents, q.DeleteAutomationSnoozes} {
		if err := step(ctx, automationID); err != nil {
			return err
		}
	}
	return q.LeaveDeletedAutomation(ctx, db.LeaveDeletedAutomationParams{ID: automationID, Deleted: workspaceDeleted})
}

// earlierVersions returns what the changes by agents replaced since the user last dismissed the news (the newest first,
// always including version 1), together with the cumulative differences from version 1 to the present version (or to the last
// version before deletion) whenever more than one version exists.
func (svc *Service) earlierVersions(ctx context.Context, automationRow *db.Automation) ([]*leapmuxv1.AutomationEarlierVersion, []*leapmuxv1.AutomationDifference, error) {
	rows, err := svc.Queries.ListReplacedAutomationSpecs(ctx, db.ListReplacedAutomationSpecsParams{AutomationID: automationRow.ID, Newest: newestVersionsShown})
	if err != nil {
		return nil, nil, fmt.Errorf("list the earlier versions of an Automation: %w", err)
	}
	names := svc.roleNamesOrID(ctx)
	versions := make([]*leapmuxv1.AutomationEarlierVersion, len(rows))
	for i := range rows {
		if versions[i], err = svc.earlierVersionOf(&rows[i].AutomationReplacedSpec, uint32(rows[i].Number), names); err != nil {
			return nil, nil, err
		}
	}
	if len(rows) <= 1 {
		return versions, nil, nil
	}
	first := versionBefore(&rows[len(rows)-1].AutomationReplacedSpec)
	target := versionOf(automationRow)
	if target.isDeleted {
		target = versionBefore(&rows[0].AutomationReplacedSpec)
	}
	total, err := svc.differencesOf(first, target, names)
	if err != nil {
		return nil, nil, err
	}
	return versions, protoDifferences(total), nil
}

// listAutomationVersions returns one page of earlier versions strictly older than before_version (or from the newest
// version when before_version is 0), in descending order.
func (svc *Service) listAutomationVersions(ctx context.Context, r *leapmuxv1.ListAutomationVersionsRequest) (versions []*leapmuxv1.AutomationEarlierVersion, hasMore bool, err error) {
	if _, err := svc.shownAutomation(ctx, svc.Queries, r.GetAutomationId()); err != nil {
		return nil, false, err
	}
	size := int64(min(cmp.Or(r.GetPageSize(), versionsPageDefault), versionsPageMax))
	tx, err := svc.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, false, fmt.Errorf("start reading the earlier versions: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	q := svc.Queries.WithTx(tx)
	total, err := q.CountReplacedAutomationSpecs(ctx, r.GetAutomationId())
	if err != nil {
		return nil, false, fmt.Errorf("count the earlier versions of an Automation: %w", err)
	}
	top := total
	if before := int64(r.GetBeforeVersion()); before > 0 && before <= total {
		top = before - 1
	}
	if top <= 0 {
		return nil, false, nil
	}
	rows, err := q.ListReplacedAutomationSpecsPage(ctx, db.ListReplacedAutomationSpecsPageParams{
		AutomationID: r.GetAutomationId(), PageSize: size + 1, Skipped: total - top,
	})
	if err != nil {
		return nil, false, fmt.Errorf("list the earlier versions of an Automation: %w", err)
	}
	if hasMore = int64(len(rows)) > size; hasMore {
		rows = rows[:size]
	}
	names := svc.roleNamesOrID(ctx)
	versions = make([]*leapmuxv1.AutomationEarlierVersion, len(rows))
	for i := range rows {
		if versions[i], err = svc.earlierVersionOf(&rows[i], uint32(top-int64(i)), names); err != nil {
			return nil, false, err
		}
	}
	return versions, hasMore, nil
}

func (svc *Service) roleNamesOrID(ctx context.Context) func(string) string {
	names := svc.roleNames(ctx)
	return func(roleID string) string {
		if name := memory.RepositoryRoleName(roleID); name != "" {
			return name
		}
		if names != nil {
			return names(roleID)
		}
		return roleID
	}
}

func (svc *Service) earlierVersionOf(row *db.AutomationReplacedSpec, number uint32, names func(string) string) (*leapmuxv1.AutomationEarlierVersion, error) {
	version := &leapmuxv1.AutomationEarlierVersion{Number: number, ReplacedAt: timestamppb.New(row.ReplacedAt.Time)}
	var err error
	if version.ReplacedBy, err = decodeAgentActor(row.ReplacedBy); err != nil {
		return nil, err
	}
	differences, err := svc.differencesOf(versionBefore(row), storedVersion{spec: row.NextSpec, isPaused: row.NextPaused, isDeleted: row.NextDeleted}, names)
	if err != nil {
		return nil, err
	}
	version.Differences = protoDifferences(differences)
	return version, nil
}

func protoDifferences(differences []automation.Difference) []*leapmuxv1.AutomationDifference {
	if len(differences) == 0 {
		return nil
	}
	out := make([]*leapmuxv1.AutomationDifference, len(differences))
	for i, d := range differences {
		out[i] = &leapmuxv1.AutomationDifference{Label: d.Label, OldValue: d.Old, NewValue: d.New, IsCode: d.IsCode}
	}
	return out
}

// versionBefore returns the version that a change by an agent replaced.
func versionBefore(row *db.AutomationReplacedSpec) storedVersion {
	return storedVersion{spec: row.Spec, isPaused: row.WasPaused, isDeleted: row.WasDeleted}
}
