package ohmypi

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"github.com/leapmux/leapmux/generated/contracts"
)

// The reader below follows omp's own form parser (`tools/html-form/parse.ts`,
// omp 19.6.0): choice fields (radio and checkbox groups, lone checkboxes and
// <select> menus), text fields (an <input> of a text type and a <textarea>),
// tables of controls, and the cards of a <booldeck> swipe deck.
const maxAskFormDepth = 128

type askHTMLOption struct {
	label, value      string
	presentation      choicePresentation
	checked, disabled bool
}

// askHTMLTextInput is the control of a text field.
type askHTMLTextInput struct {
	// inputType is the lowercase <input type>, or "textarea".
	inputType, value, placeholder  string
	min, max, minLength, maxLength *float64
}

type askHTMLField struct {
	name, label           string
	options               []askHTMLOption
	multi, menu, required bool
	// text is the control of a text field, and nil for a choice field.
	text *askHTMLTextInput
}

// askHTMLCard is one card of a <booldeck> deck: a question that the reader
// answers yes or no, or skips.
type askHTMLCard struct {
	name    string
	blocks  []*askHTMLFormBlock
	yes, no string
}

type askHTMLReader struct {
	sections      []*askHTMLSection
	section       *askHTMLSection
	groups        map[string]*askHTMLGroup
	labels        map[string]*html.Node
	controlCounts map[*html.Node]int
	inline        []askHTMLSpan
	fieldsetDepth int
	// inCard holds while the reader reads the content of a card, which holds
	// no controls and no sections.
	inCard       bool
	cards        []askHTMLCard
	metadataLeft int
	// loaded holds the pictures that the Worker loaded for the cards
	// (askFormRequest).
	loaded map[string]askLoadedPicture
	// pixelsLeft is what remains of askPictureMaxPixels for the pictures of
	// the form.
	pixelsLeft int
	err        error
}

func askHTMLAttr(node *html.Node, key string) (string, bool) {
	for _, attr := range node.Attr {
		if attr.Key == key {
			return attr.Val, true
		}
	}
	return "", false
}

func askHTMLValue(node *html.Node, key string) string {
	value, _ := askHTMLAttr(node, key)
	return value
}

func askHTMLControl(node *html.Node) bool {
	return node.Type == html.ElementNode && (node.Data == "input" || node.Data == "select" || node.Data == "textarea")
}

func askHTMLSkipped(tag string) bool {
	switch tag {
	case "button", "head", "iframe", "link", "meta", "noscript", "script", "style", "template", "title":
		return true
	}
	return false
}

func askHTMLBlock(tag string) bool {
	switch tag {
	case "address", "article", "aside", "blockquote", "dd", "details", "div", "dl", "dt", "figure", "figcaption", "footer", "header", "li", "main", "nav", "p", "section", "h1", "h2", "h3", "h4", "h5", "h6", "summary":
		return true
	}
	return false
}

// askIgnoredInput reports an <input> type that asks nothing (`isField`).
// omp submits a hidden input's own value itself.
func askIgnoredInput(typeName string) bool {
	switch typeName {
	case "button", "file", "hidden", "image", "reset", "submit":
		return true
	}
	return false
}

// askHTMLInputType is the lowercase type of an <input>, "text" when the
// attribute is absent.
func askHTMLInputType(node *html.Node) string {
	typeName, present := askHTMLAttr(node, "type")
	if !present {
		return "text"
	}
	return strings.ToLower(typeName)
}

// askChoiceGroupKey is the key of the group of a radio or a checkbox: one
// field for each type and name (`choiceGroupKey`). Any other control has no
// group, and the key is empty.
func askChoiceGroupKey(node *html.Node) string {
	if node.Data != "input" {
		return ""
	}
	typeName := askHTMLInputType(node)
	if typeName != "radio" && typeName != "checkbox" {
		return ""
	}
	return typeName + "\x00" + askHTMLValue(node, "name")
}

// askHTMLIsField reports whether a control asks anything (`isField`).
func askHTMLIsField(node *html.Node) bool {
	return node.Data != "input" || !askIgnoredInput(askHTMLInputType(node))
}

