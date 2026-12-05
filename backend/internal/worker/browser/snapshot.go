package browser

import (
	"context"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/chromedp/cdproto/accessibility"
	"github.com/chromedp/cdproto/cdp"
	cdpjson "github.com/chromedp/cdproto/cdp/jsonv2"
	cdpdom "github.com/chromedp/cdproto/dom"
	"golang.org/x/sync/errgroup"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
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
	runes := []rune(s)
	return string(runes[:limit]) + "…"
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
	anchoredNode *snapNode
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
	passwords := b.passwordFields(frame)
	c := &frameConverter{b: b, frame: frame, byID: byID, nesting: nesting, passwords: passwords}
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
	if hoistedRoles[role] && strings.TrimSpace(name) == "" {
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
			c.b.anchoredNode = &snapNode{role: strings.ToLower(role), loc: loc, showRef: true, children: children}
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
	if valueRoles[role] {
		node.password = c.passwords[n.BackendDOMNodeID]
		if node.password {
			node.states = append(node.states, "password")
		} else {
			node.value = axText(n.Value)
		}
	}
	node.showRef = n.BackendDOMNodeID != 0 && (node.interactive || role == "iframe" || (refContainerRoles[role] && strings.TrimSpace(name) != ""))
	return node
}

// passwordFields checks value controls in parallel. A failed description
// withholds the value and any children that could repeat it.
func (b *outlineBuilder) passwordFields(frame *axFrame) map[cdp.BackendNodeID]bool {
	fields := make(map[cdp.BackendNodeID]bool)
	var ids []cdp.BackendNodeID
	for _, node := range frame.nodes {
		id := node.BackendDOMNodeID
		if id == 0 || node.Ignored || !valueRoles[strings.ToLower(axText(node.Role))] || fields[id] {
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
			masked[i] = err != nil || desc == nil || isPasswordAttributes(desc.NodeName, desc.Attributes)
			return nil
		})
	}
	// The description errors are represented by masked.
	_ = reads.Wait()
	for i, id := range ids {
		fields[id] = masked[i]
	}
	return fields
}

// childFrame reads the frame of an iframe element and converts its tree.
func (c *frameConverter) childFrame(n *accessibility.Node) []*snapNode {
	if c.nesting+1 >= maxFrameNesting || n.BackendDOMNodeID == 0 {
		return nil
	}
	desc, err := c.b.reader.describe(c.b.ctx, c.frame.base.SessionID, n.BackendDOMNodeID)
	if err != nil || desc == nil || desc.FrameID == "" {
		return nil
	}
	frame, err := c.b.reader.frame(c.b.ctx, desc.FrameID)
	if err != nil {
		return nil
	}
	root, err := c.b.buildFrame(frame, c.nesting+1)
	if err != nil {
		return nil
	}
	return []*snapNode{root}
}

