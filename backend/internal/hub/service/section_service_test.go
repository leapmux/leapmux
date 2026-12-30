package service_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/leapmux/leapmux/internal/util/userid"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/leapmux/leapmux/internal/hub/password"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/hub/auth"
	hubtestutil "github.com/leapmux/leapmux/internal/hub/testutil"

	"github.com/leapmux/leapmux/internal/hub/service"
	"github.com/leapmux/leapmux/internal/hub/store"
	"github.com/leapmux/leapmux/internal/hub/store/sqlite"
	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/util/sqlitedb"
)

type sectionTestEnv struct {
	client          leapmuxv1connect.SectionServiceClient
	workspaceClient leapmuxv1connect.WorkspaceServiceClient
	store           store.Store
	token           string
	userID          string
}

func setupSectionTest(t *testing.T) *sectionTestEnv {
	t.Helper()

	st, err := sqlite.Open(":memory:", sqlitedb.Config{}, hubtestutil.TestKeystore(t))
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	err = st.Migrator().Migrate(context.Background())
	require.NoError(t, err)

	sectionSvc := service.NewSectionService(st)

	mux := http.NewServeMux()
	interceptor, _ := hubtestutil.NewAuthInterceptor(t, auth.InterceptorOptions{SessionHasher: hubtestutil.TestSecretHasher(), Store: st})
	connectServer := connect.NewServer(interceptor)
	leapmuxv1connect.RegisterSectionServiceHandler(connectServer, sectionSvc)
	leapmuxv1connect.RegisterWorkspaceServiceHandler(connectServer,
		service.NewWorkspaceService(st, nil))
	connecthttp.Mount(mux, connectServer, connecthttp.WithReadMaxBytes(0))

	server := httptest.NewUnstartedServer(mux)
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)

	client := leapmuxv1connect.NewSectionServiceClient(connect.NewClient(connecthttp.NewTransport(
		server.Client(),
		server.URL,
		connecthttp.WithReadMaxBytes(0),
		connecthttp.WithGRPC(),
	)))
	workspaceClient := leapmuxv1connect.NewWorkspaceServiceClient(connect.NewClient(connecthttp.NewTransport(
		server.Client(), server.URL, connecthttp.WithReadMaxBytes(0), connecthttp.WithGRPC(),
	)))

	hash, _ := password.Hash("testpass")

	// Route through CreateUser, the production path, because that is what seeds
	// the default sections up front in the same transaction as the user row.
	user, err := service.CreateUser(context.Background(), st, service.CreateUserParams{
		Username:              "testuser",
		PasswordHash:          hash,
		DisplayName:           "Test",
		FirstCredentialExempt: true,
		IsAdmin:               true,
	})
	require.NoError(t, err)
	userID := user.ID

	session, _ := hubtestutil.LoginWithoutWindow(t, st, hubtestutil.TestSecretHasher(), "testuser", "testpass", auth.DefaultSessionDuration)

	return &sectionTestEnv{
		client:          client,
		workspaceClient: workspaceClient,
		store:           st,
		token:           session.Token,
		userID:          userID,
	}
}

