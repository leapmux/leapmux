package hubtransport

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/leapmux/leapmux/locallisten"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLocalDialBudgetDoesNotExpireTheRequest(t *testing.T) {
	const budget = 30 * time.Second
	const slowDial = 75 * time.Second
	for _, tc := range []struct {
		name  string
		http2 bool
		timed bool
	}{
		{name: "leaves an ordinary HTTP/2 dial alone", http2: true},
		{name: "limits the opted in HTTP/1 dial", timed: true},
		{name: "limits the opted in HTTP/2 dial", http2: true, timed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				late := errors.New("fixture socket remained busy")
				dial := localSocketDialWithBudget(func(ctx context.Context) (net.Conn, error) {
					select {
					case <-ctx.Done():
						return nil, ctx.Err()
					case <-time.After(slowDial):
						return nil, late
					}
				})
				protocols := new(http.Protocols)
				protocols.SetHTTP1(!tc.http2)
				protocols.SetUnencryptedHTTP2(tc.http2)
				client := &http.Client{Transport: &http.Transport{
					DialContext: locallisten.HTTPDialContext(dial),
					Protocols:   protocols,
				}}
				ctx := t.Context()
				if tc.timed {
					ctx = WithLocalDialTimeout(ctx, budget)
				}
				request, err := http.NewRequestWithContext(ctx, http.MethodPost, locallisten.LocalConnectURL, nil)
				require.NoError(t, err)
				started := time.Now()
				_, err = client.Do(request)
				if tc.timed {
					require.ErrorIs(t, err, context.DeadlineExceeded)
					assert.Equal(t, budget, time.Since(started))
				} else {
					require.ErrorIs(t, err, late)
					assert.Equal(t, slowDial, time.Since(started))
				}
				assert.NoError(t, request.Context().Err())
			})
		})
	}
}
