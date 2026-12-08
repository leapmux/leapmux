package browser

import (
	_ "embed"
	"encoding/hex"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

// pinFile is the pinned Chrome for Testing archive of each platform. `task
// sync-chrome-for-testing` writes it from versions.env; the Worker reads it
// from the binary, never from the network.
//
//go:embed chrome-for-testing.sha256
var pinFile string

// Pin is one platform's pinned Chrome for Testing archive.
type Pin struct {
	// Platform is Chrome for Testing's platform name, such as "linux64".
	Platform string
	Version  string
	URL      string
	Size     int64
	// SHA256 is the lowercase hex digest of the archive.
	SHA256 string
}

// ParsePins reads the pin file format: one `<sha256>  <size>  <platform>
// <version>  <url>` line per platform. A blank line and a line that starts
// with `#` are skipped. Any other malformed line fails the parse.
func ParsePins(text string) ([]Pin, error) {
	var pins []Pin
	seen := map[string]bool{}
	for index, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 5 {
			return nil, fmt.Errorf("pin line %d has %d fields, want 5: %q", index+1, len(fields), line)
		}
		digest := fields[0]
		if len(digest) != 64 || strings.ToLower(digest) != digest {
			return nil, fmt.Errorf("pin line %d has an invalid SHA-256 %q", index+1, digest)
		}
		if _, err := hex.DecodeString(digest); err != nil {
			return nil, fmt.Errorf("pin line %d has an invalid SHA-256 %q", index+1, digest)
		}
		size, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || size <= 0 {
			return nil, fmt.Errorf("pin line %d has an invalid size %q", index+1, fields[1])
		}
		pin := Pin{SHA256: digest, Size: size, Platform: fields[2], Version: fields[3], URL: fields[4]}
		if !strings.HasPrefix(pin.URL, "https://") {
			return nil, fmt.Errorf("pin line %d has a URL that is not https://: %q", index+1, pin.URL)
		}
		if seen[pin.Platform] {
			return nil, fmt.Errorf("pin line %d repeats the platform %s", index+1, pin.Platform)
		}
		seen[pin.Platform] = true
		pins = append(pins, pin)
	}
	return pins, nil
}

// cftPlatforms maps each supported Go platform ("<goos>/<goarch>") to
// Chrome for Testing's platform identifier.
var cftPlatforms = map[string]string{
	"linux/amd64":   "linux64",
	"linux/arm64":   "linux-arm64",
	"darwin/arm64":  "mac-arm64",
	"darwin/amd64":  "mac-x64",
	"windows/amd64": "win64",
}

// cftPlatform maps a Go platform to Chrome for Testing's name for it, and
// reports false for a platform that Chrome for Testing does not publish.
func cftPlatform(goos, goarch string) (string, bool) {
	name, ok := cftPlatforms[goos+"/"+goarch]
	return name, ok
}

var embeddedPins = sync.OnceValues(func() ([]Pin, error) { return ParsePins(pinFile) })

// PinFor returns the embedded pin of one Go platform, and false when the pin
// file lists none for it.
func PinFor(goos, goarch string) (Pin, bool) {
	platform, ok := cftPlatform(goos, goarch)
	if !ok {
		return Pin{}, false
	}
	pins, err := embeddedPins()
	if err != nil {
		// The embedded file is checked at build time by pins_test.go; a
		// parse error here means a broken build, which no platform can use.
		return Pin{}, false
	}
	for _, pin := range pins {
		if pin.Platform == platform {
			return pin, true
		}
	}
	return Pin{}, false
}

// HostPin returns the embedded pin of the platform that this Worker runs on.
func HostPin() (Pin, bool) { return PinFor(runtime.GOOS, runtime.GOARCH) }