// Native question and menu strings collapse JavaScript whitespace.
func askOneLine(value string) string {
	return strings.Join(strings.FieldsFunc(value, askHTMLSpace), " ")
}

// askHTMLLabelText interprets the label string needed to match the native RPC
// dialog. Structured presentation (display label, description, and code
// preview) is extracted separately via readChoicePresentation.
func askHTMLLabelText(node *html.Node) string {
	return askOneLine(askHTMLSpansText(node))
}

// askMermaidClass matches the class of a Mermaid diagram (`mermaidSource`,
// omp 19.6.0).
var askMermaidClass = regexp.MustCompile(`(?i)(?:^|\s)(?:language-)?mermaid(?:\s|$)`)

// askMermaidSource is the source of a Mermaid diagram, as omp reads it
// (`mermaidSource`, omp 19.6.0): the text of a <pre> whose class, or the
// class of its only element child when that child is a <code>, states
// mermaid or language-mermaid. It reports false for any other <pre>.
func askMermaidSource(pre *html.Node) (string, bool) {
	classes := askHTMLValue(pre, "class")
	var only *html.Node
	elements := 0
	for child := pre.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode {
			only = child
			elements++
		}
	}
	if elements == 1 && only.Data == "code" {
		classes += " " + askHTMLValue(only, "class")
	}
	if !askMermaidClass.MatchString(classes) {
		return "", false
	}
	return strings.TrimFunc(askHTMLTextContent(pre), askHTMLSpace), true
}

// askSVGTitle is the alternative text of an inline svg, as omp reads it
// (`svgTitle`, omp 19.6.0): its aria-label, else the text of its first
// <title> child on one line.
func askSVGTitle(svg *html.Node) string {
	if label := askHTMLValue(svg, "aria-label"); label != "" {
		return strings.TrimFunc(label, askHTMLSpace)
	}
	for child := svg.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode && child.Data == "title" {
			return askOneLine(askHTMLTextContent(child))
		}
	}
	return ""
}

func askHTMLTextContent(node *html.Node) string {
	var text strings.Builder
	var visit func(*html.Node)
	visit = func(current *html.Node) {
		if current.Type == html.TextNode {
			text.WriteString(current.Data)
		}
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			visit(child)
		}
	}
	visit(node)
	return text.String()
}

// askHTMLDescendants lists the elements below root that match, in document
// order, as querySelectorAll lists them.
func askHTMLDescendants(root *html.Node, match func(*html.Node) bool) []*html.Node {
	var found []*html.Node
	var visit func(*html.Node)
	visit = func(node *html.Node) {
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if child.Type == html.ElementNode && match(child) {
				found = append(found, child)
			}
			visit(child)
		}
	}
	visit(root)
	return found
}

// askHTMLClosest returns node or its nearest ancestor that is a tag element,
// or nil.
func askHTMLClosest(node *html.Node, tag string) *html.Node {
	for current := node; current != nil; current = current.Parent {
		if current.Type == html.ElementNode && current.Data == tag {
			return current
		}
	}
	return nil
}

// askHTMLContains reports whether node is root or below it.
func askHTMLContains(root, node *html.Node) bool {
	for current := node; current != nil; current = current.Parent {
		if current == root {
			return true
		}
	}
	return false
}

// askHTMLNumberAttr reads a number attribute as `numberAttr` does: nil for an
// absent or blank attribute, and for one that is no finite number.
func askHTMLNumberAttr(node *html.Node, key string) *float64 {
	value, ok := askParseNumber(askHTMLValue(node, key))
	if !ok {
		return nil
	}
	return &value
}

// askParseNumber reads text as a finite number, as JavaScript's Number reads
// it: the white space around it is ignored, and blank text is no number.
func askParseNumber(text string) (float64, bool) {
	text = strings.TrimFunc(text, askHTMLSpace)
	if text == "" {
		return 0, false
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, false
	}
	return value, true
}

// askHTMLPlaceholder reads a placeholder as one row: each line break, with the
// white space around it, becomes one space (`placeholderAttr`).
func askHTMLPlaceholder(node *html.Node) string {
	placeholder := askHTMLValue(node, "placeholder")
	return askPlaceholderBreak.ReplaceAllString(placeholder, " ")
}

