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

	// CreateUser seeded all eight: Needs attention, In progress, Archived, Workers (left), Files,
	// Artifacts, Goals & To-dos, Background tasks (right).
	sections := resp.GetSections()
	require.Len(t, sections, 8)

	var hasNeedsAttention, hasInProgress, hasArchived, hasWorkers, hasFiles, hasArtifacts, hasTodos, hasBackgroundTasks bool
	for _, s := range sections {
		switch s.GetSectionType() {
		case leapmuxv1.SectionType_SECTION_TYPE_NEEDS_ATTENTION:
			hasNeedsAttention = true
			assert.Equal(t, "Needs attention", s.GetName())
			assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_LEFT, s.GetSidebar())
		case leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS:
			hasInProgress = true
			assert.Equal(t, "In progress", s.GetName())
			assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_LEFT, s.GetSidebar())
		case leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED:
			hasArchived = true
			assert.Equal(t, "Archived", s.GetName())
			assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_LEFT, s.GetSidebar())
		case leapmuxv1.SectionType_SECTION_TYPE_WORKERS:
			hasWorkers = true
			assert.Equal(t, "Workers", s.GetName())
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
			// UNSPECIFIED and WORKSPACES_CUSTOM are not seeded defaults, so the
			// per-type assertions above do not apply to them.
		}
	}
	assert.True(t, hasNeedsAttention, "missing needs_attention section")
	assert.True(t, hasInProgress, "missing in_progress section")
	assert.True(t, hasArchived, "missing archived section")
	assert.True(t, hasWorkers, "missing workers section")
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
			leapmuxv1.SectionType_SECTION_TYPE_NEEDS_ATTENTION,
			leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS,
			leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED,
			leapmuxv1.SectionType_SECTION_TYPE_WORKERS,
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
		positions[leapmuxv1.SectionType_SECTION_TYPE_NEEDS_ATTENTION],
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
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			resp, callErr := env.client.ListSections(authedReq(ctx,
				&leapmuxv1.ListSectionsRequest{}, bareToken))
			results <- callResult{resp: resp, err: callErr}
		}()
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

// Existing users who already have older default sections plus custom sections
// get only the newly introduced default section(s) inserted in place, keeping
// their existing section IDs and custom sections intact.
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

	// Seed every default EXCEPT Artifacts and Needs attention, plus one custom section.
	// Give In progress and Goals & To-dos older labels to verify name sync during backfill.
	preExisting := []store.CreateWorkspaceSectionParams{
		{ID: "sec-inprog", UserID: owner, Name: "In Progress", Position: "n", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS, Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT},
		{ID: "sec-arch", UserID: owner, Name: "Archived", Position: "nn", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED, Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT},
		{ID: "sec-workers", UserID: owner, Name: "Workers", Position: "nnn", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKERS, Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT},
		{ID: "sec-custom", UserID: owner, Name: "Custom", Position: "nnnn", SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_CUSTOM, Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT},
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
	require.Len(t, got, 9, "all 8 default sections plus the 1 custom section")

	byType := make(map[leapmuxv1.SectionType]*leapmuxv1.Section, len(got))
	for _, s := range got {
		byType[s.GetSectionType()] = s
	}
	assert.Equal(t, "sec-inprog", byType[leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS].GetId())
	assert.Equal(t, "In progress", byType[leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS].GetName())
	assert.Equal(t, "sec-todos", byType[leapmuxv1.SectionType_SECTION_TYPE_TODOS].GetId())
	assert.Equal(t, "Goals & To-dos", byType[leapmuxv1.SectionType_SECTION_TYPE_TODOS].GetName())
	assert.Equal(t, "sec-custom", byType[leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_CUSTOM].GetId())
	assert.Equal(t, "Custom", byType[leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_CUSTOM].GetName())
	assert.Equal(t, "sec-files", byType[leapmuxv1.SectionType_SECTION_TYPE_FILES].GetId())

	art := byType[leapmuxv1.SectionType_SECTION_TYPE_ARTIFACTS]
	require.NotNil(t, art)
	assert.Equal(t, "Artifacts", art.GetName())
	assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_RIGHT, art.GetSidebar())
	assert.Greater(t, art.GetPosition(), "n")
	assert.Less(t, art.GetPosition(), "nn")

	na := byType[leapmuxv1.SectionType_SECTION_TYPE_NEEDS_ATTENTION]
	require.NotNil(t, na)
	assert.Equal(t, "Needs attention", na.GetName())
	assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_LEFT, na.GetSidebar())
	assert.Less(t, na.GetPosition(), "n")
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

