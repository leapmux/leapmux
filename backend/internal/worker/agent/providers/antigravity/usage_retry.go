package antigravity

import (
	"encoding/json"
	"time"

	"github.com/leapmux/leapmux/internal/worker/agent"
)

const (
	quotaErrorInfo = "type.googleapis.com/google.rpc.ErrorInfo"
	quotaRetryInfo = "type.googleapis.com/google.rpc.RetryInfo"
)

type quotaDetail struct {
	Type       string `json:"@type"`
	Reason     string `json:"reason"`
	RetryDelay string `json:"retryDelay"`
	Metadata   struct {
		Model     string `json:"model"`
		Timestamp string `json:"quotaResetTimeStamp"`
		Delay     string `json:"quotaResetDelay"`
	} `json:"metadata"`
}

// The language server sends stringified RPC details and can also embed
// the Google error response in details. The HTTP dump can contain headers.
// Retain only the quota declaration as the source of the retry.
func quotaRetry(raw json.RawMessage, now time.Time) (time.Time, []byte) {
	var step struct {
		ErrorMessage struct {
			Error struct {
				Code    int               `json:"errorCode"`
				Details string            `json:"details"`
				RPC     []json.RawMessage `json:"rpcErrorDetails"`
			} `json:"error"`
		} `json:"errorMessage"`
	}
	if json.Unmarshal(raw, &step) != nil {
		return time.Time{}, nil
	}
	failure := step.ErrorMessage.Error
	var nested struct {
		Error struct {
			Code    int               `json:"code"`
			Details []json.RawMessage `json:"details"`
		} `json:"error"`
	}
	if failure.Details != "" {
		if json.Unmarshal([]byte(failure.Details), &nested) != nil {
			nested.Error.Code = 0
			nested.Error.Details = nil
		}
	}
	if failure.Code != 429 && (failure.Code != 0 || nested.Error.Code != 429) {
		return time.Time{}, nil
	}
	var info quotaDetail
	var delay string
	var source []byte
	for _, record := range append(failure.RPC, nested.Error.Details...) {
		if len(record) > 0 && record[0] == '"' {
			var data string
			if json.Unmarshal(record, &data) != nil {
				continue
			}
			record = []byte(data)
		}
		var detail quotaDetail
		if json.Unmarshal(record, &detail) != nil {
			continue
		}
		switch detail.Type {
		case quotaErrorInfo:
			if detail.Reason == "QUOTA_EXHAUSTED" && source == nil {
				source = record
				info = detail
			}
		case quotaRetryInfo:
			delay = detail.RetryDelay
		}
	}
	if source == nil {
		return time.Time{}, nil
	}
	if reset, err := time.Parse(time.RFC3339Nano, info.Metadata.Timestamp); err == nil && reset.Unix() > 0 {
		return reset.UTC(), source
	}
	// Replayed steps must keep the original deadline.
	if created, ok := stepCreationTime(raw); ok {
		now = created
	}
	for _, value := range []string{info.Metadata.Delay, delay} {
		if wait, err := time.ParseDuration(value); err == nil && wait > 0 {
			return now.Add(wait).UTC(), source
		}
	}
	return time.Time{}, nil
}

func quotaForModels(models map[string]bool) agent.UsageLimitMatch {
	// A Gemini API-key error reports the family. A subscription error can
	// identify the exact variant. Never accept a different variant for it.
	eligible := make(map[string]bool, len(models)*2)
	for model, available := range models {
		if model != "" && available {
			family, _ := splitModelEffort(model)
			eligible[model] = true
			eligible[family] = true
		}
	}
	return func(source []byte, _ time.Time) bool {
		var info quotaDetail
		return json.Unmarshal(source, &info) == nil && info.Type == quotaErrorInfo && info.Reason == "QUOTA_EXHAUSTED" && eligible[info.Metadata.Model]
	}
}

// Wait for the root's native idle frame. A later successful model request
// can replace a held error before that frame arrives.
func (a *Agent) settleUsageRetry(completion agent.MessageCompletion, model string, failure json.RawMessage) {
	switch completion {
	case agent.MessageCompletionError:
		if reset, source := quotaRetry(failure, a.clock.Now()); source != nil {
			var info quotaDetail
			if model != "" && json.Unmarshal(source, &info) == nil && info.Metadata.Model == "" {
				info.Metadata.Model = model
				source, _ = json.Marshal(info)
			}
			a.sink.ScheduleUsageLimitRetry(reset, source)
		}
	case agent.MessageCompletionComplete:
		if model != "" {
			a.sink.CancelUsageLimitRetry(quotaForModels(map[string]bool{model: true}))
		}
	case agent.MessageCompletionFinished, agent.MessageCompletionInterrupted:
	}
}