var askPlaceholderBreak = regexp.MustCompile(`[^\S\n]*\r?\n\s*`)

// askHTMLNameLabel is the last label of a text field: its name, with each run
// of "_" and "-" read as a space (`#nameLabel`).
func askHTMLNameLabel(name string) string {
	return askNameSeparators.ReplaceAllString(name, " ")
}

var askNameSeparators = regexp.MustCompile(`[_-]+`)

// askHTMLSideLabel reads the yes or the no label of a deck or a card: its
// attribute on one line, or "" when it is absent or blank (`sideLabel`).
func askHTMLSideLabel(node *html.Node, key string) string {
	return askOneLine(askHTMLValue(node, key))
}

// askHTMLParseInt reads the leading integer of an attribute as JavaScript's
// parseInt does, and false when it starts with no digit.
func askHTMLParseInt(raw string) (int, bool) {
	raw = strings.TrimLeftFunc(raw, askHTMLSpace)
	sign := 1
	if raw != "" && (raw[0] == '-' || raw[0] == '+') {
		if raw[0] == '-' {
			sign = -1
		}
		raw = raw[1:]
	}
	end := 0
	for end < len(raw) && raw[end] >= '0' && raw[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0, false
	}
	value, err := strconv.Atoi(raw[:end])
	if err != nil {
		// More digits than an int holds is a span other than 1.
		return 2, true
	}
	return sign * value, true
}

// askFormRequest is what reading a form takes from its control request.
type askFormRequest struct {
	// markup is the HTML of the form.
	markup string
	// loaded holds the pictures that the Worker loaded for the cards of the
	// form, each under the source that the form states (ask_picture_load.go).
	loaded map[string]askLoadedPicture
	// size is the size in bytes of the request's payload. One message carries
	// the payload and the prompt that the reader builds, so the reader keeps
	// both within the message limit.
	size int
}

// askFormRequestOf is the form request of a control request's payload.
func askFormRequestOf(payload ompControlPayload, size int) askFormRequest {
	request := askFormRequest{markup: payload.text("html"), size: size}
	if raw, ok := payload[askLoadedPicturesField]; ok {
		_ = json.Unmarshal(raw, &request.loaded)
	}
	return request
}

// readAskForm reads the fields and the cards that a form asks. It refuses a
// form that it cannot read as omp reads it.
func readAskForm(request askFormRequest) (askForm, error) {
	reader, err := walkAskForm(request.markup, contracts.MaxMessageSize-request.size)
	if err != nil {
		return askForm{}, err
	}
	reader.loaded = request.loaded
	return reader.form()
}

