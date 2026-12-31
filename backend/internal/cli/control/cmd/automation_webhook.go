package cmd

import (
	"bytes"
	"context"
	"crypto/hmac"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"golang.org/x/net/http/httpguts"
	"golang.org/x/term"

	"github.com/leapmux/leapmux/generated/contracts"
	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/internal/cli/control"
	"github.com/leapmux/leapmux/internal/seal"
	"github.com/leapmux/leapmux/internal/tabcreation"
)

func newAutomationWebhookCommand() *cobra.Command {
	return cli.Group("webhook", "Manage external Automation events",
		cli.Group("secret", "Set, rotate, or clear a mailbox signing secret",
			newAutomationSecretLeaf("set", "Read the signing secret from standard input"),
			newAutomationSecretLeaf("rotate", "Generate a new signing secret and show it once"),
			newAutomationSecretLeaf("clear", "Clear the signing secret on the Worker"),
		),
		cli.NewLeaf(cli.Leaf{
			Use: "deliveries <automation>", Short: "List the recorded webhook deliveries",
			Args:     map[string]string{"automation": automationHelp},
			Examples: []cli.Example{{Command: "leapmux automation webhook deliveries Deploy"}},
			Run: func(inv *cli.Invocation) (any, error) {
				result := struct {
					Deliveries []*v1.AutomationWebhookDelivery `json:"deliveries"`
				}{}
				err := withAutomations(inv, func(a *automationCall) error {
					found, err := a.findAutomation(inv.Arg("automation"))
					if err != nil {
						return err
					}
					var reply v1.ListAutomationWebhookDeliveriesResponse
					err = a.call(found.machine.id, leapmuxv1connect.WorkerAutomationServiceListAutomationWebhookDeliveriesProcedure,
						&v1.ListAutomationWebhookDeliveriesRequest{AutomationId: found.GetAutomationId()}, &reply)
					result.Deliveries = reply.GetDeliveries()
					return err
				})
				return result, err
			},
		}),
	)
}

func newAutomationSecretLeaf(operation, description string) *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use: operation + " <automation>", Short: description, Mutates: true,
		Args:     map[string]string{"automation": automationHelp},
		Flags:    func(fs *pflag.FlagSet) { fs.String("event", "", "the exact mailbox event ID") },
		Examples: []cli.Example{{Command: "leapmux automation webhook secret " + operation + " Deploy --event event-id"}},
		Run:      func(inv *cli.Invocation) (any, error) { return runAutomationSecret(inv, operation) },
	})
}

func runAutomationSecret(inv *cli.Invocation, op string) (any, error) {
	request := &v1.SetAutomationWebhookSecretRequest{}
	switch op {
	case "set":
		if file, ok := inv.Stdin.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
			return nil, cli.Usagef("pipe the signing secret to standard input")
		}
		raw, err := readWebhookInput(inv.Stdin, 4096)
		if err != nil {
			return nil, err
		}
		request.Operation = &v1.SetAutomationWebhookSecretRequest_Secret{Secret: strings.TrimRight(string(raw), "\r\n")}
	case "rotate":
		request.Operation = &v1.SetAutomationWebhookSecretRequest_Generate{Generate: true}
	case "clear":
		request.Operation = &v1.SetAutomationWebhookSecretRequest_Clear{Clear: true}
	}
	reply := &v1.SetAutomationWebhookSecretResponse{}
	err := withAutomations(inv, func(a *automationCall) error {
		found, err := a.findAutomation(inv.Arg("automation"))
		if err != nil {
			return err
		}
		eventID, err := selectWebhookEvent(found.GetEvents(), stringFlag(inv, "event"), v1.AutomationWebhookMode_AUTOMATION_WEBHOOK_MODE_MAILBOX)
		if err != nil {
			return err
		}
		request.AutomationId, request.EventId = found.GetAutomationId(), eventID
		// One call per user operation. A retry after a lost reply could rotate again.
		return callInnerRPC(a.s.ctx, a.s.c, found.machine.id, leapmuxv1connect.WorkerAutomationServiceSetAutomationWebhookSecretProcedure, request, reply)
	})
	if err != nil {
		return nil, err
	}
	return struct {
		HasSecret       bool   `json:"has_secret"`
		GeneratedSecret string `json:"generated_secret,omitempty"`
	}{
		HasSecret:       reply.GetHasSecret(),
		GeneratedSecret: reply.GetGeneratedSecret(),
	}, nil
}