func TestSectionService_CreateSection(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)

	// Load the sections CreateUser seeded.
	_, _ = env.client.ListSections(authedReq(context.Background(),
		&leapmuxv1.ListSectionsRequest{}, env.token))

	// Create a custom section.
	resp, err := env.client.CreateSection(authedReq(context.Background(),
		&leapmuxv1.CreateSectionRequest{Name: "My Custom", Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT}, env.token))
	require.NoError(t, err)

	// The whole row, not just the id: the SERVER computes the position, and a
	// client that had to re-derive it would be a second source of truth for the
	// section order.
	created := resp.GetSection()
	require.NotNil(t, created)
	assert.NotEmpty(t, created.GetId())
	assert.Equal(t, "My Custom", created.GetName())
	assert.NotEmpty(t, created.GetPosition())
	assert.Equal(t, leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_CUSTOM, created.GetSectionType())
	assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_LEFT, created.GetSidebar())

	// Verify it appears in the list.
	listResp, _ := env.client.ListSections(authedReq(context.Background(),
		&leapmuxv1.ListSectionsRequest{}, env.token))
	require.Len(t, listResp.GetSections(), 9)
}

func TestSectionService_CreateSection_EmptyName(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)

	_, err := env.client.CreateSection(authedReq(context.Background(),
		&leapmuxv1.CreateSectionRequest{Name: "", Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT}, env.token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

func TestSectionService_RenameSection(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)

	_, _ = env.client.ListSections(authedReq(context.Background(),
		&leapmuxv1.ListSectionsRequest{}, env.token))

	// Create a section first.
	createResp, _ := env.client.CreateSection(authedReq(context.Background(),
		&leapmuxv1.CreateSectionRequest{Name: "Old Name", Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT}, env.token))
	sectionID := createResp.GetSection().GetId()

	// Rename it.
	_, err := env.client.RenameSection(authedReq(context.Background(),
		&leapmuxv1.RenameSectionRequest{SectionId: sectionID, Name: "New Name"}, env.token))
	require.NoError(t, err)

	// Verify the name changed.
	listResp, _ := env.client.ListSections(authedReq(context.Background(),
		&leapmuxv1.ListSectionsRequest{}, env.token))
	for _, s := range listResp.GetSections() {
		if s.GetId() == sectionID {
			assert.Equal(t, "New Name", s.GetName())
			return
		}
	}
	assert.Fail(t, "section not found after rename")
}

// The two built-in workspace sections cannot be renamed or deleted, and this is
// the first coverage of that rule.
//
// The store queries have always carried it as their own `section_type = custom`
// filter, so it HELD -- what it could not do is say which rule refused. A
// built-in and a missing row both came back as zero rows, so both answered
// NotFound with a message that admitted the ambiguity ("not found or not a
// custom section"). The handlers now separate the two, so these assertions are
// about the diagnosis and not about the enforcement.
func TestSectionService_RenameSection_RefusesBuiltIn(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)
	ctx := context.Background()

	for _, sectionType := range []leapmuxv1.SectionType{
		leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS,
		leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED,
		leapmuxv1.SectionType_SECTION_TYPE_ARTIFACTS,
	} {
		sectionID := sectionIDOfType(t, env.store, env.userID, sectionType)

		_, err := env.client.RenameSection(authedReq(ctx,
			&leapmuxv1.RenameSectionRequest{SectionId: sectionID, Name: "Renamed"}, env.token))
		require.Error(t, err, "%v must not be renamable", sectionType)
		assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err),
			"the section exists and the caller owns it; only its state forbids the rename")
		assert.Contains(t, err.Error(), "built-in section")

		// And the row is untouched.
		section, getErr := env.store.WorkspaceSections().GetByID(ctx, sectionID)
		require.NoError(t, getErr)
		assert.NotEqual(t, "Renamed", section.Name)
	}
}

