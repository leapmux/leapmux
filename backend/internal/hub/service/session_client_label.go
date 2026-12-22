package service

import "strings"

// unknownSessionClient is the label of a session whose client sent no
// user agent at all.
const unknownSessionClient = "Unknown browser or app"

// userAgentToken maps one marker of a browser's user agent to the name that a
// person knows.
type userAgentToken struct {
	marker string
	name   string
}

// userAgentBrowsers is ORDERED, because browsers claim to be each other. Every
// Chromium browser also sends "Chrome/", and Chrome and Edge on iOS also send
// "Safari/", so a more specific marker must come first.
var userAgentBrowsers = []userAgentToken{
	{"Edg/", "Microsoft Edge"},
	{"EdgA/", "Microsoft Edge"},
	{"EdgiOS/", "Microsoft Edge"},
	{"OPR/", "Opera"},
	{"SamsungBrowser/", "Samsung Internet"},
	{"FxiOS/", "Firefox"},
	{"Firefox/", "Firefox"},
	{"CriOS/", "Chrome"},
	{"Chrome/", "Chrome"},
	{"Safari/", "Safari"},
}

// userAgentSystems is ORDERED for the same reason: an iPhone sends "like Mac
// OS X", and Android sends "Linux".
var userAgentSystems = []userAgentToken{
	{"iPhone", "iPhone"},
	{"iPad", "iPad"},
	{"Android", "Android"},
	{"CrOS", "ChromeOS"},
	{"Windows", "Windows"},
	{"Macintosh", "macOS"},
	{"Linux", "Linux"},
}

// sessionClientLabel states a session's client in words, such as "Chrome on
// macOS". A browser sends a user agent of a hundred characters that a person
// cannot compare, and this list is what somebody reads to find the laptop that
// they lost.
//
// An app gives its own name ("LeapMux Desktop on alice@laptop"), so a text
// that is not a browser's stays as it is. So does a browser's text that this
// table does not know: a raw text is more useful than a wrong name.
func sessionClientLabel(userAgent string) string {
	userAgent = strings.TrimSpace(userAgent)
	if userAgent == "" {
		return unknownSessionClient
	}
	// Every browser starts with this token, and no app of LeapMux does.
	if !strings.HasPrefix(userAgent, "Mozilla/") {
		return userAgent
	}
	browser := firstUserAgentName(userAgent, userAgentBrowsers)
	system := firstUserAgentName(userAgent, userAgentSystems)
	switch {
	case browser == "" && system == "":
		return userAgent
	case browser == "":
		return "Browser on " + system
	case system == "":
		return browser
	default:
		return browser + " on " + system
	}
}

func firstUserAgentName(userAgent string, tokens []userAgentToken) string {
	for _, token := range tokens {
		if strings.Contains(userAgent, token.marker) {
			return token.name
		}
	}
	return ""
}