// walkAskForm walks a form into its sections, its fields and its cards, with
// budget bytes of the message limit for what the form states.
func walkAskForm(markup string, budget int) (*askHTMLReader, error) {
	if len(markup) > budget {
		return nil, fmt.Errorf("the ask form exceeds the Worker message limit")
	}
	document, err := html.Parse(strings.NewReader(markup))
	if err != nil {
		return nil, err
	}
	root := document
	var nodes []*html.Node
	var collect func(*html.Node, int) error
	collect = func(node *html.Node, depth int) error {
		if depth > maxAskFormDepth {
			return fmt.Errorf("the ask form exceeds the supported grouping depth")
		}
		nodes = append(nodes, node)
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if err := collect(child, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := collect(document, 0); err != nil {
		return nil, err
	}
	for _, node := range nodes {
		if node.Type == html.ElementNode && node.Data == "form" {
			root = node
			break
		}
	}
	nodes = nil
	if err := collect(root, 0); err != nil {
		return nil, err
	}
	reader := &askHTMLReader{groups: make(map[string]*askHTMLGroup), labels: make(map[string]*html.Node), controlCounts: make(map[*html.Node]int), metadataLeft: budget, pixelsLeft: askPictureMaxPixels}
	reader.startSection(nil)
	ids := make(map[string]struct{})
	for _, node := range nodes {
		if !askHTMLControl(node) {
			continue
		}
		if id := askHTMLValue(node, "id"); id != "" {
			ids[id] = struct{}{}
		}
		for parent := node.Parent; parent != nil; parent = parent.Parent {
			reader.controlCounts[parent]++
			if parent == root {
				break
			}
		}
	}
	for _, node := range nodes {
		if node.Type != html.ElementNode || node.Data != "label" {
			continue
		}
		target := askHTMLValue(node, "for")
		if _, exists := ids[target]; exists && reader.labels[target] == nil {
			reader.labels[target] = node
		}
	}
	reader.children(root, askTextStyle{})
	reader.flush()
	if reader.err != nil {
		return nil, reader.err
	}
	return reader, nil
}

// readAskChoiceQuestions reads the questions of a form whose named fields are
// all choice fields and that asks no card, and refuses any other form.
func readAskChoiceQuestions(request askFormRequest) ([]askQuestion, error) {
	form, err := readAskForm(request)
	if err != nil {
		return nil, err
	}
	questions, ok := form.choiceQuestions()
	if !ok {
		return nil, fmt.Errorf("the ask form asks more than choices")
	}
	return questions, nil
}

func (reader *askHTMLReader) flush() {
	if text := askHTMLSpanText(reader.inline); len(text) > 0 {
		reader.section.blocks = append(reader.section.blocks, askTextBlock(text))
	}
	reader.inline = nil
}

func (reader *askHTMLReader) children(node *html.Node, style askTextStyle) {
	for child := node.FirstChild; child != nil && reader.err == nil; child = child.NextSibling {
		reader.walk(child, style)
	}
}

func (reader *askHTMLReader) walk(node *html.Node, style askTextStyle) {
	if node.Type == html.TextNode {
		appendAskHTMLSpan(&reader.inline, node.Data, style)
		return
	}
	if node.Type != html.ElementNode || askHTMLSkipped(node.Data) {
		return
	}
	switch node.Data {
	case "input", "select", "textarea":
		reader.control(node, nil)
		return
	case "label":
		if reader.controlCounts[node] > 0 {
			reader.flush()
			for _, control := range askHTMLDescendants(node, askHTMLControl) {
				if reader.err != nil {
					return
				}
				reader.control(control, node)
			}
			return
		}
		if target := askHTMLValue(node, "for"); target != "" && reader.labels[target] == node {
			return
		}
	case "fieldset":
		if reader.inCard {
			// A card has no sections: its fieldset is a plain block.
			reader.flush()
			reader.children(node, style)
			reader.flush()
			return
		}
		reader.flush()
		var legend *html.Node
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if child.Type == html.ElementNode && child.Data == "legend" {
				legend = child
				break
			}
		}
		if reader.fieldsetDepth == 0 {
			var title askStyledText
			if legend != nil {
				title = askHTMLSpansStyledText(legend)
			}
			reader.startSection(title)
		} else if legend != nil {
			reader.walk(legend, askTextStyle{})
		}
		reader.fieldsetDepth++
		for child := node.FirstChild; child != nil && reader.err == nil; child = child.NextSibling {
			if child != legend {
				reader.walk(child, askTextStyle{})
			}
		}
		reader.flush()
		reader.fieldsetDepth--
		if reader.fieldsetDepth == 0 {
			reader.startSection(nil)
		}
		return
	case "booldeck":
		if !reader.inCard {
			reader.deck(node)
		}
		return
	case "card":
		// A card inside a card is a card of its deck on its own, and a card
		// outside a deck is plain content.
		if reader.inCard {
			return
		}
	case "table":
		if reader.controlCounts[node] > 0 {
			reader.table(node)
			return
		}
		reader.flush()
		if block, exists := askHTMLTableBlock(node); exists {
			reader.section.blocks = append(reader.section.blocks, block)
		}
		return
	case "pre":
		reader.flush()
		if source, ok := askMermaidSource(node); ok {
			reader.section.blocks = append(reader.section.blocks, &askHTMLFormBlock{text: source, markdown: askCodeBlock("mermaid", source)})
			return
		}
		text := strings.TrimRightFunc(strings.TrimPrefix(askHTMLTextContent(node), "\n"), askHTMLSpace)
		reader.section.blocks = append(reader.section.blocks, &askHTMLFormBlock{text: text, markdown: askCodeBlock("", text)})
		return
	case "svg":
		reader.flush()
		reader.section.blocks = append(reader.section.blocks, &askHTMLFormBlock{picture: &askHTMLPicture{svg: node, alt: askSVGTitle(node)}})
		return
	case "img":
		if src := strings.TrimFunc(askHTMLValue(node, "src"), askHTMLSpace); src != "" {
			reader.flush()
			reader.section.blocks = append(reader.section.blocks, &askHTMLFormBlock{picture: &askHTMLPicture{
				src: src, alt: strings.TrimFunc(askHTMLValue(node, "alt"), askHTMLSpace),
			}})
		}
		return
	case "br":
		appendAskHTMLSpan(&reader.inline, "\n", askTextStyle{})
		return
	case "hr":
		reader.flush()
		return
	case "legend":
		reader.flush()
		reader.children(node, style)
		reader.flush()
		return
	case "ul", "ol":
		reader.flush()
		if reader.controlCounts[node] > 0 {
			reader.children(node, askTextStyle{})
			reader.flush()
		} else if block, exists := askHTMLListBlock(node, node.Data == "ol"); exists {
			reader.section.blocks = append(reader.section.blocks, block)
		}
		return
	}
	if askHTMLBlock(node.Data) {
		reader.flush()
		reader.children(node, style)
		reader.flush()
		return
	}
	reader.children(node, askHTMLStyle(node.Data, style))
}

// deck reads each card of a <booldeck> (`#deck`): every <card> below the
// deck, the cards of a deck inside a card included. The yes and the no
// label of a card are its own, else its deck's, else "Yes" and "No".
func (reader *askHTMLReader) deck(deck *html.Node) {
	reader.flush()
	yes := cmp.Or(askHTMLSideLabel(deck, "yes"), "Yes")
	no := cmp.Or(askHTMLSideLabel(deck, "no"), "No")
	outer := reader.section
	reader.inCard = true
	for _, card := range askHTMLDescendants(deck, func(node *html.Node) bool { return node.Data == "card" }) {
		if reader.err != nil {
			break
		}
		reader.section = &askHTMLSection{}
		reader.children(card, askTextStyle{})
		reader.flush()
		reader.cards = append(reader.cards, askHTMLCard{
			name:   askHTMLValue(card, "name"),
			blocks: reader.section.blocks,
			yes:    cmp.Or(askHTMLSideLabel(card, "yes"), yes),
			no:     cmp.Or(askHTMLSideLabel(card, "no"), no),
		})
	}
	reader.inCard = false
	reader.section = outer
}

// detachedLabel is the label of a control that no <label> wraps: its
// <label for>, else its aria-label, else its title (`#detachedLabel`), with
// the <label for> node.
func (reader *askHTMLReader) detachedLabel(node *html.Node) (string, *html.Node) {
	if labelNode := reader.labels[askHTMLValue(node, "id")]; labelNode != nil {
		return askHTMLLabelText(labelNode), labelNode
	}
	if ariaLabel, present := askHTMLAttr(node, "aria-label"); present {
		return askOneLine(ariaLabel), nil
	}
	return askOneLine(askHTMLValue(node, "title")), nil
}

// askHTMLJoin joins the nonempty parts on one line, separated by " · "
// (`joinSpans`).
func askHTMLJoin(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(part string) bool { return part == "" }), " · ")
}

