package hermes

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

type controlPeer struct {
	pid   int
	uid   uint32
	token [8]uint32
}
type gatewayControl func(context.Context, string) (net.Conn, controlPeer, error)

const maxGatewayReply = 512 << 10

func (dial gatewayControl) query(ctx context.Context, home, verb string, timeout time.Duration) ([]byte, controlPeer, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, peer, err := dial(ctx, home)
	if err != nil {
		return nil, peer, err
	}
	defer func() { _ = conn.Close() }()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	deadline, _ := ctx.Deadline()
	if conn.SetDeadline(deadline) != nil {
		return nil, peer, agent.ErrGatewayUnverified
	}
	if _, err = fmt.Fprintf(conn, "{\"protocol\":1,\"verb\":%q,\"id\":1}\n", verb); err != nil {
		return nil, peer, agent.ErrGatewayUnverified
	}
	line, err := bufio.NewReaderSize(conn, maxGatewayReply).ReadSlice('\n')
	var envelope struct {
		ID       int            `json:"id"`
		Protocol int            `json:"protocol"`
		OK       bool           `json:"ok"`
		Result   jsontext.Value `json:"result"`
	}
	if err != nil || json.Unmarshal(line, &envelope) != nil || envelope.ID != 1 || envelope.Protocol != 1 || !envelope.OK || len(envelope.Result) == 0 || envelope.Result[0] != '{' {
		return nil, peer, agent.ErrGatewayUnverified
	}
	return envelope.Result, peer, nil
}

var gatewayRunID = regexp.MustCompile("^[0-9a-f]{32}$")

func readGatewayIdentity(raw []byte, peer controlPeer, home string) (gatewayInstance, error) {
	var result struct {
		PID          int            `json:"pid"`
		Protocol     int            `json:"protocol"`
		Kind         string         `json:"kind"`
		Home         string         `json:"hermes_home"`
		Supervisor   string         `json:"supervisor"`
		Launch       jsontext.Value `json:"launch_supervisor"`
		Instance     string         `json:"instance_id"`
		SessionsOnly jsontext.Value `json:"sessions_only"`
		State        string         `json:"state"`
		Runtime      int            `json:"runtime_protocol"`
		Epoch        int64          `json:"authority_epoch"`
		Origin       string         `json:"api_origin"`
		Capabilities []string       `json:"capabilities"`
		Profiles     []struct {
			ID   string `json:"profile_id"`
			Home string `json:"home"`
		} `json:"served_profiles"`
	}
	invalid := agent.ErrGatewayUnverified
	if json.Unmarshal(raw, &result) != nil || result.PID <= 0 || result.PID != peer.pid || result.Protocol != 1 || result.Kind != "hermes-gateway" || result.Runtime != 1 || result.Home != home || len(result.SessionsOnly) != 0 && string(result.SessionsOnly) != "false" || result.State != "ready" || result.Epoch <= 0 || !gatewayRunID.MatchString(result.Instance) || !slices.Contains(result.Capabilities, "session-authority-v1") {
		return gatewayInstance{}, invalid
	}
	u, err := url.Parse(result.Origin)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.User != nil || u.Host == "" || u.Scheme+"://"+u.Host != result.Origin {
		return gatewayInstance{}, invalid
	}
	address, err := netip.ParseAddr(u.Hostname())
	port, portErr := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || !address.IsLoopback() || portErr != nil || port == 0 {
		return gatewayInstance{}, invalid
	}
	var launch string
	if len(result.Launch) != 0 && (result.Launch.Kind() != '"' || json.Unmarshal(result.Launch, &launch) != nil) {
		return gatewayInstance{}, invalid
	}
	if launch != "" && launch != result.Supervisor {
		return gatewayInstance{}, agent.ErrGatewayUnsupported
	}
	if result.Supervisor != "systemd" && result.Supervisor != "launchd" {
		return gatewayInstance{}, agent.ErrGatewayUnsupported
	}
	instance := gatewayInstance{peer: peer, id: result.Instance, epoch: result.Epoch, supervisor: result.Supervisor, origin: result.Origin}
	labels := make(map[string]bool)
	for _, p := range result.Profiles {
		if p.ID != p.Home || filepath.Clean(p.Home) != p.Home {
			return gatewayInstance{}, invalid
		}
		label := "default"
		if p.Home != home {
			label = filepath.Base(p.Home)
			if filepath.Dir(p.Home) != filepath.Join(home, "profiles") || label == "default" || strings.HasPrefix(label, ".") || strings.TrimSpace(label) != label || strings.ContainsAny(label, "/\\") || strings.IndexFunc(label, unicode.IsControl) >= 0 {
				return gatewayInstance{}, invalid
			}
		}
		if labels[label] {
			return gatewayInstance{}, invalid
		}
		labels[label] = true
		instance.profiles = append(instance.profiles, agent.GatewayProfile{ProfileID: p.ID, Label: label})
	}
	if !labels["default"] {
		return gatewayInstance{}, invalid
	}
	slices.SortFunc(instance.profiles, func(a, b agent.GatewayProfile) int { return strings.Compare(a.Label, b.Label) })
	return instance, nil
}

func readGatewayActivity(raw []byte, peer controlPeer) (bool, error) {
	var result struct {
		PID     int              `json:"pid"`
		Count   *int             `json:"active_agents"`
		Work    []jsontext.Value `json:"active_work"`
		Profile jsontext.Value   `json:"profile"`
	}
	if json.Unmarshal(raw, &result) != nil || result.PID != peer.pid || result.PID <= 0 || result.Count == nil || *result.Count < 0 || result.Work == nil || result.Profile != nil {
		return false, agent.ErrGatewayUnverified
	}
	return *result.Count > 0 || len(result.Work) > 0, nil
}
