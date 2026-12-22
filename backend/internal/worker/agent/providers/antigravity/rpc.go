package antigravity

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/leapmux/leapmux/internal/util/id"
	"github.com/leapmux/leapmux/internal/worker/agent"
	"github.com/leapmux/leapmux/internal/worker/agent/providers/internal/providerkit"
)

const (
	languageServerService = "/exa.language_server_pb.LanguageServerService/"
	// The first update includes conversation-wide metadata even when the
	// requested page omits all steps. Long sessions can exceed 56 MiB.
	antigravityMaxFrameBytes = 256 << 20
	connectReadBufferBytes   = 64 * 1024
	connectJSONContentType   = "application/connect+json"
)

var connectHeaders = http.Header{"Connect-Protocol-Version": {"1"}}

var errLanguageServerNotConnected = errors.New("antigravity language server is not connected")

type antigravityRPC struct {
	endpoint *providerkit.HTTPEndpoint
	timeout  time.Duration
}

func (r antigravityRPC) do(ctx context.Context, method string, body, out any) error {
	if r.endpoint == nil {
		return errLanguageServerNotConnected
	}
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	return r.endpoint.Do(ctx, http.MethodPost, languageServerService+method, body, out)
}

func (r antigravityRPC) sendUserMessage(ctx context.Context, request map[string]any) error {
	return r.deliver(ctx, "SendUserCascadeMessage", request)
}

func (r antigravityRPC) handleInteraction(ctx context.Context, cascadeID string, interaction map[string]any) error {
	return r.deliver(ctx, "HandleCascadeUserInteraction", map[string]any{"cascadeId": cascadeID, "interaction": interaction})
}

func (r antigravityRPC) forkConversation(ctx context.Context, source string) (string, error) {
	count, err := r.readStepCount(ctx, source)
	if err != nil {
		return "", err
	}
	if count < 1 {
		return "", errors.New("the Antigravity conversation has no steps to fork")
	}
	var reply struct {
		ID string `json:"newCascadeId"`
	}
	if err := r.do(ctx, "ForkConversation", map[string]any{"sourceCascadeId": source, "forkAtStepIndex": count - 1, "targetForkWorkspace": "FORK_TARGET_CURRENT_WORKSPACE"}, &reply); err != nil {
		return "", err
	}
	if !agent.ValidForkID(source, reply.ID) {
		return "", errors.New("the Antigravity fork returned an invalid ID")
	}
	return reply.ID, nil
}

func (r antigravityRPC) startCascade(ctx context.Context, dirs []string) (string, error) {
	var reply struct {
		CascadeID string `json:"cascadeId"`
	}
	uris := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		uris = append(uris, fileURI(dir))
	}
	err := r.do(ctx, "StartCascade", map[string]any{
		"workspaceUris":  uris,
		"source":         "CORTEX_TRAJECTORY_SOURCE_CLI",
		"trajectoryType": "CORTEX_TRAJECTORY_TYPE_CASCADE",
	}, &reply)
	if err != nil {
		return "", err
	}
	if reply.CascadeID == "" {
		return "", fmt.Errorf("the Antigravity StartCascade call returned no cascade ID")
	}
	return reply.CascadeID, nil
}

func (r antigravityRPC) deliver(ctx context.Context, method string, body any) error {
	err := r.do(ctx, method, body, nil)
	if errors.Is(err, errLanguageServerNotConnected) {
		return err
	}
	return providerkit.ClassifyHTTPDeliveryError("the Antigravity request", err)
}

func (r antigravityRPC) cancel(ctx context.Context, cascadeID string) error {
	return r.do(ctx, "CancelCascadeInvocation", map[string]any{"cascadeId": cascadeID, "killBackgroundTasks": true}, nil)
}

func (r antigravityRPC) forceStopCascadeTree(ctx context.Context, cascadeID string) error {
	return r.do(ctx, "ForceStopCascadeTree", map[string]string{"conversationId": cascadeID}, nil)
}

func (r antigravityRPC) modelConfig(ctx context.Context) (antigravityCatalogReply, error) {
	var reply antigravityCatalogReply
	err := r.do(ctx, "GetCascadeModelConfigData", map[string]any{}, &reply)
	return reply, err
}

