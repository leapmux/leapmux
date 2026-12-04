package browser

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// AboutBlank is the one URL outside http and https that a browser tab may
// open: the empty page of a tab that a user opened without a URL.
const AboutBlank = "about:blank"

// ErrURLNotAllowed is the error of a URL that URLAllowed refuses.
var ErrURLNotAllowed = errors.New("the URL is not allowed in a browser tab")

// URLAllowed is the one URL rule of browser tabs. It applies to every URL that
// a caller gives (a tab's payload, goto, open, page new) and to the URL that
// the Worker stores: an http or https URL that parses with a host, or exactly
// about:blank. javascript:, file:, data:, chrome: and every other scheme are
// refused.
func URLAllowed(raw string) error {
	if raw == AboutBlank {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("%w: %q does not parse: %v", ErrURLNotAllowed, raw, err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return fmt.Errorf("%w: %q must be an http or https URL, or about:blank", ErrURLNotAllowed, raw)
	}
	if u.Opaque != "" || u.Hostname() == "" {
		return fmt.Errorf("%w: %q has no host", ErrURLNotAllowed, raw)
	}
	return nil
}