func TestSectionService_DeleteSection_RefusesBuiltIn(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)
	ctx := context.Background()

	for _, sectionType := range []leapmuxv1.SectionType{
		leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS,
		leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_ARCHIVED,
		leapmuxv1.SectionType_SECTION_TYPE_ARTIFACTS,
	} {
		sectionID := sectionIDOfType(t, env.store, env.userID, sectionType)

		_, err := env.client.DeleteSection(authedReq(ctx,
			&leapmuxv1.DeleteSectionRequest{SectionId: sectionID}, env.token))
		require.Error(t, err, "%v must not be deletable", sectionType)
		assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
		assert.Contains(t, err.Error(), "built-in section")

		_, getErr := env.store.WorkspaceSections().GetByID(ctx, sectionID)
		require.NoError(t, getErr, "the section must still be there")
	}
}

// The other half of the split: an id that matches nothing is still NotFound, so
// the two outcomes a single code could not distinguish are now distinguishable.
func TestSectionService_RenameSection_NotFoundOnBogusID(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)

	_, err := env.client.RenameSection(authedReq(context.Background(),
		&leapmuxv1.RenameSectionRequest{SectionId: "section-id-that-does-not-exist", Name: "New Name"}, env.token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
}

// A custom section on the RIGHT sidebar gets a position past that sidebar's
// last section.
//
// The scan used to be hard-coded to the left sidebar, where "between the last
// custom section and Archived" is a well-defined place. The right sidebar has
// neither anchor, so both ends came back empty and every new section fell to
// lexorank.First() -- always "n", colliding with the first built-in section
// already there.
func TestSectionService_CreateSection_RightSidebarAppendsPastTheLast(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)
	ctx := context.Background()

	before := mustListSections(t, env, userid.MustNew(env.userID))
	var lastRightPos string
	for _, sec := range before {
		if sec.Sidebar == leapmuxv1.Sidebar_SIDEBAR_RIGHT {
			lastRightPos = sec.Position
		}
	}
	require.NotEmpty(t, lastRightPos, "the seeded set must put at least one section on the right")

	resp, err := env.client.CreateSection(authedReq(ctx,
		&leapmuxv1.CreateSectionRequest{Name: "Right Custom", Sidebar: leapmuxv1.Sidebar_SIDEBAR_RIGHT}, env.token))
	require.NoError(t, err)
	created := resp.GetSection()
	require.NotNil(t, created)

	assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_RIGHT, created.GetSidebar())
	assert.Greater(t, created.GetPosition(), lastRightPos,
		"a right-sidebar section must sort after the sections already there")

	// Two in a row must not collide either, which is what a First() fallback
	// would produce.
	second, err := env.client.CreateSection(authedReq(ctx,
		&leapmuxv1.CreateSectionRequest{Name: "Right Custom 2", Sidebar: leapmuxv1.Sidebar_SIDEBAR_RIGHT}, env.token))
	require.NoError(t, err)
	assert.NotEqual(t, created.GetPosition(), second.GetSection().GetPosition())
}

func TestSectionService_CreateSection_RejectsUnspecifiedSidebar(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)

	_, err := env.client.CreateSection(authedReq(context.Background(),
		&leapmuxv1.CreateSectionRequest{Name: "Nowhere"}, env.token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err),
		"MoveSection applies the same rule, so a section cannot be created into a sidebar it could not be moved to")
}

