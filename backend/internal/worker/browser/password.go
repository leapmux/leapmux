package browser

import "strings"

// passwordFieldJS declares isPasswordField(e), the page's spelling of the
// rule. It is a function declaration, for the body of another function.
const passwordFieldJS = `function isPasswordField(e) {
	if (!e || e.nodeType !== 1) return false;
	if (e.tagName.toLowerCase() === 'input' && (e.getAttribute('type') || '').toLowerCase() === 'password') return true;
	const tokens = (e.getAttribute('autocomplete') || '').toLowerCase().split(/[ \t\n\f\r]+/);
	return tokens.includes('current-password') || tokens.includes('new-password');
}`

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
