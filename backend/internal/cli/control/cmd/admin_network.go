package cmd

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/cli"
	"github.com/leapmux/leapmux/util/termsanitize"
)

func newAdminNetworkStatus() *cobra.Command {
	return cli.NewLeaf(cli.Leaf{
		Use:              "status",
		Short:            "Show the Hub's live TCP listeners, local IPC endpoints, and machine interfaces",
		QuietUnsupported: true,
		Examples: []cli.Example{
			{Command: "leapmux admin network status"},
			{Command: "leapmux admin network status --json"},
		},
		Run: runAdminNetworkStatus,
	})
}

type adminBoundAddressRow struct {
	Address string `json:"address" table:"ADDRESS"`
	Source  string `json:"source" table:"SOURCE"`
	Error   string `json:"error,omitempty" table:"ERROR"`
}

type adminNetworkInterfaceAddr struct {
	IP       string `json:"ip"`
	IPv6     bool   `json:"ipv6,omitempty"`
	Loopback bool   `json:"loopback,omitempty"`
}

type adminNetworkInterfaceRow struct {
	Name      string                      `json:"name"`
	Up        bool                        `json:"up"`
	Addresses []adminNetworkInterfaceAddr `json:"addresses,omitempty"`
}

type adminNetworkStatusResult struct {
	BaseTCPAddresses  []string                   `json:"base_tcp_addresses,omitempty"`
	ConfiguredExtra   []string                   `json:"configured,omitempty"`
	LocalIPCAddresses []string                   `json:"local_ipc_addresses,omitempty"`
	Bound             []adminBoundAddressRow     `json:"bound,omitempty"`
	Interfaces        []adminNetworkInterfaceRow `json:"interfaces,omitempty"`
}

func (r adminNetworkStatusResult) RenderText(w io.Writer) error {
	return r.RenderTextWithOptions(w, cli.TableOptions{})
}

func joinSanitized(addrs []string) string {
	clean := make([]string, len(addrs))
	for i, addr := range addrs {
		clean[i] = strings.TrimSpace(termsanitize.SingleLine(addr))
	}
	return strings.Join(clean, ", ")
}

func (r adminNetworkStatusResult) RenderTextWithOptions(w io.Writer, opts cli.TableOptions) error {
	wrote := false
	writeSeparator := func() error {
		if !wrote {
			return nil
		}
		_, err := fmt.Fprintln(w)
		return err
	}
	if len(r.Bound) > 0 {
		if _, err := fmt.Fprintln(w, "TCP listeners:"); err != nil {
			return err
		}
		if err := cli.WriteTableWithOptions(w, r.Bound, opts); err != nil {
			return err
		}
		wrote = true
	}
	if len(r.BaseTCPAddresses) > 0 || len(r.LocalIPCAddresses) > 0 || len(r.ConfiguredExtra) > 0 {
		if err := writeSeparator(); err != nil {
			return err
		}
		if len(r.BaseTCPAddresses) > 0 {
			if _, err := fmt.Fprintf(w, "Base TCP addresses: %s\n", joinSanitized(r.BaseTCPAddresses)); err != nil {
				return err
			}
		}
		if len(r.LocalIPCAddresses) > 0 {
			if _, err := fmt.Fprintf(w, "Local IPC: %s\n", joinSanitized(r.LocalIPCAddresses)); err != nil {
				return err
			}
		}
		if len(r.ConfiguredExtra) > 0 {
			if _, err := fmt.Fprintf(w, "Extra listen addresses: %s\n", joinSanitized(r.ConfiguredExtra)); err != nil {
				return err
			}
		}
		wrote = true
	}
	if len(r.Interfaces) > 0 {
		if err := writeSeparator(); err != nil {
			return err
		}
		if _, err := fmt.Fprintln(w, "Interfaces:"); err != nil {
			return err
		}
		for _, iface := range r.Interfaces {
			state := "down"
			if iface.Up {
				state = "up"
			}
			ips := make([]string, 0, len(iface.Addresses))
			for _, a := range iface.Addresses {
				tag := termsanitize.SingleLine(a.IP)
				if a.Loopback {
					tag += " (loopback)"
				}
				ips = append(ips, tag)
			}
			if _, err := fmt.Fprintf(w, "  %-10s %-4s %s\n", termsanitize.SingleLine(iface.Name), state, strings.Join(ips, ", ")); err != nil {
				return err
			}
		}
	}
	return nil
}

func runAdminNetworkStatus(inv *cli.Invocation) (any, error) {
	c, err := requireAdminClient(inv)
	if err != nil {
		return nil, err
	}
	resp, err := c.AdminNetworkService().GetListenStatus(inv.Context, &leapmuxv1.GetListenStatusRequest{})
	if err != nil {
		return nil, err
	}
	bound := make([]adminBoundAddressRow, 0, len(resp.GetBound()))
	for _, b := range resp.GetBound() {
		bound = append(bound, adminBoundAddressRow{
			Address: b.GetAddress(),
			Source:  b.GetSource(),
			Error:   b.GetError(),
		})
	}
	ifaces := make([]adminNetworkInterfaceRow, 0, len(resp.GetInterfaces()))
	for _, iface := range resp.GetInterfaces() {
		addrs := make([]adminNetworkInterfaceAddr, 0, len(iface.GetAddresses()))
		for _, a := range iface.GetAddresses() {
			addrs = append(addrs, adminNetworkInterfaceAddr{
				IP:       a.GetIp(),
				IPv6:     a.GetIpv6(),
				Loopback: a.GetLoopback(),
			})
		}
		ifaces = append(ifaces, adminNetworkInterfaceRow{
			Name:      iface.GetName(),
			Up:        iface.GetUp(),
			Addresses: addrs,
		})
	}
	return adminNetworkStatusResult{
		BaseTCPAddresses:  resp.GetBaseTcpAddresses(),
		ConfiguredExtra:   resp.GetConfigured(),
		LocalIPCAddresses: resp.GetLocalIpcAddresses(),
		Bound:             bound,
		Interfaces:        ifaces,
	}, nil
}