func (r antigravityRPC) quotaSummary(ctx context.Context) (antigravityQuotaSummary, error) {
	var reply struct {
		Response *antigravityQuotaSummary `json:"response"`
	}
	if err := r.do(ctx, "RetrieveUserQuotaSummary", map[string]any{"request": map[string]any{}}, &reply); err != nil {
		return antigravityQuotaSummary{}, err
	}
	if reply.Response == nil {
		return antigravityQuotaSummary{}, errors.New("the Antigravity language server returned no quota summary")
	}
	return *reply.Response, nil
}

type antigravityUserStatusPayload struct {
	Email            string `json:"email"`
	G1Tier           string `json:"g1Tier"`
	GoogleOneTier    string `json:"googleOneTier"`
	OrganizationName string `json:"organizationName"`
	AuthMode         string `json:"authMode"`
	AuthType         string `json:"authType"`
	UserTier         struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"userTier"`
	Organization struct {
		Name string `json:"name"`
	} `json:"organization"`
	PlanStatus struct {
		PlanInfo struct {
			TeamsTier        string `json:"teamsTier"`
			PlanName         string `json:"planName"`
			G1Tier           string `json:"g1Tier"`
			OrganizationName string `json:"organizationName"`
		} `json:"planInfo"`
	} `json:"planStatus"`
}

func (p antigravityUserStatusPayload) toUsageAccountInfo() (agent.UsageAccountInfo, bool) {
	emailHash := providerkit.HashEmailForIdentity(p.Email)
	if emailHash == "" {
		return agent.UsageAccountInfo{}, false
	}
	redacted := providerkit.RedactEmail(p.Email)
	planTier := providerkit.FirstNonEmpty(
		p.G1Tier,
		p.GoogleOneTier,
		p.PlanStatus.PlanInfo.G1Tier,
		p.PlanStatus.PlanInfo.PlanName,
		p.UserTier.Name,
		p.UserTier.ID,
		p.PlanStatus.PlanInfo.TeamsTier,
	)
	orgName := providerkit.FirstNonEmpty(
		p.OrganizationName,
		p.PlanStatus.PlanInfo.OrganizationName,
		p.Organization.Name,
	)
	authMode := providerkit.FirstNonEmpty(p.AuthMode, p.AuthType, "google_oauth")
	return agent.UsageAccountInfo{
		IdentityKey:   "agy:email:" + emailHash,
		DisplayLabel:  redacted,
		EmailRedacted: redacted,
		PlanTier:      planTier,
		AuthMode:      authMode,
		OrgName:       orgName,
	}, true
}

func (r antigravityRPC) userStatus(ctx context.Context) (antigravityUserStatusPayload, error) {
	var reply struct {
		UserStatus *antigravityUserStatusPayload `json:"userStatus"`
		antigravityUserStatusPayload
	}
	if err := r.do(ctx, "GetUserStatus", map[string]any{}, &reply); err != nil {
		return antigravityUserStatusPayload{}, err
	}
	if reply.UserStatus != nil {
		return *reply.UserStatus, nil
	}
	return reply.antigravityUserStatusPayload, nil
}

func (r antigravityRPC) authStatus(ctx context.Context) (antigravityUserStatusPayload, error) {
	var reply struct {
		AuthStatus *antigravityUserStatusPayload `json:"authStatus"`
		antigravityUserStatusPayload
	}
	if err := r.do(ctx, "GetAuthStatus", map[string]any{}, &reply); err != nil {
		return antigravityUserStatusPayload{}, err
	}
	if reply.AuthStatus != nil {
		return *reply.AuthStatus, nil
	}
	return reply.antigravityUserStatusPayload, nil
}

func (r antigravityRPC) steps(ctx context.Context, cascadeID string, offset int) ([]json.RawMessage, error) {
	var reply struct {
		Steps []json.RawMessage `json:"steps"`
	}
	err := r.do(ctx, "GetCascadeTrajectorySteps", map[string]any{"cascadeId": cascadeID, "stepOffset": offset}, &reply)
	return reply.Steps, err
}

// slashCommands lists the slash commands of the cascade, each with the whole
// info object that the language server returned for it. The language server
// needs that object back unchanged to run a command: a skill command states
// its skill only in fields beyond its name and type. A command whose info is
// absent or states no name is skipped.
func (r antigravityRPC) slashCommands(ctx context.Context, cascadeID string, config map[string]any) ([]listedSlashCommand, error) {
	var reply struct {
		Commands []struct {
			Info json.RawMessage `json:"info"`
		} `json:"commands"`
	}
	if err := r.do(ctx, "GetSlashCommands", map[string]any{"cascadeId": cascadeID, "cascadeConfig": config}, &reply); err != nil {
		return nil, err
	}
	commands := make([]listedSlashCommand, 0, len(reply.Commands))
	for _, command := range reply.Commands {
		var info struct {
			DefinitionPath string `json:"definitionPath"`
			Name           string `json:"name"`
			Type           string `json:"type"`
		}
		if len(command.Info) == 0 || json.Unmarshal(command.Info, &info) != nil || info.Name == "" {
			continue
		}
		commands = append(commands, listedSlashCommand{DefinitionPath: info.DefinitionPath, Name: info.Name, Type: info.Type, Info: command.Info})
	}
	return commands, nil
}

// cascadeSummary is what GetAllCascadeTrajectories states about one cascade.
type cascadeSummary struct {
	// ParentID is the cascade that started this one, or "" for a root.
	ParentID string
	// TypeName is the type of a subagent, such as antigravitySwarmWorkerType
	// for a worker of a native swarm.
	TypeName string
	// Killed reports that a swarm kill ended the cascade while it ran. A kill of
	// an idle worker leaves it false.
	Killed bool
}

// cascadeSummaries reads the summary of every cascade that the language
// server has loaded. A fresh language server has loaded only the cascades that
// something read since it started. A summary of another shape is skipped, so
// one such summary does not hide the rest.
func (r antigravityRPC) cascadeSummaries(ctx context.Context) (map[string]cascadeSummary, error) {
	var reply struct {
		TrajectorySummaries map[string]json.RawMessage `json:"trajectorySummaries"`
	}
	if err := r.do(ctx, "GetAllCascadeTrajectories", map[string]any{}, &reply); err != nil {
		return nil, err
	}
	summaries := make(map[string]cascadeSummary, len(reply.TrajectorySummaries))
	for id, raw := range reply.TrajectorySummaries {
		var summary struct {
			Killed             bool `json:"killed"`
			TrajectoryMetadata struct {
				ParentConversationID string `json:"parentConversationId"`
				SubagentSpec         struct {
					TypeName string `json:"typeName"`
				} `json:"subagentSpec"`
			} `json:"trajectoryMetadata"`
		}
		if id == "" || json.Unmarshal(raw, &summary) != nil {
			continue
		}
		summaries[id] = cascadeSummary{
			ParentID: summary.TrajectoryMetadata.ParentConversationID,
			TypeName: summary.TrajectoryMetadata.SubagentSpec.TypeName,
			Killed:   summary.Killed,
		}
	}
	return summaries, nil
}

// languageServerReadAttempts is the number of tries of one read of the
// language server (retryLanguageServerRead).
const languageServerReadAttempts = 3

// retryLanguageServerRead runs read up to languageServerReadAttempts times,
// each try under the API timeout, and waits on the agent's clock between two
// tries, 100 ms longer before each retry than before the last one. A "stream
// not found" answer ends the tries at once: the cascade does not exist, and
// asking again cannot change that. When ctx ends, it returns the error of ctx
// and waits no more.
func (a *Agent) retryLanguageServerRead(ctx context.Context, read func(context.Context) error) error {
	var err error
	for attempt := range languageServerReadAttempts {
		attemptCtx, cancel := context.WithTimeout(ctx, a.rpc.timeout)
		err = read(attemptCtx)
		cancel()
		if err == nil || isStreamNotFound(err) || attempt == languageServerReadAttempts-1 {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		timer := a.clock.NewTimer(time.Duration(attempt+1)*100*time.Millisecond, antigravityStreamReconnectTimerTag)
		select {
		case <-ctx.Done():
			timer.Stop(antigravityStreamReconnectTimerTag)
			return ctx.Err()
		case <-timer.C:
		}
	}
	return err
}

func (r antigravityRPC) status(ctx context.Context) error {
	return r.do(ctx, "GetStatus", map[string]any{}, nil)
}

var errStepCountRead = errors.New("antigravity step count read")

func (r antigravityRPC) readStepCount(ctx context.Context, conversationID string) (int, error) {
	return r.readStepProjection(ctx, conversationID, false)
}

func (r antigravityRPC) readStepProjection(ctx context.Context, conversationID string, requireProjection bool) (int, error) {
	var count int
	_, err := r.consumeStream(ctx, conversationID, pastEveryStep, func(update agentStateUpdate) error {
		// A status frame has no step projection. An empty step projection
		// still identifies a conversation and represents a valid zero count.
		steps := update.MainTrajectory.StepsUpdate
		if steps == nil {
			if !requireProjection {
				return errStepCountRead
			}
			return nil
		}
		count = steps.TotalLength
		return errStepCountRead
	})
	if errors.Is(err, errStepCountRead) {
		return count, nil
	}
	if err == nil {
		err = io.EOF
	}
	return 0, err
}

func encodeStreamRequest(conversationID, subscriberID string, startIndex int) ([]byte, error) {
	if subscriberID == "" {
		subscriberID = id.Generate()
	}
	payload, err := json.Marshal(map[string]any{
		"conversationId":         conversationID,
		"subscriberId":           subscriberID,
		"initialStepsPageBounds": map[string]any{"startIndex": startIndex},
	})
	if err != nil {
		return nil, err
	}
	return encodeSingleFrame(payload), nil
}

type streamEndError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *streamEndError) Error() string {
	if e.Message != "" {
		return "Antigravity stream ended: " + e.Code + ": " + e.Message
	}
	return "Antigravity stream ended: " + e.Code
}

type frameSizeError struct{ size uint32 }

func (e frameSizeError) Error() string {
	return fmt.Sprintf("Antigravity stream frame of %d bytes exceeds the %d-byte limit", e.size, antigravityMaxFrameBytes)
}

// frameReader preserves a transport failure even if the JSON decoder
// consumes it before the rest of the frame is drained.
type frameReader struct {
	io.LimitedReader
	readErr error
}

func (f *frameReader) Read(p []byte) (int, error) {
	n, err := f.LimitedReader.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		f.readErr = err
	}
	return n, err
}

// Decode straight from the frame. The legacy error mode validates the
// whole JSON value first, which would buffer the entire metadata array.
// Each target is private to one frame until the decoder accepts it.
func readStateFrame(reader io.Reader, length uint32, out any) error {
	frame := frameReader{LimitedReader: io.LimitedReader{R: reader, N: int64(length)}}
	err := jsonv2.UnmarshalRead(&frame, out, json.DefaultOptionsV1(), json.ReportErrorsWithLegacySemantics(false))
	if frame.readErr != nil {
		return frame.readErr
	}
	if frame.N > 0 {
		// A semantic error can leave part of the frame unread. Distinguish
		// that case from a short transport read, even if the JSON was valid.
		if _, drainErr := io.Copy(io.Discard, &frame); drainErr != nil {
			return drainErr
		}
		if frame.N > 0 {
			return io.ErrUnexpectedEOF
		}
	}
	if err != nil {
		return &undecodableFrameError{err: err}
	}
	return nil
}

func consumeStateStream(reader io.Reader, handler func(agentStateUpdate) error) (bool, error) {
	buffered := bufio.NewReaderSize(reader, connectReadBufferBytes)
	delivered := false
	for {
		header := make([]byte, 5)
		if _, err := io.ReadFull(buffered, header); err != nil {
			return delivered, err
		}
		flags := header[0]
		length := binary.BigEndian.Uint32(header[1:5])
		if length > antigravityMaxFrameBytes {
			return delivered, frameSizeError{size: length}
		}
		if flags&0x02 != 0 {
			var end struct {
				Error *streamEndError `json:"error"`
			}
			if err := readStateFrame(buffered, length, &end); err != nil {
				return delivered, fmt.Errorf("decode the Antigravity end frame: %w", err)
			}
			if end.Error != nil {
				return delivered, end.Error
			}
			return delivered, io.EOF
		}
		var envelope agentStateEnvelope
		if err := readStateFrame(buffered, length, &envelope); err != nil {
			return delivered, err
		}
		if envelope.Update == nil {
			return delivered, &undecodableFrameError{err: errors.New("frame has no update")}
		}
		if err := handler(*envelope.Update); err != nil {
			return delivered, err
		}
		delivered = true
	}
}

func (r antigravityRPC) openStateStream(ctx context.Context, conversationID string, startIndex int) (io.ReadCloser, error) {
	if r.endpoint == nil {
		return nil, errLanguageServerNotConnected
	}
	body, err := encodeStreamRequest(conversationID, id.Generate(), startIndex)
	if err != nil {
		return nil, err
	}
	response, err := r.endpoint.OpenStreamBody(ctx, http.MethodPost, languageServerService+"StreamAgentStateUpdates", connectHeaders, connectJSONContentType, body)
	if err != nil {
		return nil, err
	}
	return response.Body, nil
}

func (r antigravityRPC) consumeStream(ctx context.Context, conversationID string, startIndex int, handler func(agentStateUpdate) error) (bool, error) {
	body, err := r.openStateStream(ctx, conversationID, startIndex)
	if err != nil {
		return false, err
	}
	defer func() { _ = body.Close() }()
	return consumeStateStream(body, handler)
}

type preparedStateStream struct {
	body   io.ReadCloser
	reader *bufio.Reader
	first  agentStateUpdate
}

var errInitialStateRead = errors.New("the first Antigravity update arrived")

func (r antigravityRPC) prepareStateStream(ctx context.Context, conversationID string) (*preparedStateStream, error) {
	body, err := r.openStateStream(ctx, conversationID, 0)
	if err != nil {
		return nil, err
	}
	// Keep the same buffered reader when consumption resumes after adoption.
	stream := &preparedStateStream{body: body, reader: bufio.NewReaderSize(body, connectReadBufferBytes)}
	_, err = consumeStateStream(stream.reader, func(update agentStateUpdate) error {
		stream.first = update
		return errInitialStateRead
	})
	if !errors.Is(err, errInitialStateRead) {
		_ = stream.body.Close()
		return nil, err
	}
	return stream, nil
}

func (stream *preparedStateStream) consume(handler func(agentStateUpdate) error) (bool, error) {
	defer func() { _ = stream.body.Close() }()
	first := stream.first
	stream.first = agentStateUpdate{}
	if err := handler(first); err != nil {
		return false, err
	}
	_, err := consumeStateStream(stream.reader, handler)
	return true, err
}

type undecodableFrameError struct{ err error }

func (e *undecodableFrameError) Error() string {
	return "undecodable Antigravity frame: " + e.err.Error()
}
func (e *undecodableFrameError) Unwrap() error { return e.err }

func isStreamFatalOpen(err error) bool {
	var status *providerkit.HTTPStatusError
	if !errors.As(err, &status) {
		return false
	}
	return status.StatusCode == http.StatusNotImplemented || status.StatusCode >= 400 && status.StatusCode < 500 && status.StatusCode != http.StatusTooManyRequests
}

func isStreamNotFound(err error) bool {
	var end *streamEndError
	return errors.As(err, &end) && (end.Code == "not_found" || end.Code == "unimplemented") || providerkit.IsHTTPStatus(err, http.StatusNotFound)
}

func isFrameOversized(err error) bool {
	var size frameSizeError
	return errors.As(err, &size)
}

func isUndecodableFrame(err error) bool {
	var decode *undecodableFrameError
	return errors.As(err, &decode)
}

func streamErrorText(err error) string {
	var status *providerkit.HTTPStatusError
	if errors.As(err, &status) && status.Body != "" {
		return status.Body
	}
	return err.Error()
}

func encodeSingleFrame(payload []byte) []byte {
	var header [5]byte
	binary.BigEndian.PutUint32(header[1:], uint32(len(payload)))
	return slices.Concat(header[:], payload)
}
