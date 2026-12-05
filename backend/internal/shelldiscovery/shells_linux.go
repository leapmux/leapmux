//go:build linux

package shelldiscovery

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type LinuxLogin struct {
	Name, UID, Home, Shell string
}

// LookupLinuxLogin reads the effective account and login shell from one record.
func LookupLinuxLogin(ctx context.Context) (LinuxLogin, error) {
	uid := strconv.Itoa(os.Geteuid())
	login, ok := lookupLinuxLogin(uid, "/etc/passwd", func() ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		for _, path := range []string{"/usr/bin/getent", "/bin/getent"} {
			if _, err := exec.LookPath(path); err == nil {
				return exec.CommandContext(ctx, path, "passwd", uid).Output()
			}
		}
		return nil, os.ErrNotExist
	})
	if !ok {
		return LinuxLogin{}, errors.New("the effective account could not be identified")
	}
	if login.Shell == "" {
		login.Shell = "/bin/sh"
	}
	return login, nil
}

func detectDefaultShell() string {
	login, err := LookupLinuxLogin(context.Background())
	if err != nil {
		return "/bin/sh"
	}
	return login.Shell
}

func lookupLinuxLogin(uid, passwdPath string, nss func() ([]byte, error)) (LinuxLogin, bool) {
	if out, err := nss(); err == nil {
		if login, ok := scanLogin(bufio.NewScanner(bytes.NewReader(out)), uid); ok {
			return login, true
		}
	}
	f, err := os.Open(passwdPath)
	if err != nil {
		return LinuxLogin{}, false
	}
	defer func() { _ = f.Close() }()
	return scanLogin(bufio.NewScanner(f), uid)
}

func scanLogin(scanner *bufio.Scanner, uid string) (LinuxLogin, bool) {
	for scanner.Scan() {
		// passwd format: name:password:uid:gid:gecos:home:shell
		fields := strings.Split(scanner.Text(), ":")
		if len(fields) == 7 && fields[2] == uid && fields[0] != "" {
			return LinuxLogin{Name: fields[0], UID: fields[2], Home: fields[5], Shell: fields[6]}, true
		}
	}
	return LinuxLogin{}, false
}