func TestSectionService_RenameSection_EmptyName(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)

	_, err := env.client.RenameSection(authedReq(context.Background(),
		&leapmuxv1.RenameSectionRequest{SectionId: "whatever", Name: ""}, env.token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

func TestSectionService_DeleteSection(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)

	_, _ = env.client.ListSections(authedReq(context.Background(),
		&leapmuxv1.ListSectionsRequest{}, env.token))

	// Create a section, then delete it.
	createResp, _ := env.client.CreateSection(authedReq(context.Background(),
		&leapmuxv1.CreateSectionRequest{Name: "Temp Section", Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT}, env.token))
	sectionID := createResp.GetSection().GetId()

	_, err := env.client.DeleteSection(authedReq(context.Background(),
		&leapmuxv1.DeleteSectionRequest{SectionId: sectionID}, env.token))
	require.NoError(t, err)

	// Verify it's gone (back to 8 default sections).
	listResp, _ := env.client.ListSections(authedReq(context.Background(),
		&leapmuxv1.ListSectionsRequest{}, env.token))
	require.Len(t, listResp.GetSections(), 8)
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

func TestSectionService_DeleteSection_WithItems(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)
	ctx := context.Background()

	// Create a workspace so the FK in workspace_section_items is satisfied.
	workspaceID := id.Generate()
	err := env.store.Workspaces().Create(ctx, store.CreateWorkspaceParams{
		ID:          workspaceID,
		OwnerUserID: userid.MustNew(env.userID),
		Title:       "ws for delete test",
		RootNodeID:  id.Generate(),
	})
	require.NoError(t, err)

	// Load the sections CreateUser seeded.
	listResp, err := env.client.ListSections(authedReq(ctx,
		&leapmuxv1.ListSectionsRequest{}, env.token))
	require.NoError(t, err)

	// Create a custom section and assign a workspace to it.
	createResp, err := env.client.CreateSection(authedReq(ctx,
		&leapmuxv1.CreateSectionRequest{Name: "Custom With Items", Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT}, env.token))
	require.NoError(t, err)
	customID := createResp.GetSection().GetId()

	_, err = env.workspaceClient.MoveWorkspace(authedReq(ctx,
		&leapmuxv1.MoveWorkspaceRequest{
			WorkspaceId:          workspaceID,
			SectionId:            customID,
			Position:             "a",
			ExpectedArchiveState: leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE,
		}, env.token))
	require.NoError(t, err)

	// Delete the custom section — items should be moved to "In progress".
	_, err = env.client.DeleteSection(authedReq(ctx,
		&leapmuxv1.DeleteSectionRequest{SectionId: customID}, env.token))
	require.NoError(t, err)

	// Find the "In progress" section ID.
	var inProgressID string
	for _, s := range listResp.GetSections() {
		if s.GetSectionType() == leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS {
			inProgressID = s.GetId()
			break
		}
	}
	require.NotEmpty(t, inProgressID)

	// Verify the workspace was moved to "In progress".
	listResp2, err := env.client.ListSections(authedReq(ctx,
		&leapmuxv1.ListSectionsRequest{}, env.token))
	require.NoError(t, err)
	var found bool
	for _, item := range listResp2.GetItems() {
		if item.GetWorkspaceId() == workspaceID {
			assert.Equal(t, inProgressID, item.GetSectionId())
			found = true
			break
		}
	}
	assert.True(t, found, "workspace should be in 'In progress' section after deleting custom section")
}

// TestDeleteSection_IgnoresAnItemOfASoftDeletedWorkspace pins the emptiness
// probe to the view the relocation loop walks. A soft delete leaves the
// workspace's placement row behind (SoftDeleteAllByUser removes none), and
// ListByUser hides it, so the loop never moves it. A probe that still counted
// it refused the delete with FailedPrecondition for a section the user sees
// as empty.
func TestDeleteSection_IgnoresAnItemOfASoftDeletedWorkspace(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)
	ctx := context.Background()
	owner := userid.MustNew(env.userID)

	createResp, err := env.client.CreateSection(authedReq(ctx,
		&leapmuxv1.CreateSectionRequest{Name: "Holds A Deleted Workspace", Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT}, env.token))
	require.NoError(t, err)
	sectionID := createResp.GetSection().GetId()

	workspaceID := id.Generate()
	require.NoError(t, env.store.Workspaces().Create(ctx, store.CreateWorkspaceParams{
		ID:          workspaceID,
		OwnerUserID: owner,
		Title:       "soon deleted",
		RootNodeID:  id.Generate(),
	}))
	require.NoError(t, env.store.WorkspaceSectionItems().Set(ctx, store.SetWorkspaceSectionItemParams{
		UserID:      owner,
		WorkspaceID: workspaceID,
		SectionID:   sectionID,
		Position:    "n",
	}))
	require.NoError(t, env.store.Workspaces().SoftDeleteAllByUser(ctx, owner))

	_, err = env.client.DeleteSection(authedReq(ctx,
		&leapmuxv1.DeleteSectionRequest{SectionId: sectionID}, env.token))
	require.NoError(t, err, "a section whose only item belongs to a soft-deleted workspace is empty to its user")

	_, err = env.store.WorkspaceSections().GetByID(ctx, sectionID)
	assert.ErrorIs(t, err, store.ErrNotFound, "the section must be gone")
}

