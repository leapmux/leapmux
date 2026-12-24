package providerkit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/leapmux/leapmux/internal/util/regularfile"
)

const fileGuardHashBytes = 4096

// NormalizeCacheInclusiveInput subtracts cache read and cache write tokens from
// a cache-inclusive input token count, clamping at zero.
func NormalizeCacheInclusiveInput(input, cacheRead, cacheWrite int64) int64 {
	if input <= 0 {
		return 0
	}
	uncached := input - max(0, cacheRead) - max(0, cacheWrite)
	if uncached < 0 {
		return 0
	}
	return uncached
}

// NormalizeReasoningInclusiveOutput subtracts reasoning/thinking tokens from a
// reasoning-inclusive output token count, clamping at zero.
func NormalizeReasoningInclusiveOutput(output, reasoning int64) int64 {
	if output <= 0 {
		return 0
	}
	nonReasoning := output - max(0, reasoning)
	if nonReasoning < 0 {
		return 0
	}
	return nonReasoning
}

// HashEmailForIdentity returns a deterministic lowercase SHA-256 hex prefix
// suitable for canonical cross-Worker identity keys without storing raw PII.
func HashEmailForIdentity(email string) string {
	normalized := strings.ToLower(strings.TrimSpace(email))
	if normalized == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:8])
}

// RedactEmail masks the local part of an email address (for example,
// "trustin@company.com" -> "t***@company.com"). Non-email values are masked to
// their first character followed by "***" or returned empty when blank.
func RedactEmail(email string) string {
	trimmed := strings.TrimSpace(email)
	if trimmed == "" {
		return ""
	}
	local, domain, ok := strings.Cut(trimmed, "@")
	if !ok || local == "" || domain == "" {
		runes := []rune(trimmed)
		return string(runes[0]) + "***"
	}
	localRunes := []rune(local)
	return string(localRunes[0]) + "***@" + strings.ToLower(domain)
}

// FileGuardHash returns the lowercase SHA-256 hex digest of the first 4 KiB of
// path so incremental file scanners can detect file truncation or rotation.
func FileGuardHash(path string) (string, error) {
	return FileGuardHashPrefix(path, fileGuardHashBytes)
}

// FileGuardHashPrefix returns the lowercase SHA-256 hex digest of up to
// min(maxBytes, 4096) leading bytes of path. When maxBytes <= 0, it hashes up
// to 4096 bytes.
func FileGuardHashPrefix(path string, maxBytes int64) (string, error) {
	f, _, err := regularfile.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()

	limit := int64(fileGuardHashBytes)
	if maxBytes > 0 && maxBytes < limit {
		limit = maxBytes
	}
	h := sha256.New()
	if _, err := io.CopyN(h, f, limit); err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// FileGuardMatches reports whether path still starts with the same prefix that
// produced prevHash when prevOffset bytes were previously consumed. When
// prevOffset < 4096, it hashes only the first prevOffset bytes so append-only
// growth below 4 KiB does not trigger a false rewrite reset.
func FileGuardMatches(path string, prevOffset int64, prevHash, currentHash string) bool {
	if prevHash == "" {
		return true
	}
	if prevOffset >= fileGuardHashBytes {
		return currentHash != "" && currentHash == prevHash
	}
	if prevOffset <= 0 {
		return false
	}
	prefixHash, err := FileGuardHashPrefix(path, prevOffset)
	if err != nil {
		return false
	}
	return prefixHash == prevHash
}

// FloatToMicros converts a non-negative finite float64 amount (USD, credits,
// etc.) into micro-units (1e-6), clamping NaN/Inf/negative to 0 and saturating
// values that exceed int64 range at math.MaxInt64.
func FloatToMicros(v float64) int64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0
	}
	scaled := math.Round(v * 1_000_000)
	if math.IsNaN(scaled) || math.IsInf(scaled, 0) || scaled <= 0 {
		return 0
	}
	if scaled >= float64(math.MaxInt64) {
		return math.MaxInt64
	}
	return int64(scaled)
}

// SafeUtilization computes used / limit when both are finite, limit > 0, and
// used >= 0, returning (0, false) if the quotient is NaN or infinite.
func SafeUtilization(used, limit float64) (float64, bool) {
	if math.IsNaN(used) || math.IsInf(used, 0) || math.IsNaN(limit) || math.IsInf(limit, 0) || used < 0 || limit <= 0 {
		return 0, false
	}
	util := used / limit
	if math.IsNaN(util) || math.IsInf(util, 0) || util < 0 {
		return 0, false
	}
	return util, true
}

// FirstNonEmpty returns the first trimmed non-empty string among values.
func FirstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// ParseFlexibleTimestamp decodes an RFC3339/RFC3339Nano string or a Unix
// seconds/milliseconds numeric or numeric-string JSON value, falling back to
// fallback when absent or invalid.
func ParseFlexibleTimestamp(raw json.RawMessage, fallback time.Time) time.Time {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return fallback
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		s = strings.TrimSpace(s)
		if s == "" {
			return fallback
		}
		if ts, ok := parseTimestampString(s); ok {
			return ts
		}
		return fallback
	}
	var num float64
	if err := json.Unmarshal(raw, &num); err == nil {
		if ts, ok := UnixFloatToTime(num); ok {
			return ts
		}
	}
	return fallback
}

// UnixFloatToTime converts a finite positive Unix timestamp in seconds or
// milliseconds (when >= 1e12) to UTC time, rejecting values that overflow int64.
func UnixFloatToTime(num float64) (time.Time, bool) {
	if math.IsNaN(num) || math.IsInf(num, 0) || num <= 0 {
		return time.Time{}, false
	}
	if num >= 1e12 {
		if num >= float64(math.MaxInt64) {
			return time.Time{}, false
		}
		return time.UnixMilli(int64(num)).UTC(), true
	}
	if num >= float64(math.MaxInt64)/1e9 {
		// Still valid as Unix seconds up to ~292 billion years if we don't multiply by 1e9,
		// reject implausible far-future values that overflow int64.
		if num >= float64(math.MaxInt64) {
			return time.Time{}, false
		}
		return time.Unix(int64(num), 0).UTC(), true
	}
	return time.Unix(int64(num), 0).UTC(), true
}

// UnixIntToTime converts a positive Unix timestamp in seconds or milliseconds
// (when >= 1e12) to UTC time.
func UnixIntToTime(v int64) (time.Time, bool) {
	if v <= 0 {
		return time.Time{}, false
	}
	if v >= 1_000_000_000_000 {
		return time.UnixMilli(v).UTC(), true
	}
	return time.Unix(v, 0).UTC(), true
}

func parseTimestampString(s string) (time.Time, bool) {
	if ts, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return ts.UTC(), true
	}
	if ts, err := time.Parse(time.RFC3339, s); err == nil {
		return ts.UTC(), true
	}
	if iv, err := strconv.ParseInt(s, 10, 64); err == nil {
		return UnixIntToTime(iv)
	}
	if fv, err := strconv.ParseFloat(s, 64); err == nil {
		return UnixFloatToTime(fv)
	}
	return time.Time{}, false
}