// children converts the children of n, merges adjacent text, and drops a
// text that repeats the owner's name or a sibling's.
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
		if node.text && i < len(flat) && flat[i].text {
			var text strings.Builder
			text.WriteString(node.name)
			for i < len(flat) && flat[i].text {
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
	return jsonText(v.Value)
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
	if !r.exhausted {
		return r.b.String(), false, ""
	}
	hint = r.hint()
	r.b.WriteString("- … " + hint + "\n")
	return r.b.String(), true, hint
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

type outlineRenderer struct {
	opts         outlineOptions
	b            strings.Builder
	used         int
	exhausted    bool
	omitted      []*snapNode
	omittedLines int
}

func (r *outlineRenderer) visit(n *snapNode, depth int) {
	if !r.exhausted {
		r.assignRef(n)
	}
	line := strings.Repeat("  ", depth) + n.line() + "\n"
	if r.exhausted || r.used+len(line) > r.opts.maxChars {
		r.exhausted = true
		r.omitted = append(r.omitted, n)
		r.omittedLines += r.count(n, depth)
		return
	}
	r.b.WriteString(line)
	r.used += len(line)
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
func (r *outlineRenderer) hint() string {
	var named []string
	for _, n := range r.omitted {
		if n.ref == "" {
			r.assignRef(n)
		}
		if n.ref == "" {
			continue
		}
		label := n.role
		if n.name != "" {
			label += " " + quoteName(n.name)
		}
		named = append(named, n.ref+" ("+label+")")
		if len(named) == hintSubtrees {
			break
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d more lines omitted, in %d subtrees", r.omittedLines, len(r.omitted))
	switch len(named) {
	case 0:
	case 1:
		b.WriteString(" such as " + named[0])
	default:
		b.WriteString(" such as " + strings.Join(named[:len(named)-1], ", "))
		if len(named) > 2 {
			b.WriteString(",")
		}
		b.WriteString(" and " + named[len(named)-1])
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

// findElements returns up to limit elements whose name, value, or text
// contains text, case-insensitively, each with the line of its nearest named
// ancestor. A text match stands for the element that holds the text. A match
// without a ref gets one.
func findElements(root *snapNode, refs *RefTable, text, role string, limit int) ([]*leapmuxv1.BrowserFoundElement, bool) {
	query := strings.ToLower(collapseSpace(text))
	var out []*leapmuxv1.BrowserFoundElement
	seen := map[refKey]bool{}
	truncated := false
	var walk func(n *snapNode, context string)
	walk = func(n *snapNode, context string) {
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
				ref := refs.Assign(n.loc)
				if n.showRef {
					n.ref = ref
				}
				out = append(out, &leapmuxv1.BrowserFoundElement{Ref: ref, Role: n.locRole, Name: collapseSpace(n.name), Context: context})
			}
		}
		next := context
		if n.name != "" && !n.text {
			next = n.line()
		}
		for _, child := range n.children {
			walk(child, next)
		}
	}
	walk(root, "")
	return out, truncated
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
	var result *leapmuxv1.BrowserSnapshotResult
	err = p.withOutline(ctx, anchor, strings.TrimPrefix(q.GetRef(), "@"), func(root *snapNode) {
		text, truncated, hint := renderOutline(root, outlineOptions{
			depth: int(q.GetDepth()), interactiveOnly: q.GetInteractiveOnly(), maxChars: maxChars, refs: s.refs,
		})
		result = &leapmuxv1.BrowserSnapshotResult{Text: text, Truncated: truncated, Hint: hint}
	})
	return result, target, err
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
	p, err := s.page(pageID)
	if err != nil {
		return nil, nil, err
	}
	target := s.targetInfo(p)
	var result *leapmuxv1.BrowserFindResult
	err = p.withOutline(ctx, nil, "", func(root *snapNode) {
		elements, truncated := findElements(root, s.refs, q.GetText(), q.GetRole(), limit)
		result = &leapmuxv1.BrowserFindResult{Elements: elements, Truncated: truncated}
	})
	return result, target, err
}

// withOutline reads each accessibility tree without publishing refs. It
// compares both browser reads and the frame events before it lets the
// callback issue refs under the page ownership lock.
func (p *Page) withOutline(ctx context.Context, anchor *NodeRef, ref string, publish func(*snapNode)) error {
	for range maxOutlineAttempts {
		p.s.mu.Lock()
		recorded := maps.Clone(p.frames)
		loaderRevision := p.s.refs.documentRevision()
		p.s.mu.Unlock()
		reader, err := p.newAXReader(ctx)
		if err != nil {
			return err
		}
		builder := &outlineBuilder{ctx: ctx, reader: reader, anchor: anchor}
		root, err := builder.build()
		if err != nil {
			return err
		}
		after, err := p.newAXReader(ctx)
		if err != nil {
			return err
		}

		p.s.mu.Lock()
		if p.stopped || p.s.pages[p.id] != p {
			p.s.mu.Unlock()
			return &NotFoundError{Message: fmt.Sprintf("browser page %s closed while reading its accessibility tree", p.id)}
		}
		if err := ctx.Err(); err != nil {
			p.s.mu.Unlock()
			return err
		}
		if !maps.Equal(recorded, p.frames) || !outlineDocumentsAgree(reader, after, recorded) {
			p.s.mu.Unlock()
			continue
		}
		if anchor != nil {
			if builder.anchoredNode != nil {
				root = builder.anchoredNode
			} else {
				root = findNode(root, anchor.key())
			}
			if root == nil {
				p.s.mu.Unlock()
				return &NotFoundError{Message: fmt.Sprintf("%s is no longer in the page's accessibility tree; run `leapmux browser snapshot` again", ref)}
			}
			root.showRef = true
		}
		if !p.s.refs.recordOutlineDocuments(loaderRevision, p.id, after.frames, reader.read) {
			p.s.mu.Unlock()
			continue
		}
		publish(root)
		p.s.mu.Unlock()
		return nil
	}
	return &ActionError{Message: "the page kept changing while its accessibility tree was read"}
}

// maxOutlineAttempts limits retries while a page navigates.
const maxOutlineAttempts = 3

func outlineDocumentsAgree(before, after *pageAXReader, recorded map[cdp.FrameID]cdp.LoaderID) bool {
	for frameID := range before.read {
		now := after.frames.byID[frameID]
		earlier := before.frames.byID[frameID]
		if now == nil || now.ref.SessionID != earlier.ref.SessionID || now.ref.LoaderID != earlier.ref.LoaderID {
			return false
		}
		if loader, known := recorded[frameID]; known && loader != now.ref.LoaderID {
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
	// read holds the frames whose trees the build read.
	read map[cdp.FrameID]bool
}

func (p *Page) newAXReader(ctx context.Context) (*pageAXReader, error) {
	frames, err := p.readFrames(ctx)
	if err != nil {
		return nil, err
	}
	return &pageAXReader{p: p, frames: frames, read: map[cdp.FrameID]bool{}}, nil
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
	r.read[frameID] = true
	var result accessibility.GetFullAXTreeResult
	if err := r.p.callOn(ctx, base.SessionID, accessibility.CommandGetFullAXTree, &accessibility.GetFullAXTreeParams{FrameID: frameID}, &result); err != nil {
		return nil, fmt.Errorf("read the accessibility tree: %w", err)
	}
	return &axFrame{base: base, nodes: result.Nodes}, nil
}

func (r *pageAXReader) describe(ctx context.Context, sessionID string, backend cdp.BackendNodeID) (*cdp.Node, error) {
	var result cdpdom.DescribeNodeResult
	if err := r.p.callOn(ctx, sessionID, cdpdom.CommandDescribeNode, &cdpdom.DescribeNodeParams{BackendNodeID: backend}, &result); err != nil {
		return nil, err
	}
	return result.Node, nil
}
