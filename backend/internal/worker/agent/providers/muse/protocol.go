package muse

// These item kinds supply worker state and never persist as transcript rows.
const (
	museItemSubagent          = "subagent"
	museItemReminderChild     = "reminderChild"
	museItemToolCallArguments = "toolCallArguments"
)

// Muse reports whether an input starts a turn or enters its queue.
const (
	museDispositionStarted = "started"
	museDispositionQueued  = "queued"
)

// Muse reports these goal states in session/goalChanged.
const (
	museGoalActive        = "active"
	museGoalPaused        = "paused"
	museGoalBlocked       = "blocked"
	museGoalUsageLimited  = "usage_limited"
	museGoalBudgetLimited = "budget_limited"
	museGoalComplete      = "complete"
)

// These commands have only a Go reader. Shared native events live in the contract.
const (
	methodInitialize          = "initialize"
	methodInitialized         = "initialized"
	methodSessionStart        = "session/start"
	methodSessionFork         = "session/fork"
	methodSessionResume       = "session/resume"
	methodSessionRead         = "session/read"
	methodSessionList         = "session/list"
	methodTurnStart           = "turn/start"
	methodTurnSteer           = "turn/steer"
	methodTurnInterrupt       = "turn/interrupt"
	methodSessionCompact      = "session/compact"
	methodSetModel            = "session/setModel"
	methodSetEffort           = "session/setReasoningEffort"
	methodSetApprovalMode     = "session/setApprovalMode"
	methodModelList           = "model/list"
	methodUsageRead           = "usage/read"
	methodUsageRefresh        = "usage/refresh"
	methodAccountRead         = "account/read"
	methodApprovalDecide      = "approval/decide"
	methodApprovalListPending = "approval/listPending"
	methodUserInputAnswer     = "userInput/answer"
	methodUserInputCancel     = "userInput/cancel"
	methodGoalSet             = "goal/set"
	methodGoalClear           = "goal/clear"
	methodGoalPause           = "goal/pause"
	methodGoalResume          = "goal/resume"
	methodViewSubscribe       = "view/subscribe"
	methodViewUnsubscribe     = "view/unsubscribe"
	methodViewPage            = "view/page"
	methodLogStreams          = "log/streams"
	methodLogSubscribe        = "log/subscribe"
	methodLogUnsubscribe      = "log/unsubscribe"
	methodLogPage             = "log/page"
	methodItemReadOutput      = "item/readOutput"
	methodChildSend           = "subagent/sendMessage"
	methodChildFollowup       = "subagent/followupTask"
	methodChildInterrupt      = "subagent/interrupt"
	methodChildReadResult     = "subagent/readResult"
	methodMCPStartupNotices   = "mcpServer/readStartupNotices"
	methodProfileList         = "permissionProfile/list"
	methodSetProfile          = "session/setPermissionProfile"
)

const (
	methodTurnStarted                     = "turn/started"
	methodSessionStarted                  = "session/started"
	methodSessionClosed                   = "session/closed"
	methodSessionStatusChanged            = "session/statusChanged"
	methodSessionModelChanged             = "session/modelChanged"
	methodSessionEffortChanged            = "session/reasoningEffortChanged"
	methodSessionApprovalChanged          = "session/approvalModeChanged"
	methodSessionGoalChanged              = "session/goalChanged"
	methodViewGap                         = "view/gap"
	methodLogGap                          = "log/gap"
	methodSessionBranchChanged            = "session/branchChanged"
	methodSessionNameChanged              = "session/nameChanged"
	methodSessionPermissionProfileChanged = "session/permissionProfileChanged"
	methodSessionViewHealthChanged        = "session/viewHealthChanged"
	methodTurnRetracted                   = "turn/retracted"
	methodTurnUnqueued                    = "turn/unqueued"
	methodTurnForegroundCompleted         = "turn/foregroundCompleted"
	methodTurnModelAttemptStarted         = "turn/modelAttemptStarted"
	methodSkillChanged                    = "skill/changed"
	methodAccountChanged                  = "account/changed"
	methodAccountLoginCompleted           = "account/loginCompleted"
	methodMcpOAuthLoginCompleted          = "mcpServer/oauthLoginCompleted"
	methodSessionListChanged              = "session/listChanged"
	// methodApprovalReviewing starts the review of an approval by the model of the
	// :auto-review profile. A person sees the approval only after the model escalates it.
	methodApprovalReviewing = "approval/reviewing"
)

// The words of an approval that the model of the :auto-review profile reviews.
const (
	// approvalResolvedByJudge is the resolvedBy of an approval/resolved frame whose
	// decision that model made.
	approvalResolvedByJudge = "llmJudge"
	// approvalChangeReviewStarted and approvalChangeReviewCompleted are the change.kind
	// of an approval/updated frame that reports the progress of that model.
	approvalChangeReviewStarted   = "reviewStarted"
	approvalChangeReviewCompleted = "reviewCompleted"
)
