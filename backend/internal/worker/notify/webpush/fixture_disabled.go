//go:build !setup_e2e

package webpush

import (
	"net/http"
	"net/url"
)

func parseFixtureEndpoint(string) (*url.URL, bool) { return nil, false }

func fixturePushClient(*url.URL) *http.Client { return nil }