func TestSectionService_ListSections_ReturnsSeededDefaults(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)

	resp, err := env.client.ListSections(authedReq(context.Background(),
		&leapmuxv1.ListSectionsRequest{}, env.token))
	require.NoError(t, err)

	sections := resp.GetSections()
	require.Len(t, sections, 8)

	var hasInProgress, hasArchived, hasWorkers, hasUsage, hasFiles, hasArtifacts, hasTodos, hasBackgroundTasks bool
	for _, s := range sections {
		switch s.GetSectionType() {
		case leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS:
			hasInProgress = true
			assert.Equal(t, "Workspaces", s.GetName())
			assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_LEFT, s.GetSidebar())
		case leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED:
			hasArchived = true
			assert.Equal(t, "Archived", s.GetName())
			assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_LEFT, s.GetSidebar())
		case leapmuxv1.SectionType_SECTION_TYPE_WORKERS:
			hasWorkers = true
			assert.Equal(t, "Workers", s.GetName())
			assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_LEFT, s.GetSidebar())
		case leapmuxv1.SectionType_SECTION_TYPE_USAGE:
			hasUsage = true
			assert.Equal(t, "Usage", s.GetName())
			assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_LEFT, s.GetSidebar())
		case leapmuxv1.SectionType_SECTION_TYPE_FILES:
			hasFiles = true
			assert.Equal(t, "Files", s.GetName())
			assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_RIGHT, s.GetSidebar())
		case leapmuxv1.SectionType_SECTION_TYPE_ARTIFACTS:
			hasArtifacts = true
			assert.Equal(t, "Artifacts", s.GetName())
			assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_RIGHT, s.GetSidebar())
		case leapmuxv1.SectionType_SECTION_TYPE_TODOS:
			hasTodos = true
			assert.Equal(t, "Goals & To-dos", s.GetName())
			assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_RIGHT, s.GetSidebar())
		case leapmuxv1.SectionType_SECTION_TYPE_BACKGROUND_TASKS:
			hasBackgroundTasks = true
			assert.Equal(t, "Background tasks", s.GetName())
			assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_RIGHT, s.GetSidebar())
		default:
			t.Fatalf("unexpected section type %v", s.GetSectionType())
		}
	}
	assert.True(t, hasInProgress, "missing in_progress section")
	assert.True(t, hasArchived, "missing archived section")
	assert.True(t, hasWorkers, "missing workers section")
	assert.True(t, hasUsage, "missing usage section")
	assert.True(t, hasFiles, "missing files section")
	assert.True(t, hasArtifacts, "missing artifacts section")
	assert.True(t, hasTodos, "missing todos section")
	assert.True(t, hasBackgroundTasks, "missing background_tasks section")

	// Ordering is the half the checks above cannot see: they confirm each
	// section EXISTS with the right name and sidebar, which stays true even if
	// every position collapsed to the same rank or the two sidebars were ranked
	// against one shared chain. Assert the ranks directly, per sidebar, so the
	// order the user actually sees is pinned rather than inferred.
	positions := map[leapmuxv1.SectionType]string{}
	for _, s := range sections {
		positions[s.GetSectionType()] = s.GetPosition()
	}
	for _, chain := range [][]leapmuxv1.SectionType{
		{
			leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS,
			leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED,
			leapmuxv1.SectionType_SECTION_TYPE_WORKERS,
			leapmuxv1.SectionType_SECTION_TYPE_USAGE,
		},
		{
			leapmuxv1.SectionType_SECTION_TYPE_FILES,
			leapmuxv1.SectionType_SECTION_TYPE_ARTIFACTS,
			leapmuxv1.SectionType_SECTION_TYPE_TODOS,
			leapmuxv1.SectionType_SECTION_TYPE_BACKGROUND_TASKS,
		},
	} {
		for i := 1; i < len(chain); i++ {
			prev, cur := positions[chain[i-1]], positions[chain[i]]
			require.NotEmpty(t, prev)
			require.NotEmpty(t, cur)
			assert.Less(t, prev, cur, "%v must rank before %v within its sidebar", chain[i-1], chain[i])
		}
	}
	// Each sidebar starts its own chain, so the two first entries share a rank.
	// That is the property a single shared chain would break.
	assert.Equal(t,
		positions[leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS],
		positions[leapmuxv1.SectionType_SECTION_TYPE_FILES],
		"each sidebar is ranked independently, so both start at the same first rank")
}