// table reads a table that holds controls (`#table`). In a decision matrix,
// the options of a group side by side in one row, each row's text becomes a
// line, and each unlabeled control borrows its column header as its label. A
// group spread down a column, one option per row, is a list of options
// instead, and each option takes its row's text as its label.
func (reader *askHTMLReader) table(table *html.Node) {
	reader.flush()
	rows := askHTMLDescendants(table, func(node *html.Node) bool {
		return node.Data == "tr" && askHTMLClosest(node.Parent, "table") == table
	})
	cellsOf := func(row *html.Node) []*html.Node {
		var cells []*html.Node
		for child := row.FirstChild; child != nil; child = child.NextSibling {
			if child.Type == html.ElementNode && (child.Data == "td" || child.Data == "th") {
				cells = append(cells, child)
			}
		}
		return cells
	}
	rowKeys := make([][]string, len(rows))
	hasText := make([]bool, len(rows))
	merged := false
	for index, row := range rows {
		for _, cell := range cellsOf(row) {
			for _, control := range askHTMLDescendants(cell, askHTMLControl) {
				if askHTMLIsField(control) {
					rowKeys[index] = append(rowKeys[index], askChoiceGroupKey(control))
				}
			}
			if reader.controlCounts[cell] == 0 && askHTMLSpansText(cell) != "" {
				hasText[index] = true
			}
			for _, key := range []string{"rowspan", "colspan"} {
				if raw, present := askHTMLAttr(cell, key); present {
					if span, ok := askHTMLParseInt(raw); ok && span != 1 {
						merged = true
					}
				}
			}
		}
	}
	// A group lists its options by row when no merged cell moves the cells,
	// each row holds one option of it at most, and two rows with text at least
	// hold one.
	isRowOption := func(key string) bool {
		if merged || key == "" {
			return false
		}
		rowsWithText := 0
		for index, keys := range rowKeys {
			if slices.Index(keys, key) != askLastIndex(keys, key) {
				return false
			}
			if hasText[index] && slices.Contains(keys, key) {
				rowsWithText++
			}
		}
		return rowsWithText > 1
	}
	var header []string
	for index, row := range rows {
		if reader.err != nil {
			return
		}
		cells := cellsOf(row)
		if reader.controlCounts[row] == 0 && !slices.ContainsFunc(cells, func(cell *html.Node) bool { return cell.Data != "th" }) {
			header = header[:0:0]
			for _, cell := range cells {
				header = append(header, askHTMLSpansText(cell))
			}
			continue
		}
		var plain []string
		for _, cell := range cells {
			if reader.controlCounts[cell] == 0 {
				plain = append(plain, askHTMLSpansText(cell))
			}
		}
		text := askHTMLJoin(plain...)
		keys := rowKeys[index]
		optionRow := !reader.inCard && hasText[index] && len(keys) > 0 && !slices.ContainsFunc(keys, func(key string) bool { return !isRowOption(key) })
		if text != "" && !optionRow {
			reader.section.blocks = append(reader.section.blocks, askTextBlock(askUnstyled(text)))
		}
		blocks := reader.section.blocks
		asked := (len(blocks) > 0 && blocks[len(blocks)-1].isText) || len(reader.section.title) > 0
		rowGroups := make(map[string]struct{})
		for _, key := range keys {
			if isRowOption(key) {
				rowGroups[key] = struct{}{}
			}
		}
		captioned := !reader.inCard && (len(rowGroups) > 1 || !asked)
		for column, cell := range cells {
			var caption string
			if column < len(header) {
				caption = header[column]
			}
			for _, control := range askHTMLDescendants(cell, askHTMLControl) {
				if reader.err != nil {
					return
				}
				key := askChoiceGroupKey(control)
				spans := askHTMLSpansText(cell)
				if own := askHTMLClosest(control, "label"); own != nil && askHTMLContains(cell, own) {
					spans = askHTMLSpansText(own)
				}
				label := cmp.Or(spans, caption)
				if optionRow {
					named := spans
					if named == "" {
						named, _ = reader.detachedLabel(control)
					}
					if slices.Contains(plain, named) {
						named = ""
					}
					label = askHTMLJoin(named, text)
				} else if spans == "" && isRowOption(key) {
					rowLabel, _ := reader.detachedLabel(control)
					if rowLabel == "" {
						rowLabel = text
					}
					if rowLabel == "" {
						var others []string
						for _, other := range cells {
							if other != cell {
								others = append(others, askHTMLSpansText(other))
							}
						}
						rowLabel = askHTMLJoin(others...)
					}
					if rowLabel != "" {
						label = rowLabel
					}
				}
				if captioned && isRowOption(key) && reader.groups[key] == nil && caption != "" {
					reader.section.blocks = append(reader.section.blocks, askTextBlock(askUnstyled(caption)))
				}
				reader.controlWithLabel(control, askOneLine(label), nil)
			}
		}
	}
}

