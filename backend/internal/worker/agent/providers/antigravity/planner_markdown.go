package antigravity

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// preprocessAntigravityPlannerMarkdown rewrites Antigravity CLI custom tags,
// goal markers, and links into standard inline Markdown. Mirrors
// frontend/src/components/chat/providers/antigravity/extractors/plannerMarkdown.ts
// byte-for-byte; both implementations share testdata/antigravity_planner_markdown_conformance.json.

type fencedBlock struct {
	text     string
	isFenced bool
}

type proseToken struct {
	text        string
	isProtected bool
}

type linePieceKind uint8

const (
	linePieceText linePieceKind = iota
	linePieceProtected
	linePieceMarker
)

type linePiece struct {
	kind linePieceKind
	text string
}

type logicalLine struct {
	pieces       []linePiece
	ending       string
	hasProtected bool
}

var (
	fastPathTriggerRe = regexp.MustCompile(`<|[cC][cC][iI]:|[cC][oO][nN][vV][eE][rR][sS][aA][tT][iI][oO][nN]://`)

	pluginCardRe = regexp.MustCompile(`^<plugin-card[ \t\r\n]+catalog-id[ \t\r\n]*=[ \t\r\n]*(?:"([^"<>]*)"|'([^'<>]*)')[ \t\r\n]*(?:/>|>[ \t\r\n]*</plugin-card[ \t\r\n]*>)`)

	trailingClosePluginRe     = regexp.MustCompile(`^[ \t\r\n]*</plugin-card[ \t\r\n]*>`)
	trailingCloseCredentialRe = regexp.MustCompile(`^[ \t\r\n]*</credential-card[ \t\r\n]*>`)
	trailingCloseAutomationRe = regexp.MustCompile(`(?i)^[ \t\r\n]*</automation-card[ \t\r\n]*>`)
	trailingCloseAgentEmbedRe = regexp.MustCompile(`(?i)^[ \t\r\n]*</agent-embed[ \t\r\n]*>`)

	pluginIDValidRe       = regexp.MustCompile(`^[A-Za-z0-9_.@:/ -]{1,256}$`)
	pluginIDMarketplaceRe = regexp.MustCompile(`^(?:-?[0-9]+|[^/ \t\r\n]+/[^/ \t\r\n]+/[^/ \t\r\n]+)$`)
	automationSegmentRe   = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	agentEmbedSrcRe       = regexp.MustCompile(`(?i)^file:///[^"<>?#]+\.html$`)
	agentEmbedUncRe       = regexp.MustCompile(`(?i)^file:///(?:[/\\]|%2f|%5c)`)

	blankLineAtRe      = regexp.MustCompile(`^\r?\n[ \t]*\r?\n`)
	conversationDestRe = regexp.MustCompile(`^\(<?[cC][oO][nN][vV][eE][rR][sS][aA][tT][iI][oO][nN]://([A-Za-z0-9._-]+)>?\)`)

	cciInlineLinkRe        = regexp.MustCompile(`(\]\([ \t]*<?)[cC][cC][iI]:[0-9]+://([fF][iI][lL][eE]:///)`)
	cciRefDefRe            = regexp.MustCompile(`(?m)^([ ]{0,3}\[[^\]\r\n]+\]:[ \t]*<?)[cC][cC][iI]:[0-9]+://([fF][iI][lL][eE]:///)`)
	cciAutolinkRe          = regexp.MustCompile(`(<)[cC][cC][iI]:[0-9]+://([fF][iI][lL][eE]:///[^<> \t\r\n]+>)`)
	conversationAutolinkRe = regexp.MustCompile(`<[cC][oO][nN][vV][eE][rR][sS][aA][tT][iI][oO][nN]://([A-Za-z0-9._-]+)>`)

	goalMarkerRe          = regexp.MustCompile(`<!--[ \t]*(?:GOAL_COMPLETE|GOAL_CANCELLED)[ \t]*-->`)
	horizontalSpaceOnlyRe = regexp.MustCompile(`^[ \t]*$`)
)

func isAsciiSpaceByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func isAsciiAlphaByte(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func isAsciiAttrNameByte(b byte) bool {
	return isAsciiAlphaByte(b) || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func toAsciiLower(value string) string {
	var b strings.Builder
	last := 0
	for i := 0; i < len(value); i++ {
		if value[i] >= 'A' && value[i] <= 'Z' {
			if b.Len() == 0 {
				b.Grow(len(value))
			}
			b.WriteString(value[last:i])
			b.WriteByte(value[i] + 32)
			last = i + 1
		}
	}
	if last == 0 {
		return value
	}
	b.WriteString(value[last:])
	return b.String()
}

func trimAsciiSpace(value string) string {
	start := 0
	end := len(value)
	for start < end && isAsciiSpaceByte(value[start]) {
		start++
	}
	for end > start && isAsciiSpaceByte(value[end-1]) {
		end--
	}
	return value[start:end]
}

func normalizeAttrText(value string) string {
	var b strings.Builder
	b.Grow(len(value))
	pendingSpace := false
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c <= 0x20 || c == 0x7F {
			if b.Len() > 0 {
				pendingSpace = true
			}
			continue
		}
		if pendingSpace {
			b.WriteByte(' ')
			pendingSpace = false
		}
		b.WriteByte(c)
	}
	return b.String()
}

func escapeMarkdownText(value string) string {
	norm := normalizeAttrText(value)
	var b strings.Builder
	b.Grow(len(norm))
	for i := 0; i < len(norm); i++ {
		c := norm[i]
		switch c {
		case '\\', '`', '*', '_', '[', ']', '<', '>', '~', '|', '#':
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	return b.String()
}

func inlineCodeSpan(value string) string {
	norm := normalizeAttrText(value)
	maxRun := 0
	run := 0
	for i := 0; i < len(norm); i++ {
		if norm[i] == '`' {
			run++
			if run > maxRun {
				maxRun = run
			}
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", maxRun+1)
	needsPad := strings.HasPrefix(norm, "`") || strings.HasSuffix(norm, "`") ||
		(len(norm) > 0 && norm[0] == ' ' && norm[len(norm)-1] == ' ')
	if needsPad {
		return fence + " " + norm + " " + fence
	}
	return fence + norm + fence
}

func encodeMarkdownLinkDest(uri string) string {
	var b strings.Builder
	last := 0
	for i := 0; i < len(uri); i++ {
		var encoded string
		switch uri[i] {
		case ' ':
			encoded = "%20"
		case '(':
			encoded = "%28"
		case ')':
			encoded = "%29"
		case '<':
			encoded = "%3C"
		case '>':
			encoded = "%3E"
		case '\\':
			encoded = "%5C"
		default:
			continue
		}
		if b.Len() == 0 {
			b.Grow(len(uri) + 16)
		}
		b.WriteString(uri[last:i])
		b.WriteString(encoded)
		last = i + 1
	}
	if last == 0 {
		return uri
	}
	b.WriteString(uri[last:])
	return b.String()
}

func safeDecodePathSegment(segment string) string {
	if decoded, err := url.PathUnescape(segment); err == nil && utf8.ValidString(decoded) {
		return decoded
	}
	return segment
}

func hasAsciiControlChar(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] <= 0x1F || value[i] == 0x7F {
			return true
		}
	}
	return false
}

func shortConversationID(id string) string {
	runes := []rune(id)
	if len(runes) <= 8 {
		return id
	}
	return string(runes[:8])
}

type parsedCustomTag struct {
	attrs       map[string]string
	end         int
	selfClosing bool
}

func matchesTagNameAt(text string, pos int, tagName string, caseInsensitive bool) bool {
	if pos+len(tagName) > len(text) {
		return false
	}
	slice := text[pos : pos+len(tagName)]
	if caseInsensitive {
		return toAsciiLower(slice) == tagName
	}
	return slice == tagName
}

// parseCustomTag parses an opening custom tag with quote-aware attributes and
// its closing delimiter (`/>` or `>[ \t\r\n]*</tagName[ \t\r\n]*>`) in a single
// linear scan.
func parseCustomTag(
	text string,
	pos int,
	tagName string,
	caseInsensitive bool,
	requireSpaceAfterName bool,
	trailingCloseRe *regexp.Regexp,
) (parsedCustomTag, bool) {
	if pos >= len(text) || text[pos] != '<' {
		return parsedCustomTag{}, false
	}
	nameStart := pos + 1
	if !matchesTagNameAt(text, nameStart, tagName, caseInsensitive) {
		return parsedCustomTag{}, false
	}

	cur := nameStart + len(tagName)
	hasLeadingSpace := cur < len(text) && isAsciiSpaceByte(text[cur])
	if requireSpaceAfterName && !hasLeadingSpace {
		return parsedCustomTag{}, false
	}
	if !hasLeadingSpace {
		isClose := (cur < len(text) && text[cur] == '>') ||
			(cur+1 < len(text) && text[cur] == '/' && text[cur+1] == '>')
		if !isClose {
			return parsedCustomTag{}, false
		}
	}

	attrs := make(map[string]string)
	selfClosing := false
	closed := false

	for cur < len(text) {
		for cur < len(text) && isAsciiSpaceByte(text[cur]) {
			cur++
		}
		if cur >= len(text) {
			return parsedCustomTag{}, false
		}

		ch := text[cur]
		if ch == '>' {
			cur++
			closed = true
			break
		}
		if ch == '/' && cur+1 < len(text) && text[cur+1] == '>' {
			cur += 2
			selfClosing = true
			closed = true
			break
		}

		if !isAsciiAlphaByte(ch) {
			return parsedCustomTag{}, false
		}
		attrNameStart := cur
		cur++
		for cur < len(text) && isAsciiAttrNameByte(text[cur]) {
			cur++
		}
		name := text[attrNameStart:cur]

		wsStart := cur
		for cur < len(text) && isAsciiSpaceByte(text[cur]) {
			cur++
		}
		consumedWs := cur > wsStart

		if cur < len(text) && text[cur] == '=' {
			cur++
			for cur < len(text) && isAsciiSpaceByte(text[cur]) {
				cur++
			}
			if cur >= len(text) {
				return parsedCustomTag{}, false
			}
			quote := text[cur]
			if quote != '"' && quote != '\'' {
				return parsedCustomTag{}, false
			}
			cur++
			valStart := cur
			for cur < len(text) && text[cur] != quote {
				cur++
			}
			if cur >= len(text) {
				return parsedCustomTag{}, false
			}
			val := text[valStart:cur]
			cur++
			key := name
			if caseInsensitive {
				key = toAsciiLower(name)
			}
			if _, exists := attrs[key]; !exists {
				attrs[key] = val
			}

			if cur >= len(text) {
				return parsedCustomTag{}, false
			}
			next := text[cur]
			nextIsDelimiter := isAsciiSpaceByte(next) ||
				next == '>' ||
				(next == '/' && cur+1 < len(text) && text[cur+1] == '>')
			if !nextIsDelimiter {
				return parsedCustomTag{}, false
			}
		} else {
			if cur >= len(text) {
				return parsedCustomTag{}, false
			}
			next := text[cur]
			nextIsDelimiter := consumedWs ||
				next == '>' ||
				(next == '/' && cur+1 < len(text) && text[cur+1] == '>')
			if !nextIsDelimiter {
				return parsedCustomTag{}, false
			}
		}
	}

	if !closed {
		return parsedCustomTag{}, false
	}

	if !selfClosing {
		loc := trailingCloseRe.FindStringIndex(text[cur:])
		if loc == nil {
			return parsedCustomTag{}, false
		}
		cur += loc[1]
	}

	return parsedCustomTag{attrs: attrs, end: cur, selfClosing: selfClosing}, true
}

func parseOpeningFence(lineContent string) (byte, int, bool) {
	i := 0
	for i < len(lineContent) && i < 3 && lineContent[i] == ' ' {
		i++
	}
	if i >= len(lineContent) {
		return 0, 0, false
	}
	fenceChar := lineContent[i]
	if fenceChar != '`' && fenceChar != '~' {
		return 0, 0, false
	}
	start := i
	for i < len(lineContent) && lineContent[i] == fenceChar {
		i++
	}
	length := i - start
	if length < 3 {
		return 0, 0, false
	}
	if fenceChar == '`' && strings.ContainsRune(lineContent[i:], '`') {
		return 0, 0, false
	}
	return fenceChar, length, true
}

func isClosingFence(lineContent string, fenceChar byte, minLen int) bool {
	i := 0
	for i < len(lineContent) && i < 3 && lineContent[i] == ' ' {
		i++
	}
	start := i
	for i < len(lineContent) && lineContent[i] == fenceChar {
		i++
	}
	if i-start < minLen {
		return false
	}
	for i < len(lineContent) {
		if lineContent[i] != ' ' && lineContent[i] != '\t' {
			return false
		}
		i++
	}
	return true
}

func splitFencedCodeBlocks(text string) []fencedBlock {
	var blocks []fencedBlock
	inFence := false
	var fenceChar byte
	fenceLen := 0
	blockStart := 0
	pos := 0

	for pos < len(text) {
		nlRel := strings.IndexByte(text[pos:], '\n')
		var lineEnd, contentEnd int
		if nlRel == -1 {
			lineEnd = len(text)
			contentEnd = len(text)
		} else {
			lineEnd = pos + nlRel + 1
			contentEnd = pos + nlRel
		}
		if contentEnd > pos && text[contentEnd-1] == '\r' {
			contentEnd--
		}
		lineContent := text[pos:contentEnd]

		if !inFence {
			if ch, length, ok := parseOpeningFence(lineContent); ok {
				if pos > blockStart {
					blocks = append(blocks, fencedBlock{text: text[blockStart:pos], isFenced: false})
				}
				inFence = true
				fenceChar = ch
				fenceLen = length
				blockStart = pos
			}
		} else if isClosingFence(lineContent, fenceChar, fenceLen) {
			blocks = append(blocks, fencedBlock{text: text[blockStart:lineEnd], isFenced: true})
			inFence = false
			blockStart = lineEnd
		}

		pos = lineEnd
	}

	if blockStart < len(text) {
		blocks = append(blocks, fencedBlock{text: text[blockStart:], isFenced: inFence})
	}

	return blocks
}

func formatPluginCard(rawID string) (string, bool) {
	id := trimAsciiSpace(rawID)
	if !pluginIDValidRe.MatchString(id) {
		return "", false
	}
	action := "sign in via Antigravity `/plugin`."
	if pluginIDMarketplaceRe.MatchString(id) {
		action = "install via Antigravity `/plugin`."
	}
	return "**Plugin:** " + inlineCodeSpan(id) + " — " + action, true
}

func formatEnvCredential(label, envVar string) string {
	if label != "" && envVar != "" && label != envVar {
		return "**Credential:** " + escapeMarkdownText(label) + " (" + inlineCodeSpan(envVar) + ") — add this environment secret via Antigravity `/credentials`."
	}
	if envVar != "" {
		return "**Credential:** " + inlineCodeSpan(envVar) + " — add this environment secret via Antigravity `/credentials`."
	}
	if label != "" {
		return "**Credential:** " + escapeMarkdownText(label) + " — add this environment secret via Antigravity `/credentials`."
	}
	return "**Credential:** Add this environment secret via Antigravity `/credentials`."
}

func formatCredentialCard(attrs map[string]string) (string, bool) {
	get := func(key string) string {
		return normalizeAttrText(attrs[key])
	}
	kind := get("kind")
	pluginID := get("plugin-id")
	label := get("label")
	envVar := get("env-var")
	reason := get("reason")
	allowedHosts := get("allowed-hosts")
	headerName := get("header-name")
	headerPrefix := get("header-prefix")
	location := get("location")

	var body string
	switch {
	case kind == "env":
		body = formatEnvCredential(label, envVar)
	case kind == "http_secret":
		var parts []string
		if location != "" && (toAsciiLower(location) != "header" || headerName == "") {
			parts = append(parts, "location "+inlineCodeSpan(location))
		}
		if headerName != "" && headerPrefix != "" {
			parts = append(parts, "header "+inlineCodeSpan(headerName)+" with prefix "+inlineCodeSpan(headerPrefix))
		} else if headerName != "" {
			parts = append(parts, "header "+inlineCodeSpan(headerName))
		} else if headerPrefix != "" {
			parts = append(parts, "prefix "+inlineCodeSpan(headerPrefix))
		}
		if allowedHosts != "" {
			parts = append(parts, "hosts "+inlineCodeSpan(allowedHosts))
		}
		details := strings.Join(parts, ", ")
		switch {
		case label != "":
			if details != "" {
				body = "**Credential:** " + escapeMarkdownText(label) + " (" + details + ") — add this HTTP secret via Antigravity `/credentials`."
			} else {
				body = "**Credential:** " + escapeMarkdownText(label) + " — add this HTTP secret via Antigravity `/credentials`."
			}
		case details != "":
			body = "**Credential:** HTTP secret (" + details + ") — add via Antigravity `/credentials`."
		default:
			body = "**Credential:** Add this HTTP secret via Antigravity `/credentials`."
		}
	case pluginID != "":
		if label != "" && label != pluginID {
			body = "**Credential:** " + escapeMarkdownText(label) + " for plugin " + inlineCodeSpan(pluginID) + " — configure via Antigravity `/plugin`."
		} else {
			body = "**Credential:** Plugin " + inlineCodeSpan(pluginID) + " — configure credentials via Antigravity `/plugin`."
		}
	case kind == "" && (envVar != "" || label != ""):
		if envVar != "" {
			body = formatEnvCredential(label, envVar)
		} else {
			body = "**Credential:** " + escapeMarkdownText(label) + " — configure via Antigravity `/credentials`."
		}
	default:
		return "", false
	}

	if reason != "" {
		return body + " Reason: " + escapeMarkdownText(reason), true
	}
	return body, true
}

func formatAutomationCard(attrs map[string]string) (string, bool) {
	sidecarID := trimAsciiSpace(attrs["sidecar-id"])
	if len(sidecarID) == 0 || len(sidecarID) > 256 {
		return "", false
	}
	for seg := range strings.SplitSeq(sidecarID, "/") {
		if len(seg) == 0 || seg == "." || seg == ".." || !automationSegmentRe.MatchString(seg) {
			return "", false
		}
	}
	return "**Automation:** " + inlineCodeSpan(sidecarID) + " — manage in the Antigravity Automations dashboard.", true
}

func formatAgentEmbed(attrs map[string]string) (string, bool) {
	src := attrs["src"]
	if !agentEmbedSrcRe.MatchString(src) || hasAsciiControlChar(src) || agentEmbedUncRe.MatchString(src) {
		return "", false
	}

	pathPart := src[len("file:///"):]
	segments := strings.Split(pathPart, "/")
	rawSegment := ""
	for _, seg := range slices.Backward(segments) {
		if len(seg) > 0 {
			rawSegment = seg
			break
		}
	}
	if rawSegment == "" {
		return "", false
	}
	filename := escapeMarkdownText(safeDecodePathSegment(rawSegment))
	if filename == "" {
		return "", false
	}
	return "Embedded view ([" + filename + "](" + encodeMarkdownLinkDest(src) + "))", true
}

func countPrecedingBackslashes(text string, pos, minPos int) int {
	count := 0
	for i := pos - 1; i >= minPos && text[i] == '\\'; i-- {
		count++
	}
	return count
}

func findClosingBackticks(text string, start, fenceLen int) int {
	pos := start
	for pos < len(text) {
		ch := text[pos]
		if ch == '\n' || ch == '\r' {
			if blankLineAtRe.MatchString(text[pos:]) {
				return -1
			}
			pos++
			continue
		}
		if ch == '`' {
			runStart := pos
			for pos < len(text) && text[pos] == '`' {
				pos++
			}
			if pos-runStart == fenceLen {
				return pos
			}
			continue
		}
		pos++
	}
	return -1
}

type customTagMatch struct {
	end       int
	rewritten string
	valid     bool
}

func tryMatchCustomTag(text string, pos int) (customTagMatch, bool) {
	sub := text[pos:]
	if loc := pluginCardRe.FindStringSubmatchIndex(sub); loc != nil {
		end := pos + loc[1]
		if strings.HasSuffix(sub[:loc[1]], "/>") {
			if closeLoc := trailingClosePluginRe.FindStringIndex(text[end:]); closeLoc != nil {
				return customTagMatch{end: end + closeLoc[1]}, true
			}
		}
		rawID := ""
		if loc[2] >= 0 {
			rawID = sub[loc[2]:loc[3]]
		} else if loc[4] >= 0 {
			rawID = sub[loc[4]:loc[5]]
		}
		rewritten, ok := formatPluginCard(rawID)
		return customTagMatch{end: end, rewritten: rewritten, valid: ok}, true
	}

	if cred, ok := parseCustomTag(text, pos, "credential-card", false, true, trailingCloseCredentialRe); ok {
		if cred.selfClosing {
			if closeLoc := trailingCloseCredentialRe.FindStringIndex(text[cred.end:]); closeLoc != nil {
				return customTagMatch{end: cred.end + closeLoc[1]}, true
			}
		}
		rewritten, valid := formatCredentialCard(cred.attrs)
		return customTagMatch{end: cred.end, rewritten: rewritten, valid: valid}, true
	}

	if auto, ok := parseCustomTag(text, pos, "automation-card", true, false, trailingCloseAutomationRe); ok {
		if auto.selfClosing {
			if closeLoc := trailingCloseAutomationRe.FindStringIndex(text[auto.end:]); closeLoc != nil {
				return customTagMatch{end: auto.end + closeLoc[1]}, true
			}
		}
		rewritten, valid := formatAutomationCard(auto.attrs)
		return customTagMatch{end: auto.end, rewritten: rewritten, valid: valid}, true
	}

	if embed, ok := parseCustomTag(text, pos, "agent-embed", true, false, trailingCloseAgentEmbedRe); ok {
		if embed.selfClosing {
			if closeLoc := trailingCloseAgentEmbedRe.FindStringIndex(text[embed.end:]); closeLoc != nil {
				return customTagMatch{end: embed.end + closeLoc[1]}, true
			}
		}
		rewritten, valid := formatAgentEmbed(embed.attrs)
		return customTagMatch{end: embed.end, rewritten: rewritten, valid: valid}, true
	}

	return customTagMatch{}, false
}

func coalesceTokens(tokens []proseToken) []proseToken {
	out := make([]proseToken, 0, len(tokens))
	for _, tok := range tokens {
		if len(tok.text) == 0 {
			continue
		}
		if len(out) > 0 && !out[len(out)-1].isProtected && !tok.isProtected {
			out[len(out)-1].text += tok.text
		} else {
			out = append(out, tok)
		}
	}
	return out
}

// Pass 1: Tag-aware inline code scan and custom tag rewriting.
func scanProseAndCustomTags(text string) []proseToken {
	var tokens []proseToken
	plainStart := 0
	segmentMin := 0
	pos := 0

	for pos < len(text) {
		ch := text[pos]
		if ch == '`' {
			if countPrecedingBackslashes(text, pos, segmentMin)%2 == 1 {
				pos++
				continue
			}
			runStart := pos
			for pos < len(text) && text[pos] == '`' {
				pos++
			}
			fenceLen := pos - runStart
			if closeEnd := findClosingBackticks(text, pos, fenceLen); closeEnd != -1 {
				if runStart > plainStart {
					tokens = append(tokens, proseToken{text: text[plainStart:runStart], isProtected: false})
				}
				tokens = append(tokens, proseToken{text: text[runStart:closeEnd], isProtected: true})
				pos = closeEnd
				plainStart = pos
				segmentMin = pos
			}
			continue
		}

		if ch == '<' {
			if tag, ok := tryMatchCustomTag(text, pos); ok {
				if tag.valid {
					if pos > plainStart {
						tokens = append(tokens, proseToken{text: text[plainStart:pos], isProtected: false})
					}
					tokens = append(tokens, proseToken{text: tag.rewritten, isProtected: true})
					pos = tag.end
					plainStart = pos
					segmentMin = pos
				} else {
					pos = tag.end
				}
				continue
			}
		}

		pos++
	}

	if plainStart < len(text) {
		tokens = append(tokens, proseToken{text: text[plainStart:], isProtected: false})
	}

	return coalesceTokens(tokens)
}

type conversationLinkMatch struct {
	endTokenIdx int
	endOffset   int
	captured    []proseToken
	id          string
}

func tryMatchConversationLink(tokens []proseToken, startTokenIdx, openBracketOffset int) (conversationLinkMatch, bool) {
	var captured []proseToken
	curTok := startTokenIdx
	curOff := openBracketOffset + 1

	for curTok < len(tokens) {
		tok := tokens[curTok]
		if tok.isProtected {
			captured = append(captured, tok)
			curTok++
			curOff = 0
			continue
		}

		t := tok.text
		for i := curOff; i < len(t); i++ {
			switch t[i] {
			case '\n', '\r':
				if blankLineAtRe.MatchString(t[i:]) {
					return conversationLinkMatch{}, false
				}
			case '[':
				if countPrecedingBackslashes(t, i, 0)%2 == 0 {
					return conversationLinkMatch{}, false
				}
			case ']':
				if countPrecedingBackslashes(t, i, 0)%2 == 0 {
					loc := conversationDestRe.FindStringSubmatchIndex(t[i+1:])
					if loc == nil {
						return conversationLinkMatch{}, false
					}
					if i > curOff {
						captured = append(captured, proseToken{text: t[curOff:i], isProtected: false})
					}
					id := t[i+1+loc[2] : i+1+loc[3]]
					return conversationLinkMatch{
						endTokenIdx: curTok,
						endOffset:   i + 1 + loc[1],
						captured:    captured,
						id:          id,
					}, true
				}
			}
		}

		if curOff < len(t) {
			captured = append(captured, proseToken{text: t[curOff:], isProtected: false})
		}
		curTok++
		curOff = 0
	}

	return conversationLinkMatch{}, false
}

// Pass 2: Token-aware inline Markdown conversation links [label](conversation://<id>).
func rewriteConversationLinks(tokens []proseToken) []proseToken {
	out := make([]proseToken, 0, len(tokens))
	tokenIdx := 0
	offset := 0

	for tokenIdx < len(tokens) {
		tok := tokens[tokenIdx]
		if tok.isProtected {
			out = append(out, tok)
			tokenIdx++
			offset = 0
			continue
		}

		t := tok.text
		plainStart := offset
		movedToken := false
		for offset < len(t) {
			if t[offset] == '[' {
				precededByBang := offset > 0 && t[offset-1] == '!'
				escaped := countPrecedingBackslashes(t, offset, 0)%2 == 1
				if !precededByBang && !escaped {
					if match, ok := tryMatchConversationLink(tokens, tokenIdx, offset); ok {
						if offset > plainStart {
							out = append(out, proseToken{text: t[plainStart:offset], isProtected: false})
						}

						shortID := shortConversationID(match.id)
						var labelBuilder strings.Builder
						for _, piece := range match.captured {
							labelBuilder.WriteString(piece.text)
						}
						trimmedLabel := trimAsciiSpace(labelBuilder.String())
						switch {
						case trimmedLabel == "":
							out = append(out, proseToken{text: "conversation " + shortID, isProtected: false})
						case strings.Contains(toAsciiLower(trimmedLabel), toAsciiLower(shortID)):
							out = append(out, match.captured...)
						default:
							out = append(out, match.captured...)
							out = append(out, proseToken{text: " (" + shortID + ")", isProtected: false})
						}

						if match.endTokenIdx != tokenIdx {
							tokenIdx = match.endTokenIdx
							offset = match.endOffset
							movedToken = true
							break
						}
						offset = match.endOffset
						plainStart = offset
						continue
					}
				}
			}
			offset++
		}

		if !movedToken {
			if plainStart < len(t) {
				out = append(out, proseToken{text: t[plainStart:], isProtected: false})
			}
			tokenIdx++
			offset = 0
		}
	}

	return coalesceTokens(out)
}

func replaceCCIRefDefs(text string, atLineStart bool) string {
	matches := cciRefDefRe.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	last := 0
	for _, m := range matches {
		if m[0] == 0 && !atLineStart {
			continue
		}
		b.WriteString(text[last:m[0]])
		b.WriteString(text[m[2]:m[3]])
		b.WriteString(text[m[4]:m[5]])
		last = m[1]
	}
	b.WriteString(text[last:])
	return b.String()
}

func replaceConversationAutolinks(text string) string {
	matches := conversationAutolinkRe.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	last := 0
	for _, m := range matches {
		b.WriteString(text[last:m[0]])
		b.WriteString("conversation ")
		b.WriteString(shortConversationID(text[m[2]:m[3]]))
		last = m[1]
	}
	b.WriteString(text[last:])
	return b.String()
}

// Pass 3: Per-prose-token cci: and <conversation://<id>> rewrites.
func rewriteCciAndConversationAutolinks(tokens []proseToken) []proseToken {
	atLineStart := true
	out := make([]proseToken, 0, len(tokens))

	for _, tok := range tokens {
		nextText := tok.text
		if !tok.isProtected {
			nextText = cciInlineLinkRe.ReplaceAllString(nextText, "${1}${2}")
			nextText = replaceCCIRefDefs(nextText, atLineStart)
			nextText = cciAutolinkRe.ReplaceAllString(nextText, "${1}${2}")
			nextText = replaceConversationAutolinks(nextText)
		}
		out = append(out, proseToken{text: nextText, isProtected: tok.isProtected})
		if len(nextText) > 0 {
			atLineStart = nextText[len(nextText)-1] == '\n'
		}
	}

	return out
}

func splitTokensIntoLogicalLines(tokens []proseToken) []logicalLine {
	var lines []logicalLine
	current := logicalLine{}
	hasContent := false

	for _, tok := range tokens {
		if tok.isProtected {
			current.pieces = append(current.pieces, linePiece{kind: linePieceProtected, text: tok.text})
			current.hasProtected = true
			hasContent = true
			continue
		}

		pos := 0
		for pos < len(tok.text) {
			nlRel := strings.IndexByte(tok.text[pos:], '\n')
			if nlRel == -1 {
				current.pieces = append(current.pieces, linePiece{kind: linePieceText, text: tok.text[pos:]})
				hasContent = true
				break
			}
			nl := pos + nlRel
			hasCr := nl > pos && tok.text[nl-1] == '\r'
			contentEnd := nl
			if hasCr {
				contentEnd = nl - 1
			}
			if contentEnd > pos {
				current.pieces = append(current.pieces, linePiece{kind: linePieceText, text: tok.text[pos:contentEnd]})
			}
			if hasCr {
				current.ending = "\r\n"
			} else {
				current.ending = "\n"
			}
			lines = append(lines, current)
			current = logicalLine{}
			hasContent = false
			pos = nl + 1
		}
	}

	if hasContent || len(lines) == 0 {
		lines = append(lines, current)
	}

	return lines
}

func trimTrailingHorizontalSpace(text string) (string, bool) {
	end := len(text)
	for end > 0 && (text[end-1] == ' ' || text[end-1] == '\t') {
		end--
	}
	return text[:end], end < len(text)
}

func trimLeadingHorizontalSpace(text string) (string, bool) {
	start := 0
	for start < len(text) && (text[start] == ' ' || text[start] == '\t') {
		start++
	}
	return text[start:], start > 0
}

func stripGoalMarkersFromLine(line logicalLine) (string, bool) {
	var expanded []linePiece
	hasMarker := false

	for _, piece := range line.pieces {
		if piece.kind != linePieceText {
			expanded = append(expanded, piece)
			continue
		}
		matches := goalMarkerRe.FindAllStringIndex(piece.text, -1)
		if len(matches) == 0 {
			expanded = append(expanded, piece)
			continue
		}
		hasMarker = true
		last := 0
		for _, m := range matches {
			if m[0] > last {
				expanded = append(expanded, linePiece{kind: linePieceText, text: piece.text[last:m[0]]})
			}
			expanded = append(expanded, linePiece{kind: linePieceMarker})
			last = m[1]
		}
		if last < len(piece.text) {
			expanded = append(expanded, linePiece{kind: linePieceText, text: piece.text[last:]})
		}
	}

	if !hasMarker {
		var b strings.Builder
		for _, piece := range line.pieces {
			if piece.kind != linePieceMarker {
				b.WriteString(piece.text)
			}
		}
		return b.String(), false
	}

	if !line.hasProtected {
		allSpace := true
		for _, piece := range expanded {
			if piece.kind != linePieceMarker && (piece.kind != linePieceText || !horizontalSpaceOnlyRe.MatchString(piece.text)) {
				allSpace = false
				break
			}
		}
		if allSpace {
			return "", true
		}
	}

	isSpaceOrMarker := func(p linePiece) bool {
		return p.kind == linePieceMarker || (p.kind == linePieceText && horizontalSpaceOnlyRe.MatchString(p.text))
	}

	var out []linePiece
	i := 0
	for i < len(expanded) {
		if isSpaceOrMarker(expanded[i]) {
			j := i
			runHasMarker := false
			runHasSpace := false
			for j < len(expanded) && isSpaceOrMarker(expanded[j]) {
				if expanded[j].kind == linePieceMarker {
					runHasMarker = true
				} else if expanded[j].kind == linePieceText && len(expanded[j].text) > 0 {
					runHasSpace = true
				}
				j++
			}
			if !runHasMarker {
				for k := i; k < j; k++ {
					if expanded[k].kind == linePieceText {
						out = append(out, expanded[k])
					}
				}
				i = j
				continue
			}

			if len(out) > 0 && out[len(out)-1].kind == linePieceText {
				trimmed, removed := trimTrailingHorizontalSpace(out[len(out)-1].text)
				if removed {
					runHasSpace = true
				}
				if trimmed == "" {
					out = out[:len(out)-1]
				} else {
					out[len(out)-1].text = trimmed
				}
			}

			hasNextText := false
			nextText := ""
			if j < len(expanded) && expanded[j].kind == linePieceText {
				trimmed, removed := trimLeadingHorizontalSpace(expanded[j].text)
				if removed {
					runHasSpace = true
				}
				hasNextText = true
				nextText = trimmed
				j++
			}

			hasBefore := len(out) > 0
			hasAfter := (hasNextText && nextText != "") || j < len(expanded)
			if hasBefore && hasAfter && runHasSpace {
				out = append(out, linePiece{kind: linePieceText, text: " "})
			}
			if hasNextText && nextText != "" {
				out = append(out, linePiece{kind: linePieceText, text: nextText})
			}

			i = j
			continue
		}

		if expanded[i].kind != linePieceMarker {
			out = append(out, expanded[i])
		}
		i++
	}

	var b strings.Builder
	for _, piece := range out {
		b.WriteString(piece.text)
	}
	return b.String(), false
}

// Pass 4: Single-line goal marker stripping with leftover blank-line collapsing.
func stripGoalMarkers(tokens []proseToken, atDocStart, atDocEnd bool) string {
	hasAny := false
	for _, tok := range tokens {
		if !tok.isProtected && goalMarkerRe.MatchString(tok.text) {
			hasAny = true
			break
		}
	}
	if !hasAny {
		var b strings.Builder
		for _, tok := range tokens {
			b.WriteString(tok.text)
		}
		return b.String()
	}

	logicalLines := splitTokensIntoLogicalLines(tokens)
	type processedLine struct {
		text    string
		ending  string
		removed bool
		isBlank bool
	}
	processed := make([]processedLine, len(logicalLines))
	for idx, line := range logicalLines {
		text, removed := stripGoalMarkersFromLine(line)
		isBlank := !removed && !line.hasProtected && horizontalSpaceOnlyRe.MatchString(text)
		processed[idx] = processedLine{
			text:    text,
			ending:  line.ending,
			removed: removed,
			isBlank: isBlank,
		}
	}

	type keptLine struct {
		text      string
		ending    string
		origIndex int
	}
	kept := make([]keptLine, 0, len(processed))
	i := 0
	for i < len(processed) {
		line := processed[i]
		if !line.removed && !line.isBlank {
			kept = append(kept, keptLine{text: line.text, ending: line.ending, origIndex: i})
			i++
			continue
		}

		runStart := i
		hasRemoved := false
		firstBlankIndex := -1
		for i < len(processed) && (processed[i].removed || processed[i].isBlank) {
			if processed[i].removed {
				hasRemoved = true
			} else if firstBlankIndex == -1 {
				firstBlankIndex = i
			}
			i++
		}
		runEnd := i

		if !hasRemoved {
			for k := runStart; k < runEnd; k++ {
				kept = append(kept, keptLine{text: processed[k].text, ending: processed[k].ending, origIndex: k})
			}
			continue
		}

		if firstBlankIndex == -1 {
			continue
		}
		if runStart == 0 && atDocStart {
			continue
		}
		if runEnd == len(processed) && atDocEnd {
			continue
		}

		kept = append(kept, keptLine{text: "", ending: processed[firstBlankIndex].ending, origIndex: firstBlankIndex})
	}

	if len(kept) == 0 {
		return ""
	}

	if atDocEnd && kept[len(kept)-1].origIndex < len(processed)-1 {
		kept[len(kept)-1].ending = ""
	}

	var b strings.Builder
	for _, line := range kept {
		b.WriteString(line.text)
		b.WriteString(line.ending)
	}
	return b.String()
}

func preprocessProseBlock(text string, atDocStart, atDocEnd bool) string {
	pass1 := scanProseAndCustomTags(text)
	pass2 := rewriteConversationLinks(pass1)
	pass3 := rewriteCciAndConversationAutolinks(pass2)
	return stripGoalMarkers(pass3, atDocStart, atDocEnd)
}

func preprocessAntigravityPlannerMarkdown(text string) string {
	if !fastPathTriggerRe.MatchString(text) {
		return text
	}

	blocks := splitFencedCodeBlocks(text)
	var b strings.Builder
	b.Grow(len(text))
	for i, block := range blocks {
		if block.isFenced {
			b.WriteString(block.text)
		} else {
			b.WriteString(preprocessProseBlock(block.text, i == 0, i == len(blocks)-1))
		}
	}
	return b.String()
}