// ListSections idempotently backfills any missing built-in default sections for
// pre-existing users (for example, accounts created before a new built-in
// section was introduced). Under concurrent calls, the schema's
// idx_workspace_sections_user_default_type unique index guarantees exactly one
// row per default section type and zero errors.
func TestSectionService_ListSections_BackfillsMissingDefaultsConcurrently(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)
	ctx := context.Background()

	// Create a bare user straight through the store so it starts with zero sections.
	hash, err := password.Hash("testpass")
	require.NoError(t, err)
	bareID := id.Generate()
	require.NoError(t, env.store.Users().Create(ctx, store.CreateUserParams{
		ID:                    bareID,
		Username:              "unseeded",
		PasswordHash:          hash,
		DisplayName:           "Unseeded",
		FirstCredentialExempt: true,
	}))
	sess, _ := hubtestutil.LoginWithoutWindow(t, env.store, hubtestutil.TestSecretHasher(), "unseeded", "testpass", auth.DefaultSessionDuration)
	bareToken := sess.Token
	userID := userid.MustNew(bareID)

	require.Empty(t, mustListSections(t, env, userID),
		"the bypassing path must genuinely leave the user unseeded")

	const callers = 8
	start := make(chan struct{})
	type callResult struct {
		resp *leapmuxv1.ListSectionsResponse
		err  error
	}
	results := make(chan callResult, callers)
	var wg sync.WaitGroup
	for range callers {
		wg.Go(func() {
			<-start
			resp, callErr := env.client.ListSections(authedReq(ctx,
				&leapmuxv1.ListSectionsRequest{}, bareToken))
			results <- callResult{resp: resp, err: callErr}
		})
	}
	close(start)
	wg.Wait()
	close(results)

	for res := range results {
		require.NoError(t, res.err)
		assert.Len(t, res.resp.GetSections(), 8, "every concurrent caller must observe the full default set")
	}

	stored := mustListSections(t, env, userID)
	assert.Len(t, stored, 8, "concurrent ListSections must backfill each default section exactly once")
}

func TestSectionService_ListSections_BackfillsOnlyMissingDefaultSections(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)
	ctx := context.Background()

	hash, err := password.Hash("testpass")
	require.NoError(t, err)
	legacyID := id.Generate()
	require.NoError(t, env.store.Users().Create(ctx, store.CreateUserParams{
		ID:                    legacyID,
		Username:              "legacy-user",
		PasswordHash:          hash,
		DisplayName:           "Legacy",
		FirstCredentialExempt: true,
	}))
	owner := userid.MustNew(legacyID)

	// Seed every default except Artifacts.
	// Give Workspaces and Goals & To-dos older labels to verify name sync during backfill.
	preExisting := []store.CreateWorkspaceSectionParams{
		{ID: "sec-inprog", UserID: owner, Name: "In Progress", Position: "n", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS, Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT},
		{ID: "sec-arch", UserID: owner, Name: "Archived", Position: "nn", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED, Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT},
		{ID: "sec-workers", UserID: owner, Name: "Workers", Position: "nnn", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKERS, Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT},
		{ID: "sec-files", UserID: owner, Name: "Files", Position: "n", SectionType: leapmuxv1.SectionType_SECTION_TYPE_FILES, Sidebar: leapmuxv1.Sidebar_SIDEBAR_RIGHT},
		{ID: "sec-todos", UserID: owner, Name: "To-dos", Position: "nn", SectionType: leapmuxv1.SectionType_SECTION_TYPE_TODOS, Sidebar: leapmuxv1.Sidebar_SIDEBAR_RIGHT},
		{ID: "sec-bgtasks", UserID: owner, Name: "Background tasks", Position: "nnn", SectionType: leapmuxv1.SectionType_SECTION_TYPE_BACKGROUND_TASKS, Sidebar: leapmuxv1.Sidebar_SIDEBAR_RIGHT},
	}
	for _, p := range preExisting {
		require.NoError(t, env.store.WorkspaceSections().Create(ctx, p))
	}

	sess, _ := hubtestutil.LoginWithoutWindow(t, env.store, hubtestutil.TestSecretHasher(), "legacy-user", "testpass", auth.DefaultSessionDuration)
	resp, err := env.client.ListSections(authedReq(ctx, &leapmuxv1.ListSectionsRequest{}, sess.Token))
	require.NoError(t, err)

	got := resp.GetSections()
	require.Len(t, got, 8)

	byType := make(map[leapmuxv1.SectionType]*leapmuxv1.Section, len(got))
	for _, s := range got {
		byType[s.GetSectionType()] = s
	}
	assert.Equal(t, "sec-inprog", byType[leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS].GetId())
	assert.Equal(t, "Workspaces", byType[leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS].GetName())
	assert.Equal(t, "sec-todos", byType[leapmuxv1.SectionType_SECTION_TYPE_TODOS].GetId())
	assert.Equal(t, "Goals & To-dos", byType[leapmuxv1.SectionType_SECTION_TYPE_TODOS].GetName())
	assert.Equal(t, "sec-files", byType[leapmuxv1.SectionType_SECTION_TYPE_FILES].GetId())

	usage := byType[leapmuxv1.SectionType_SECTION_TYPE_USAGE]
	require.NotNil(t, usage)
	assert.Equal(t, "Usage", usage.GetName())
	assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_LEFT, usage.GetSidebar())
	assert.Greater(t, usage.GetPosition(), "nnn")

	art := byType[leapmuxv1.SectionType_SECTION_TYPE_ARTIFACTS]
	require.NotNil(t, art)
	assert.Equal(t, "Artifacts", art.GetName())
	assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_RIGHT, art.GetSidebar())
	assert.Greater(t, art.GetPosition(), "n")
	assert.Less(t, art.GetPosition(), "nn")
}

