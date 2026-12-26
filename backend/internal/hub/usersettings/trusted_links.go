package usersettings

import (
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/leapmux/leapmux/generated/contracts"
)

var disallowedWildcardSuffixSet = func() map[string]struct{} {
	m := make(map[string]struct{}, len(contracts.TrustedLinkDisallowedWildcardSuffixes))
	for _, s := range contracts.TrustedLinkDisallowedWildcardSuffixes {
		m[s] = struct{}{}
	}
	return m
}()

// ValidateTrustedLinkDomain validates a single canonical trusted-link domain
// pattern: either an exact host (lowercase ASCII hostname, IPv4 literal, or
// bracketed IPv6 literal) or a strict subdomain wildcard ("*.example.com").
//
// The validator refuses non-canonical forms (uppercase, surrounding spaces,
// trailing dots, schemes, ports, or paths) rather than rewriting them, matching
// validateFontFamily and validateTheme.
func ValidateTrustedLinkDomain(pattern string) error {
	if pattern == "" {
		return fmt.Errorf("domain pattern must not be empty")
	}
	if len(pattern) > contracts.MaxTrustedLinkDomainLength {
		return fmt.Errorf("domain pattern %q is too long: %d bytes (max %d)", echoLimit(pattern), len(pattern), contracts.MaxTrustedLinkDomainLength)
	}
	if strings.ContainsAny(pattern, " \t\r\n/?#\\@") {
		return fmt.Errorf("invalid domain pattern %q: must be a bare hostname or *.domain pattern", echoLimit(pattern))
	}
	for i := range len(pattern) {
		b := pattern[i]
		if b < 0x21 || b > 0x7e {
			return fmt.Errorf("invalid domain pattern %q: must contain ASCII characters only", echoLimit(pattern))
		}
		if b >= 'A' && b <= 'Z' {
			return fmt.Errorf("invalid domain pattern %q: must be lowercase", echoLimit(pattern))
		}
	}

	if strings.HasPrefix(pattern, "*.") {
		base := pattern[2:]
		if strings.Contains(base, "*") {
			return fmt.Errorf("invalid domain pattern %q: wildcard is allowed only as a leading \"*.\" prefix", echoLimit(pattern))
		}
		if err := validateDNSName(base, true); err != nil {
			return fmt.Errorf("invalid domain pattern %q: %w", echoLimit(pattern), err)
		}
		if _, blocked := disallowedWildcardSuffixSet[base]; blocked {
			return fmt.Errorf("invalid domain pattern %q: wildcard is too broad for %q", echoLimit(pattern), base)
		}
		return nil
	}

	if strings.Contains(pattern, "*") {
		return fmt.Errorf("invalid domain pattern %q: wildcard is allowed only as a leading \"*.\" prefix", echoLimit(pattern))
	}

	// Bracketed IPv6 literal (matching URL.hostname).
	if strings.HasPrefix(pattern, "[") || strings.HasSuffix(pattern, "]") {
		if !strings.HasPrefix(pattern, "[") || !strings.HasSuffix(pattern, "]") {
			return fmt.Errorf("invalid domain pattern %q: malformed IPv6 literal", echoLimit(pattern))
		}
		inner := pattern[1 : len(pattern)-1]
		addr, err := netip.ParseAddr(inner)
		if err != nil || !addr.Is6() || addr.Zone() != "" || addr.String() != inner {
			return fmt.Errorf("invalid domain pattern %q: must be a canonical bracketed IPv6 address", echoLimit(pattern))
		}
		return nil
	}

	// IPv4 literal (canonical dotted-quad).
	if addr, err := netip.ParseAddr(pattern); err == nil && addr.Is4() {
		if addr.String() != pattern {
			return fmt.Errorf("invalid domain pattern %q: must be a canonical IPv4 address", echoLimit(pattern))
		}
		return nil
	}

	if err := validateDNSName(pattern, false); err != nil {
		return fmt.Errorf("invalid domain pattern %q: %w", echoLimit(pattern), err)
	}
	return nil
}

func validateDNSName(name string, requireMultiLabel bool) error {
	if name == "" || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".") {
		return fmt.Errorf("must not start or end with a dot")
	}
	labels := strings.Split(name, ".")
	if requireMultiLabel && len(labels) < 2 {
		return fmt.Errorf("wildcard base must have at least two labels")
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return fmt.Errorf("each label must be between 1 and 63 characters")
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return fmt.Errorf("labels must not start or end with a hyphen")
		}
		for i := range len(label) {
			b := label[i]
			if (b < 'a' || b > 'z') && (b < '0' || b > '9') && b != '-' {
				return fmt.Errorf("labels may contain only lowercase letters, digits, and hyphens")
			}
		}
	}
	// Multi-label hostnames whose final label is all digits are not valid DNS
	// domains (and prevent bogus numeric strings like 999.999.999.999 or
	// wildcard IP bases like *.168.1.1).
	if len(labels) >= 2 && isAllDigits(labels[len(labels)-1]) {
		return fmt.Errorf("top-level label must not be all digits")
	}
	return nil
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func normalizeTrustedLinkDomains(_, next []string, _ map[string]bool) []string {
	if next == nil {
		return []string{}
	}
	return next
}

func validateTrustedLinkDomains(domains []string) error {
	if len(domains) > contracts.MaxTrustedLinkDomains {
		return fmt.Errorf("too many trusted link domains: %d (max %d)", len(domains), contracts.MaxTrustedLinkDomains)
	}
	seen := make(map[string]struct{}, len(domains))
	for _, pattern := range domains {
		if err := ValidateTrustedLinkDomain(pattern); err != nil {
			return err
		}
		if _, dup := seen[pattern]; dup {
			return fmt.Errorf("duplicate trusted link domain %q", pattern)
		}
		seen[pattern] = struct{}{}
	}
	return nil
}

func defaultTrustedLinkDomains() []string {
	return slices.Clone(contracts.TrustedLinkDefaultDomains)
}