// askLastIndex is the index of the last element of values that equals value,
// or -1.
func askLastIndex(values []string, value string) int {
	for index := len(values) - 1; index >= 0; index-- {
		if values[index] == value {
			return index
		}
	}
	return -1
}

// control reads one control, labelled by the <label> that wraps it, or by
// nothing.
func (reader *askHTMLReader) control(node, labelNode *html.Node) {
	label := ""
	if labelNode != nil {
		label = askHTMLLabelText(labelNode)
	}
	reader.controlWithLabel(node, label, labelNode)
}

// controlWithLabel reads one control with the label that its surroundings
// give it (`#control`). An empty label takes the control's detached label.
// labelNode is the <label> of the label, whose markup states the presentation
// of a choice, or nil.
func (reader *askHTMLReader) controlWithLabel(node *html.Node, label string, labelNode *html.Node) {
	reader.flush()
	if reader.inCard {
		return
	}
	if label == "" {
		label, labelNode = reader.detachedLabel(node)
	}
	name := askHTMLValue(node, "name")
	_, required := askHTMLAttr(node, "required")
	if node.Data == "select" {
		_, multi := askHTMLAttr(node, "multiple")
		field := &askHTMLField{name: name, label: label, multi: multi, menu: true, required: required}
		var visit func(*html.Node)
		visit = func(current *html.Node) {
			if reader.err != nil {
				return
			}
			if current.Type == html.ElementNode && current.Data == "option" {
				text := askOneLine(askHTMLTextContent(current))
				if !reader.retainMetadata(text) {
					return
				}
				value, present := askHTMLAttr(current, "value")
				if !present {
					value = text
				}
				_, checked := askHTMLAttr(current, "selected")
				_, disabled := askHTMLAttr(current, "disabled")
				field.options = append(field.options, askHTMLOption{label: text, value: value, checked: checked, disabled: disabled})
				return
			}
			for child := current.FirstChild; child != nil; child = child.NextSibling {
				visit(child)
			}
		}
		visit(node)
		if reader.err != nil {
			return
		}
		if !multi {
			anyChecked := false
			for _, option := range field.options {
				anyChecked = anyChecked || option.checked
			}
			if !anyChecked {
				for index := range field.options {
					if !field.options[index].disabled {
						field.options[index].checked = true
						break
					}
				}
			}
		}
		reader.addField(field)
		return
	}
	if node.Data == "textarea" {
		input := &askHTMLTextInput{
			inputType: "textarea",
			// The HTML parser drops the line break right after the start tag,
			// as omp's parser does (`#control`).
			value:       askHTMLTextContent(node),
			placeholder: askHTMLPlaceholder(node),
			minLength:   askHTMLNumberAttr(node, "minlength"),
			maxLength:   askHTMLNumberAttr(node, "maxlength"),
		}
		reader.addTextField(name, label, required, input)
		return
	}
	typeName := askHTMLInputType(node)
	if askIgnoredInput(typeName) {
		return
	}
	if typeName != "radio" && typeName != "checkbox" {
		input := &askHTMLTextInput{
			inputType:   typeName,
			value:       askHTMLValue(node, "value"),
			placeholder: askHTMLPlaceholder(node),
			min:         askHTMLNumberAttr(node, "min"),
			max:         askHTMLNumberAttr(node, "max"),
			minLength:   askHTMLNumberAttr(node, "minlength"),
			maxLength:   askHTMLNumberAttr(node, "maxlength"),
		}
		reader.addTextField(name, label, required, input)
		return
	}
	value, present := askHTMLAttr(node, "value")
	if !present {
		value = "on"
	}
	if label == "" {
		if present {
			label = value
		} else {
			label = name
		}
	}
	var presentation choicePresentation
	if labelNode != nil {
		presentation = readChoicePresentation(labelNode, "", "")
	}
	if !reader.retainMetadata(label, presentation.label, presentation.description, presentation.preview) {
		return
	}
	_, checked := askHTMLAttr(node, "checked")
	_, disabled := askHTMLAttr(node, "disabled")
	option := askHTMLOption{label: label, value: value, presentation: presentation, checked: checked, disabled: disabled}
	key := typeName + "\x00" + name
	if group := reader.groups[key]; group != nil {
		group.field.options = append(group.field.options, option)
		group.field.required = group.field.required || required
		if group.section == reader.section && reader.section.blocks[len(reader.section.blocks)-1] != group.block {
			group.block.optionsEnd = len(reader.section.blocks)
		}
		return
	}
	field := &askHTMLField{name: name, options: []askHTMLOption{option}, multi: typeName == "checkbox", required: required}
	block := reader.addField(field)
	reader.groups[key] = &askHTMLGroup{field: field, section: reader.section, block: block}
}

