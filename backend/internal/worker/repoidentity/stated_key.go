package repoidentity

import (
	"context"
	"regexp"
	"strings"
	"unicode"

	"github.com/leapmux/leapmux/internal/util/id"
)

var (
	// keyHost is the part of a key before the first slash: a host, and its port when the key has one.
	keyHost = regexp.MustCompile(`^(\[[0-9A-Fa-f:.]+\]|[^\s:\[\]]+)(?::([0-9]+))?$`)
	// colonThenAt has the form of "user:password@".
	colonThenAt = regexp.MustCompile(`:[^@]*@`)
)

// StatedKey returns the key of a repository that a person wrote as a key, such as "github.com/acme/app",
// as a URL, or in the short form of SSH. Each spelling of one repository gives the one key that Keys
// returns for its clones, and a key gives itself. It is empty for everything else, such as a path. A
// user, a token, or a password in the text never gets into the key.
//
// sure is false for a key whose first part is not clearly a host. "acme/app" has the same form as the key
// "gitserver/app" of a host with a short name.
func StatedKey(ctx context.Context, stated string) (key string, sure bool) {
	return statedKey(stated, func(host string) string { return sshHosts.resolve(ctx, host) })
}

func statedKey(stated string, sshHost func(string) string) (key string, sure bool) {
	stated = strings.TrimSpace(stated)
	if strings.ContainsFunc(stated, unicode.IsControl) {
		return "", false
	}
	if local, ok := strings.CutPrefix(stated, localPrefix); ok {
		if !id.IsGenerated(local) {
			return "", false
		}
		return stated, true
	}
	address := stated
	if schemeForm.MatchString(stated) || helperForm.MatchString(stated) {
		key, _ = Normalize(stated, sshHost)
		address, sure = stated[strings.LastIndex(stated, "://")+1:], true
	} else {
		key, sure = keyWithoutScheme(stated, sshHost)
	}
	if strings.Contains(key, "@") && colonThenAt.MatchString(address) {
		return "", false // A password with a slash can look like a part of the path.
	}
	return key, sure && key != ""
}

// keyWithoutScheme reads "host/path" and the short form of SSH. A user can stand before both, as in a URL
// without its scheme.
func keyWithoutScheme(stated string, sshHost func(string) string) (key string, sure bool) {
	authority, repository, _ := strings.Cut(stated, "/")
	user, host, hasUser := strings.CutLast(authority, "@")
	if !hasUser {
		user, host = "", authority
	}
	parts := keyHost.FindStringSubmatch(host)
	// Git reads the digits in "git@github.com:123/app" as a folder. Only a key has a port there.
	if parts != nil && (parts[2] == "" || !hasUser || strings.Contains(user, ":")) && !strings.HasPrefix(host, ".") {
		name, port := strings.Trim(parts[1], "[]"), parts[2]
		return repositoryKey("", name, port, repository, sshHost), hasUser || port != "" || strings.ContainsAny(name, ".:")
	}
	if strings.ContainsAny(authority, "[]") || windowsPath.MatchString(stated) {
		return "", false
	}
	key, _ = Normalize(stated[len(authority)-len(host):], sshHost)
	return key, true
}
