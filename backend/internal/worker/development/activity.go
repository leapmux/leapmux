package development

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/procutil"
	netinfo "github.com/shirou/gopsutil/v4/net"
	ps "github.com/shirou/gopsutil/v4/process"
)

var githubOrigin = regexp.MustCompile(`^(?:https://github\.com/|git@github\.com:|ssh://git@github\.com/)([a-zA-Z0-9_-]+/[a-zA-Z0-9_.-]+?)(?:\.git)?/?$`)

func pullRequest(ctx context.Context, root string) (string, error) {
	origin, err := gitutil.Output(ctx, root, "config", "--get", "remote.origin.url")
	if err != nil {
		return "", errors.New("origin unavailable")
	}
	match := githubOrigin.FindStringSubmatch(strings.TrimSpace(origin))
	if len(match) == 0 || strings.HasSuffix(match[1], "/..") || strings.HasSuffix(match[1], "/.") {
		return "", errors.New("only GitHub.com origins support pull request lookup")
	}
	branch, err := gitutil.Output(ctx, root, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return "", errors.New("no attached branch")
	}
	dir, err := os.MkdirTemp("", "leapmux-forge-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	cmd := exec.CommandContext(ctx, "gh", "pr", "view", "--repo", "github.com/"+match[1], "--json", "url,state,reviewDecision,statusCheckRollup", "--", strings.TrimSpace(branch))
	cmd.Dir = dir
	cmd.Env = []string{"GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "GH_HOST=github.com"}
	for _, k := range []string{"PATH", "HOME", "USERPROFILE", "SYSTEMROOT", "APPDATA", "XDG_CONFIG_HOME", "GH_CONFIG_DIR", "GITHUB_TOKEN", "GH_TOKEN"} {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	procutil.HideConsoleWindow(cmd)
	data, err := cmd.Output()
	if err != nil {
		return "", errors.New("pull request unavailable")
	}
	return strings.TrimSpace(string(data)), nil
}

func (m *Manager) InspectWorktreeActivity(ctx context.Context, _ channel.Caller, r *pb.InspectWorktreeActivityRequest, _ int64) (*pb.InspectWorktreeActivityResponse, error) {
	if !filepath.IsAbs(r.Path) {
		return nil, errors.New("select an absolute path")
	}
	root, err := gitutil.QueryToplevel(ctx, r.Path)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res := &pb.InspectWorktreeActivityResponse{}
	processes, err := ps.ProcessesWithContext(ctx)
	if err != nil {
		res.Warnings = append(res.Warnings, "process inspection unavailable")
	}
	ids := map[int32]bool{}
	for _, p := range processes {
		dir, err := p.CwdWithContext(ctx)
		if err != nil || dir == "" {
			continue
		}
		rel, err := filepath.Rel(root, dir)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		name, _ := p.NameWithContext(ctx)
		ids[p.Pid] = true
		res.Processes = append(res.Processes, fmt.Sprintf("%d %s", p.Pid, name))
	}
	conns, err := netinfo.ConnectionsWithContext(ctx, "tcp")
	if err != nil {
		res.Warnings = append(res.Warnings, "listening port inspection unavailable")
	}
	for _, conn := range conns {
		if conn.Status == "LISTEN" && ids[conn.Pid] {
			res.Listeners = append(res.Listeners, fmt.Sprintf("%d %s", conn.Pid, net.JoinHostPort(conn.Laddr.IP, strconv.Itoa(int(conn.Laddr.Port)))))
		}
	}
	slices.Sort(res.Processes)
	slices.Sort(res.Listeners)
	res.PullRequest, err = pullRequest(ctx, root)
	if err != nil {
		res.Warnings = append(res.Warnings, err.Error())
	}
	return res, nil
}
