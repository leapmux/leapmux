package cmd

import (
	"strings"
	"sync"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/cli"
)

func newSearchStatusCommand() *cobra.Command {
	return withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use:   "status",
		Short: "Show Worker search index health, counts, quotas, and indexed roots",
		Long:  "Inspect local search index status across one or all online Workers.",
		Examples: []cli.Example{
			{Command: "leapmux search status"},
			{Command: "leapmux search status --worker w1 --json"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addWorkerFilterFlag(fs)
		},
		Run: runSearchStatus,
	}), commandSshPolicy{temporary: temporarySshAllow})
}

func newSearchRebuildCommand() *cobra.Command {
	return withSshPolicy(cli.NewLeaf(cli.Leaf{
		Use:     "rebuild",
		Short:   "Rebuild, pause, resume, clear, or configure Worker search indexes",
		Mutates: true,
		Long:    "Manage the disposable search indexes on one or all online Workers.",
		Examples: []cli.Example{
			{Command: "leapmux search rebuild --worker w1"},
			{Comment: "Pause code indexing on all Workers.", Command: "leapmux search rebuild --domain code --action pause"},
		},
		Flags: func(fs *pflag.FlagSet) {
			addWorkerFilterFlag(fs)
			fs.String("domain", "all", "search domain to manage")
			cli.SetEnum(fs, "domain", "all", "chat", "code", "artifact")
			fs.String("action", "rebuild", "management action to run")
			cli.SetEnum(fs, "action", "rebuild", "pause", "resume", "clear", "forget-root", "set-quotas")
			fs.String("root", "", "canonical root path for --action forget-root")
			fs.Uint64("doc-quota-bytes", 0, "document index quota in bytes for --action set-quotas")
			fs.Uint64("code-quota-bytes", 0, "code index quota in bytes for --action set-quotas")
		},
		Run: runSearchRebuild,
	}), commandSshPolicy{temporary: temporarySshAllow})
}

type searchStoreStatusRow struct {
	WorkerID        string   `json:"worker_id" table:"WORKER,short"`
	Store           string   `json:"store" table:"STORE"`
	State           string   `json:"state" table:"STATE"`
	DiskBytes       uint64   `json:"disk_bytes" table:"BYTES"`
	QuotaBytes      uint64   `json:"quota_bytes" table:"QUOTA"`
	ProgressPercent uint32   `json:"progress_percent" table:"PROGRESS"`
	Paused          bool     `json:"paused" table:"PAUSED"`
	IndexedRoots    []string `json:"indexed_roots,omitempty"`
	LastError       string   `json:"last_error,omitempty"`
}

type searchStatusRow struct {
	WorkerID        string   `json:"worker_id" table:"WORKER,short"`
	Domain          string   `json:"domain" table:"DOMAIN"`
	State           string   `json:"state" table:"STATE"`
	DocCount        uint64   `json:"doc_count" table:"DOCS"`
	ProgressPercent uint32   `json:"progress_percent" table:"PROGRESS"`
	Paused          bool     `json:"paused" table:"PAUSED"`
	IndexedRoots    []string `json:"indexed_roots,omitempty"`
}

func appendSearchStatusRows(
	stores []searchStoreStatusRow,
	rows []searchStatusRow,
	wid string,
	docStore *leapmuxv1.SearchIndexStoreStatus,
	codeStore *leapmuxv1.SearchIndexStoreStatus,
	domains []*leapmuxv1.SearchIndexDomainStatus,
) ([]searchStoreStatusRow, []searchStatusRow) {
	if docStore != nil {
		stores = append(stores, searchStoreStatusRow{
			WorkerID:        wid,
			Store:           "doc",
			State:           enumToken(docStore.GetState()),
			DiskBytes:       docStore.GetDiskBytes(),
			QuotaBytes:      docStore.GetQuotaBytes(),
			ProgressPercent: docStore.GetProgressPercent(),
			Paused:          docStore.GetPaused(),
			LastError:       docStore.GetLastError(),
		})
	}
	if codeStore != nil {
		stores = append(stores, searchStoreStatusRow{
			WorkerID:        wid,
			Store:           "code",
			State:           enumToken(codeStore.GetState()),
			DiskBytes:       codeStore.GetDiskBytes(),
			QuotaBytes:      codeStore.GetQuotaBytes(),
			ProgressPercent: codeStore.GetProgressPercent(),
			Paused:          codeStore.GetPaused(),
			IndexedRoots:    codeStore.GetIndexedRoots(),
			LastError:       codeStore.GetLastError(),
		})
	}
	for _, d := range domains {
		backing := docStore
		var roots []string
		if d.GetDomain() == leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE {
			backing = codeStore
			if codeStore != nil {
				roots = codeStore.GetIndexedRoots()
			}
		}
		rows = append(rows, searchStatusRow{
			WorkerID:        wid,
			Domain:          searchDomainWireName(d.GetDomain()),
			State:           enumToken(backing.GetState()),
			DocCount:        d.GetDocCount(),
			ProgressPercent: backing.GetProgressPercent(),
			Paused:          backing.GetPaused(),
			IndexedRoots:    roots,
		})
	}
	return stores, rows
}