// TestSectionService_DeleteSection_ReassignsPositionsOnMerge pins the
// position-uniqueness fix: when a custom section is deleted, its items
// must be appended to "In progress" with FRESH lexorank positions that
// don't collide with the items already there. The buggy bulk-move
// preserved the source items' positions, so any source item at
// lexorank.First() ("n") collided with an in-progress item that also
// sat at "n" (the common case for fresh accounts dragging "the first
// item" into each section). On a tie the SQL planner picked an
// order, and the sidebar shuffled across page refreshes.
func TestSectionService_DeleteSection_ReassignsPositionsOnMerge(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)
	ctx := context.Background()

	// Create two workspaces — one for In progress, one for the custom
	// section that's about to be merged in.
	wsInProgress := id.Generate()
	require.NoError(t, env.store.Workspaces().Create(ctx, store.CreateWorkspaceParams{
		ID:          wsInProgress,
		OwnerUserID: userid.MustNew(env.userID),
		Title:       "ws in progress",
		RootNodeID:  id.Generate(),
	}))
	wsCustom := id.Generate()
	require.NoError(t, env.store.Workspaces().Create(ctx, store.CreateWorkspaceParams{
		ID:          wsCustom,
		OwnerUserID: userid.MustNew(env.userID),
		Title:       "ws custom",
		RootNodeID:  id.Generate(),
	}))

	// Load the seeded sections.
	listResp, err := env.client.ListSections(authedReq(ctx,
		&leapmuxv1.ListSectionsRequest{}, env.token))
	require.NoError(t, err)
	var inProgressID string
	for _, s := range listResp.GetSections() {
		if s.GetSectionType() == leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS {
			inProgressID = s.GetId()
			break
		}
	}
	require.NotEmpty(t, inProgressID)

	// Drag wsInProgress into the In progress section at lexorank.First().
	_, err = env.workspaceClient.MoveWorkspace(authedReq(ctx,
		&leapmuxv1.MoveWorkspaceRequest{
			WorkspaceId:          wsInProgress,
			SectionId:            inProgressID,
			Position:             "n", // lexorank.First()
			ExpectedArchiveState: leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE,
		}, env.token))
	require.NoError(t, err)

	// Create a custom section and drop wsCustom into it at "n" too —
	// the colliding position that the bug exploited.
	createResp, err := env.client.CreateSection(authedReq(ctx,
		&leapmuxv1.CreateSectionRequest{Name: "Custom", Sidebar: leapmuxv1.Sidebar_SIDEBAR_LEFT}, env.token))
	require.NoError(t, err)
	customID := createResp.GetSection().GetId()
	_, err = env.workspaceClient.MoveWorkspace(authedReq(ctx,
		&leapmuxv1.MoveWorkspaceRequest{
			WorkspaceId:          wsCustom,
			SectionId:            customID,
			Position:             "n",
			ExpectedArchiveState: leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE,
		}, env.token))
	require.NoError(t, err)

	// Delete the custom section. wsCustom must land in In progress
	// AND its position must differ from wsInProgress's "n".
	_, err = env.client.DeleteSection(authedReq(ctx,
		&leapmuxv1.DeleteSectionRequest{SectionId: customID}, env.token))
	require.NoError(t, err)

	items, err := env.store.WorkspaceSectionItems().ListByUser(ctx, userid.MustNew(env.userID))
	require.NoError(t, err)
	posByWs := map[string]string{}
	sectionByWs := map[string]string{}
	for _, item := range items {
		posByWs[item.WorkspaceID] = item.Position
		sectionByWs[item.WorkspaceID] = item.SectionID
	}
	assert.Equal(t, inProgressID, sectionByWs[wsInProgress])
	assert.Equal(t, inProgressID, sectionByWs[wsCustom])
	assert.Equal(t, "n", posByWs[wsInProgress], "untouched in-progress item keeps its position")
	assert.NotEqual(t, posByWs[wsInProgress], posByWs[wsCustom],
		"merged item must be reassigned to a unique position")
	assert.Greater(t, posByWs[wsCustom], posByWs[wsInProgress],
		"merged item must sort AFTER existing in-progress items")
}

