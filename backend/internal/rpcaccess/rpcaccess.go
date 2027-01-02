// Package rpcaccess indexes the access options that the leapmux.v1 protos
// declare on every service and method (proto/leapmux/v1/access.proto).
//
// The proto is the one source of what a method demands of a scoped credential
// and where it is served. The hub derives its scope and public-procedure tables
// from this index, and the worker's registrar reads each method's scope and
// reply shape from it, so neither side keeps a hand-written copy that could
// drift from the declaration.
package rpcaccess

import (
	"sort"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	leapmuxv1connect "github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
)

// Package is the proto package whose services the index covers.
const Package protoreflect.FullName = "leapmux.v1"

// MetadataOnlyLogging identifies procedures whose request contents, results,
// and error diagnostics may contain private source bytes, paths, titles or keys.
func MetadataOnlyLogging(procedure string) bool {
	return procedure == leapmuxv1connect.WorkerAgentServiceAskSideChatProcedure ||
		procedure == leapmuxv1connect.WorkerAgentServiceWatchSideChatProcedure ||
		procedure == leapmuxv1connect.WorkerAgentServiceListSideChatsProcedure ||
		procedure == leapmuxv1connect.WorkerAgentServiceListSideChatStepsProcedure ||
		procedure == leapmuxv1connect.WorkerAgentServiceStopSideChatProcedure ||
		procedure == leapmuxv1connect.WorkerAgentServiceDeleteSideChatProcedure ||
		procedure == leapmuxv1connect.WorkerAgentServiceFailoverAgentProcedure ||
		procedure == leapmuxv1connect.WorkerSystemServiceReviewWorkerLifecycleProcedure ||
		procedure == leapmuxv1connect.WorkerSystemServiceApplyWorkerLifecycleProcedure ||
		procedure == leapmuxv1connect.WorkerSystemServiceStageSshWorkerRefreshProcedure ||
		procedure == leapmuxv1connect.WorkerSystemServiceDiscardSshWorkerRefreshProcedure ||
		procedure == leapmuxv1connect.WorkerSystemServiceApplySshWorkerLifecycleProcedure ||
		strings.HasPrefix(procedure, "/"+leapmuxv1connect.WorkerDevelopmentServiceName+"/") ||
		strings.HasPrefix(procedure, "/"+leapmuxv1connect.WorkerArtifactServiceName+"/") ||
		strings.HasPrefix(procedure, "/"+leapmuxv1connect.WorkerMemoryServiceName+"/") ||
		strings.HasPrefix(procedure, "/"+leapmuxv1connect.WorkerAutomationServiceName+"/") ||
		strings.HasPrefix(procedure, "/"+leapmuxv1connect.WorkerNotificationChannelServiceName+"/") ||
		strings.HasPrefix(procedure, "/"+leapmuxv1connect.WorkerSearchServiceName+"/") ||
		procedure == leapmuxv1connect.WorkerAgentServiceSearchAgentMessagesProcedure ||
		procedure == leapmuxv1connect.WorkerFileServiceSearchFilesProcedure ||
		strings.HasPrefix(procedure, "/"+leapmuxv1connect.WorkerComputerServiceName+"/") ||
		procedure == leapmuxv1connect.WorkerFileServiceReadFileProcedure ||
		procedure == leapmuxv1connect.WorkerFileServiceFindFilesProcedure ||
		procedure == leapmuxv1connect.WorkerAgentServiceListAgentCommandsProcedure ||
		procedure == leapmuxv1connect.WorkerGitServiceGetGitFileMetadataProcedure ||
		procedure == leapmuxv1connect.WorkerGitServiceReadGitFileProcedure ||
		procedure == leapmuxv1connect.WorkerGitServiceListGitBranchChangesProcedure ||
		procedure == leapmuxv1connect.WorkerGitServiceListReviewMarksProcedure ||
		procedure == leapmuxv1connect.WorkerGitServiceMarkFileReviewedProcedure ||
		procedure == leapmuxv1connect.WorkerGitServiceListReviewDraftCommentsProcedure ||
		procedure == leapmuxv1connect.WorkerGitServiceGetReviewDraftAttachmentProcedure ||
		procedure == leapmuxv1connect.WorkerGitServiceSaveReviewDraftCommentProcedure ||
		procedure == leapmuxv1connect.WorkerGitServiceClaimReviewDraftCommentsProcedure ||
		procedure == leapmuxv1connect.WorkerGitServiceReleaseReviewDraftCommentsProcedure ||
		procedure == leapmuxv1connect.WorkerGitServiceDeleteReviewDraftCommentsProcedure ||
		procedure == leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure ||
		procedure == leapmuxv1connect.WorkerPrivateServiceSnoozeTabAttentionProcedure ||
		procedure == leapmuxv1connect.WorkerPrivateServicePrepareCheckoutPinProcedure ||
		procedure == leapmuxv1connect.WorkerPrivateServiceResolveSidebarLocationsProcedure ||
		procedure == leapmuxv1connect.WorkerPrivateServiceResolveCheckoutPinsProcedure ||
		procedure == leapmuxv1connect.WorkerPrivateServiceListScratchFoldersProcedure ||
		procedure == leapmuxv1connect.WorkerPrivateServiceDeleteScratchFolderProcedure ||
		procedure == leapmuxv1connect.WorkerPrivateServiceListWorkspaceInfoProcedure ||
		procedure == leapmuxv1connect.WorkerPrivateServiceSetWorkspaceTitleProcedure ||
		procedure == leapmuxv1connect.WorkerPrivateServiceGetTabPayloadProcedure ||
		procedure == leapmuxv1connect.WorkerPrivateServiceGetWorkerDigestProcedure
}