// Prefix-filtered ListSections only reads the matching subset, so it must not
// backfill missing defaults when a caller is looking up a specific section ID.
func TestSectionService_ListSections_PrefixFilterDoesNotBackfill(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)
	ctx := context.Background()

	hash, err := password.Hash("testpass")
	require.NoError(t, err)
	bareID := id.Generate()
	require.NoError(t, env.store.Users().Create(ctx, store.CreateUserParams{
		ID:                    bareID,
		Username:              "prefix-unseeded",
		PasswordHash:          hash,
		DisplayName:           "Prefix Unseeded",
		FirstCredentialExempt: true,
	}))
	sess, _ := hubtestutil.LoginWithoutWindow(t, env.store, hubtestutil.TestSecretHasher(), "prefix-unseeded", "testpass", auth.DefaultSessionDuration)

	resp, err := env.client.ListSections(authedReq(ctx, &leapmuxv1.ListSectionsRequest{
		IdPrefix: "sec-does-not-exist",
	}, sess.Token))
	require.NoError(t, err)
	assert.Empty(t, resp.GetSections())
	assert.Empty(t, mustListSections(t, env, userid.MustNew(bareID)),
		"prefix-filtered ListSections must not backfill default sections")
}

// mustListSections reads one user's sections straight from the store, which is
// where a stray write is provable (the RPC response is derived from it).
func mustListSections(t *testing.T, env *sectionTestEnv, userID userid.UserID) []store.WorkspaceSection {
	t.Helper()
	sections, err := env.store.WorkspaceSections().ListByUserID(context.Background(), userID)
	require.NoError(t, err)
	return sections
}

// The seeded set is exactly one row per default type. A second write path (or a
// re-run of the seeding) shows up here as a duplicated type rather than only as
// a moved total.
func TestSectionService_CreateUser_SeedsOneSectionPerType(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)

	sections := mustListSections(t, env, userid.MustNew(env.userID))
	require.Len(t, sections, 8)

	perType := map[leapmuxv1.SectionType]int{}
	for _, sec := range sections {
		perType[sec.SectionType]++
	}
	assert.Len(t, perType, 8, "eight distinct default types")
	for sectionType, count := range perType {
		assert.Equal(t, 1, count, "%v must exist exactly once", sectionType)
	}
}

func TestSectionService_MoveSection_ArtifactsToLeftSidebar(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)
	ctx := context.Background()
	artifactsID := sectionIDOfType(t, env.store, env.userID, leapmuxv1.SectionType_SECTION_TYPE_ARTIFACTS)

	_, err := env.client.MoveSection(authedReq(ctx, &leapmuxv1.MoveSectionRequest{
		SectionId: artifactsID,
		Sidebar:   leapmuxv1.Sidebar_SIDEBAR_LEFT,
		Position:  "z",
	}, env.token))
	require.NoError(t, err)

	section, err := env.store.WorkspaceSections().GetByID(ctx, artifactsID)
	require.NoError(t, err)
	assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_LEFT, section.Sidebar)
	assert.Equal(t, "z", section.Position)
}

