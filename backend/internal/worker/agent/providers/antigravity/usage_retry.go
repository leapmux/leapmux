package antigravity

import (
	"encoding/json"
	"strings"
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

// googleRPCRetryAfter extracts a structured retry deadline from a Google API or
// Connect RPC JSON error body containing google.rpc.RetryInfo (retryDelay) or
// google.rpc.ErrorInfo (quotaResetTimeStamp / quotaResetDelay).
func googleRPCRetryAfter(body string, now time.Time) (time.Time, bool) {
	trimmed := strings.TrimSpace(body)
	if trimmed == "" || trimmed[0] != '{' {
		return time.Time{}, false
	}
	var envelope struct {
		Code    string            `json:"code"`
		Details []json.RawMessage `json:"details"`
		Error   *struct {
			Code    int               `json:"code"`
			Status  string            `json:"status"`
			Details []json.RawMessage `json:"details"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(trimmed), &envelope) != nil {
		return time.Time{}, false
	}

	details := envelope.Details
	if envelope.Error != nil && len(envelope.Error.Details) > 0 {
		details = append(details, envelope.Error.Details...)
	}
	if len(details) == 0 {
		return time.Time{}, false
	}

	var (
		retryDelay string
		resetTS    string
		resetDelay string
	)
	for _, rawDetail := range details {
		if len(rawDetail) > 0 && rawDetail[0] == '"' {
			var unquoted string
			if json.Unmarshal(rawDetail, &unquoted) != nil {
				continue
			}
			rawDetail = []byte(unquoted)
		}
		var detail struct {
			AtType     string `json:"@type"`
			Type       string `json:"type"`
			RetryDelay string `json:"retryDelay"`
			Metadata   struct {
				Timestamp string `json:"quotaResetTimeStamp"`
				Delay     string `json:"quotaResetDelay"`
			} `json:"metadata"`
			Debug *struct {
				RetryDelay string `json:"retryDelay"`
				Metadata   struct {
					Timestamp string `json:"quotaResetTimeStamp"`
					Delay     string `json:"quotaResetDelay"`
				} `json:"metadata"`
			} `json:"debug"`
		}
		if json.Unmarshal(rawDetail, &detail) != nil {
			continue
		}
		typeName := detail.AtType
		if typeName == "" {
			typeName = detail.Type
		}
		switch typeName {
		case quotaRetryInfo, "google.rpc.RetryInfo":
			if retryDelay == "" {
				if detail.RetryDelay != "" {
					retryDelay = detail.RetryDelay
				} else if detail.Debug != nil && detail.Debug.RetryDelay != "" {
					retryDelay = detail.Debug.RetryDelay
				}
			}
		case quotaErrorInfo, "google.rpc.ErrorInfo":
			if resetTS == "" {
				if detail.Metadata.Timestamp != "" {
					resetTS = detail.Metadata.Timestamp
				} else if detail.Debug != nil && detail.Debug.Metadata.Timestamp != "" {
					resetTS = detail.Debug.Metadata.Timestamp
				}
			}
			if resetDelay == "" {
				if detail.Metadata.Delay != "" {
					resetDelay = detail.Metadata.Delay
				} else if detail.Debug != nil && detail.Debug.Metadata.Delay != "" {
					resetDelay = detail.Debug.Metadata.Delay
				}
			}
		}
	}

	// Prefer explicit RetryInfo.retryDelay, then ErrorInfo.quotaResetDelay, then quotaResetTimeStamp.
	for _, rawDur := range []string{retryDelay, resetDelay} {
		if rawDur == "" {
			continue
		}
		if wait, err := time.ParseDuration(rawDur); err == nil && wait > 0 {
			return now.UTC().Add(wait), true
		}
	}
	if resetTS != "" {
		if ts, err := time.Parse(time.RFC3339Nano, resetTS); err == nil && ts.After(now) {
			return ts.UTC(), true
		}
	}
	return time.Time{}, false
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