func runSearchStatus(inv *cli.Invocation) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	workers, err := resolveSearchTargetWorkers(s)
	if err != nil {
		return nil, err
	}
	type statusOut struct {
		wid       string
		docStore  *leapmuxv1.SearchIndexStoreStatus
		codeStore *leapmuxv1.SearchIndexStoreStatus
		domains   []*leapmuxv1.SearchIndexDomainStatus
		err       error
	}
	outs := make([]statusOut, len(workers))
	var wg sync.WaitGroup
	for i, wid := range workers {
		wg.Add(1)
		go func(idx int, w string) {
			defer wg.Done()
			var resp leapmuxv1.GetSearchIndexStatusResponse
			callErr := callInnerRPC(s.ctx, s.c, w, leapmuxv1connect.WorkerSearchServiceGetSearchIndexStatusProcedure, &leapmuxv1.GetSearchIndexStatusRequest{}, &resp)
			outs[idx] = statusOut{
				wid:       w,
				docStore:  resp.GetDocStore(),
				codeStore: resp.GetCodeStore(),
				domains:   resp.GetDomains(),
				err:       callErr,
			}
		}(i, wid)
	}
	wg.Wait()
	var stores []searchStoreStatusRow
	var rows []searchStatusRow
	for _, o := range outs {
		if o.err != nil {
			if len(workers) == 1 {
				return nil, o.err
			}
			continue
		}
		stores, rows = appendSearchStatusRows(stores, rows, o.wid, o.docStore, o.codeStore, o.domains)
	}
	return map[string]any{"stores": stores, "domains": rows}, nil
}

func runSearchRebuild(inv *cli.Invocation) (any, error) {
	s, err := openSession(inv)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	workers, err := resolveSearchTargetWorkers(s)
	if err != nil {
		return nil, err
	}

	var action leapmuxv1.SearchIndexAction
	switch strings.ToLower(stringFlag(inv, "action")) {
	case "rebuild":
		action = leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_REBUILD
	case "pause":
		action = leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_PAUSE
	case "resume":
		action = leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_RESUME
	case "clear":
		action = leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_CLEAR
	case "forget-root":
		action = leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_FORGET_ROOT
	case "set-quotas":
		action = leapmuxv1.SearchIndexAction_SEARCH_INDEX_ACTION_SET_QUOTAS
	default:
		return nil, cli.Usagef("unsupported --action %q", stringFlag(inv, "action"))
	}

	var dom leapmuxv1.SearchDomain
	switch strings.ToLower(stringFlag(inv, "domain")) {
	case "chat":
		dom = leapmuxv1.SearchDomain_SEARCH_DOMAIN_CHAT
	case "code":
		dom = leapmuxv1.SearchDomain_SEARCH_DOMAIN_CODE
	case "artifact":
		dom = leapmuxv1.SearchDomain_SEARCH_DOMAIN_ARTIFACT
	}

	docQuota, _ := inv.Command.Flags().GetUint64("doc-quota-bytes")
	codeQuota, _ := inv.Command.Flags().GetUint64("code-quota-bytes")
	req := &leapmuxv1.ManageSearchIndexRequest{
		Action:         action,
		Domain:         dom,
		RootPath:       stringFlag(inv, "root"),
		DocQuotaBytes:  docQuota,
		CodeQuotaBytes: codeQuota,
	}

	type manageOut struct {
		wid       string
		docStore  *leapmuxv1.SearchIndexStoreStatus
		codeStore *leapmuxv1.SearchIndexStoreStatus
		domains   []*leapmuxv1.SearchIndexDomainStatus
		err       error
	}
	outs := make([]manageOut, len(workers))
	var wg sync.WaitGroup
	for i, wid := range workers {
		wg.Add(1)
		go func(idx int, w string) {
			defer wg.Done()
			var resp leapmuxv1.ManageSearchIndexResponse
			callErr := callInnerRPC(s.ctx, s.c, w, leapmuxv1connect.WorkerSearchServiceManageSearchIndexProcedure, req, &resp)
			outs[idx] = manageOut{
				wid:       w,
				docStore:  resp.GetDocStore(),
				codeStore: resp.GetCodeStore(),
				domains:   resp.GetDomains(),
				err:       callErr,
			}
		}(i, wid)
	}
	wg.Wait()
	var stores []searchStoreStatusRow
	var rows []searchStatusRow
	for _, o := range outs {
		if o.err != nil {
			return nil, o.err
		}
		stores, rows = appendSearchStatusRows(stores, rows, o.wid, o.docStore, o.codeStore, o.domains)
	}
	return map[string]any{"stores": stores, "domains": rows}, nil
}