// CoalescesClientStreamFrames reports whether a server-streaming procedure's
// client-to-worker frames are full-state snapshots where only the latest frame
// matters, allowing a cross-worker relay to drop superseded frames. Every other
// streaming procedure relays client frames in strict FIFO order.
func CoalescesClientStreamFrames(procedure string) bool {
	return procedure == leapmuxv1connect.WorkerWatchServiceWatchEventsProcedure
}

// Method is one declared leapmux.v1 method and its access options.
type Method struct {
	// Procedure is the Connect procedure path: /leapmux.v1.<Service>/<Method>.
	Procedure string
	// Host is the service's ServiceHost option. UNSPECIFIED when the service
	// declares none.
	Host leapmuxv1.ServiceHost
	// Access is the method's MethodAccess option, or nil when the method
	// declares none. Each call to Lookup, Methods or All returns a fresh
	// copy, so a caller may keep or change it without affecting the index.
	Access *leapmuxv1.MethodAccess
	// ServerStreaming reports whether the method returns a stream.
	ServerStreaming bool
}

// index maps a procedure path to its method. Built once at package init from
// the descriptors leapmuxv1 registers; the descriptors never change after init,
// so the index needs no lock.
var index = build()

func build() map[string]Method {
	out := make(map[string]Method)
	protoregistry.GlobalFiles.RangeFilesByPackage(Package, func(fd protoreflect.FileDescriptor) bool {
		services := fd.Services()
		for i := range services.Len() {
			sd := services.Get(i)
			host := leapmuxv1.ServiceHost_SERVICE_HOST_UNSPECIFIED
			if proto.HasExtension(sd.Options(), leapmuxv1.E_Host) {
				host = proto.GetExtension(sd.Options(), leapmuxv1.E_Host).(leapmuxv1.ServiceHost)
			}
			methods := sd.Methods()
			for j := range methods.Len() {
				md := methods.Get(j)
				var access *leapmuxv1.MethodAccess
				if proto.HasExtension(md.Options(), leapmuxv1.E_Access) {
					access = proto.GetExtension(md.Options(), leapmuxv1.E_Access).(*leapmuxv1.MethodAccess)
				}
				procedure := "/" + string(sd.FullName()) + "/" + string(md.Name())
				out[procedure] = Method{
					Procedure:       procedure,
					Host:            host,
					Access:          access,
					ServerStreaming: md.IsStreamingServer(),
				}
			}
		}
		return true
	})
	return out
}

// copyOf returns m with its own copy of Access.
func copyOf(m Method) Method {
	if m.Access != nil {
		m.Access = proto.CloneOf(m.Access)
	}
	return m
}

// Lookup returns the declared method for a procedure path.
func Lookup(procedure string) (Method, bool) {
	m, ok := index[procedure]
	if !ok {
		return Method{}, false
	}
	return copyOf(m), true
}

// Methods returns every declared method of a service with the given host,
// sorted by procedure.
func Methods(host leapmuxv1.ServiceHost) []Method {
	var out []Method
	for _, m := range index {
		if m.Host == host {
			out = append(out, copyOf(m))
		}
	}
	sortByProcedure(out)
	return out
}

// All returns every declared method, sorted by procedure.
func All() []Method {
	out := make([]Method, 0, len(index))
	for _, m := range index {
		out = append(out, copyOf(m))
	}
	sortByProcedure(out)
	return out
}

func sortByProcedure(methods []Method) {
	sort.Slice(methods, func(i, j int) bool { return methods[i].Procedure < methods[j].Procedure })
}

// ConstName returns the name of the leapmuxv1connect constant that holds a
// procedure path: /leapmux.v1.WorkerAgentService/OpenAgent becomes
// WorkerAgentServiceOpenAgentProcedure. It returns "" for a path that is not
// of that form. Source-scanning tests use it to match a registration written
// with the constant against the declared procedure.
func ConstName(procedure string) string {
	rest, ok := strings.CutPrefix(procedure, "/"+string(Package)+".")
	if !ok {
		return ""
	}
	service, method, ok := strings.Cut(rest, "/")
	if !ok || service == "" || method == "" || strings.Contains(method, "/") {
		return ""
	}
	return service + method + "Procedure"
}
