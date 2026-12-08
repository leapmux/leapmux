package browser

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/chromedp/cdproto/accessibility"
	"github.com/chromedp/cdproto/cdp"
	cdpjson "github.com/chromedp/cdproto/cdp/jsonv2"
	cdpdom "github.com/chromedp/cdproto/dom"
	"golang.org/x/sync/errgroup"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
)

const (
	// defaultSnapshotChars and maxSnapshotChars are
	// BrowserSnapshotQuery.max_chars' default and maximum.
	defaultSnapshotChars = 20_000
	maxSnapshotChars     = 100_000
	// defaultFindLimit and maxFindLimit are BrowserFindQuery.limit's default
	// and maximum.
	defaultFindLimit = 20
	maxFindLimit     = 100
	// maxFrameNesting stops the outline at this depth of nested frames.
	maxFrameNesting = 8
	// maxNameRunes cuts a long name or text in the outline.
	maxNameRunes = 200
	// hintSubtrees is how many omitted subtrees a truncated outline lists.
	hintSubtrees = 3
)

// interactiveRoles are the roles that an agent acts on; each gets a ref.
var interactiveRoles = map[string]bool{
	"button": true, "link": true, "textbox": true, "searchbox": true, "combobox": true,
	"listbox": true, "option": true, "checkbox": true, "radio": true, "switch": true,
	"slider": true, "spinbutton": true, "tab": true, "menuitem": true,
	"menuitemcheckbox": true, "menuitemradio": true, "treeitem": true,
}

// refContainerRoles get a ref when they have a name, so that a snapshot can
// narrow to them with --ref, and a screenshot can clip to them.
var refContainerRoles = map[string]bool{
	"dialog": true, "alertdialog": true, "form": true, "region": true, "navigation": true,
	"main": true, "complementary": true, "banner": true, "contentinfo": true, "search": true,
	"group": true, "list": true, "table": true, "grid": true, "tree": true, "treegrid": true,
	"menu": true, "menubar": true, "tablist": true, "tabpanel": true, "toolbar": true,
	"article": true, "figure": true, "image": true, "img": true,
}

// hoistedRoles render no line when they have no name: their children take
// their place, so a wrapper adds no level to the outline.
var hoistedRoles = map[string]bool{
	"generic": true, "none": true, "presentation": true, "LabelText": true, "MenuListPopup": true,
	"paragraph": true, "Section": true, "form": true, "group": true, "region": true,
}

// skippedRoles render nothing, children included: they repeat their
// parent's text or mark its layout.
var skippedRoles = map[string]bool{"InlineTextBox": true, "ListMarker": true, "LineBreak": true}

// valueRoles show their value after a colon.
var valueRoles = map[string]bool{"textbox": true, "searchbox": true, "combobox": true, "spinbutton": true, "slider": true}

// opaqueRoles hide their descendants: an editable field's inner editor
// repeats its value.
var opaqueRoles = map[string]bool{"textbox": true, "searchbox": true, "spinbutton": true}

// snapNode is one line of an outline.
type snapNode struct {
	role        string
	name        string
	url         string
	value       string
	states      []string
	ref         string
	showRef     bool
	interactive bool
	password    bool
	text        bool
	// loc is the node's DOM location: the element itself, or for a text
	// node the element that holds the text.
	loc      NodeRef
	locRole  string
	children []*snapNode
}

// line is the node's outline line without its indentation.
func (n *snapNode) line() string {
	var b strings.Builder
	b.WriteString("- ")
	b.WriteString(n.role)
	if n.name != "" || n.text {
		b.WriteString(" ")
		b.WriteString(quoteName(n.name))
	}
	if n.url != "" {
		b.WriteString(" url=")
		b.WriteString(n.url)
	}
	if n.ref != "" {
		b.WriteString(" [ref=")
		b.WriteString(n.ref)
		b.WriteString("]")
	}
	for _, state := range n.states {
		b.WriteString(" [")
		b.WriteString(state)
		b.WriteString("]")
	}
	if n.value != "" {
		b.WriteString(": ")
		b.WriteString(cutRunes(collapseSpace(n.value), maxNameRunes))
	}
	return b.String()
}

// collapseSpace turns each run of white space, newlines included, into one
// space, and trims the ends.
func collapseSpace(s string) string { return strings.Join(strings.Fields(s), " ") }

