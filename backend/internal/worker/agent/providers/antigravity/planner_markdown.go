package antigravity

import (
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

// preprocessAntigravityPlannerMarkdown rewrites Antigravity CLI custom tags,
// goal markers, and links into standard inline Markdown. Mirrors
// frontend/src/components/chat/providers/antigravity/extractors/plannerMarkdown.ts
// byte-for-byte; both implementations share testdata/antigravity_planner_markdown_conformance.json.

type codeBlock struct {
	text   string
	isCode bool
}

type proseToken struct {
	text        string
	isProtected bool
}

type logicalLine struct {
	tokens []proseToken
	ending string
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

type customTagSpec struct {
	name                  string
	caseInsensitive       bool
	requireSpaceAfterName bool
	format                func(map[string]string) (string, bool)
}

var (
	fastPathTriggerRe = regexp.MustCompile(`<|[cC][cC][iI]:|[cC][oO][nN][vV][eE][rR][sS][aA][tT][iI][oO][nN]://`)

	pluginIDValidRe         = regexp.MustCompile(`^[A-Za-z0-9_.@:/ -]{1,256}$`)
	pluginIDMarketplaceRe   = regexp.MustCompile(`^(?:-?[0-9]+|[^/ \t\r\n]+/[^/ \t\r\n]+/[^/ \t\r\n]+)$`)
	automationSegmentRe     = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	agentEmbedSrcRe         = regexp.MustCompile(`(?i)^file:///[^"<>?#]+\.html$`)
	agentEmbedUncRe         = regexp.MustCompile(`(?i)^file:///(?:[/\\]|%2f|%5c)`)
	percentEncodedControlRe = regexp.MustCompile(`(?i)%(?:[01][0-9a-f]|7f)`)
	blankLineAtRe           = regexp.MustCompile(`^\r?\n[ \t]*\r?\n`)
	cciLineSuffixRe         = regexp.MustCompile(`:([0-9]+)(:[0-9]+)?(?:-([0-9]+)(:[0-9]+)?)?$`)
	cciRefDefRe             = regexp.MustCompile(`(?m)^([ ]{0,3}\[[^\]\r\n]+\]:[ \t]*)(?:<[cC][cC][iI]:[0-9]+://([fF][iI][lL][eE]:///[^<>\r\n]+)>|[cC][cC][iI]:[0-9]+://([fF][iI][lL][eE]:///[^<> \t\r\n]+))`)
	cciAutolinkRe           = regexp.MustCompile(`<([cC][cC][iI]:[0-9]+://)([fF][iI][lL][eE]:///[^<> \t\r\n]+)>`)
	conversationAutolinkRe  = regexp.MustCompile(`<[cC][oO][nN][vV][eE][rR][sS][aA][tT][iI][oO][nN]://([A-Za-z0-9._-]+)>`)
	goalMarkerRe            = regexp.MustCompile(`<!--[ \t]*(?:GOAL_COMPLETE|GOAL_CANCELLED)[ \t]*-->`)
	horizontalSpaceOnlyRe   = regexp.MustCompile(`^[ \t]*$`)

	customTagSpecs = []customTagSpec{
		{
			name:                  "plugin-card",
			caseInsensitive:       false,
			requireSpaceAfterName: true,
			format:                func(attrs map[string]string) (string, bool) { return formatPluginCard(attrs["catalog-id"]) },
		},
		{
			name:                  "credential-card",
			caseInsensitive:       false,
			requireSpaceAfterName: true,
			format:                formatCredentialCard,
		},
		{
			name:                  "automation-card",
			caseInsensitive:       true,
			requireSpaceAfterName: false,
			format:                formatAutomationCard,
		},
		{
			name:                  "agent-embed",
			caseInsensitive:       true,
			requireSpaceAfterName: false,
			format:                formatAgentEmbed,
		},
	}
)

func isAsciiSpaceByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func isAsciiAlphaByte(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func isAsciiDigitByte(b byte) bool {
	return b >= '0' && b <= '9'
}

func isAsciiAttrNameByte(b byte) bool {
	return isAsciiAlphaByte(b) || isAsciiDigitByte(b) || b == '_' || b == '-'
}

func isAsciiPunctByte(b byte) bool {
	return (b >= 0x21 && b <= 0x2F) ||
		(b >= 0x3A && b <= 0x40) ||
		(b >= 0x5B && b <= 0x60) ||
		(b >= 0x7B && b <= 0x7E)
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

func hasAsciiPrefixFold(text string, pos int, lowerPrefix string) bool {
	if pos+len(lowerPrefix) > len(text) {
		return false
	}
	for i := 0; i < len(lowerPrefix); i++ {
		c := text[pos+i]
		if c >= 'A' && c <= 'Z' {
			c += 32
		}
		if c != lowerPrefix[i] {
			return false
		}
	}
	return true
}

func containsAsciiFolded(haystack, lowerNeedle string) bool {
	if len(lowerNeedle) == 0 {
		return true
	}
	limit := len(haystack) - len(lowerNeedle)
	first := lowerNeedle[0]
	for i := 0; i <= limit; i++ {
		c := haystack[i]
		if c >= 'A' && c <= 'Z' {
			c += 32
		}
		if c == first && hasAsciiPrefixFold(haystack, i, lowerNeedle) {
			return true
		}
	}
	return false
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
		case '\\', '`', '*', '_', '[', ']', '<', '>', '~', '|', '#', '&':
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
	if strings.HasPrefix(norm, "`") || strings.HasSuffix(norm, "`") {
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
		case '&':
			encoded = "%26"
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

func isDriveRelativeFileURI(src string) bool {
	const prefixLen = len("file:///")
	if len(src) <= prefixLen+1 || !isAsciiAlphaByte(src[prefixLen]) {
		return false
	}
	var afterColon int
	if src[prefixLen+1] == ':' {
		afterColon = prefixLen + 2
	} else if hasAsciiPrefixFold(src, prefixLen+1, "%3a") {
		afterColon = prefixLen + 4
	} else {
		return false
	}
	if afterColon >= len(src) {
		return true
	}
	next := src[afterColon]
	if next == '/' || next == '\\' {
		return false
	}
	return !hasAsciiPrefixFold(src, afterColon, "%2f") && !hasAsciiPrefixFold(src, afterColon, "%5c")
}

func shortConversationID(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[:8]
}

func matchesTagNameAt(text string, pos int, tagName string, caseInsensitive bool) bool {
	if pos+len(tagName) > len(text) {
		return false
	}
	if caseInsensitive {
		return hasAsciiPrefixFold(text, pos, tagName)
	}
	return text[pos:pos+len(tagName)] == tagName
}

func matchTrailingCloseTag(text string, pos int, tagName string, caseInsensitive bool) int {
	cur := pos
	for cur < len(text) && isAsciiSpaceByte(text[cur]) {
		cur++
	}
	if cur+2+len(tagName) > len(text) || text[cur] != '<' || text[cur+1] != '/' {
		return -1
	}
	cur += 2
	if !matchesTagNameAt(text, cur, tagName, caseInsensitive) {
		return -1
	}
	cur += len(tagName)
	for cur < len(text) && isAsciiSpaceByte(text[cur]) {
		cur++
	}
	if cur >= len(text) || text[cur] != '>' {
		return -1
	}
	return cur + 1
}

type parsedCustomTag struct {
	attrs     map[string]string
	end       int
	malformed bool
}

// parseCustomTag parses an opening custom tag with quote-aware attributes and
// its closing delimiter (`/>` or `>[ \t\r\n]*</tagName[ \t\r\n]*>`), flagging
// self-closing tags followed by a redundant closing tag as malformed.
func parseCustomTag(text string, pos int, spec customTagSpec) (parsedCustomTag, bool) {
	if pos >= len(text) || text[pos] != '<' {
		return parsedCustomTag{}, false
	}
	nameStart := pos + 1
	if !matchesTagNameAt(text, nameStart, spec.name, spec.caseInsensitive) {
		return parsedCustomTag{}, false
	}

	cur := nameStart + len(spec.name)
	hasLeadingSpace := cur < len(text) && isAsciiSpaceByte(text[cur])
	if spec.requireSpaceAfterName && !hasLeadingSpace {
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

		hasValue := cur < len(text) && text[cur] == '='
		if hasValue {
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
			if spec.caseInsensitive {
				key = toAsciiLower(name)
			}
			if _, exists := attrs[key]; !exists {
				attrs[key] = val
			}
		}

		if cur >= len(text) {
			return parsedCustomTag{}, false
		}
		next := text[cur]
		spaceOK := (hasValue && isAsciiSpaceByte(next)) || (!hasValue && consumedWs)
		isSelfClose := next == '/' && cur+1 < len(text) && text[cur+1] == '>'
		if !spaceOK && next != '>' && !isSelfClose {
			return parsedCustomTag{}, false
		}
	}

	if !closed {
		return parsedCustomTag{}, false
	}

	if selfClosing {
		if closeEnd := matchTrailingCloseTag(text, cur, spec.name, spec.caseInsensitive); closeEnd != -1 {
			return parsedCustomTag{end: closeEnd, malformed: true}, true
		}
		return parsedCustomTag{attrs: attrs, end: cur}, true
	}

	closeEnd := matchTrailingCloseTag(text, cur, spec.name, spec.caseInsensitive)
	if closeEnd == -1 {
		return parsedCustomTag{}, false
	}
	return parsedCustomTag{attrs: attrs, end: closeEnd}, true
}

func leadingColumns(line string) (cols int, byteIdx int) {
	for byteIdx < len(line) {
		switch line[byteIdx] {
		case ' ':
			cols++
			byteIdx++
		case '\t':
			cols += 4 - (cols % 4)
			byteIdx++
		default:
			return cols, byteIdx
		}
	}
	return cols, byteIdx
}

func stripColumns(line string, targetCols int) string {
	cols := 0
	i := 0
	for i < len(line) && cols < targetCols {
		switch line[i] {
		case ' ':
			cols++
			i++
		case '\t':
			cols += 4 - (cols % 4)
			i++
		default:
			return line[i:]
		}
	}
	return line[i:]
}

func stripBlockquotePrefix(line string) (depth int, rest string) {
	cur := line
	for {
		i := 0
		for i < len(cur) && i < 3 && cur[i] == ' ' {
			i++
		}
		if i < len(cur) && cur[i] == '>' {
			depth++
			i++
			if i < len(cur) && cur[i] == ' ' {
				i++
			}
			cur = cur[i:]
			continue
		}
		return depth, cur
	}
}

func parseListMarker(rest string, baseCols int) (contentCol int, remainder string, ok bool) {
	leadCols, idx := leadingColumns(rest)
	if leadCols-baseCols > 3 || idx >= len(rest) {
		return 0, "", false
	}
	markerCol := leadCols
	var markerEnd int
	switch rest[idx] {
	case '-', '+', '*':
		markerEnd = idx + 1
	default:
		if !isAsciiDigitByte(rest[idx]) {
			return 0, "", false
		}
		digitsEnd := idx
		for digitsEnd < len(rest) && isAsciiDigitByte(rest[digitsEnd]) && digitsEnd-idx < 9 {
			digitsEnd++
		}
		if digitsEnd >= len(rest) || (rest[digitsEnd] != '.' && rest[digitsEnd] != ')') {
			return 0, "", false
		}
		markerEnd = digitsEnd + 1
	}

	if markerEnd < len(rest) && rest[markerEnd] != ' ' && rest[markerEnd] != '\t' {
		return 0, "", false
	}
	markerWidth := markerEnd - idx
	afterMarkerCol := markerCol + markerWidth
	if markerEnd == len(rest) {
		return afterMarkerCol + 1, "", true
	}

	spaceCols := 0
	wsEnd := markerEnd
	for wsEnd < len(rest) {
		switch rest[wsEnd] {
		case ' ':
			spaceCols++
			wsEnd++
		case '\t':
			spaceCols += 4 - ((afterMarkerCol + spaceCols) % 4)
			wsEnd++
		default:
			goto doneListSpace
		}
	}
doneListSpace:
	if wsEnd == len(rest) || spaceCols >= 5 {
		return afterMarkerCol + 1, rest[markerEnd+1:], true
	}
	return afterMarkerCol + spaceCols, rest[wsEnd:], true
}

func isAtxHeading(line string) bool {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	start := i
	for i < len(line) && line[i] == '#' {
		i++
	}
	hashes := i - start
	if hashes < 1 || hashes > 6 {
		return false
	}
	return i == len(line) || line[i] == ' ' || line[i] == '\t'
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

func appendCodeBlock(blocks []codeBlock, text string, isCode bool) []codeBlock {
	if len(text) == 0 {
		return blocks
	}
	if len(blocks) > 0 && blocks[len(blocks)-1].isCode == isCode {
		blocks[len(blocks)-1].text += text
		return blocks
	}
	return append(blocks, codeBlock{text: text, isCode: isCode})
}

func splitCodeBlocks(text string) []codeBlock {
	var blocks []codeBlock
	inFence := false
	var fenceChar byte
	fenceLen := 0
	fenceQuoteDepth := 0
	fenceListIndent := 0
	prevQuoteDepth := 0
	inParagraph := false
	var listIndents []int
	blockStart := 0
	blockIsCode := false
	pos := 0

	flush := func(end int, nextIsCode bool) {
		if end > blockStart {
			blocks = appendCodeBlock(blocks, text[blockStart:end], blockIsCode)
		}
		blockStart = end
		blockIsCode = nextIsCode
	}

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
		quoteDepth, afterQuote := stripBlockquotePrefix(lineContent)

		if inFence {
			if quoteDepth < fenceQuoteDepth {
				flush(pos, false)
				inFence = false
				inParagraph = false
				listIndents = listIndents[:0]
				prevQuoteDepth = quoteDepth
			} else {
				trimmedForClose := stripColumns(afterQuote, fenceListIndent)
				if isClosingFence(trimmedForClose, fenceChar, fenceLen) {
					flush(lineEnd, false)
					inFence = false
					inParagraph = false
					pos = lineEnd
					continue
				}
				pos = lineEnd
				continue
			}
		}

		if quoteDepth != prevQuoteDepth {
			listIndents = listIndents[:0]
			inParagraph = false
			prevQuoteDepth = quoteDepth
		}

		leadCols, nonSpaceIdx := leadingColumns(afterQuote)
		if nonSpaceIdx == len(afterQuote) {
			if blockIsCode {
				flush(pos, false)
			}
			inParagraph = false
			pos = lineEnd
			continue
		}

		for len(listIndents) > 0 && leadCols < listIndents[len(listIndents)-1] {
			listIndents = listIndents[:len(listIndents)-1]
		}
		activeListIndent := 0
		if len(listIndents) > 0 {
			activeListIndent = listIndents[len(listIndents)-1]
		}

		if !inParagraph && leadCols >= activeListIndent+4 {
			if !blockIsCode {
				flush(pos, true)
			}
			pos = lineEnd
			continue
		}

		if blockIsCode {
			flush(pos, false)
		}

		candidate := afterQuote
		for {
			nextCol, rem, ok := parseListMarker(candidate, activeListIndent)
			if !ok {
				break
			}
			listIndents = append(listIndents, nextCol)
			activeListIndent = nextCol
			candidate = rem
			if candidate == "" {
				break
			}
		}

		fenceCandidate := candidate
		if candidate == afterQuote {
			fenceCandidate = stripColumns(afterQuote, activeListIndent)
		}
		if ch, length, ok := parseOpeningFence(fenceCandidate); ok {
			flush(pos, true)
			inFence = true
			fenceChar = ch
			fenceLen = length
			fenceQuoteDepth = quoteDepth
			fenceListIndent = activeListIndent
			inParagraph = false
			pos = lineEnd
			continue
		}

		inParagraph = !isAtxHeading(fenceCandidate) && candidate != ""
		pos = lineEnd
	}

	if blockStart < len(text) {
		blocks = appendCodeBlock(blocks, text[blockStart:], blockIsCode)
	}

	return blocks
}

func formatPluginCard(rawID string) (string, bool) {
	id := strings.Trim(rawID, " \t\r\n")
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
	var subject string
	switch {
	case label != "" && envVar != "" && label != envVar:
		subject = escapeMarkdownText(label) + " (" + inlineCodeSpan(envVar) + ")"
	case envVar != "":
		subject = inlineCodeSpan(envVar)
	case label != "":
		subject = escapeMarkdownText(label)
	default:
		return "**Credential:** Add this environment secret via Antigravity `/credentials`."
	}
	return "**Credential:** " + subject + " — add this environment secret via Antigravity `/credentials`."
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
	sidecarID := strings.Trim(attrs["sidecar-id"], " \t\r\n")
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
	if !agentEmbedSrcRe.MatchString(src) ||
		hasAsciiControlChar(src) ||
		percentEncodedControlRe.MatchString(src) ||
		agentEmbedUncRe.MatchString(src) ||
		isDriveRelativeFileURI(src) {
		return "", false
	}

	pathPart := src[len("file:///"):]
	rawSegment := pathPart[strings.LastIndexByte(pathPart, '/')+1:]
	filename := escapeMarkdownText(safeDecodePathSegment(rawSegment))
	if filename == "" {
		return "", false
	}
	return "Embedded view ([" + filename + "](" + encodeMarkdownLinkDest(src) + "))", true
}

// findClosingBackticks scans forward in the current paragraph for a backtick
// run of exact length fenceLen. On a miss it also returns the paragraph end and
// records the last position of every run length seen so subsequent unclosed
// runs in the same paragraph fail in O(1).
func findClosingBackticks(text string, start, fenceLen int) (closeEnd int, paraEnd int, lastByLen map[int]int) {
	pos := start
	for pos < len(text) {
		ch := text[pos]
		if ch == '\n' || ch == '\r' {
			if blankLineAtRe.MatchString(text[pos:]) {
				return -1, pos, lastByLen
			}
			pos++
			continue
		}
		if ch == '`' {
			runStart := pos
			for pos < len(text) && text[pos] == '`' {
				pos++
			}
			runLen := pos - runStart
			if runLen == fenceLen {
				return pos, -1, nil
			}
			if lastByLen == nil {
				lastByLen = make(map[int]int)
			}
			lastByLen[runLen] = pos
			continue
		}
		pos++
	}
	return -1, len(text), lastByLen
}

type customTagMatch struct {
	end       int
	rewritten string
	valid     bool
}

func tryMatchCustomTag(text string, pos int) (customTagMatch, bool) {
	for _, spec := range customTagSpecs {
		parsed, ok := parseCustomTag(text, pos, spec)
		if !ok {
			continue
		}
		if parsed.malformed {
			return customTagMatch{end: parsed.end}, true
		}
		rewritten, valid := spec.format(parsed.attrs)
		return customTagMatch{end: parsed.end, rewritten: rewritten, valid: valid}, true
	}
	return customTagMatch{}, false
}

func coalesceTokens(tokens []proseToken) []proseToken {
	out := make([]proseToken, 0, len(tokens))
	var pending strings.Builder
	flushPending := func() {
		if pending.Len() > 0 {
			out = append(out, proseToken{text: pending.String(), isProtected: false})
			pending.Reset()
		}
	}
	for _, tok := range tokens {
		if len(tok.text) == 0 {
			continue
		}
		if tok.isProtected {
			flushPending()
			out = append(out, tok)
		} else {
			pending.WriteString(tok.text)
		}
	}
	flushPending()
	return out
}

// Pass 1: Backslash escapes, inline code spans, and custom tag rewriting.
func scanProseAndCustomTags(text string) []proseToken {
	var tokens []proseToken
	plainStart := 0
	pos := 0
	failedParaEnd := -1
	var failedLastByLen map[int]int

	for pos < len(text) {
		ch := text[pos]
		if ch == '\\' && pos+1 < len(text) && isAsciiPunctByte(text[pos+1]) {
			if pos > plainStart {
				tokens = append(tokens, proseToken{text: text[plainStart:pos], isProtected: false})
			}
			tokens = append(tokens, proseToken{text: text[pos : pos+2], isProtected: true})
			pos += 2
			plainStart = pos
			continue
		}

		if ch == '`' {
			runStart := pos
			for pos < len(text) && text[pos] == '`' {
				pos++
			}
			fenceLen := pos - runStart
			if pos < failedParaEnd && failedLastByLen[fenceLen] <= pos {
				continue
			}
			closeEnd, paraEnd, lastByLen := findClosingBackticks(text, pos, fenceLen)
			if closeEnd != -1 {
				if runStart > plainStart {
					tokens = append(tokens, proseToken{text: text[plainStart:runStart], isProtected: false})
				}
				tokens = append(tokens, proseToken{text: text[runStart:closeEnd], isProtected: true})
				pos = closeEnd
				plainStart = pos
			} else if paraEnd > failedParaEnd {
				failedParaEnd = paraEnd
				failedLastByLen = lastByLen
			}
			continue
		}

		if ch == '<' {
			if tag, ok := tryMatchCustomTag(text, pos); ok {
				if pos > plainStart {
					tokens = append(tokens, proseToken{text: text[plainStart:pos], isProtected: false})
				}
				replacement := text[pos:tag.end]
				if tag.valid {
					replacement = tag.rewritten
				}
				tokens = append(tokens, proseToken{text: replacement, isProtected: true})
				pos = tag.end
				plainStart = pos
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

type inlineLinkKind uint8

const (
	inlineLinkConversation inlineLinkKind = iota + 1
	inlineLinkCci
)

type inlineLinkMatch struct {
	kind        inlineLinkKind
	endTokenIdx int
	endOffset   int
	captured    []proseToken
	id          string
	cciPrefix   string
	cciDest     string
}

func isAllZeros(value string) bool {
	if len(value) == 0 {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] != '0' {
			return false
		}
	}
	return true
}

func normalizeCciFileURI(uri string) string {
	m := cciLineSuffixRe.FindStringSubmatchIndex(uri)
	if m == nil {
		return uri
	}
	startLine := uri[m[2]:m[3]]
	startCol := ""
	if m[4] >= 0 {
		startCol = uri[m[4]:m[5]]
	}
	hasEnd := m[6] >= 0
	endLine := ""
	if hasEnd {
		endLine = uri[m[6]:m[7]]
	}
	endCol := ""
	if m[8] >= 0 {
		endCol = uri[m[8]:m[9]]
	}
	startZero := isAllZeros(startLine)
	endZero := hasEnd && isAllZeros(endLine)
	if !startZero && !endZero {
		return uri
	}
	if startZero && (!hasEnd || endZero) {
		return uri[:m[0]]
	}
	if startZero {
		startLine = "1"
	}
	if endZero {
		endLine = "1"
	}
	return uri[:m[0]] + ":" + startLine + startCol + "-" + endLine + endCol
}

func isConversationIDByte(b byte) bool {
	return isAsciiAlphaByte(b) || isAsciiDigitByte(b) || b == '.' || b == '_' || b == '-'
}

func skipOptionalLinkWs(text string, pos int) int {
	cur := pos
	for cur < len(text) && (text[cur] == ' ' || text[cur] == '\t') {
		cur++
	}
	if cur < len(text) && text[cur] == '\r' {
		if cur+1 < len(text) && text[cur+1] == '\n' {
			cur += 2
		} else {
			return cur
		}
	} else if cur < len(text) && text[cur] == '\n' {
		cur++
	} else {
		return cur
	}
	for cur < len(text) && (text[cur] == ' ' || text[cur] == '\t') {
		cur++
	}
	return cur
}

func skipOptionalLinkTitle(text string, pos int) (int, bool) {
	wsEnd := skipOptionalLinkWs(text, pos)
	if wsEnd < len(text) && text[wsEnd] == ')' {
		return wsEnd + 1, true
	}
	if wsEnd == pos || wsEnd >= len(text) {
		return 0, false
	}
	var closeQuote byte
	switch text[wsEnd] {
	case '"':
		closeQuote = '"'
	case '\'':
		closeQuote = '\''
	case '(':
		closeQuote = ')'
	default:
		return 0, false
	}
	cur := wsEnd + 1
	for cur < len(text) {
		ch := text[cur]
		if ch == closeQuote {
			afterTitle := skipOptionalLinkWs(text, cur+1)
			if afterTitle < len(text) && text[afterTitle] == ')' {
				return afterTitle + 1, true
			}
			return 0, false
		}
		if closeQuote == ')' && ch == '(' {
			return 0, false
		}
		if (ch == '\n' || ch == '\r') && blankLineAtRe.MatchString(text[cur:]) {
			return 0, false
		}
		cur++
	}
	return 0, false
}

func matchInlineConversationDest(text string, pos int) (end int, id string, ok bool) {
	if pos >= len(text) || text[pos] != '(' {
		return 0, "", false
	}
	cur := skipOptionalLinkWs(text, pos+1)
	angle := cur < len(text) && text[cur] == '<'
	if angle {
		cur++
	}
	if !hasAsciiPrefixFold(text, cur, "conversation://") {
		return 0, "", false
	}
	idStart := cur + len("conversation://")
	idEnd := idStart
	for idEnd < len(text) && isConversationIDByte(text[idEnd]) {
		idEnd++
	}
	if idEnd == idStart {
		return 0, "", false
	}
	cur = idEnd
	if angle {
		if cur >= len(text) || text[cur] != '>' {
			return 0, "", false
		}
		cur++
	}
	end, ok = skipOptionalLinkTitle(text, cur)
	if !ok {
		return 0, "", false
	}
	return end, text[idStart:idEnd], true
}

func matchInlineCciDest(text string, pos int) (prefixEnd, destEnd int, normalized string, ok bool) {
	if pos >= len(text) || text[pos] != '(' {
		return 0, 0, "", false
	}
	cur := skipOptionalLinkWs(text, pos+1)
	angle := cur < len(text) && text[cur] == '<'
	if angle {
		cur++
	}
	if !hasAsciiPrefixFold(text, cur, "cci:") {
		return 0, 0, "", false
	}
	digitsStart := cur + len("cci:")
	digitsEnd := digitsStart
	for digitsEnd < len(text) && isAsciiDigitByte(text[digitsEnd]) {
		digitsEnd++
	}
	if digitsEnd == digitsStart || !strings.HasPrefix(text[digitsEnd:], "://") {
		return 0, 0, "", false
	}
	afterScheme := digitsEnd + len("://")
	if !hasAsciiPrefixFold(text, afterScheme, "file:///") {
		return 0, 0, "", false
	}
	if angle {
		closeAngle := -1
		for i := afterScheme + len("file:///"); i < len(text); i++ {
			if text[i] == '>' {
				closeAngle = i
				break
			}
			if text[i] == '<' || text[i] == '\r' || text[i] == '\n' {
				return 0, 0, "", false
			}
		}
		if closeAngle == -1 {
			return 0, 0, "", false
		}
		return cur, closeAngle, normalizeCciFileURI(text[afterScheme:closeAngle]), true
	}

	parenDepth := 0
	scanEnd := afterScheme + len("file:///")
	for scanEnd < len(text) {
		ch := text[scanEnd]
		if isAsciiSpaceByte(ch) || ch == '<' || ch == '>' {
			break
		}
		if ch == '(' {
			parenDepth++
		} else if ch == ')' {
			if parenDepth == 0 {
				break
			}
			parenDepth--
		}
		scanEnd++
	}
	return cur, scanEnd, normalizeCciFileURI(text[afterScheme:scanEnd]), true
}

func tryMatchInlineLink(tokens []proseToken, startTokenIdx, openBracketOffset int) (inlineLinkMatch, bool) {
	var captured []proseToken
	curTok := startTokenIdx
	curOff := openBracketOffset + 1
	bracketDepth := 0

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
					return inlineLinkMatch{}, false
				}
			case '[':
				bracketDepth++
			case ']':
				if bracketDepth > 0 {
					bracketDepth--
					if bracketDepth == 0 && i+1 < len(t) && t[i+1] == '(' {
						return inlineLinkMatch{}, false
					}
					continue
				}
				afterBracket := i + 1
				if end, id, ok := matchInlineConversationDest(t, afterBracket); ok {
					if i > curOff {
						captured = append(captured, proseToken{text: t[curOff:i], isProtected: false})
					}
					return inlineLinkMatch{
						kind:        inlineLinkConversation,
						endTokenIdx: curTok,
						endOffset:   end,
						captured:    captured,
						id:          id,
					}, true
				}
				if prefixEnd, destEnd, normalized, ok := matchInlineCciDest(t, afterBracket); ok {
					if i > curOff {
						captured = append(captured, proseToken{text: t[curOff:i], isProtected: false})
					}
					return inlineLinkMatch{
						kind:        inlineLinkCci,
						endTokenIdx: curTok,
						endOffset:   destEnd,
						captured:    captured,
						cciPrefix:   t[afterBracket:prefixEnd],
						cciDest:     normalized,
					}, true
				}
				return inlineLinkMatch{}, false
			}
		}

		if curOff < len(t) {
			captured = append(captured, proseToken{text: t[curOff:], isProtected: false})
		}
		curTok++
		curOff = 0
	}

	return inlineLinkMatch{}, false
}

func appendConversationLink(out []proseToken, captured []proseToken, id string) []proseToken {
	shortID := shortConversationID(id)
	var labelBuilder strings.Builder
	for _, piece := range captured {
		labelBuilder.WriteString(piece.text)
	}
	trimmedLabel := strings.Trim(labelBuilder.String(), " \t\r\n")
	switch {
	case trimmedLabel == "":
		return append(out, proseToken{text: "conversation " + shortID, isProtected: false})
	case strings.Contains(toAsciiLower(trimmedLabel), toAsciiLower(shortID)):
		return append(out, captured...)
	default:
		out = append(out, captured...)
		return append(out, proseToken{text: " (" + shortID + ")", isProtected: false})
	}
}

func rewriteInlineLinksInToken(tokens []proseToken, tokenIdx, offset int, out []proseToken) ([]proseToken, int, int) {
	t := tokens[tokenIdx].text
	plainStart := offset
	for offset < len(t) {
		if t[offset] != '[' || (offset > 0 && t[offset-1] == '!') {
			offset++
			continue
		}
		match, ok := tryMatchInlineLink(tokens, tokenIdx, offset)
		if !ok {
			offset++
			continue
		}
		if offset > plainStart {
			out = append(out, proseToken{text: t[plainStart:offset], isProtected: false})
		}
		if match.kind == inlineLinkConversation {
			out = appendConversationLink(out, match.captured, match.id)
		} else {
			out = append(out, proseToken{text: "[", isProtected: false})
			out = append(out, match.captured...)
			out = append(out, proseToken{text: "]" + match.cciPrefix + match.cciDest, isProtected: false})
		}
		if match.endTokenIdx != tokenIdx {
			return out, match.endTokenIdx, match.endOffset
		}
		offset = match.endOffset
		plainStart = offset
	}
	if plainStart < len(t) {
		out = append(out, proseToken{text: t[plainStart:], isProtected: false})
	}
	return out, tokenIdx + 1, 0
}

// Pass 2: Token-aware inline Markdown links for conversation://<id> and cci:<n>://file:///.
func rewriteInlineLinks(tokens []proseToken) []proseToken {
	hasCandidate := false
	for _, tok := range tokens {
		if !tok.isProtected && (containsAsciiFolded(tok.text, "conversation://") || containsAsciiFolded(tok.text, "cci:")) {
			hasCandidate = true
			break
		}
	}
	if !hasCandidate {
		return tokens
	}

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
		out, tokenIdx, offset = rewriteInlineLinksInToken(tokens, tokenIdx, offset, out)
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
		if m[4] >= 0 {
			b.WriteByte('<')
			b.WriteString(normalizeCciFileURI(text[m[4]:m[5]]))
			b.WriteByte('>')
		} else {
			b.WriteString(normalizeCciFileURI(text[m[6]:m[7]]))
		}
		last = m[1]
	}
	b.WriteString(text[last:])
	return b.String()
}

func replaceCCIAutolinks(text string) string {
	matches := cciAutolinkRe.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	last := 0
	for _, m := range matches {
		b.WriteString(text[last:m[0]])
		b.WriteByte('<')
		b.WriteString(normalizeCciFileURI(text[m[4]:m[5]]))
		b.WriteByte('>')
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

// Pass 3: Per-prose-token cci: reference definitions/autolinks and <conversation://<id>> autolinks.
func rewriteCciAndConversationAutolinks(tokens []proseToken) []proseToken {
	atLineStart := true
	out := make([]proseToken, 0, len(tokens))

	for _, tok := range tokens {
		nextText := tok.text
		if !tok.isProtected {
			if containsAsciiFolded(nextText, "cci:") {
				nextText = replaceCCIRefDefs(nextText, atLineStart)
				nextText = replaceCCIAutolinks(nextText)
			}
			if containsAsciiFolded(nextText, "conversation://") {
				nextText = replaceConversationAutolinks(nextText)
			}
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
			current.tokens = append(current.tokens, tok)
			hasContent = true
			continue
		}

		pos := 0
		for pos < len(tok.text) {
			nlRel := strings.IndexByte(tok.text[pos:], '\n')
			if nlRel == -1 {
				current.tokens = append(current.tokens, proseToken{text: tok.text[pos:], isProtected: false})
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
				current.tokens = append(current.tokens, proseToken{text: tok.text[pos:contentEnd], isProtected: false})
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

func lineHasProtected(line logicalLine) bool {
	for _, tok := range line.tokens {
		if tok.isProtected {
			return true
		}
	}
	return false
}

func stripGoalMarkersFromLine(line logicalLine) (string, bool) {
	hasMarker := false
	for _, tok := range line.tokens {
		if !tok.isProtected && goalMarkerRe.MatchString(tok.text) {
			hasMarker = true
			break
		}
	}
	if !hasMarker {
		var b strings.Builder
		for _, tok := range line.tokens {
			b.WriteString(tok.text)
		}
		return b.String(), false
	}

	expanded := make([]linePiece, 0, len(line.tokens)+2)
	for _, tok := range line.tokens {
		if tok.isProtected {
			expanded = append(expanded, linePiece{kind: linePieceProtected, text: tok.text})
			continue
		}
		matches := goalMarkerRe.FindAllStringIndex(tok.text, -1)
		if len(matches) == 0 {
			expanded = append(expanded, linePiece{kind: linePieceText, text: tok.text})
			continue
		}
		last := 0
		for _, m := range matches {
			if m[0] > last {
				expanded = append(expanded, linePiece{kind: linePieceText, text: tok.text[last:m[0]]})
			}
			expanded = append(expanded, linePiece{kind: linePieceMarker})
			last = m[1]
		}
		if last < len(tok.text) {
			expanded = append(expanded, linePiece{kind: linePieceText, text: tok.text[last:]})
		}
	}

	var out []proseToken
	i := 0
	for i < len(expanded) {
		piece := expanded[i]
		if piece.kind != linePieceMarker {
			out = append(out, proseToken{text: piece.text, isProtected: piece.kind == linePieceProtected})
			i++
			continue
		}

		runHasSpace := false
		if len(out) > 0 && !out[len(out)-1].isProtected {
			trimmed := strings.TrimRight(out[len(out)-1].text, " \t")
			if len(trimmed) < len(out[len(out)-1].text) {
				runHasSpace = true
			}
			if trimmed == "" {
				out = out[:len(out)-1]
			} else {
				out[len(out)-1].text = trimmed
			}
		}

		j := i + 1
		for j < len(expanded) {
			next := expanded[j]
			if next.kind == linePieceMarker {
				j++
				continue
			}
			if next.kind == linePieceText && horizontalSpaceOnlyRe.MatchString(next.text) {
				if len(next.text) > 0 {
					runHasSpace = true
				}
				j++
				continue
			}
			break
		}

		hasNextText := false
		nextText := ""
		if j < len(expanded) && expanded[j].kind == linePieceText {
			trimmed := strings.TrimLeft(expanded[j].text, " \t")
			if len(trimmed) < len(expanded[j].text) {
				runHasSpace = true
			}
			hasNextText = true
			nextText = trimmed
			j++
		}

		hasBefore := len(out) > 0
		hasAfter := (hasNextText && nextText != "") || j < len(expanded)
		if hasBefore && hasAfter && runHasSpace {
			out = append(out, proseToken{text: " ", isProtected: false})
		}
		if hasNextText && nextText != "" {
			out = append(out, proseToken{text: nextText, isProtected: false})
		}
		i = j
	}

	if len(out) == 0 {
		return "", true
	}

	var b strings.Builder
	for _, tok := range out {
		b.WriteString(tok.text)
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
		isBlank := !removed && !lineHasProtected(line) && horizontalSpaceOnlyRe.MatchString(text)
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
	pass2 := rewriteInlineLinks(pass1)
	pass3 := rewriteCciAndConversationAutolinks(pass2)
	return stripGoalMarkers(pass3, atDocStart, atDocEnd)
}

func preprocessAntigravityPlannerMarkdown(text string) string {
	if !fastPathTriggerRe.MatchString(text) {
		return text
	}

	blocks := splitCodeBlocks(text)
	var b strings.Builder
	b.Grow(len(text))
	for i, block := range blocks {
		if block.isCode {
			b.WriteString(block.text)
		} else {
			b.WriteString(preprocessProseBlock(block.text, i == 0, i == len(blocks)-1))
		}
	}
	return b.String()
}
