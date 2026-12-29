package repoidentity

import (
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode"

	"github.com/leapmux/leapmux/generated/contracts"
)

// caseless are the hosts that ignore the case of a path.
var caseless = map[string]bool{"github.com": true, "gitlab.com": true, "bitbucket.org": true}

// sshOver443 maps the hosts that take SSH on the port of HTTPS to the ones of the repositories.
var sshOver443 = map[string]string{
	"ssh.github.com":       "github.com",
	"altssh.gitlab.com":    "gitlab.com",
	"altssh.bitbucket.org": "bitbucket.org",
}

var defaultPorts = map[string]string{"http": "80", "https": "443", "ssh": "22", "git": "9418"}

var (
	windowsPath = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
	schemeForm  = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://`)
	// Git reads "<transport>::<address>" with the program git-remote-<transport>, such as
	// git-remote-gcrypt.
	helperForm = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+.-]*::`)
	// A host can come from a repository of somebody else, and it becomes an argument of ssh.
	plainHost = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*$`)
)

// Normalize returns the key of a remote URL, or the path of a remote that is a folder of this
// machine. Both are empty for a URL that identifies nothing. sshHost returns the real host of a
// short name from the configuration of SSH.
func Normalize(remote string, sshHost func(string) string) (key, localPath string) {
	remote = strings.TrimSpace(remote)
	if remote == "" || strings.ContainsFunc(remote, unicode.IsControl) {
		return "", ""
	}
	if helper := helperForm.FindString(remote); helper != "" {
		// The address behind these two is a command or the numbers of open files.
		if helper == "ext::" || helper == "fd::" {
			return "", ""
		}
		return Normalize(strings.TrimPrefix(remote, helper), sshHost)
	}
	if windowsPath.MatchString(remote) {
		return "", remote
	}
	if !schemeForm.MatchString(remote) {
		if _, _, _, isSCPCreds := splitSCPCredentials(remote); isSCPCreds {
			return "", ""
		}
		host, repository, ok := scpForm(remote)
		if !ok {
			return "", remote
		}
		return repositoryKey("ssh", host, "", repository, sshHost), ""
	}
	u, err := url.Parse(remote)
	if err != nil {
		return "", ""
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "file":
		// file:///C:/src/api has a slash before the drive.
		if p := strings.TrimPrefix(u.Path, "/"); windowsPath.MatchString(p) {
			return "", p
		}
		return "", u.Path
	case "git+ssh", "ssh+git":
		scheme = "ssh"
	}
	return repositoryKey(scheme, u.Hostname(), u.Port(), u.Path, sshHost), ""
}

// scpForm splits "user@host:path". A colon after a slash belongs to a path, as Git reads it.
func scpForm(remote string) (host, repository string, ok bool) {
	before, repository, ok := strings.Cut(remote, ":")
	if !ok || strings.Contains(before, "/") {
		return "", "", false
	}
	return before[strings.LastIndex(before, "@")+1:], repository, true
}

func repositoryKey(scheme, host, port, repository string, sshHost func(string) string) string {
	host = strings.ToLower(host)
	if scheme == "ssh" && plainHost.MatchString(host) && !strings.Contains(host, ".") {
		if real := strings.ToLower(sshHost(host)); real != "" {
			host = real
		}
	}
	if real, ok := sshOver443[host]; ok {
		host, port = real, ""
	}
	if port == defaultPorts[scheme] {
		port = ""
	}
	repository = strings.Trim(path.Clean("/"+repository), "/")
	repository = strings.TrimRight(strings.TrimSuffix(repository, ".git"), "/")
	if host == "" || repository == "" {
		return ""
	}
	if caseless[host] {
		repository = strings.ToLower(repository)
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" {
		host += ":" + port
	}
	key := host + "/" + repository
	if len(key) > contracts.MemoryLimitsRepositoryKeyMaxBytes {
		return ""
	}
	return key
}

// WithoutCredentials removes the password from a remote URL, so that nobody sees it. An HTTP URL
// loses its user also, because it can be a token. Every other URL keeps its user, because Git needs
// it for SSH.
func WithoutCredentials(remote string) string {
	if helper := helperForm.FindString(remote); helper != "" {
		return helper + WithoutCredentials(strings.TrimPrefix(remote, helper))
	}
	scheme := schemeForm.FindString(remote)
	if scheme == "" {
		if user, host, ok := stripSCPPassword(remote); ok {
			if user == "" {
				return host
			}
			return user + "@" + host
		}
		return remote
	}
	rest := remote[len(scheme):]
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		end = len(rest)
	}
	at := strings.LastIndex(rest[:end], "@")
	if at < 0 && hasInvalidPort(rest[:end]) {
		query := strings.IndexAny(rest, "?#")
		if query < 0 {
			query = len(rest)
		}
		at = strings.LastIndex(rest[:query], "@")
	}
	if at < 0 {
		return remote
	}
	user, _, _ := strings.Cut(rest[:at], ":")
	if user == "" || strings.EqualFold(scheme, "http://") || strings.EqualFold(scheme, "https://") {
		return scheme + rest[at+1:]
	}
	return scheme + user + rest[at:]
}

// hasInvalidPort reports whether an authority prefix has ":<non-digits>" outside IPv6 brackets,
// which cannot be a valid host:port and therefore holds a password split by "/".
func hasInvalidPort(authority string) bool {
	if strings.HasPrefix(authority, "[") {
		return false
	}
	_, port, ok := strings.Cut(authority, ":")
	return ok && (port == "" || strings.ContainsFunc(port, func(r rune) bool { return r < '0' || r > '9' }))
}

// splitSCPCredentials matches "user:password@host:path" (with no "/" before the first ":" and
// another ":" before "/" after "@"), excluding local paths and Windows drive paths.
func splitSCPCredentials(remote string) (user, password, hostAndPath string, ok bool) {
	if windowsPath.MatchString(remote) || strings.HasPrefix(remote, "/") || strings.HasPrefix(remote, ".") {
		return "", "", "", false
	}
	user, rest, hasColon := strings.Cut(remote, ":")
	if !hasColon || strings.ContainsAny(user, "/@") {
		return "", "", "", false
	}
	password, hostAndPath, hasAt := strings.CutLast(rest, "@")
	if !hasAt {
		return "", "", "", false
	}
	colon := strings.IndexByte(hostAndPath, ':')
	slash := strings.IndexByte(hostAndPath, '/')
	if colon <= 0 || (slash >= 0 && slash < colon) {
		return "", "", "", false
	}
	return user, password, hostAndPath, true
}

func stripSCPPassword(remote string) (user, hostAndPath string, ok bool) {
	user, _, hostAndPath, ok = splitSCPCredentials(remote)
	return user, hostAndPath, ok
}