// addTextField adds a text field. A field that no label names takes its
// name as its label.
func (reader *askHTMLReader) addTextField(name, label string, required bool, input *askHTMLTextInput) {
	label = cmp.Or(label, askHTMLNameLabel(name))
	if !reader.retainMetadata(label, input.value, input.placeholder) {
		return
	}
	reader.addField(&askHTMLField{name: name, label: label, required: required, text: input})
}

var askOtherLabelPrefix = regexp.MustCompile(`(?i)^other\b`)

// questionText is the question that the field answers (`fieldQuestions`): its
// own label, else the text right before it (caption), else the legend of its
// fieldset (section), else the label of its one option, else its name.
func (field *askHTMLField) questionText(caption, section string) (string, error) {
	question := field.label
	if question == "" {
		question = caption
	}
	if question == "" {
		question = section
	}
	if question == "" && field.text == nil && len(field.options) == 1 {
		question = field.options[0].label
	}
	if question == "" {
		question = field.name
	}
	question = askOneLine(question)
	if question == "" {
		return "", fmt.Errorf("the ask form has no usable native question title")
	}
	return question, nil
}

// askHeader is the legend of the field's fieldset, when it states more than
// the question.
func askHeader(section, question string) string {
	if header := askOneLine(section); header != "" && header != question {
		return header
	}
	return ""
}