// TestSectionService_DeleteSection_NotFoundOnBogusID pins the
// NotFound mapping the DeleteSection rewrite preserves: the move loop
// runs inside a transaction whose final `WorkspaceSections().Delete`
// is what decides whether the operation is allowed (custom sections
// only). When the section id doesn't exist (or isn't custom), the
// handler returns CodeNotFound and the entire move loop is rolled
// back atomically — the implementation guarantees this structurally
// via RunInTransaction; this test verifies the user-visible status
// code on the cheapest input that triggers the path (no real items to
// move, but the code path through ListByUserID + the empty move loop +
// the rows=0 Delete still exercises the sentinel-roll-back branch).
func TestSectionService_DeleteSection_NotFoundOnBogusID(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)
	ctx := context.Background()
	_, err := env.client.ListSections(authedReq(ctx,
		&leapmuxv1.ListSectionsRequest{}, env.token))
	require.NoError(t, err)

	_, err = env.client.DeleteSection(authedReq(ctx,
		&leapmuxv1.DeleteSectionRequest{SectionId: "section-id-that-does-not-exist"}, env.token))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err),
		"a delete of a missing section must surface NotFound via the rollback sentinel, not Internal")
}

func TestSectionService_MoveSection(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)

	// Load the seeded sections.
	listResp, _ := env.client.ListSections(authedReq(context.Background(),
		&leapmuxv1.ListSectionsRequest{}, env.token))

	// Find the "In progress" section (should be on left sidebar).
	var inProgressID string
	for _, s := range listResp.GetSections() {
		if s.GetSectionType() == leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_IN_PROGRESS {
			inProgressID = s.GetId()
			assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_LEFT, s.GetSidebar())
		}
	}
	require.NotEmpty(t, inProgressID)

	// Move it to the right sidebar.
	_, err := env.client.MoveSection(authedReq(context.Background(),
		&leapmuxv1.MoveSectionRequest{
			SectionId: inProgressID,
			Sidebar:   leapmuxv1.Sidebar_SIDEBAR_RIGHT,
			Position:  "z",
		}, env.token))
	require.NoError(t, err)

	// Verify it's now on the right sidebar.
	listResp2, _ := env.client.ListSections(authedReq(context.Background(),
		&leapmuxv1.ListSectionsRequest{}, env.token))
	for _, s := range listResp2.GetSections() {
		if s.GetId() == inProgressID {
			assert.Equal(t, leapmuxv1.Sidebar_SIDEBAR_RIGHT, s.GetSidebar())
			assert.Equal(t, "z", s.GetPosition())
		}
	}
}

func TestSectionService_ListSectionsReportsAMovedWorkspace(t *testing.T) {
	t.Parallel()

	env := setupSectionTest(t)

	// Create a workspace (hub-owned) so that the FK in workspace_section_items is satisfied.
	workspaceID := id.Generate()
	err := env.store.Workspaces().Create(context.Background(), store.CreateWorkspaceParams{
		ID:          workspaceID,
		OwnerUserID: userid.MustNew(env.userID),
		Title:       "test workspace",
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
		Title:       "test workspace",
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
			WorkspaceId: workspaceID, SectionId: inProgressID, Position: "a",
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

	// Return by moving back into In progress.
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
// empty ids matched and granted Move/Delete on a blank-owner row. It now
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

	sectionID := id.Generate()
	require.NoError(t, env.store.WorkspaceSections().Create(ctx, store.CreateWorkspaceSectionParams{
		ID: sectionID, UserID: userid.MustNew(env.userID), Name: "real-owned", Position: "n",
		SectionType: leapmuxv1.SectionType_SECTION_TYPE_WORKSPACES_CUSTOM,
		Sidebar:     leapmuxv1.Sidebar_SIDEBAR_LEFT,
	}))

	// A UserInfo whose ID never got minted -- the zero value.
	zeroCaller := auth.WithUser(ctx, &auth.UserInfo{Username: "nobody"})
	_, err := service.NewSectionService(env.store).MoveSection(zeroCaller,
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
	assert.Equal(t, "n", section.Position, "the denied move must not have written")
}