func selectWebhookEvent(events []*v1.AutomationEventState, id string, mode v1.AutomationWebhookMode) (string, error) {
	var matched string
	for _, event := range events {
		if event.GetWebhook().GetWebhook().GetMode() != mode || id != "" && event.GetEventId() != id {
			continue
		}
		if matched != "" {
			return "", cli.Usagef("use --event to select one webhook event")
		}
		matched = event.GetEventId()
	}
	if matched == "" {
		return "", cli.Newf(cli.CodeNotFound, "no webhook event matches the requested mode and ID")
	}
	return matched, nil
}

type webhookTarget struct{ worker, automation, event string }

func (t webhookTarget) path(sealed bool) string {
	path := contracts.AutomationDoorbellPath
	if sealed {
		path = contracts.AutomationMailboxPath
	}
	return strings.NewReplacer("{worker_id}", url.PathEscape(t.worker), "{automation_id}", url.PathEscape(t.automation), "{event_id}", url.PathEscape(t.event)).Replace(path)
}

func webhookTargetOf(inv *cli.Invocation, automationID string) (webhookTarget, error) {
	target := webhookTarget{worker: stringFlag(inv, workerFlag), automation: automationID, event: stringFlag(inv, "event")}
	if !tabcreation.ValidTabID(target.worker) || !tabcreation.ValidTabID(target.automation) || !tabcreation.ValidTabID(target.event) {
		return webhookTarget{}, cli.Usagef("give exact Worker, Automation, and event IDs")
	}
	return target, nil
}

func newAutomationFireLeaf() *cobra.Command {
	return withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use: "fire <automation>", Short: "Ring a Doorbell or send a sealed webhook event", Mutates: true,
		Args: map[string]string{"automation": "An Automation selector, or its exact ID with --seal."},
		Flags: func(fs *pflag.FlagSet) {
			addWorkerFlag(fs)
			fs.String("event", "", "the exact webhook event ID")
			fs.Bool("seal", false, "seal the raw payload to the Worker's pinned keys and deposit it in its mailbox")
			fs.String("payload", "", "read the raw body from this file, or - for standard input")
			fs.String("signature", "", "the producer's signature header value")
			fs.String("delivery-id", "", "the producer's delivery ID")
		},
		Examples: []cli.Example{
			{Command: "leapmux automation fire Deploy"},
			{Command: "leapmux automation fire automation-id --worker worker-id --event event-id --seal --payload event.json"},
		},
		Run: runAutomationFire,
	}), commandSshPolicy{ambientWorker: true})
}

