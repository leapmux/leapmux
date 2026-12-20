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
	"sync"
	"time"

	pb "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/worker/channel"
	"github.com/leapmux/leapmux/internal/worker/gitutil"
	"github.com/leapmux/leapmux/util/procutil"
	"github.com/leapmux/leapmux/util/validate"
	netinfo "github.com/shirou/gopsutil/v4/net"
	ps "github.com/shirou/gopsutil/v4/process"
	"google.golang.org/protobuf/proto"
)

var githubOrigin = regexp.MustCompile(`^(?:https://github\.com/|git@github\.com:|ssh://git@github\.com/)([a-zA-Z0-9_-]+/[a-zA-Z0-9_.-]+?)(?:\.git)?/?$`)

func pullRequest(ctx context.Context, root string) (string, error) {
	dir, err := os.MkdirTemp("", "leapmux-forge-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	g := gitSpace{dir: dir}
	origin, err := g.git(ctx, nil, "-C", root, "config", "--local", "--no-includes", "--get", "remote.origin.url")
	if err != nil {
		return "", errors.New("origin unavailable")
	}
	match := githubOrigin.FindStringSubmatch(strings.TrimSpace(origin))
	if len(match) == 0 || strings.HasSuffix(match[1], "/..") || strings.HasSuffix(match[1], "/.") {
		return "", errors.New("only GitHub.com origins support pull request lookup")
	}
	branch, err := g.git(ctx, nil, "-C", root, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return "", errors.New("no attached branch")
	}
	cmd := exec.CommandContext(ctx, "gh", "pr", "view", "--repo", "github.com/"+match[1], "--json", "url,state,reviewDecision,statusCheckRollup", "--", strings.TrimSpace(branch))
	cmd.Dir = dir
	// Only an explicit Worker profile may supply credentials. In particular,
	// never inherit the account or token used by the parent shell.
	profile := os.Getenv("LEAPMUX_WORKTREE_GH_CONFIG_DIR")
	if profile == "" {
		profile = dir
	}
	if !filepath.IsAbs(profile) {
		return "", errors.New("the GitHub CLI profile needs an absolute directory")
	}
	cmd.Env = []string{
		"GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "GH_HOST=github.com",
		"GH_CONFIG_DIR=" + profile, "HOME=" + dir, "USERPROFILE=" + dir, "XDG_CONFIG_HOME=" + dir,
	}
	for _, key := range []string{"PATH", "SYSTEMROOT", "WINDIR"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	procutil.HideConsoleWindow(cmd)
	data, err := cmd.Output()
	if err != nil {
		return "", errors.New("pull request unavailable")
	}
	return strings.ToValidUTF8(strings.TrimSpace(string(data)), "�"), nil
}

func (m *Manager) InspectWorktreeActivity(ctx context.Context, _ channel.Caller, r *pb.InspectWorktreeActivityRequest, budget int64) (*pb.InspectWorktreeActivityResponse, error) {
	path, err := validate.ResolveLiteralPath(r.Path, m.home)
	if err != nil {
		return nil, err
	}
	root, err := gitutil.QueryToplevel(ctx, path)
	if err != nil {
		return nil, err
	}
	res := &pb.InspectWorktreeActivityResponse{}
	var group sync.WaitGroup
	var forgeErr, listenerErr error
	var conns []netinfo.ConnectionStat
	group.Go(func() {
		work, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		res.PullRequest, forgeErr = pullRequest(work, root)
	})
	group.Go(func() {
		work, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		conns, listenerErr = netinfo.ConnectionsWithContext(work, "tcp")
	})
	scan, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	processes, err := ps.ProcessesWithContext(scan)
	if err != nil {
		res.Warnings = append(res.Warnings, "process inspection unavailable")
	}
	ids := map[int32]bool{}
	partial := false
	for _, p := range processes {
		dir, err := p.CwdWithContext(scan)
		if err != nil || dir == "" {
			partial = true
			continue
		}
		rel, err := filepath.Rel(root, dir)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		name, err := p.NameWithContext(scan)
		if err != nil || name == "" {
			partial = true
		}
		name = strings.ToValidUTF8(name, "�")
		ids[p.Pid] = true
		res.Processes = append(res.Processes, fmt.Sprintf("%d %s", p.Pid, name))
	}
	if partial {
		res.Warnings = append(res.Warnings, "some process details are unavailable")
	}
	group.Wait()
	if listenerErr != nil {
		res.Warnings = append(res.Warnings, "listening port inspection unavailable")
	}
	for _, conn := range conns {
		if conn.Status == "LISTEN" && ids[conn.Pid] {
			res.Listeners = append(res.Listeners, fmt.Sprintf("%d %s", conn.Pid, net.JoinHostPort(conn.Laddr.IP, strconv.Itoa(int(conn.Laddr.Port)))))
		}
	}
	slices.Sort(res.Processes)
	slices.Sort(res.Listeners)
	if forgeErr != nil {
		res.Warnings = append(res.Warnings, forgeErr.Error())
	}
	if int64(proto.Size(res))+64 > budget {
		return nil, fmt.Errorf("%w: activity exceeds channel budget", ErrRefused)
	}
	return res, nil
}