func TestSectionService_MoveSection_RefusesAMalformedRank(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)
	sectionID := sectionIDOfType(t, env.store, env.userID, leapmuxv1.SectionType_SECTION_TYPE_ARTIFACTS)
	before, err := env.store.WorkspaceSections().GetByID(t.Context(), sectionID)
	require.NoError(t, err)

	for _, position := range []string{"", "a", "na", "N", "0", "é"} {
		_, err := env.client.MoveSection(authedReq(t.Context(), &leapmuxv1.MoveSectionRequest{
			SectionId: sectionID, Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT, Position: position,
		}, env.token))
		assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), "%q", position)
	}
	after, err := env.store.WorkspaceSections().GetByID(t.Context(), sectionID)
	require.NoError(t, err)
	assert.Equal(t, before, after)
}

func TestSectionService_MoveSection(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)

	inProgressID := sectionIDOfType(t, env.store, env.userID, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS)
	// Move it to the right sidebar.
	_, err := env.client.MoveSection(authedReq(context.Background(),
		&leapmuxv1.MoveSectionRequest{
			SectionId: inProgressID,
			Sidebar:   leapmuxv1.Sidebar_SIDEBAR_RIGHT,
			Position:  "z",
		}, env.token))
	require.NoError(t, err)

	resp, err := env.client.ListSections(authedReq(t.Context(), &leapmuxv1.ListSectionsRequest{}, env.token))
	require.NoError(t, err)
	moved := make([]*leapmuxv1.Section, 0, 1)
	for _, section := range resp.GetSections() {
		if section.GetId() == inProgressID {
			moved = append(moved, section)
		}
	}
	require.Len(t, moved, 1)
	assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_RIGHT, moved[0].GetSidebar())
	assert.Equal(t, "z", moved[0].GetPosition())
	assert.Equal(t, "Workspaces", moved[0].GetName())
}

func TestSectionService_ListSectionsReportsAMovedWorkspace(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)

	// Create a workspace (hub-owned) so that the FK in workspace_section_items is satisfied.
	workspaceID := id.Generate()
	err := env.store.Workspaces().Create(context.Background(), store.CreateWorkspaceParams{
		ID:          workspaceID,
		OwnerUserID: userid.MustNew(env.userID),
		RootNodeID:  id.Generate(),
	})
	require.NoError(t, err)

	// Load the sections CreateUser seeded.
	listResp, _ := env.client.ListSections(authedReq(context.Background(),
		&leapmuxv1.ListSectionsRequest{}, env.token))

	var inProgressID string
	for _, s := range listResp.GetSections() {
		if s.GetSectionType() == leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS {
			inProgressID = s.GetId()
		}
	}

	// A generic move keeps an active workspace inside the active boundary.
	_, err = env.workspaceClient.MoveWorkspace(authedReq(context.Background(),
		&leapmuxv1.MoveWorkspaceRequest{
			WorkspaceId:          workspaceID,
			SectionId:            inProgressID,
			Position:             "n",
			ExpectedArchiveState: leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE,
		}, env.token))
	require.NoError(t, err)

	// Verify the item appears in the list.
	listResp2, _ := env.client.ListSections(authedReq(context.Background(),
		&leapmuxv1.ListSectionsRequest{}, env.token))

	require.Greater(t, listResp2.GetRev(), listResp.GetRev())
	for _, prefix := range []string{inProgressID, "missing"} {
		filtered, err := env.client.ListSections(authedReq(t.Context(), &leapmuxv1.ListSectionsRequest{IdPrefix: prefix}, env.token))
		require.NoError(t, err)
		assert.Equal(t, listResp2.Rev, filtered.Rev)
		if prefix == "missing" {
			assert.Empty(t, filtered.Items)
		} else {
			require.Len(t, filtered.Items, 1)
			assert.Equal(t, workspaceID, filtered.Items[0].WorkspaceId)
		}
	}
	for _, section := range listResp2.GetSections() {
		if section.GetSectionType() != leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED {
			continue
		}
		_, err := env.workspaceClient.MoveWorkspace(authedReq(t.Context(), &leapmuxv1.MoveWorkspaceRequest{WorkspaceId: workspaceID, SectionId: section.GetId(), ExpectedArchiveState: expectActive}, env.token))
		require.NoError(t, err)
		archived, err := env.client.ListSections(authedReq(t.Context(), &leapmuxv1.ListSectionsRequest{}, env.token))
		require.NoError(t, err)
		require.Len(t, archived.Items, 1)
		assert.Greater(t, archived.Rev, listResp2.Rev)
		assert.Equal(t, archived.Rev, archived.Items[0].ArchivedLayoutRev)
	}
	items := listResp2.GetItems()
	require.Len(t, items, 1)
	assert.Equal(t, inProgressID, items[0].GetSectionId())
	assert.Equal(t, workspaceID, items[0].GetWorkspaceId())
}

