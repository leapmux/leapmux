package hermes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/internal/launch"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

// maxAttachOutput caps the verdict of the attach command. The command prints one
// JSON line.
const maxAttachOutput = 1 << 20

// attachment is the verdict of `hermes gateway attach --json`: where the gateway
// listens, and the credential for one connection.
//
// Protocols holds a ticket that works once and expires after 30 seconds. Nothing
// may log the verdict.
type attachment struct {
	URL       string   `json:"url"`
	Protocols []string `json:"protocols"`
	Endpoint  struct {
		// ProfileID is the path of the profile home that the gateway serves.
		ProfileID  string `json:"profile_id"`
		InstanceID string `json:"instance_id"`
		CodeSHA    string `json:"code_sha"`
	} `json:"endpoint"`
	ClientCodeSHA string `json:"client_code_sha"`
}

// hermesCLI runs short commands of the installed `hermes` through the user's
// login shell, which is how the user's own terminal runs it.
type hermesCLI struct {
	locator    launch.Locator
	shell      string
	loginShell bool
	workingDir string
	// run starts one command. The command never gets the remote-control context of
	// the tab, because the gateway that it can start would inherit it.
	run func(ctx context.Context, run providerkit.CLIRun) ([]byte, error)
}

func newHermesCLI(opts agent.Options, locator launch.Locator) hermesCLI {
	return hermesCLI{
		locator: locator, shell: opts.Shell, loginShell: opts.LoginShell, workingDir: opts.WorkingDir,
		run: providerkit.RunCLI,
	}
}

func (c hermesCLI) command(ctx context.Context, timeout time.Duration, args ...string) ([]byte, error) {
	return c.run(ctx, providerkit.CLIRun{
		Locator: c.locator, Label: "hermes", Shell: c.shell, LoginShell: c.loginShell,
		WorkingDir: c.workingDir, Args: args, Timeout: timeout, MaxOutput: maxAttachOutput,
	})
}

// attach finds the gateway of the profile, or starts it, and returns a ticket
// for one connection. Hermes limits its own wait for a start to timeout, and
// the command gets a little longer, so Hermes states why a start failed.
func (c hermesCLI) attach(ctx context.Context, timeout time.Duration) (attachment, error) {
	seconds := max(1, int(timeout/time.Second))
	output, err := c.command(ctx, timeout+10*time.Second,
		"gateway", "attach", "--json", "--start", "--timeout", strconv.Itoa(seconds))
	if err != nil {
		return attachment{}, fmt.Errorf("attach to the Hermes gateway: %w", err)
	}
	verdict, err := parseAttachment(output)
	if err != nil {
		return attachment{}, err
	}
	if verdict.ClientCodeSHA != "" && verdict.Endpoint.CodeSHA != "" && verdict.ClientCodeSHA != verdict.Endpoint.CodeSHA {
		slog.Info("the Hermes gateway runs another version than the installed hermes; restart the gateway to use the installed version",
			"gateway", verdict.Endpoint.CodeSHA, "installed", verdict.ClientCodeSHA)
	}
	return verdict, nil
}

// parseAttachment reads the verdict line and checks it before any credential
// leaves the process. The errors never quote the output, which holds the ticket.
func parseAttachment(output []byte) (attachment, error) {
	for line := range strings.Lines(string(output)) {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var verdict attachment
		if json.Unmarshal([]byte(line), &verdict) != nil {
			continue
		}
		if _, err := verdict.endpoint(); err != nil {
			return attachment{}, err
		}
		if !slices.Contains(verdict.Protocols, gatewaySubprotocol) || len(verdict.Protocols) < 2 {
			return attachment{}, errors.New("the Hermes gateway offers no ticket for " + gatewaySubprotocol)
		}
		return verdict, nil
	}
	return attachment{}, errors.New("hermes gateway attach printed no verdict")
}

// endpoint returns the HTTP origin of the gateway and the path of its WebSocket.
// Only a loopback address is valid: the ticket must not leave the machine.
func (v attachment) endpoint() (gatewayAddress, error) {
	parsed, err := url.Parse(v.URL)
	if err != nil || parsed.Scheme != "ws" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return gatewayAddress{}, errors.New("the Hermes gateway announced an invalid address")
	}
	origin := url.URL{Scheme: "http", Host: parsed.Host}
	if _, err := providerkit.ParseLoopbackHTTPURL(origin.String()); err != nil {
		return gatewayAddress{}, errors.New("the Hermes gateway announced an address outside this machine")
	}
	return gatewayAddress{origin: origin.String(), path: parsed.Path}, nil
}

// gatewayAddress is where the gateway listens.
type gatewayAddress struct {
	origin string
	path   string
}
