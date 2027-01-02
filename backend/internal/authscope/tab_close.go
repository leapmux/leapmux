package authscope

import leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"

// TabCloseScope is the resource permission required to close a tab.
func TabCloseScope(tabType leapmuxv1.TabType) leapmuxv1.Scope {
	switch tabType {
	case leapmuxv1.TabType_TAB_TYPE_AGENT:
		return leapmuxv1.Scope_SCOPE_AGENT_WRITE
	case leapmuxv1.TabType_TAB_TYPE_ARTIFACT, leapmuxv1.TabType_TAB_TYPE_ARTIFACT_GROUP:
		return leapmuxv1.Scope_SCOPE_ARTIFACT_WRITE
	case leapmuxv1.TabType_TAB_TYPE_TERMINAL:
		return leapmuxv1.Scope_SCOPE_TERMINAL_WRITE
	case leapmuxv1.TabType_TAB_TYPE_FILE, leapmuxv1.TabType_TAB_TYPE_IMAGE:
		return leapmuxv1.Scope_SCOPE_FILE_READ
	case leapmuxv1.TabType_TAB_TYPE_ARTIFACTS:
		return leapmuxv1.Scope_SCOPE_ARTIFACT_READ
	case leapmuxv1.TabType_TAB_TYPE_BROWSER:
		return leapmuxv1.Scope_SCOPE_BROWSER_WRITE
	case leapmuxv1.TabType_TAB_TYPE_COMPUTER:
		return leapmuxv1.Scope_SCOPE_COMPUTER_WRITE
	case leapmuxv1.TabType_TAB_TYPE_USAGE, leapmuxv1.TabType_TAB_TYPE_SIDE_CHATS,
		leapmuxv1.TabType_TAB_TYPE_PREVIOUS_ATTEMPT, leapmuxv1.TabType_TAB_TYPE_OVERVIEW, leapmuxv1.TabType_TAB_TYPE_SEARCH:
		return leapmuxv1.Scope_SCOPE_AGENT_READ
	case leapmuxv1.TabType_TAB_TYPE_MEMORY:
		return leapmuxv1.Scope_SCOPE_MEMORY_READ
	case leapmuxv1.TabType_TAB_TYPE_AUTOMATION:
		return leapmuxv1.Scope_SCOPE_AUTOMATION_READ
	default:
		return leapmuxv1.Scope_SCOPE_NEVER
	}
}
