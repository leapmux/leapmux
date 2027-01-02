package audit

// identityComparisonSites classifies every function IN THE REPOSITORY that
// compares a caller identity against a stored one -- `userid.UserID.Matches` or
// `auth.IsOwner`. The value identifies the test that pins its zero-id denial.
//
// Keys are directory- and receiver-qualified ("dir.(*Recv).Method"). The
// directory rather than the package NAME is load-bearing: internal/hub/service
// and internal/worker/service are both `package service`, so a name-keyed table
// would apply a hub-side entry to a worker-side function.
//
// This is the counterpart to hub/auth's zeroUserIDDenyFuncs net, and it is
// keyed on the COMPARISON rather than on a parameter type on purpose. Several
// of the decisions below take their identity from the request context rather
// than a parameter -- the delegation-mint handler, for one -- so a
// parameter-keyed table would not classify them, and the net would read as
// complete while missing the sharpest sites. Keying on the comparison follows
// the rule instead of the signature.
//
// TestRepoInvariants fails on any comparison whose enclosing function is not
// listed here, AND on any listed test that no longer exists -- so neither
// adding an unguarded comparison nor deleting the coverage for an existing one
// can pass silently.
//
// internal/hub/auth is IN scope, despite having its own fixture-driven net.
// That net keys off exported functions carrying an identity PARAMETER, so
// neither table covered the package's three eviction-path comparisons --
// unexported, and taking a bare `userID string`. They are the sites where
// getting it wrong is worst: see the eviction-polarity block below.
var identityComparisonSites = map[string]string{
	// Failover transfers; the inventory and IPC token must belong to the same owner.
	"internal/worker/service.(*Service).failoverInventory":         "TestFailoverInventoryRefusesMissingAndChangedOwners",
	"internal/worker/controlipc.(*TokenStore).RewriteCallingAgent": "TestTokenStore_RewriteRefusesUnmintedOwner",

	"internal/hub/service.(layoutScope).matches":                  "TestLayoutCheckpointRequiresOwner",
	"internal/hub/service.(*layoutCheckpoints).lookup":            "TestLayoutCheckpointRequiresOwner",
	"internal/worker/service.(PrivateSubscribeOptions).canResume": "TestPrivateCheckpointRequiresOwner",
	"internal/worker/service.(*privateCheckpoints).claim":         "TestPrivateCheckpointRequiresOwner",
	"internal/worker/service.(*Service).prepareCheckoutPin":       "TestPrivateLocationRefusesZeroOwner",
	"internal/worker/service.(*Service).ReconcileCheckoutPins":    "TestPrivateLocationRefusesZeroOwner",
	// Scratch creation checks the registered owner before creating any files.
	"internal/worker/service.(*Service).createScratchWithHooks": "TestScratchCreationRefusesZeroAndForeignOwners",
	// Recovery accepts only a nonzero row owner matching the delivered Worker identity.
	"internal/worker/service.(*Service).resumeTabCreation": "TestCreationRecovery_RejectsZeroAndForeignStoredOwners",
	// The account store shows and sends only the objects of the present owner.
	"internal/worker/accountstore.sameOwner": "TestStore_BeforeItKnowsItsOwner",
	// The cancellation of a Browser or Computer call requires a matching, nonzero owner.
	"internal/worker/service.(*tabLifetime).cancelUses": "TestBrowserCancellationRequiresMatchingOwner",
	// The interactive-input fast path validates the cached row owner before it
	// registers a write use, so a zero caller must not reach a tab owned by
	// nobody or by someone else.
	"internal/worker/service.(*tabLifetime).beginFastInputUse": "TestBrowserInputRequiresMatchingOwner",
	"internal/worker/service.browserSessionOwnedBy":            "TestBrowserSessionRequiresMatchingOwner",
	// Persistent browser profile management requires a live direct owner matching the Worker's registered owner.
	"internal/worker/service.(*Service).isBrowserProfileOwner": "TestBrowserProfileLifecycle",
	// Live direct account procedures require the live direct owner matching the Worker's registered owner before decoding.
	"internal/worker/service.refuseNonLiveDirectAccount": "TestEveryOwnerOnlyMethodRefusesAnUndecodablePayloadInItsShape",
	// External notification dispatch and messaging listeners match the active owner with MatchesUser/Matches (zero rejects).
	"internal/worker/notify.(*Dispatcher).run":                              "TestDispatcherSendsOnlyALinkForSecretPrompts",
	"internal/worker/notify/messaging.(*Manager).reconcile":                 "TestMessagingCandidateAndActionRouting",
	"internal/worker/service.(*Service).isNotificationAdmin":                "TestNotificationChannel_AccessControlEnforcesLiveDirectAdmin",
	"internal/worker/service.(*Service).requireAuthenticatedListenerOrigin": "TestNotificationChannel_ResolveMessagingActionAuthorizationAndLeaseLock",
	// Computer tab agent binding checks Worker ownership before verifying the target agent.
	"internal/worker/service.(*Service).checkComputerBinding": "TestComputer_BindingAndDelegatedActorSecurity",
	// ---- hub/service: grant polarity (false means "deny") ----

	// Workspace access is owner-only, and this is the single door onto it.
	"internal/hub/service.loadOwnedWorkspaceOr403": "TestZeroCallerCannotLoadBlankOwnedWorkspace",
	// Decides whether the credential-issued notice reads as an ALARM ("an
	// administrator issued this, you did not authorize it") or as a receipt.
	// Not a grant: it picks the wording of a mail the hub already decided to
	// send. It fails closed -- a blank id keeps the alarm -- because the
	// stronger notice is the safe answer for an actor the hub cannot identify.
	"internal/hub/service.issuedByAnotherPerson": "TestIssuedByAnotherPerson_BlankIdKeepsTheAlarm",
	// The package's other resource-ownership predicate.
	"internal/hub/service.requireOwnedSection": "TestMoveSectionDeniesZeroCallerOnBlankOwnedSection",
	// Every change of a workspace locks its row and checks the owner inside that lock,
	// so it does not use the loader above. TestDeleteWorkspaceRefusesZeroAndForeignCallers
	// pins the same denial for the deletion.
	"internal/hub/service.lockOwnedWorkspace": "TestWorkspaceMutationRefusesZeroOwner",
	// A repeated create returns the workspace of the first call only to its owner.
	"internal/hub/service.(*WorkspaceService).createdWorkspace": "TestWorkspaceMutationRefusesZeroOwner",
	// Decides whether a request may see one registered app. A PRIVATE app is
	// visible to its owner alone, so a zero caller must resolve none: an
	// unauthenticated stage (the device-code first hop) reaches hub-wide apps
	// and nothing else, which is exactly what a blank comparison would break.
	"internal/hub/service.(*OAuthServerHandler).resolveApp": "TestResolveApp_ZeroCallerReachesNoPrivateApp",
	// Decides whether a caller may EDIT one registered app. It is the early
	// refusal with a message; the store statement carries the same predicate,
	// so this is the second of two independent checks rather than the only one.
	"internal/hub/service.assertAppOwner": "TestAssertAppOwner_ZeroCallerOwnsNothing",
	// Decides whether a caller may end one session. Somebody else's session
	// answers as an absent one does.
	"internal/hub/service.(*UserService).RevokeMySession": "TestRevokeMySessionDeniesZeroCaller",
	// Decides whether a caller may reuse an already-registered channel.
	"internal/hub/service.userCanUseChannel": "TestUserCanUseChannelRequiresMatchingIdentity",
	// Decides whether a delegation token may be minted for a worker. The id is
	// minted (and a blank one 403'd) before the comparison, so again the listed
	// test pins the boundary rather than the comparison behind it.
	"internal/hub/service.(*WorkerDelegationHandler).handleMint": "TestWorkerDelegation_Mint_RejectsBlankUserID",
	// The mint's second, independent ownership check: the tab-propagation poll
	// re-verifies that the row it waits on is the caller's own, so the
	// mint's safety does not rest solely on the user_id predicate in a SQL file
	// three packages away. It was previously a raw `row.UserID == userID.String()`
	// -- fail-OPEN for blank-vs-blank, and invisible here, because a .String()
	// unwrap defeats the detector.
	"internal/hub/service.(*WorkerDelegationHandler).waitForTabOwnership": "TestWorkerDelegation_Mint_RejectsForeignOwnerTabRow",
	// Admission locks the key's preflight owner, then checks the consumed key
	// still belongs to that owner. A blank or changed creator must not pass.
	"internal/hub/service.(*WorkerConnectorService).Register": "TestRegisterRefusesAConsumedKeyWithAnotherCreator",
	// Decides whether a Worker may delete a workspace, or read its state. The token of the
	// Worker gives the owner.
	"internal/hub/service.isAutomationWorkspaceOf": "TestIsAutomationWorkspaceOf_RefusesABlankIdentity",
	// In-memory device authorization and WebAuthn ceremony invalidation/eviction paths.
	"internal/hub/service.(*invalidationGuard).matches":                                             "TestMemoryDeviceAuthorizationStore_TwoPhaseInvalidateAndDelete",
	"internal/hub/service.(*MemoryDeviceAuthorizationStore).CommitInvalidate":                       "TestMemoryDeviceAuthorizationStore_TwoPhaseInvalidateAndDelete",
	"internal/hub/service.(*MemoryDeviceAuthorizationStore).ConsumeApprovedForUserBeforeGeneration": "TestMemoryDeviceAuthorizationStore_ConsumeApprovedForUserBeforeGeneration",
	"internal/hub/webauthn.(*SessionStore).DeleteByUserBeforeGeneration":                            "TestSessionStore_DeleteByUserBeforeGeneration",
	// Only the account that started a step-up may end it.
	"internal/hub/webauthn.(*Service).FinishElevation": "TestFinishElevation_RefusesAnotherCallerAndABlankOne",

	// ---- hub/layout: grant polarity ----

	// Layout snapshot, command execution, and Worker tab publication/close
	// operations refuse zero and foreign owners on every workspace ownership check.
	"internal/hub/layout.BuildSnapshotWithPreloaded":                "TestEngine_SecurityChecks",
	"internal/hub/layout.(*batchExecContext).lockAndCacheWorkspace": "TestEngine_SecurityChecks",
	"internal/hub/layout.(*batchExecContext).checkWorkspaceAccess":  "TestEngine_SecurityChecks",
	"internal/hub/layout.(*Engine).ReplacePublishedTab":             "TestReplacePublishedTab_PreservesPlacementAndReplaysAfterRetirement",
	"internal/hub/layout.(*Engine).PublishTab":                      "TestEngine_PublicationAndInventory",
	"internal/hub/layout.(*Engine).CancelTabPublication":            "TestEngine_PublicationAndInventory",
	"internal/hub/layout.(*Engine).PlaceNativeAgentTab":             "TestEngine_PublicationAndInventory",
	"internal/hub/layout.(*Engine).CloseArtifactViewer":             "TestEngine_PublicationAndInventory",
	"internal/hub/layout.revokeArtifactViewerInTx":                  "TestEngine_PublicationAndInventory",

	// ---- hub/store ----

	// The store's own ownership helper, invisible to this rule while it was
	// scoped to hub/service. Its Matches has no prologue in front of it, so the
	// empty-vs-empty refusal is the only thing guarding a blank registrant.
	"internal/hub/store.GetOwnedWorker": "TestGetOwnedWorker_EmptyUserIDDenied",
	// Every viewer placement, move and workspace deletion locks its workspaces
	// here. A zero owner locks nothing, and another user's workspace reads as
	// absent.
	"internal/hub/store.LockArtifactViewerWorkspaces": "TestLockArtifactViewerWorkspacesRefusesZeroAndForeignOwners",

	// ---- hub/auth: grant polarity ----

	// The shared owner predicate every workspace read funnels through, plus the
	// predicates that call it and the worker-ownership twin. All are exported
	// and all are cases in hub/auth's fixture-driven net, which seeds a real
	// owner and asserts both the deny and the owner-side control.
	//
	// IsOwner is the canonical comparison the rest route through, but routing
	// through it does NOT excuse a caller from this table: isIdentityComparison
	// counts a CALL to auth.IsOwner as an identity comparison in its own right,
	// exactly as it counts the userid.Matches inside IsOwner. So the three
	// predicates that call it -- WorkspaceCanAccess, WorkspaceReadableByUsers,
	// WorkspacesReadableByUser -- are detected sites and must each be listed.
	// Deleting one as "duplicating IsOwner" does not de-duplicate anything; it
	// fails TestRepoInvariants with an unclassified-comparison error.
	"internal/hub/auth.IsOwner":                   "TestZeroUserIDDenies",
	"internal/hub/auth.WorkspaceCanAccess":        "TestZeroUserIDDenies",
	"internal/hub/auth.WorkspaceReadableByUsers":  "TestZeroUserIDDenies",
	"internal/hub/auth.WorkspacesReadableByUser":  "TestZeroUserIDDenies",
	"internal/hub/auth.WorkerCanUse":              "TestZeroUserIDDenies",
	"internal/hub/auth.ResolveStampedWorkerScope": "TestZeroUserIDDenies",

	// ---- hub/auth: EVICTION polarity (false means "do not revoke") ----
	//
	// These three are the reason this package is no longer exempt. Matches is
	// tuned for grants, so on an eviction path its false is a fail-OPEN: a blank
	// id would skip every cached session, bearer, and lease and report a
	// revocation that evicted nothing. What keeps the polarity right is the
	// hand-written `userID == ""` prologue on the exported entrypoint -- not the
	// type -- and deleting that prologue as "redundant with userid.UserID" used
	// to leave the whole suite passing.
	"internal/hub/auth.(*AuthContextRegistry).RevokeUserAuthContextAtGeneration": "TestBlankUserIDRevocationEvictsNothingAndBumpsNoGeneration",
	"internal/hub/auth.(*AuthContextRegistry).evictSessionsByUserGeneration":     "TestBlankUserIDRevocationEvictsNothingAndBumpsNoGeneration",
	"internal/hub/auth.(*AuthContextRegistry).evictBearersByUserGeneration":      "TestBlankUserIDRevocationEvictsNothingAndBumpsNoGeneration",

	// The relay-disconnect sweep. Not a grant: it selects which channels a
	// disconnecting connection takes down with it. The polarity still matters
	// and still points the same way -- a raw `ch.UserID != userID` counted
	// blank-vs-blank as a match, so an unidentified caller would sweep
	// every blank-owner channel; Matches refuses instead.
	"internal/hub/channelmgr.(*Manager).UnbindUserAndCleanup": "TestUnbindUserAndCleanup_BlankUserClosesNothing",

	// ---- worker/service: grant polarity ----
	//
	// Both of these compare two TYPED ids rather than a typed one against a
	// string, so they called UserID.Equal -- and while that method
	// was called Equal the net could not see them. `Equal` is Go's most
	// overloaded method name, so no syntax-level rule can tell a UserID
	// comparison from a time.Time one, and this rule therefore did not scan it
	// at all. The worker-side ownership gate, the sharpest decision in the whole
	// worker process, was outside the net for that reason alone. Renaming the
	// method MatchesUser is what brought both sites in; see userid.MatchesUser.

	// The machine-scoped gate: only the worker's owner may reach the filesystem,
	// git, tunnel, and sysinfo families. A zero id on EITHER side must refuse,
	// because an unpopulated RegisteredBy and an unnamed caller are the same
	// empty string.
	//
	// One entry: the owner gate (accessRefusal) delegates the
	// comparison here for unary and streaming methods alike, and differs between
	// them only in how it encodes the refusal, so this is the single place that
	// makes the decision.
	"internal/worker/service.callerIsWorkerOwner":              "TestOwnerGateRefusesEmptyIdentities",
	"internal/worker/service.(*Service).agentLaunchStatus":     "TestAgentLaunchStatusUsesTheExactAdmittedTypeAndWorker",
	"internal/worker/service.(*Service).inspectCloseCheckouts": "TestInspectTabsCloseRespectsOwnerAndFileReferencesInPrimaryCheckout",
	// The cleanup of old runs closes the files and the pages of the present owner only.
	"internal/worker/service.(*AutomationEngine).viewsOfFolder": "TestAutomationCleanup_TheViewsOfAnotherOwner",
	// A reviewed Git selection grants one destructive action, so it must refuse
	// a zero identity on either side: an unnamed caller must not consume a
	// stored selection, and a selection that was stored for no owner must
	// authorize nobody. Renew applies the same checks as read, so a zero
	// caller must not extend a selection either.
	"internal/worker/service.(*reviewedGitSelections).read":        "TestReviewedGitSelectionsRejectZeroOwners",
	"internal/worker/service.(*reviewedGitSelections).renew":       "TestReviewedGitSelectionsRejectZeroOwners",
	"internal/worker/service.(*Service).closeRetiredTabWithCaller": "TestTabRetirementWorkspaceCleanupRequiresProofBeforeRevoking",
	// The artifact gates admit only the Worker owner, on top of the dispatcher's
	// owner gate. The publication commits compare again because the owner can
	// change between admission and commit. A zero id on either side refuses.
	"internal/worker/service.(*Service).ArtifactRelayRefusal":            "TestArtifactGatesRefuseZeroAndForeignIdentities",
	"internal/worker/service.(*Service).authorizeArtifactCallerIdentity": "TestArtifactGatesRefuseZeroAndForeignIdentities",
	"internal/worker/service.(*Service).authorizeArtifactPublisher":      "TestArtifactGatesRefuseZeroAndForeignIdentities",
	"internal/worker/service.(*Service).directArtifactPrincipal":         "TestArtifactGatesRefuseZeroAndForeignIdentities",
	"internal/worker/service.(*Service).runTerminalPublication":          "TestArtifactGatesRefuseZeroAndForeignIdentities",
	"internal/worker/service.(*Service).runAgentPublication":             "TestArtifactGatesRefuseZeroAndForeignIdentities",
	"internal/worker/service.(*Service).discoverArtifacts":               "TestArtifactGatesRefuseZeroAndForeignIdentities",
	"internal/worker/service.(*Service).listMessageArtifacts":            "TestArtifactGatesRefuseZeroAndForeignIdentities",
	"internal/worker/service.(*Service).stageArtifactDiscovery":          "TestArtifactGatesRefuseZeroAndForeignIdentities",
	// A staged discovery transfer belongs to the caller that started it.
	"internal/worker/service.(*stagedUploadManager).authorizedUploadLocked": "TestArtifactDiscoveryStageRefusesZeroAndForeignOwners",
	// A viewer revocation proof must name this Worker's current owner.
	"internal/worker/service.(*Service).applyArtifactViewerProofs": "TestArtifactViewerProofRefusesZeroAndForeignOwners",

	// Cursor history uses the owner fixed when this journal generation starts.
	"internal/worker/eventjournal.(*Journal).OwnedBy": "TestJournalOwnerRejectsZeroDifferentAndRevokedIdentities",
	// Not a grant: it decides whether the Hub pushed a DIFFERENT owner than the
	// one already recorded. A different owner is logged, and its outcome makes
	// bootstrap's nudgeOnNewOwner start a reconcile pass, whose cost is a
	// ListOwnedTabsForWorker round trip. It appears here because the comparison
	// is the same one, and because the guard that keeps it correct -- refusing an
	// empty push rather than storing it -- is what stops the gate above from
	// ever comparing against a blank owner.
	"internal/worker/service.(*Service).ApplyWorkerIdentity": "TestApplyWorkerIdentityIgnoresEmptyOwner",
	// Seed path: ignores a zero owner and invalidates pending lifecycle reviews
	// when the seeded owner differs from the currently stored one.
	"internal/worker/service.(*Service).SetRegisteredBy": "TestSetRegisteredByIgnoresZeroOwner",
	// Reviewed Worker lifecycle admission requires the exact nonzero reviewing
	// owner and refuses zero or foreign callers as stale.
	"internal/worker/service.(*Service).applyWorkerReview": "TestApplyWorkerReviewRefusesZeroAndForeignCallers",
	// Lifecycle impact inspection verifies that live Quake terminals and browser
	// sessions belong to the Worker's nonzero owner, refusing incomplete impact
	// for zero or foreign owners.
	"internal/worker/service.(*Service).inspectWorkerImpact": "TestInspectWorkerImpactRefusesZeroAndForeignOwners",
	// Not a grant: it decides whether to report the owner's username for the
	// token's user, and a false positive would only print another account's
	// name. The zero-refusing comparison keeps an undelivered owner from
	// matching an unnamed caller.
	"internal/worker/service.(*Service).OwnerUsername": "TestOwnerUsernameAnswersOnlyTheOwner",
	// Search engine and handlers require a matching, nonzero owner before querying or mutating indexes.
	"internal/worker/service.(*SearchEngine).ownerMatchesLocked": "TestSearchOwnerGatesRefuseZeroAndForeignOwners",
	"internal/worker/service.(*Service).ensureSearchOwnerReady":  "TestSearchOwnerGatesRefuseZeroAndForeignOwners",
	// The reap gate, and the most destructive comparison in either process: a
	// false negative here closes a live agent/terminal and drops a worktree
	// link. It decides whether an ABSENCE from the hub's owner-scoped response
	// may count as an orphan for this local row. It was previously spelled as
	// a bespoke `ownerScope.covers` (`s.owner != "" && s.owner == userID`) --
	// semantically identical to Matches, but a hand-written twin that no
	// syntax-level rule could recognise, so the sharpest decision in the worker
	// sat outside this net while appearing to be inside it.
	"internal/worker/service.(*OrphanReconciler).reconcileTabPayloads": "TestOrphanReconciler_FileTab_SharedTabIDStaysWithItsOwner",
}
