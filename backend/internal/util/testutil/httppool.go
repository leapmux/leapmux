package testutil

import "net/http"

// ProtectDefaultHTTPPool stops the Close of one httptest.Server from failing a
// request of another parallel test.
//
// Close closes the idle connections of http.DefaultTransport, which every client
// without its own Transport shares. net/http returns a connection to the idle
// pool BEFORE it delivers a response without a body. A Close at that moment
// fails the request with "http: CloseIdleConnections called".
//
// The function sends each plain HTTP request of http.DefaultTransport through a
// private clone, whose pool Close cannot reach. http.DefaultTransport stays an
// *http.Transport, because some production code asserts that type, and a clone
// of it does not inherit the registration. Each test server still closes its
// own idle connections, so the private pool keeps none to a closed server.
//
// Call it once from TestMain, before any test runs: it changes the whole test
// binary, and a second call panics.
func ProtectDefaultHTTPPool() {
	shared := http.DefaultTransport.(*http.Transport)
	shared.RegisterProtocol("http", shared.Clone())
}
