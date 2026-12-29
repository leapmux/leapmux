package service

import (
	"context"
	"database/sql"
	"log/slog"
	"slices"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/bgtask"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

// Resolve each parent once, including closed or filtered ancestors. A broken
// chain has no shared authority. Each affected agent then stands on its own.
func (svc *Service) privateAgentRoots(ctx context.Context, agents []db.Agent) (map[string]*db.Agent, map[string]string) {
	rows := make(map[string]*db.Agent, len(agents))
	roots := make(map[string]string, len(agents))
	for i := range agents {
		rows[agents[i].ID] = &agents[i]
	}
	for _, agent := range agents {
		if _, ok := roots[agent.ID]; ok {
			continue
		}
		var path []string
		id := agent.ID
		for {
			if ctx.Err() != nil {
				return rows, roots
			}
			if root, seen := roots[id]; seen {
				id = root
				break
			}
			// An empty value marks a node on the current path.
			roots[id] = ""
			path = append(path, id)
			row := rows[id]
			if row == nil {
				parent, err := svc.Queries.GetAgentByID(ctx, id)
				if err != nil {
					id = ""
					break
				}
				row = &parent
				rows[id] = row
			}
			if !row.ParentAgentID.Valid {
				break
			}
			id = row.ParentAgentID.String
		}
		for _, key := range path {
			roots[key] = id
		}
	}
	for key, root := range roots {
		if root == "" {
			roots[key] = key
		}
	}
	return rows, roots
}

type privateActivityProjection struct {
	activity   map[string]backgroundTaskActivity
	totals     map[string]int32
	incomplete bool
}

func (h *OutputHandler) projectWarmTasks(root string, p *privateActivityProjection) bool {
	value, ok := h.bgtasks.Load(root)
	if !ok {
		return false
	}
	cache := value.(*bgTaskCache)
	cache.Mu.Lock()
	defer cache.Mu.Unlock()
	if !cache.seeded {
		return false
	}
	state := backgroundTaskActivityFor(cache.Rows, "")
	state.activeTasks += cache.evictedActive.count()
	state.working = state.working || cache.evictedActive.hasWorking()
	p.activity[root] = state
	p.totals[root] = int32(len(cache.Rows))
	for i := range cache.Rows {
		row := &cache.Rows[i]
		if row.ChildAgentID != "" && row.Role.IsCanonicalChildActivity() {
			p.activity[row.ChildAgentID] = backgroundTaskActivityFor(cache.Rows[i:i+1], row.ChildAgentID)
		}
	}
	return true
}

func (svc *Service) loadPrivateActivity(ctx context.Context, agents []db.Agent, roots map[string]string) (*privateActivityProjection, error) {
	p := &privateActivityProjection{activity: make(map[string]backgroundTaskActivity, len(agents)), totals: make(map[string]int32)}
	seen := make(map[string]bool)
	var cold, children []string
	for _, agent := range agents {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		root := roots[agent.ID]
		if !seen[root] {
			seen[root] = true
			if !svc.Output.projectWarmTasks(root, p) {
				cold = append(cold, root)
			}
		}
		if agent.ID != root && !p.activity[agent.ID].found {
			children = append(children, agent.ID)
		}
	}
	if len(cold)+len(children) == 0 {
		return p, nil
	}
	// Never acquire a cache mutex while holding a database connection.
	tx, err := svc.DB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err == nil {
		defer func() { _ = tx.Rollback() }()
		err = p.readCold(ctx, svc.Queries.WithTx(tx), cold, children)
		if err == nil {
			err = tx.Commit()
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		p.incomplete = true
		slog.Warn("could not load background tasks for private state", "error", err)
	}
	return p, nil
}

func (p *privateActivityProjection) readCold(ctx context.Context, q *db.Queries, roots, children []string) error {
	for batch := range slices.Chunk(roots, privateSnapshotBatchSize) {
		if err := ctx.Err(); err != nil {
			return err
		}
		rows, err := q.ListPrivateTaskCountsByRoots(ctx, batch)
		if err != nil {
			return err
		}
		p.addCounts(rows)
	}
	for batch := range slices.Chunk(children, privateSnapshotBatchSize) {
		if err := ctx.Err(); err != nil {
			return err
		}
		rows, err := q.ListPrivateCanonicalActivitiesByChildIDs(ctx, batch)
		if err != nil {
			return err
		}
		for _, row := range rows {
			item := bgtask.Item{ChildAgentID: row.ChildAgentID, Role: bgtask.Role(row.Role), Status: bgtask.Status(row.Status)}
			p.activity[row.ChildAgentID] = backgroundTaskActivityFor([]bgtask.Item{item}, row.ChildAgentID)
		}
	}
	return nil
}

func (p *privateActivityProjection) addCounts(rows []db.ListPrivateTaskCountsByRootsRow) {
	type pool struct {
		root string
		kind leapmuxv1.BackgroundTaskKind
	}
	type counts struct{ active, finished int64 }
	sizes := make(map[pool]counts)
	for _, row := range rows {
		key := pool{row.OwnerAgentID, row.Kind}
		size := sizes[key]
		status := bgtask.Status(row.Status)
		if status.IsFinished() {
			size.finished += row.Total
		} else {
			size.active += row.Total
		}
		sizes[key] = size
		if status.IsWorking() {
			a := p.activity[key.root]
			a.working = true
			if bgtask.Role(row.Role).CountsAsTask() {
				a.activeTasks += int32(row.Total)
			}
			p.activity[key.root] = a
		}
	}
	for key, size := range sizes {
		// Paused tasks occupy display slots even though they do no work.
		p.totals[key.root] += int32(size.active + min(size.finished, backgroundTaskFinishedSlots(bgtask.MaxTasks, size.active)))
	}
}