func TestSectionService_IsWorkspaceInArchivedSection(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)

	workspaceID := id.Generate()
	err := env.store.Workspaces().Create(context.Background(), store.CreateWorkspaceParams{
		ID:          workspaceID,
		OwnerUserID: userid.MustNew(env.userID),
		RootNodeID:  id.Generate(),
	})
	require.NoError(t, err)

	// Load the seeded sections and find their IDs.
	listResp, _ := env.client.ListSections(authedReq(context.Background(),
		&leapmuxv1.ListSectionsRequest{}, env.token))
	var inProgressID, archivedID string
	for _, s := range listResp.GetSections() {
		switch s.GetSectionType() {
		case leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS:
			inProgressID = s.GetId()
		case leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED:
			archivedID = s.GetId()
		default:
			// Only the two workspace sections are needed to drive this test.
		}
	}

	// Not archived initially (not in any section).
	archived, err := env.store.WorkspaceSectionItems().IsInArchivedSection(context.Background(), store.IsWorkspaceInArchivedSectionParams{
		UserID:      userid.MustNew(env.userID),
		WorkspaceID: workspaceID,
	})
	require.NoError(t, err)
	assert.False(t, archived)

	// Move to In Progress.
	_, err = env.workspaceClient.MoveWorkspace(authedReq(context.Background(),
		&leapmuxv1.MoveWorkspaceRequest{
			WorkspaceId: workspaceID, SectionId: inProgressID, Position: "n",
			ExpectedArchiveState: leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE,
		}, env.token))
	require.NoError(t, err)
	archived, err = env.store.WorkspaceSectionItems().IsInArchivedSection(context.Background(), store.IsWorkspaceInArchivedSectionParams{
		UserID:      userid.MustNew(env.userID),
		WorkspaceID: workspaceID,
	})
	require.NoError(t, err)
	assert.False(t, archived)

	// Cross the boundary by moving into the Archived section.
	_, err = env.workspaceClient.MoveWorkspace(authedReq(context.Background(),
		&leapmuxv1.MoveWorkspaceRequest{
			WorkspaceId: workspaceID, SectionId: archivedID,
			ExpectedArchiveState: leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE,
		}, env.token))
	require.NoError(t, err)
	archived, err = env.store.WorkspaceSectionItems().IsInArchivedSection(context.Background(), store.IsWorkspaceInArchivedSectionParams{
		UserID:      userid.MustNew(env.userID),
		WorkspaceID: workspaceID,
	})
	require.NoError(t, err)
	assert.True(t, archived)

	// Return by moving back into Workspaces.
	_, err = env.workspaceClient.MoveWorkspace(authedReq(context.Background(),
		&leapmuxv1.MoveWorkspaceRequest{
			WorkspaceId: workspaceID, SectionId: inProgressID,
			ExpectedArchiveState: leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED,
		}, env.token))
	require.NoError(t, err)
	archived, err = env.store.WorkspaceSectionItems().IsInArchivedSection(context.Background(), store.IsWorkspaceInArchivedSectionParams{
		UserID:      userid.MustNew(env.userID),
		WorkspaceID: workspaceID,
	})
	require.NoError(t, err)
	assert.False(t, archived)
}

