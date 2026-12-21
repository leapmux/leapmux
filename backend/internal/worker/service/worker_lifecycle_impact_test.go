package service

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/browser"
)

func TestWorkerLifecycleImpact(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupTestService(t)
	inv := &LifecycleInventory{}
	svc.LifecycleInventory = func(context.Context, userid.UserID, string) (*LifecycleInventory, error) { return inv, nil }
	empty, err := svc.inspectWorkerImpact(t.Context())
	require.NoError(t, err)
	require.Empty(t, empty.tabs)
	for i := 0; i < 2048; i++ {
		inv.Tabs = append(inv.Tabs, &v1.TabIdent{TabId: fmt.Sprint(i), TabType: v1.TabType_TAB_TYPE_FILE})
	}
	for _, kind := range []v1.TabType{v1.TabType_TAB_TYPE_IMAGE, v1.TabType_TAB_TYPE_ARTIFACT, v1.TabType_TAB_TYPE_ARTIFACTS, v1.TabType_TAB_TYPE_TERMINAL, v1.TabType_TAB_TYPE_BROWSER} {
		inv.Tabs = append(inv.Tabs, &v1.TabIdent{TabId: kind.String(), TabType: kind})
	}
	manager := newFakeBrowserManager(svc)
	svc.Browsers = manager
	key := browser.SessionKey{TabID: "new", UserID: svc.RegisteredBy()}
	_, err = manager.Session(t.Context(), key)
	require.NoError(t, err)
	impact, err := svc.inspectWorkerImpact(t.Context())
	require.NoError(t, err)
	require.Len(t, impact.tabs, 2054)
	require.False(t, impact.equal(empty))
	manager.sessions["new"] = newFakeBrowserSession(key)
	next, err := svc.inspectWorkerImpact(t.Context())
	require.NoError(t, err)
	require.False(t, impact.equal(next))
	key.UserID = userid.MustNew("foreign")
	manager.sessions["new"] = newFakeBrowserSession(key)
	_, err = svc.inspectWorkerImpact(t.Context())
	require.Error(t, err)
	delete(manager.sessions, "new")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = svc.inspectWorkerImpact(ctx)
	require.Error(t, err)
	inv.Tabs = append(inv.Tabs, inv.Tabs[0])
	_, err = svc.inspectWorkerImpact(t.Context())
	require.Error(t, err)
	svc.LifecycleInventory = func(context.Context, userid.UserID, string) (*LifecycleInventory, error) {
		return nil, context.DeadlineExceeded
	}
	_, err = svc.inspectWorkerImpact(t.Context())
	require.Error(t, err)
}