func runAutomationFire(inv *cli.Invocation) (any, error) {
	sealed := boolFlag(inv, "seal")
	if !sealed && (inv.Changed("payload") || inv.Changed("signature") || inv.Changed("delivery-id")) {
		return nil, cli.Usagef("payload and signature options require --seal")
	}
	var target webhookTarget
	var err error
	if sealed {
		target, err = webhookTargetOf(inv, inv.Arg("automation"))
		if err != nil {
			return nil, err
		}
	}
	err = withAutomations(inv, func(a *automationCall) error {
		client, ok := a.s.c.(*control.HubClient)
		if !ok {
			return cli.Usagef("run this webhook command outside an agent or terminal tab")
		}
		if target.event == "" {
			found, err := a.findAutomation(inv.Arg("automation"))
			if err != nil {
				return err
			}
			eventID, err := selectWebhookEvent(found.GetEvents(), stringFlag(inv, "event"), v1.AutomationWebhookMode_AUTOMATION_WEBHOOK_MODE_DOORBELL)
			if err != nil {
				return err
			}
			target = webhookTarget{worker: found.machine.id, automation: found.GetAutomationId(), event: eventID}
		}
		var body []byte
		if sealed {
			keys, err := loadPinnedWebhookKeys(a.s.ctx, client, target.worker)
			if err != nil {
				return err
			}
			var raw []byte
			if inv.Changed("payload") {
				raw, err = readWebhookFile(inv.Stdin, stringFlag(inv, "payload"))
				if err != nil {
					return err
				}
			}
			body, err = seal.SealAutomationWebhookEvent(keys, target.worker, target.automation, target.event, seal.AutomationWebhookEvent{
				RawBody: raw, DeliveryID: stringFlag(inv, "delivery-id"), SignatureHeaderValue: stringFlag(inv, "signature"), ReceivedAt: time.Now().UTC(),
			})
			if err != nil {
				return err
			}
			if err := client.RequireMatchingWebhookPin(a.s.ctx, target.worker, keys); err != nil {
				return err
			}
		}
		return postWebhook(a.s.ctx, client, target.path(sealed), body)
	})
	if err != nil {
		return nil, err
	}
	return struct {
		Accepted bool   `json:"accepted"`
		EventID  string `json:"event_id"`
	}{true, target.event}, nil
}

func loadPinnedWebhookKeys(ctx context.Context, client *control.HubClient, workerID string) (*v1.WorkerPublicKeys, error) {
	reply, err := client.WorkerManagementService().GetWorkerPublicKeys(ctx, &v1.GetWorkerPublicKeysRequest{WorkerId: workerID})
	if err != nil {
		return nil, err
	}
	if reply.GetWorkerId() != workerID {
		return nil, errors.New("the Hub returned keys for a different Worker")
	}
	keys := reply.GetKeys()
	return keys, client.RequireMatchingWebhookPin(ctx, workerID, keys)
}

func postWebhook(ctx context.Context, client *control.HubClient, path string, body []byte) error {
	if err := client.EnsureFreshBearer(ctx); err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, client.ConnectURL()+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	client.ApplyAuth(request.Header)
	request.Header.Set("Content-Type", "application/octet-stream")
	httpClient := *client.HTTPClient
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	reply, err := httpClient.Do(request)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(reply.Body, 16<<10))
		_ = reply.Body.Close()
	}()
	switch reply.StatusCode {
	case http.StatusAccepted:
		return nil
	case http.StatusUnauthorized:
		return cli.Newf(cli.CodeNotLoggedIn, "the webhook requires a valid bearer")
	case http.StatusForbidden:
		return cli.Newf(cli.CodePermissionDenied, "the bearer lacks the permission for this webhook")
	case http.StatusNotFound:
		return cli.Newf(cli.CodeNotFound, "the Hub could not find the webhook's Worker")
	case http.StatusServiceUnavailable:
		return cli.Newf(cli.CodeWorkerOffline, "the Worker cannot accept a Doorbell event")
	default:
		return cli.Newf(cli.CodeUnavailable, "the Hub returned HTTP %d for the webhook", reply.StatusCode)
	}
}

func readWebhookInput(r io.Reader, limit int64) ([]byte, error) {
	if r == nil {
		return nil, errors.New("standard input is unavailable")
	}
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("the webhook input exceeds the size limit")
	}
	return data, nil
}

