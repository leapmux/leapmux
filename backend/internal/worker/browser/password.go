package browser

import (
	"fmt"
	"strings"
)

// passwordFieldJS declares the page-side password-element helpers for embedding
// inside another function body:
//   - isPasswordElement(e): reports whether element e itself is a password field
//   - isPasswordField(node): reports whether node is or lies inside a password field
//   - hasPasswordSubtree(root): reports whether root or any descendant (piercing
//     open shadow roots) is a password field
//   - redactPasswordSubtree(root): strips password values and non-input password
//     text from a cloned DOM subtree and reports whether anything was redacted
//   - selectionIntersectsPassword(root, range): reports whether range intersects
//     a password field or a shadow host containing one
const passwordFieldJS = `const passwordSelector = 'input[type="password" i], [autocomplete]';
function isPasswordElement(e) {
	if (!e || e.nodeType !== 1) return false;
	if (e.tagName.toLowerCase() === 'input' && (e.getAttribute('type') || '').toLowerCase() === 'password') return true;
	const tokens = (e.getAttribute('autocomplete') || '').toLowerCase().split(/[ \t\n\f\r]+/);
	return tokens.includes('current-password') || tokens.includes('new-password');
}
function isPasswordField(node) {
	let x = node;
	if (x && x.nodeType !== 1) x = x.parentElement || (x.getRootNode && x.getRootNode().host) || null;
	for (; x; x = x.parentElement || (x.getRootNode && x.getRootNode().host) || null) {
		if (isPasswordElement(x)) return true;
	}
	return false;
}
function stripPasswordNode(n) {
	if (!n || n.nodeType !== 1) return;
	n.removeAttribute('value');
	if (n.tagName.toLowerCase() !== 'input') {
		n.textContent = '';
	}
}
function forEachPasswordInSubtree(root, visit) {
	if (!root) return false;
	if (root.nodeType === 1 && isPasswordElement(root) && visit(root)) return true;
	if (root.querySelectorAll) {
		for (const el of root.querySelectorAll(passwordSelector)) {
			if (isPasswordElement(el) && visit(el)) return true;
		}
	}
	const walkShadows = (node) => {
		if (node.shadowRoot && forEachPasswordInSubtree(node.shadowRoot, visit)) return true;
		for (let c = node.firstElementChild; c; c = c.nextElementSibling) {
			if (walkShadows(c)) return true;
		}
		return false;
	};
	return walkShadows(root);
}
function hasPasswordSubtree(root) {
	return forEachPasswordInSubtree(root, () => true);
}
function redactPasswordSubtree(root) {
	if (!root || root.nodeType !== 1) return false;
	let redacted = false;
	forEachPasswordInSubtree(root, (el) => {
		stripPasswordNode(el);
		redacted = true;
		return false;
	});
	return redacted;
}
function selectionIntersectsPassword(root, range) {
	if (!root) return false;
	if (root.nodeType === 1 && isPasswordElement(root) && range.intersectsNode(root)) return true;
	if (root.querySelectorAll) {
		for (const el of root.querySelectorAll(passwordSelector)) {
			if (isPasswordElement(el) && range.intersectsNode(el)) return true;
		}
	}
	const walkShadows = (node) => {
		if (node.shadowRoot && range.intersectsNode(node) && hasPasswordSubtree(node.shadowRoot)) return true;
		for (let c = node.firstElementChild; c; c = c.nextElementSibling) {
			if (walkShadows(c)) return true;
		}
		return false;
	};
	return walkShadows(root);
}`

// readSelectionExpr returns a JS expression that reads the document's current
// selection, refusing password selections when allowPassword is false.
func readSelectionExpr(allowPassword bool) string {
	return fmt.Sprintf(`(function(allowPassword) {
	%s
	const sel = getSelection();
	const text = String(sel || '');
	if (!allowPassword && text) {
		if (isPasswordField(document.activeElement)) return {error: 'password'};
		if (sel) {
			if (isPasswordField(sel.anchorNode) || isPasswordField(sel.focusNode)) return {error: 'password'};
			for (let i = 0; i < sel.rangeCount; i++) {
				const r = sel.getRangeAt(i);
				if (isPasswordField(r.commonAncestorContainer)) return {error: 'password'};
				const cac = r.commonAncestorContainer;
				const root = cac && (cac.nodeType === 1 || cac.nodeType === 11)
					? cac
					: cac && (cac.parentElement || (cac.getRootNode && cac.getRootNode()));
				if (selectionIntersectsPassword(root, r)) return {error: 'password'};
			}
		}
	}
	return {value: text, present: true};
})(%t)`, passwordFieldJS, allowPassword)
}

// isPasswordAttributes is the rule for an element by its node name and its
// attributes, as name and value pairs in the order that DOM.describeNode
// lists them.
func isPasswordAttributes(nodeName string, attributes []string) bool {
	for i := 0; i+1 < len(attributes); i += 2 {
		name, value := strings.ToLower(attributes[i]), strings.ToLower(attributes[i+1])
		switch name {
		case "type":
			if strings.EqualFold(nodeName, "INPUT") && value == "password" {
				return true
			}
		case "autocomplete":
			for _, token := range strings.FieldsFunc(value, func(r rune) bool {
				return strings.ContainsRune(" \t\n\f\r", r)
			}) {
				if token == "current-password" || token == "new-password" {
					return true
				}
			}
		}
	}
	return false
}