func TestSectionService_Unauthenticated(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)

	_, err := env.client.ListSections(context.Background(),
		&leapmuxv1.ListSectionsRequest{})
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

// A caller whose identity never got populated must not own someone else's
// section.
//
// requireOwnedSection is the package's OTHER resource-ownership predicate
// (loadOwnedWorkspaceOr403 is the first), and it compared raw strings, so two
// empty ids matched and granted Move on a blank-owner row. It now
// compares through userid.UserID.Matches, which refuses an empty id on either
// side.
//
// The blank-OWNER row that made the empty-vs-empty pairing observable is gone
// by construction: workspace_sections.user_id is `REFERENCES users(id)` and
// CreateUserParams.Validate refuses the blank parent, so the row cannot exist.
// The zero CALLER stays reachable -- auth.UserInfo.ID is a zero UserID whenever
// it was never minted -- and it is aimed at a REAL owner's section here, which
// is what keeps the assertion non-vacuous: a predicate that stopped comparing
// would move this section.
func TestMoveSectionDeniesZeroCallerOnBlankOwnedSection(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)
	ctx := context.Background()

	require.ErrorIs(t, env.store.Users().Create(ctx, store.CreateUserParams{
		ID: "", Username: "blank-id-user", PasswordHash: "h",
		DisplayName: "Blank", FirstCredentialExempt: true,
	}), store.ErrInvalidArgument,
		"the parent key a blank-owner section would need must stay unwritable")

	sectionID := sectionIDOfType(t, env.store, env.userID, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS)
	before, err := env.store.WorkspaceSections().GetByID(ctx, sectionID)
	require.NoError(t, err)

	// A UserInfo whose ID never got minted -- the zero value.
	zeroCaller := auth.WithUser(ctx, &auth.UserInfo{Username: "nobody"})
	_, err = service.NewSectionService(env.store).MoveSection(zeroCaller,
		&leapmuxv1.MoveSectionRequest{
			SectionId: sectionID,
			Position:  "z",
			Sidebar:   leapmuxv1.Sidebar_SIDEBAR_LEFT,
		})
	require.Error(t, err, "a zero caller id must not own another user's section")
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err),
		"non-owner hits masquerade as NotFound so section ids do not leak")

	// The row is untouched: the deny happened before the update.
	section, getErr := env.store.WorkspaceSections().GetByID(ctx, sectionID)
	require.NoError(t, getErr)
	assert.Equal(t, before.Position, section.Position, "the denied move must not have written")
}

type failedSectionLock struct{ store.Store }

func (s failedSectionLock) RunInTransaction(ctx context.Context, fn func(store.Store) error) error {
	return s.Store.RunInTransaction(ctx, func(tx store.Store) error { return fn(failedSectionLock{tx}) })
}
func (s failedSectionLock) UserSync() store.UserSyncStore {
	return deniedSectionHead{s.Store.UserSync()}
}

type deniedSectionHead struct{ store.UserSyncStore }

func (deniedSectionHead) EnsureAndLockRev(context.Context, userid.UserID) (uint64, error) {
	return 0, store.ErrInvalidArgument
}

func TestSectionService_RejectsFailedReadLock(t *testing.T) {
	t.Parallel()
	env := setupSectionTest(t)
	svc := service.NewSectionService(failedSectionLock{env.store})
	for _, prefix := range []string{"", "missing"} {
		response, err := svc.ListSections(auth.WithUser(t.Context(), sessionCaller(env.userID)), &leapmuxv1.ListSectionsRequest{IdPrefix: prefix})
		require.Error(t, err)
		assert.Nil(t, response)
	}
}