func cutRunes(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	return truncateRunes(s, limit) + "…"
}

// truncateRunes cuts s to at most limit runes without splitting a UTF-8 sequence.
func truncateRunes(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	count := 0
	for i := range s {
		if count == limit {
			return s[:i]
		}
		count++
	}
	return s
}

func quoteName(name string) string {
	name = cutRunes(collapseSpace(name), maxNameRunes)
	name = strings.ReplaceAll(name, `\`, `\\`)
	return `"` + strings.ReplaceAll(name, `"`, `\"`) + `"`
}

// axFrame is the accessibility tree of one frame and where it lives.
type axFrame struct {
	// base locates the frame: PageID, SessionID, FrameID, and LoaderID; its
	// BackendNodeID is zero.
	base  NodeRef
	nodes []*accessibility.Node
}

// axReader reads the frames of one page. A test replaces the page's reader
// with fixtures.
type axReader interface {
	// frame reads the tree of a frame of the page.
	frame(ctx context.Context, frameID cdp.FrameID) (*axFrame, error)
	// mainFrame reads the tree of the page's main frame.
	mainFrame(ctx context.Context) (*axFrame, error)
	// describe reads a DOM node, for an iframe's frame and a field's type.
	describe(ctx context.Context, sessionID string, backend cdp.BackendNodeID) (*cdp.Node, error)
}

// outlineBuilder turns the accessibility trees of a page into an outline,
// and assigns the refs of its nodes.
type outlineBuilder struct {
	ctx          context.Context
	reader       axReader
	anchor       *NodeRef
	mu           sync.Mutex
	anchoredNode *snapNode
}

func isFatalOutlineError(ctx context.Context, err error) bool {
	return err != nil && (ctx.Err() != nil ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, errDialogOpen) ||
		errors.Is(err, cdpconn.ErrClosed))
}

func (b *outlineBuilder) build() (*snapNode, error) {
	frame, err := b.reader.mainFrame(b.ctx)
	if err != nil {
		return nil, err
	}
	return b.buildFrame(frame, 0)
}

func (b *outlineBuilder) buildFrame(frame *axFrame, nesting int) (*snapNode, error) {
	byID := make(map[accessibility.NodeID]*accessibility.Node, len(frame.nodes))
	var root *accessibility.Node
	for _, n := range frame.nodes {
		byID[n.NodeID] = n
		if root == nil && n.ParentID == "" {
			root = n
		}
	}
	if root == nil {
		return nil, fmt.Errorf("the page has no accessibility tree")
	}
	passwords, err := b.passwordFields(frame)
	if err != nil {
		return nil, err
	}
	iframes, err := b.childFrames(frame, nesting)
	if err != nil {
		return nil, err
	}
	c := &frameConverter{b: b, frame: frame, byID: byID, nesting: nesting, passwords: passwords, iframes: iframes}
	nodes := c.convert(root, nil)
	if len(nodes) != 1 {
		// A root that is not a document: wrap its nodes in a page line.
		return &snapNode{role: "page", loc: frame.base, locRole: "page", children: nodes}, nil
	}
	return nodes[0], nil
}

// frameConverter converts the nodes of one frame.
type frameConverter struct {
	b         *outlineBuilder
	frame     *axFrame
	byID      map[accessibility.NodeID]*accessibility.Node
	nesting   int
	passwords map[cdp.BackendNodeID]bool
	iframes   map[cdp.BackendNodeID]*snapNode
}

func (c *frameConverter) locOf(n *accessibility.Node) NodeRef {
	loc := c.frame.base
	loc.BackendNodeID = n.BackendDOMNodeID
	loc.Role, loc.Name = strings.ToLower(axText(n.Role)), collapseSpace(axText(n.Name))
	return loc
}

// convert returns the outline nodes of an AX node: one node, none, or its
// children in its place.
func (c *frameConverter) convert(n *accessibility.Node, parent *accessibility.Node) []*snapNode {
	role := axText(n.Role)
	if skippedRoles[role] {
		return nil
	}
	if n.Ignored {
		return c.hoistedChildren(n, role)
	}
	name := axText(n.Name)
	switch role {
	case "StaticText":
		if strings.TrimSpace(name) == "" {
			return nil
		}
		node := &snapNode{role: "text", name: name, text: true}
		if parent != nil {
			node.loc, node.locRole = c.locOf(parent), axText(parent.Role)
		}
		return []*snapNode{node}
	case "RootWebArea":
		node := &snapNode{role: "page", name: name, url: axProperty(n, "url"), loc: c.frame.base, locRole: "page"}
		node.children = c.children(n, node)
		return []*snapNode{node}
	case "Iframe":
		node := c.element(n, "iframe", name)
		node.children = c.childFrame(n)
		return []*snapNode{node}
	}
	if hoistedRoles[role] && strings.TrimSpace(name) == "" && !c.passwords[n.BackendDOMNodeID] {
		return c.hoistedChildren(n, role)
	}
	node := c.element(n, strings.ToLower(role), name)
	if !opaqueRoles[role] && !node.password {
		node.children = c.children(n, node)
	}
	return []*snapNode{node}
}

func (c *frameConverter) hoistedChildren(n *accessibility.Node, role string) []*snapNode {
	children := c.children(n, nil)
	if c.b.anchor != nil {
		loc := c.locOf(n)
		if c.b.anchor.key() == loc.key() {
			c.b.mu.Lock()
			c.b.anchoredNode = &snapNode{role: strings.ToLower(role), loc: loc, showRef: true, children: children}
			c.b.mu.Unlock()
		}
	}
	return children
}

// element builds the node of an element, with its states, value, and ref.
func (c *frameConverter) element(n *accessibility.Node, role, name string) *snapNode {
	node := &snapNode{role: role, name: name, interactive: interactiveRoles[role], loc: c.locOf(n), locRole: role}
	switch axProperty(n, "checked") {
	case "true":
		node.states = append(node.states, "checked")
	case "mixed":
		node.states = append(node.states, "checked=mixed")
	}
	if axProperty(n, "disabled") == "true" {
		node.states = append(node.states, "disabled")
	}
	if axProperty(n, "expanded") == "true" {
		node.states = append(node.states, "expanded")
	}
	if level := axProperty(n, "level"); level != "" {
		node.states = append(node.states, "level="+level)
	}
	node.password = c.passwords[n.BackendDOMNodeID]
	if node.password {
		node.states = append(node.states, "password")
	} else if valueRoles[role] {
		node.value = axText(n.Value)
	}
	node.showRef = n.BackendDOMNodeID != 0 && (node.interactive || role == "iframe" || (refContainerRoles[role] && strings.TrimSpace(name) != ""))
	return node
}

// passwordFields checks value and editable controls in parallel. A non-fatal
// description failure withholds the value and any children that could repeat
// it; dialog, connection, and context failures abort the outline.
func (b *outlineBuilder) passwordFields(frame *axFrame) (map[cdp.BackendNodeID]bool, error) {
	fields := make(map[cdp.BackendNodeID]bool)
	var ids []cdp.BackendNodeID
	for _, node := range frame.nodes {
		id := node.BackendDOMNodeID
		if id == 0 || node.Ignored || fields[id] {
			continue
		}
		role := strings.ToLower(axText(node.Role))
		if !valueRoles[role] && axProperty(node, "editable") == "" {
			continue
		}
		fields[id] = true
		ids = append(ids, id)
	}
	masked := make([]bool, len(ids))
	var reads errgroup.Group
	reads.SetLimit(frameReadConcurrency)
	for i, id := range ids {
		reads.Go(func() error {
			desc, err := b.reader.describe(b.ctx, frame.base.SessionID, id)
			if isFatalOutlineError(b.ctx, err) {
				return err
			}
			masked[i] = err != nil || desc == nil || isPasswordAttributes(desc.NodeName, desc.Attributes)
			return nil
		})
	}
	if err := reads.Wait(); err != nil {
		return nil, err
	}
	for i, id := range ids {
		fields[id] = masked[i]
	}
	return fields, nil
}

// childFrames reads all sibling iframes of frame in parallel.
func (b *outlineBuilder) childFrames(frame *axFrame, nesting int) (map[cdp.BackendNodeID]*snapNode, error) {
	if nesting+1 >= maxFrameNesting {
		return nil, nil
	}
	seen := make(map[cdp.BackendNodeID]bool)
	var ids []cdp.BackendNodeID
	for _, node := range frame.nodes {
		id := node.BackendDOMNodeID
		if id == 0 || node.Ignored || axText(node.Role) != "Iframe" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	roots := make([]*snapNode, len(ids))
	var reads errgroup.Group
	reads.SetLimit(frameReadConcurrency)
	for i, id := range ids {
		reads.Go(func() error {
			desc, err := b.reader.describe(b.ctx, frame.base.SessionID, id)
			if isFatalOutlineError(b.ctx, err) {
				return err
			}
			if err != nil || desc == nil || desc.FrameID == "" {
				return nil
			}
			child, err := b.reader.frame(b.ctx, desc.FrameID)
			if isFatalOutlineError(b.ctx, err) {
				return err
			}
			if err != nil {
				return nil
			}
			root, err := b.buildFrame(child, nesting+1)
			if isFatalOutlineError(b.ctx, err) {
				return err
			}
			if err != nil {
				return nil
			}
			roots[i] = root
			return nil
		})
	}
	if err := reads.Wait(); err != nil {
		return nil, err
	}
	out := make(map[cdp.BackendNodeID]*snapNode, len(ids))
	for i, id := range ids {
		if roots[i] != nil {
			out[id] = roots[i]
		}
	}
	return out, nil
}

// childFrame returns the prefetched tree of an iframe element.
func (c *frameConverter) childFrame(n *accessibility.Node) []*snapNode {
	if root := c.iframes[n.BackendDOMNodeID]; root != nil {
		return []*snapNode{root}
	}
	return nil
}

// children converts the children of n, merges adjacent text from the same DOM
// element, and drops a text that repeats the owner's name or a sibling's.
func (c *frameConverter) children(n *accessibility.Node, owner *snapNode) []*snapNode {
	var flat []*snapNode
	for _, id := range n.ChildIDs {
		child := c.byID[id]
		if child == nil {
			continue
		}
		flat = append(flat, c.convert(child, n)...)
	}
	merged := flat[:0]
	for i := 0; i < len(flat); {
		node := flat[i]
		i++
		if node.text && i < len(flat) && flat[i].text && flat[i].loc.key() == node.loc.key() {
			var text strings.Builder
			text.WriteString(node.name)
			for i < len(flat) && flat[i].text && flat[i].loc.key() == node.loc.key() {
				text.WriteString(flat[i].name)
				i++
			}
			combined := *node
			combined.name = text.String()
			node = &combined
		}
		merged = append(merged, node)
	}
	names := map[string]bool{}
	for _, node := range merged {
		if !node.text && node.name != "" {
			names[strings.ToLower(collapseSpace(node.name))] = true
		}
	}
	if owner != nil && owner.role != "page" && owner.name != "" {
		names[strings.ToLower(collapseSpace(owner.name))] = true
	}
	out := merged[:0:0]
	for _, node := range merged {
		if node.text {
			text := strings.ToLower(collapseSpace(node.name))
			if text == "" || names[text] {
				continue
			}
		}
		out = append(out, node)
	}
	return out
}

// axText reads an AX value as text.
func axText(v *accessibility.Value) string {
	if v == nil || len(v.Value) == 0 {
		return ""
	}
	return stripNUL(jsonText(v.Value))
}

func jsonText(raw []byte) string {
	var decoded any
	if cdpjson.Unmarshal(raw, &decoded) != nil {
		return string(raw)
	}
	switch v := decoded.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	case nil:
		return ""
	default:
		return string(raw)
	}
}

func axProperty(n *accessibility.Node, name string) string {
	for _, p := range n.Properties {
		if string(p.Name) == name {
			return axText(p.Value)
		}
	}
	return ""
}

// outlineOptions are the narrowing options of a snapshot.
type outlineOptions struct {
	depth           int
	interactiveOnly bool
	maxChars        int
	refs            *RefTable
}

// renderOutline renders an outline within its budget. A truncated outline
// ends with the omitted subtrees and advice on how to narrow the
// query; hint holds that advice alone.
func renderOutline(root *snapNode, opts outlineOptions) (text string, truncated bool, hint string) {
	if opts.interactiveOnly {
		root = pruneToInteractive(root)
	}
	r := &outlineRenderer{opts: opts}
	r.visit(root, 0)
	r.assignHintRefs()
	return r.finalize()
}

// pruneToInteractive keeps the interactive nodes and the named ancestors
// that give them context.
func pruneToInteractive(root *snapNode) *snapNode {
	pruned := *root
	pruned.children = pruneChildren(root.children)
	return &pruned
}

func pruneChildren(children []*snapNode) []*snapNode {
	var out []*snapNode
	for _, child := range children {
		if child.text {
			continue
		}
		kept := pruneChildren(child.children)
		switch {
		case child.interactive || (len(kept) > 0 && (child.name != "" || child.role == "page" || child.role == "iframe")):
			copied := *child
			copied.children = kept
			out = append(out, &copied)
		default:
			out = append(out, kept...)
		}
	}
	return out
}

type omittedSubtree struct {
	node  *snapNode
	depth int
}

type outlineRenderer struct {
	opts      outlineOptions
	b         strings.Builder
	used      int
	exhausted bool
	omitted   []omittedSubtree
}

func (r *outlineRenderer) visit(n *snapNode, depth int) {
	if !r.exhausted {
		r.assignRef(n)
	}
	line := strings.Repeat("  ", depth) + n.line() + "\n"
	lineRunes := utf8.RuneCountInString(line)
	if r.exhausted || r.used+lineRunes > r.opts.maxChars {
		r.exhausted = true
		r.omitted = append(r.omitted, omittedSubtree{node: n, depth: depth})
		return
	}
	r.b.WriteString(line)
	r.used += lineRunes
	if r.opts.depth > 0 && depth >= r.opts.depth {
		return
	}
	for _, child := range n.children {
		r.visit(child, depth+1)
	}
}

func (r *outlineRenderer) assignRef(n *snapNode) {
	if r.opts.refs != nil && n.showRef {
		n.ref = r.opts.refs.Assign(n.loc)
	}
}

// assignHintRefs assigns refs to the omitted subtrees that the hint will list.
func (r *outlineRenderer) assignHintRefs() {
	if !r.exhausted {
		return
	}
	assigned := 0
	for _, entry := range r.omitted {
		n := entry.node
		if n.ref == "" {
			r.assignRef(n)
		}
		if n.ref == "" {
			continue
		}
		assigned++
		if assigned == hintSubtrees {
			break
		}
	}
}

// finalize counts omitted lines and builds the final text and hint without
// touching the RefTable, so callers may run it outside the session lock.
func (r *outlineRenderer) finalize() (text string, truncated bool, hint string) {
	if !r.exhausted {
		return r.b.String(), false, ""
	}
	omittedLines := 0
	for _, entry := range r.omitted {
		omittedLines += r.count(entry.node, entry.depth)
	}
	hint = r.hint(omittedLines)
	r.b.WriteString("- … " + hint + "\n")
	return r.b.String(), true, hint
}

// count is the number of lines of n's subtree within the depth limit.
func (r *outlineRenderer) count(n *snapNode, depth int) int {
	total := 1
	if r.opts.depth > 0 && depth >= r.opts.depth {
		return total
	}
	for _, child := range n.children {
		total += r.count(child, depth+1)
	}
	return total
}

// hint lists the omitted subtrees and explains how to narrow the query, such as
// `13 more lines omitted, in 7 subtrees such as e3 (button "Save") and e4
// (checkbox "Remember"). Narrow the snapshot with --ref <ref>, --depth, or
// --interactive, or raise --max-chars.`
func (r *outlineRenderer) hint(omittedLines int) string {
	var labeled []string
	for _, entry := range r.omitted {
		n := entry.node
		if n.ref == "" {
			continue
		}
		label := n.role
		if n.name != "" {
			label += " " + quoteName(n.name)
		}
		labeled = append(labeled, n.ref+" ("+label+")")
		if len(labeled) == hintSubtrees {
			break
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d more lines omitted, in %d subtrees", omittedLines, len(r.omitted))
	switch len(labeled) {
	case 0:
	case 1:
		b.WriteString(" such as " + labeled[0])
	default:
		b.WriteString(" such as " + strings.Join(labeled[:len(labeled)-1], ", "))
		if len(labeled) > 2 {
			b.WriteString(",")
		}
		b.WriteString(" and " + labeled[len(labeled)-1])
	}
	b.WriteString(". Narrow the snapshot with --ref <ref>, --depth, or --interactive, or raise --max-chars.")
	return b.String()
}

// findNode returns the outline node for a DOM element.
func findNode(root *snapNode, key refKey) *snapNode {
	if !root.text && root.loc.key() == key {
		return root
	}
	for _, child := range root.children {
		if found := findNode(child, key); found != nil {
			return found
		}
	}
	return nil
}

type matchedElement struct {
	node     *snapNode
	ancestor *snapNode
	ref      string
}

// collectMatchedElements scans the outline without touching the RefTable so
// callers can run the full-tree traversal outside the session lock.
func collectMatchedElements(root *snapNode, text, role string, limit int) ([]matchedElement, bool) {
	query := strings.ToLower(collapseSpace(text))
	var out []matchedElement
	seen := map[refKey]bool{}
	truncated := false
	var walk func(n *snapNode, ancestor *snapNode)
	walk = func(n *snapNode, ancestor *snapNode) {
		if truncated {
			return
		}
		if n != root && matches(n, query, role) && n.loc.BackendNodeID != 0 {
			key := n.loc.key()
			if !seen[key] {
				if len(out) == limit {
					truncated = true
					return
				}
				seen[key] = true
				out = append(out, matchedElement{node: n, ancestor: ancestor})
			}
		}
		next := ancestor
		if n.name != "" && !n.text {
			next = n
		}
		for _, child := range n.children {
			walk(child, next)
		}
	}
	walk(root, nil)
	return out, truncated
}

func assignMatchedElementRefs(found []matchedElement, refs *RefTable) {
	for i := range found {
		n := found[i].node
		ref := refs.Assign(n.loc)
		found[i].ref = ref
		if n.showRef {
			n.ref = ref
		}
	}
}

func buildFoundElements(found []matchedElement) []*leapmuxv1.BrowserFoundElement {
	if len(found) == 0 {
		return nil
	}
	out := make([]*leapmuxv1.BrowserFoundElement, 0, len(found))
	for _, m := range found {
		contextLine := ""
		if m.ancestor != nil {
			contextLine = m.ancestor.line()
		}
		out = append(out, &leapmuxv1.BrowserFoundElement{
			Ref:     m.ref,
			Role:    m.node.locRole,
			Name:    collapseSpace(m.node.name),
			Context: contextLine,
		})
	}
	return out
}

// findElements returns up to limit elements whose name, value, or text
// contains text, case-insensitively, each with the line of its nearest labeled
// ancestor. A text match stands for the element that holds the text. A match
// without a ref gets one.
func findElements(root *snapNode, refs *RefTable, text, role string, limit int) ([]*leapmuxv1.BrowserFoundElement, bool) {
	found, truncated := collectMatchedElements(root, text, role, limit)
	assignMatchedElementRefs(found, refs)
	return buildFoundElements(found), truncated
}

func matches(n *snapNode, query, role string) bool {
	if role != "" && !strings.EqualFold(n.locRole, role) {
		return false
	}
	if strings.Contains(strings.ToLower(collapseSpace(n.name)), query) {
		return true
	}
	return n.value != "" && strings.Contains(strings.ToLower(collapseSpace(n.value)), query)
}

// Snapshot renders the outline of a page, the active page for an empty id.
func (s *Session) Snapshot(ctx context.Context, pageID string, q *leapmuxv1.BrowserSnapshotQuery) (*leapmuxv1.BrowserSnapshotResult, *leapmuxv1.BrowserTargetInfo, error) {
	var target *leapmuxv1.BrowserTargetInfo
	maxChars, err := limitOf(q.GetMaxChars(), defaultSnapshotChars, maxSnapshotChars, "max_chars")
	if err != nil {
		return nil, target, err
	}
	if q.GetDepth() < 0 {
		return nil, target, &ArgumentError{Message: "depth must not be negative"}
	}
	if err := s.EnsureOpen(ctx); err != nil {
		return nil, target, err
	}
	p, err := s.page(pageID)
	if err != nil {
		return nil, target, err
	}
	target = s.targetInfo(p)
	var anchor *NodeRef
	if ref := q.GetRef(); ref != "" {
		node, err := s.refs.Resolve(ref)
		if err != nil {
			return nil, target, err
		}
		if node.PageID != p.id {
			return nil, target, &NotFoundError{Message: fmt.Sprintf("%s is on page %s, not on page %s", strings.TrimPrefix(ref, "@"), node.PageID, p.id)}
		}
		anchor = &node
	}
	opts := outlineOptions{
		depth:           int(q.GetDepth()),
		interactiveOnly: q.GetInteractiveOnly(),
		maxChars:        maxChars,
		refs:            s.refs,
	}
	var prepared *snapNode
	var renderer *outlineRenderer
	freshTarget, err := p.withOutline(ctx, anchor, strings.TrimPrefix(q.GetRef(), "@"), func(root *snapNode) {
		if opts.interactiveOnly {
			prepared = pruneToInteractive(root)
		} else {
			prepared = root
		}
	}, func(*snapNode) {
		renderer = &outlineRenderer{opts: opts}
		renderer.visit(prepared, 0)
		renderer.assignHintRefs()
	})
	if err != nil {
		return nil, target, err
	}
	text, truncated, hint := renderer.finalize()
	return &leapmuxv1.BrowserSnapshotResult{Text: text, Truncated: truncated, Hint: hint}, freshTarget, nil
}

// Find returns the elements of a page whose accessible name or text holds
// the query.
func (s *Session) Find(ctx context.Context, pageID string, q *leapmuxv1.BrowserFindQuery) (*leapmuxv1.BrowserFindResult, *leapmuxv1.BrowserTargetInfo, error) {
	if strings.TrimSpace(q.GetText()) == "" {
		return nil, nil, &ArgumentError{Message: "the text to find is empty"}
	}
	limit, err := limitOf(q.GetLimit(), defaultFindLimit, maxFindLimit, "the find limit")
	if err != nil {
		return nil, nil, err
	}
	if err := s.EnsureOpen(ctx); err != nil {
		return nil, nil, err
	}
	p, err := s.page(pageID)
	if err != nil {
		return nil, nil, err
	}
	target := s.targetInfo(p)
	var found []matchedElement
	var truncated bool
	freshTarget, err := p.withOutline(ctx, nil, "", func(root *snapNode) {
		found, truncated = collectMatchedElements(root, q.GetText(), q.GetRole(), limit)
	}, func(*snapNode) {
		assignMatchedElementRefs(found, s.refs)
	})
	if err != nil {
		return nil, target, err
	}
	return &leapmuxv1.BrowserFindResult{Elements: buildFoundElements(found), Truncated: truncated}, freshTarget, nil
}

// withOutline reads each accessibility tree without publishing refs. It runs
// prepare outside the session lock, compares both browser reads and the frame
// events under the session lock, and then lets publishLocked issue refs.
func (p *Page) withOutline(
	ctx context.Context,
	anchor *NodeRef,
	ref string,
	prepare func(*snapNode),
	publishLocked func(*snapNode),
) (*leapmuxv1.BrowserTargetInfo, error) {
	for range maxOutlineAttempts {
		p.s.mu.Lock()
		recorded, loaderRevision := p.s.refs.PageFrames(p.id)
		p.s.mu.Unlock()
		reader, err := p.newAXReader(ctx)
		if err != nil {
			return nil, err
		}
		builder := &outlineBuilder{ctx: ctx, reader: reader, anchor: anchor}
		root, err := builder.build()
		if err != nil {
			return nil, err
		}
		after, err := p.newAXReader(ctx)
		if err != nil {
			return nil, err
		}
		resolved := root
		if anchor != nil {
			if builder.anchoredNode != nil {
				resolved = builder.anchoredNode
			} else {
				resolved = findNode(root, anchor.key())
			}
			if resolved != nil {
				resolved.showRef = true
			}
		}
		if resolved != nil && prepare != nil {
			prepare(resolved)
		}

		p.s.mu.Lock()
		if p.stopped || p.s.readyPageLocked(p.id) != p {
			p.s.mu.Unlock()
			return nil, &NotFoundError{Message: fmt.Sprintf("browser page %s closed while reading its accessibility tree", p.id)}
		}
		if err := ctx.Err(); err != nil {
			p.s.mu.Unlock()
			return nil, err
		}
		readFrames, failedFrames := reader.frameOutcomes()
		currentFrames, _ := p.s.refs.PageFrames(p.id)
		if !maps.Equal(recorded, currentFrames) || !outlineDocumentsAgree(reader, after, recorded, readFrames, failedFrames) {
			p.s.mu.Unlock()
			continue
		}
		if anchor != nil && resolved == nil {
			p.s.mu.Unlock()
			return nil, &NotFoundError{Message: fmt.Sprintf("%s is no longer in the page's accessibility tree; run `leapmux browser snapshot` again", ref)}
		}
		if !p.s.refs.recordOutlineDocuments(loaderRevision, p.id, after.frames, readFrames) {
			p.s.mu.Unlock()
			continue
		}
		publishLocked(resolved)
		target := &leapmuxv1.BrowserTargetInfo{TabId: p.s.tabID, PageId: p.id, Url: p.url, Title: p.title}
		p.s.mu.Unlock()
		return target, nil
	}
	return nil, &ActionError{Message: "the page kept changing while its accessibility tree was read"}
}

// maxOutlineAttempts limits retries while a page navigates.
const maxOutlineAttempts = 3

func outlineDocumentsAgree(
	before, after *pageAXReader,
	recorded map[cdp.FrameID]cdp.LoaderID,
	readFrames, failedFrames map[cdp.FrameID]bool,
) bool {
	for frameID := range readFrames {
		now := after.frames.byID[frameID]
		earlier := before.frames.byID[frameID]
		if now == nil || now.ref.SessionID != earlier.ref.SessionID || now.ref.LoaderID != earlier.ref.LoaderID {
			return false
		}
		if loader, known := recorded[frameID]; known && loader != now.ref.LoaderID {
			return false
		}
	}
	for frameID := range failedFrames {
		if after.frames.byID[frameID] != nil {
			return false
		}
	}
	return true
}

// pageAXReader reads the frames of a live page: its own session's frames,
// and each out-of-process iframe's through that iframe's session.
type pageAXReader struct {
	p      *Page
	frames *pageFrames
	mu     sync.Mutex
	// read holds the frames whose trees the build read successfully.
	read map[cdp.FrameID]bool
	// failed holds the frames whose AX read failed, so a still-attached frame
	// triggers a retry instead of silently disappearing.
	failed map[cdp.FrameID]bool
}

func (p *Page) newAXReader(ctx context.Context) (*pageAXReader, error) {
	frames, err := p.readFrames(ctx)
	if err != nil {
		return nil, err
	}
	return &pageAXReader{p: p, frames: frames, read: map[cdp.FrameID]bool{}, failed: map[cdp.FrameID]bool{}}, nil
}

func (r *pageAXReader) frameOutcomes() (read, failed map[cdp.FrameID]bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return maps.Clone(r.read), maps.Clone(r.failed)
}

func (r *pageAXReader) mainFrame(ctx context.Context) (*axFrame, error) {
	return r.frame(ctx, r.frames.main)
}

func (r *pageAXReader) frame(ctx context.Context, frameID cdp.FrameID) (*axFrame, error) {
	known, ok := r.frames.byID[frameID]
	if !ok {
		return nil, fmt.Errorf("the page has no frame %s", frameID)
	}
	base := known.ref
	var result accessibility.GetFullAXTreeResult
	if err := r.p.callOn(ctx, base.SessionID, accessibility.CommandGetFullAXTree, &accessibility.GetFullAXTreeParams{FrameID: frameID}, &result); err != nil {
		r.mu.Lock()
		r.failed[frameID] = true
		r.mu.Unlock()
		return nil, fmt.Errorf("read the accessibility tree: %w", err)
	}
	r.mu.Lock()
	r.read[frameID] = true
	r.mu.Unlock()
	return &axFrame{base: base, nodes: result.Nodes}, nil
}

func (r *pageAXReader) describe(ctx context.Context, sessionID string, backend cdp.BackendNodeID) (*cdp.Node, error) {
	var result cdpdom.DescribeNodeResult
	if err := r.p.callOn(ctx, sessionID, cdpdom.CommandDescribeNode, &cdpdom.DescribeNodeParams{BackendNodeID: backend}, &result); err != nil {
		return nil, err
	}
	return result.Node, nil
}
