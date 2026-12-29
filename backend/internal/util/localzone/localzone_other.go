//go:build !windows

package localzone

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const localtimePath = "/etc/localtime"

func name() (string, error) {
	return system{lookupEnv: os.LookupEnv, resolve: resolveLink, readFile: os.ReadFile}.name()
}

// system is what the search asks. A test gives another one.
type system struct {
	lookupEnv func(key string) (string, bool)
	// resolve returns the places that a link points at: its direct target, and then the end of its chain.
	resolve  func(path string) ([]string, error)
	readFile func(path string) ([]byte, error)
}

func resolveLink(path string) ([]string, error) {
	target, err := os.Readlink(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	end, _ := filepath.EvalSymlinks(path)
	return []string{target, end}, nil
}

// name looks in the order of time.Local: the variable TZ, and then /etc/localtime. Without both, time.Local is UTC.
func (s system) name() (string, error) {
	if zone, set := s.lookupEnv("TZ"); set {
		zone = strings.TrimPrefix(zone, ":")
		switch {
		case zone == "":
			return "UTC", nil
		case !filepath.IsAbs(zone):
			if !exists(zone) {
				return "UTC", nil // time.Local does the same.
			}
			return zone, nil
		case zone != localtimePath:
			return found(inZoneinfo(zone))
		}
	}
	places, err := s.resolve(localtimePath)
	if errors.Is(err, fs.ErrNotExist) {
		return "UTC", nil
	}
	for _, place := range places {
		if zone := inZoneinfo(place); exists(zone) {
			return zone, nil
		}
	}
	// Debian and its relatives can have a copy of the rules in /etc/localtime, and the name in a file of its own.
	content, err := s.readFile("/etc/timezone")
	if err != nil {
		return "", errUnknown
	}
	return found(strings.TrimSpace(string(content)))
}

func found(zone string) (string, error) {
	if !exists(zone) {
		return "", errUnknown
	}
	return zone, nil
}

// inZoneinfo returns the name of the zone whose rules stand at a path, or "" for a path outside a database of zones.
func inZoneinfo(path string) string {
	_, name, found := strings.CutLast(path, "/zoneinfo/")
	if !found {
		return ""
	}
	for _, variant := range []string{"posix/", "right/"} {
		name = strings.TrimPrefix(name, variant)
	}
	return name
}

func exists(zone string) bool {
	if zone == "" || zone == "Local" {
		return false
	}
	_, err := time.LoadLocation(zone)
	return err == nil
}