func readWebhookFile(stdin io.Reader, file string) ([]byte, error) {
	if file == "-" {
		return readWebhookInput(stdin, seal.AutomationWebhookMaxBody)
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return readWebhookInput(f, seal.AutomationWebhookMaxBody)
}

func newAutomationRelayLeaf() *cobra.Command {
	return withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use: "relay", Short: "Accept webhook requests and deposit sealed events", Mutates: true,
		Flags: func(fs *pflag.FlagSet) {
			addWorkerFlag(fs)
			fs.String("automation", "", "the exact Automation ID")
			fs.String("event", "", "the exact sealed mailbox event ID")
			fs.String("listen", "127.0.0.1:8877", "address for incoming webhook requests")
			fs.String("signature-header", "", "read the producer's signature from this header")
			fs.String("delivery-id-header", "X-GitHub-Delivery", "read the producer's delivery ID from this header")
			fs.String("ingress-token-env", "", "environment variable that holds the bearer required for incoming requests")
		},
		Examples: []cli.Example{{Command: "leapmux automation relay --worker worker-id --automation automation-id --event event-id"}},
		Run:      runAutomationRelay,
	}), commandSshPolicy{ambientWorker: true})
}

func runAutomationRelay(inv *cli.Invocation) (any, error) {
	target, err := webhookTargetOf(inv, stringFlag(inv, "automation"))
	if err != nil {
		return nil, err
	}
	address := stringFlag(inv, "listen")
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, cli.Usagef("--listen must be a host and port")
	}
	ip, _ := netip.ParseAddr(host)
	tokenVar := stringFlag(inv, "ingress-token-env")
	token := os.Getenv(tokenVar)
	if tokenVar != "" && token == "" || !ip.IsLoopback() && token == "" {
		return nil, cli.Usagef("set --ingress-token-env to a variable containing the ingress bearer")
	}
	signatureHeader, deliveryHeader := stringFlag(inv, "signature-header"), stringFlag(inv, "delivery-id-header")
	for _, header := range []string{signatureHeader, deliveryHeader} {
		if header != "" && !httpguts.ValidHeaderFieldName(header) {
			return nil, cli.Usagef("give a valid HTTP header name")
		}
	}
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	client, ok := s.c.(*control.HubClient)
	if !ok {
		return nil, cli.Usagef("run the relay outside an agent or terminal tab")
	}
	keys, err := loadPinnedWebhookKeys(s.ctx, client, target.worker)
	if err != nil {
		return nil, err
	}
	listener, err := (&net.ListenConfig{}).Listen(s.ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	defer func() { _ = listener.Close() }()
	relayMux := http.NewServeMux()
	relayMux.HandleFunc("POST /{$}", func(w http.ResponseWriter, r *http.Request) {
		bearer, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if token != "" && (!ok || !hmac.Equal([]byte(token), []byte(bearer))) {
			http.Error(w, "a valid bearer is required", http.StatusUnauthorized)
			return
		}
		ctx := r.Context()
		if err := client.RequireMatchingWebhookPin(ctx, target.worker, keys); err != nil {
			http.Error(w, "the Worker pin could not be verified", http.StatusServiceUnavailable)
			return
		}
		raw, err := readWebhookInput(r.Body, seal.AutomationWebhookMaxBody)
		if err != nil {
			http.Error(w, "the webhook body could not be read within the size limit", http.StatusBadRequest)
			return
		}
		body, err := seal.SealAutomationWebhookEvent(keys, target.worker, target.automation, target.event, seal.AutomationWebhookEvent{
			RawBody: raw, DeliveryID: r.Header.Get(deliveryHeader), SignatureHeaderValue: r.Header.Get(signatureHeader), ReceivedAt: time.Now().UTC(),
		})
		if err != nil {
			http.Error(w, "the webhook body or metadata could not be sealed", http.StatusBadRequest)
			return
		}
		if err := client.RequireMatchingWebhookPin(ctx, target.worker, keys); err != nil {
			http.Error(w, "the Worker pin could not be verified", http.StatusServiceUnavailable)
			return
		}
		if err := postWebhook(ctx, client, target.path(true), body); err != nil {
			http.Error(w, "the Hub did not accept the sealed event", http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	})
	server := &http.Server{Handler: relayMux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second}
	stop := context.AfterFunc(inv.Context, func() { _ = server.Close() })
	defer stop()
	_, _ = fmt.Fprintf(inv.Command.OutOrStdout(), "Webhook relay listening on %s\n", listener.Addr())
	err = server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil, nil
	}
	return nil, err
}