// textField reads a text field.
func (field *askHTMLField) textField(caption, section string) (askTextField, error) {
	question, err := field.questionText(caption, section)
	if err != nil {
		return askTextField{}, err
	}
	input := field.text
	return askTextField{
		ID: field.name, Question: question,
		InputType: input.inputType, Value: input.value, Placeholder: input.placeholder, Required: field.required,
		Min: input.min, Max: input.max, MinLength: input.minLength, MaxLength: input.maxLength,
	}, nil
}

// question reads the field as a question. caption is the text that the form
// states right before the field, and section is the legend of its fieldset.
func (field *askHTMLField) question(caption, section string) (askQuestion, error) {
	question, err := field.questionText(caption, section)
	if err != nil {
		return askQuestion{}, err
	}
	converted := askQuestion{
		ID: field.name, Question: question, Header: askHeader(section, question),
		Multi: field.multi, AllowEmpty: field.multi && !field.required, Required: field.required,
		nativeValues: make([]string, 0, len(field.options)),
		array:        field.multi && len(field.options) > 1,
	}
	other := !field.menu && len(field.options) >= 2
	for _, option := range field.options {
		if askOtherLabelPrefix.MatchString(askOneLine(option.label)) {
			other = false
		}
	}
	taken := make(map[string]struct{})
	for index, option := range field.options {
		converted.nativeValues = append(converted.nativeValues, option.value)
		if option.checked {
			converted.InitialSelections = append(converted.InitialSelections, strconv.Itoa(index))
		}
		if option.disabled {
			continue
		}
		label := askOneLine(option.label)
		if label == "" {
			label = option.value
		}
		if askOneLine(label) == "" {
			return askQuestion{}, fmt.Errorf("the ask form has an empty native choice label")
		}
		base := label
		disambiguationSuffix := ""
		for suffix := 2; ; suffix++ {
			if _, exists := taken[label]; !exists {
				break
			}
			disambiguationSuffix = " (" + strconv.Itoa(suffix) + ")"
			label = base + disambiguationSuffix
		}
		taken[label] = struct{}{}
		value := strconv.Itoa(index)
		displayLabel := ""
		if option.presentation.label != "" {
			if candidate := option.presentation.label + disambiguationSuffix; candidate != label {
				displayLabel = candidate
			}
		}
		converted.Options = append(converted.Options, askOption{
			Value:        value,
			Label:        label,
			DisplayLabel: displayLabel,
			Description:  option.presentation.description,
			Preview:      option.presentation.preview,
		})
	}
	converted.AllowCustomText = other
	return converted, nil
}
