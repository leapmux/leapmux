package hub

import "net/http"

// localHandler is the handler of srv for a request that asks for localhost. A
// request of httptest asks for example.com, which a Hub without an owner refuses
// (unclaimedHostGuard).
func localHandler(srv *Server) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Host = "localhost"
		srv.server.Handler.ServeHTTP(w, r)
	})
}
