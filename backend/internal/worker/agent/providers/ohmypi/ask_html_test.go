package ohmypi

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAskHTMLNativeLabelRules(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, markup string
		labels       []string
	}{
		{"one label containing several controls", `<form><fieldset><legend>Targets</legend><label>Shared <input type=checkbox name=target value=a><input type=checkbox name=target value=b></label></fieldset></form>`, []string{"Shared", "Shared (2)"}},
		{"unlabeled control without a value", `<form><input type=checkbox name=enabled></form>`, []string{"enabled"}},
		{"empty aria label does not use title", `<form><input type=checkbox name=enabled value=yes aria-label="" title="Wrong"></form>`, []string{"yes"}},
		{"empty wrapping label uses detached label", `<form><label for=c>Detached</label><label><input id=c type=checkbox name=enabled value=yes></label></form>`, []string{"Detached"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			questions, err := readAskChoiceQuestions(askFormRequest{markup: tt.markup})
			require.NoError(t, err)
			require.Len(t, questions, 1)
			var labels []string
			for _, option := range questions[0].Options {
				labels = append(labels, option.Label)
			}
			assert.Equal(t, tt.labels, labels)
		})
	}
}

func TestAskHTMLChoiceBoundaries(t *testing.T) {
	t.Parallel()
	t.Run("first form excludes other controls", func(t *testing.T) {
		questions, err := readAskChoiceQuestions(askFormRequest{markup: `<input name=before><form><label><input type=checkbox name=inside checked>Inside</label></form><form><input name=after></form>`})
		require.NoError(t, err)
		require.Len(t, questions, 1)
		assert.Equal(t, "inside", questions[0].ID)
		assert.Equal(t, []string{"0"}, questions[0].InitialSelections)
		assert.False(t, questions[0].AllowCustomText)
	})
	t.Run("disabled options keep their native values and defaults", func(t *testing.T) {
		questions, err := readAskChoiceQuestions(askFormRequest{markup: `<form><fieldset><legend>Languages</legend><label><input type=checkbox name=lang value=a checked disabled>Disabled</label><label><input type=checkbox name=lang value=b checked>Enabled</label></fieldset></form>`})
		require.NoError(t, err)
		require.Len(t, questions, 1)
		assert.Equal(t, []string{"0", "1"}, questions[0].InitialSelections)
		require.Len(t, questions[0].Options, 1)
		assert.Equal(t, "1", questions[0].Options[0].Value)
		assert.Equal(t, "Enabled", questions[0].Options[0].Label)
		assert.Equal(t, []string{"a", "b"}, questions[0].nativeValues, "an option's index selects its native value")
		assert.True(t, questions[0].array, "a checkbox group of two options takes an array, the disabled one counted")
	})
	t.Run("single select defaults to first enabled option", func(t *testing.T) {
		questions, err := readAskChoiceQuestions(askFormRequest{markup: `<form><label>Color<select name=color><option disabled>Red</option><option value=b>Blue</option></select></label></form>`})
		require.NoError(t, err)
		require.Len(t, questions, 1)
		assert.Equal(t, "Color", questions[0].Question)
		assert.Equal(t, []string{"1"}, questions[0].InitialSelections)
		assert.False(t, questions[0].AllowCustomText)
		assert.False(t, questions[0].AllowEmpty)
	})
	t.Run("the questions of a form refuse a text field or a card", func(t *testing.T) {
		for _, markup := range []string{
			`<form><input type=checkbox name=c><input name=text></form>`,
			`<form><label>Notes <textarea name=notes></textarea></label></form>`,
			`<form><label>Days <input type=number name=days value=30></label></form>`,
			`<form><input type=checkbox name=c><booldeck><card name=ship><p>Ship?</p></card></booldeck></form>`,
		} {
			_, err := readAskChoiceQuestions(askFormRequest{markup: markup})
			require.ErrorContains(t, err, "more than choices", markup)
			form, err := readAskForm(askFormRequest{markup: markup})
			require.NoError(t, err, "the form itself reads")
			assert.False(t, form.empty())
		}
	})
	t.Run("a table of choices is questions", func(t *testing.T) {
		questions, err := readAskChoiceQuestions(askFormRequest{markup: `<form><table><tr><td><input type=checkbox name=c></td></tr></table></form>`})
		require.NoError(t, err)
		require.Len(t, questions, 1)
		assert.Equal(t, "c", questions[0].ID)
	})
	t.Run("each field states whether omp reads an array", func(t *testing.T) {
		questions, err := readAskChoiceQuestions(askFormRequest{markup: `<form>` +
			`<fieldset><legend>Radio</legend><label><input type=radio name=radio value=r1>R1</label><label><input type=radio name=radio value=r2>R2</label></fieldset>` +
			`<fieldset><legend>Group</legend><label><input type=checkbox name=group value=g1>G1</label><label><input type=checkbox name=group value=g2>G2</label></fieldset>` +
			`<label><input type=checkbox name=lone value=yes>Lone</label>` +
			`<label>Single<select name=single><option value=s1>S1</option><option value=s2>S2</option></select></label>` +
			`<label>Several<select name=several multiple><option value=m1>M1</option><option value=m2>M2</option></select></label>` +
			`<label>One<select name=one multiple><option value=o1>O1</option></select></label>` +
			`</form>`})
		require.NoError(t, err)
		arrays := make(map[string]bool, len(questions))
		values := make(map[string][]string, len(questions))
		for _, question := range questions {
			arrays[question.ID] = question.array
			values[question.ID] = question.nativeValues
		}
		assert.Equal(t, map[string]bool{"radio": false, "group": true, "lone": false, "single": false, "several": true, "one": false}, arrays)
		assert.Equal(t, []string{"m1", "m2"}, values["several"])
		assert.Equal(t, []string{"yes"}, values["lone"])
	})
	t.Run("empty form has no questions", func(t *testing.T) {
		questions, err := readAskChoiceQuestions(askFormRequest{markup: ""})
		require.NoError(t, err)
		assert.Empty(t, questions)
	})
	t.Run("deep form returns an error", func(t *testing.T) {
		_, err := readAskChoiceQuestions(askFormRequest{markup: strings.Repeat("<div>", maxAskFormDepth+1) + `<input type=checkbox name=c>` + strings.Repeat("</div>", maxAskFormDepth+1)})
		require.ErrorContains(t, err, "depth")
	})
}

func TestAskHTMLChoicePresentationAndDisambiguation(t *testing.T) {
	t.Parallel()

	t.Run("plain repeated labels omit redundant displayLabel across suffixes", func(t *testing.T) {
		t.Parallel()
		markup := `<form><fieldset><legend>Pick</legend>` +
			`<label><input type=radio name=choice value=a>Alpha</label>` +
			`<label><input type=radio name=choice value=b>Alpha</label>` +
			`<label><input type=radio name=choice value=c>Alpha</label>` +
			`</fieldset></form>`
		questions, err := readAskChoiceQuestions(askFormRequest{markup: markup})
		require.NoError(t, err)
		require.Len(t, questions, 1)
		require.Len(t, questions[0].Options, 3)
		assert.Equal(t, []askOption{
			{Value: "0", Label: "Alpha"},
			{Value: "1", Label: "Alpha (2)"},
			{Value: "2", Label: "Alpha (3)"},
		}, questions[0].Options)
	})

	t.Run("rich repeated labels propagate disambiguation suffixes to displayLabel", func(t *testing.T) {
		t.Parallel()
		markup := `<form><fieldset><legend>Pick</legend>` +
			`<label><input type=radio name=choice value=a><strong>Alpha</strong> <span>Fast</span></label>` +
			`<label><input type=radio name=choice value=b><strong>Alpha</strong> <span>Fast</span></label>` +
			`<label><input type=radio name=choice value=c><strong>Alpha</strong> <span>Fast</span></label>` +
			`</fieldset></form>`
		questions, err := readAskChoiceQuestions(askFormRequest{markup: markup})
		require.NoError(t, err)
		require.Len(t, questions, 1)
		require.Len(t, questions[0].Options, 3)
		assert.Equal(t, []askOption{
			{Value: "0", Label: "Alpha Fast", DisplayLabel: "Alpha", Description: "Fast"},
			{Value: "1", Label: "Alpha Fast (2)", DisplayLabel: "Alpha (2)", Description: "Fast"},
			{Value: "2", Label: "Alpha Fast (3)", DisplayLabel: "Alpha (3)", Description: "Fast"},
		}, questions[0].Options)
	})

	t.Run("detached label for id extracts structured presentation", func(t *testing.T) {
		t.Parallel()
		markup := `<form><fieldset><legend>Pick</legend>` +
			`<label for=opt1><strong>Detached</strong> <span>Details</span> <pre>x()</pre></label>` +
			`<input id=opt1 type=radio name=choice value=a>` +
			`</fieldset></form>`
		questions, err := readAskChoiceQuestions(askFormRequest{markup: markup})
		require.NoError(t, err)
		require.Len(t, questions, 1)
		require.Len(t, questions[0].Options, 1)
		assert.Equal(t, askOption{
			Value:        "0",
			Label:        "Detached Details x()",
			DisplayLabel: "Detached",
			Description:  "Details",
			Preview:      "```\nx()\n```",
		}, questions[0].Options[0])
	})

	t.Run("control without labelNode has empty presentation metadata", func(t *testing.T) {
		t.Parallel()
		markup := `<form><fieldset><legend>Pick</legend>` +
			`<input type=radio name=choice value=a aria-label="Aria">` +
			`<input type=radio name=choice value=b>` +
			`</fieldset></form>`
		questions, err := readAskChoiceQuestions(askFormRequest{markup: markup})
		require.NoError(t, err)
		require.Len(t, questions, 1)
		require.Len(t, questions[0].Options, 2)
		assert.Equal(t, []askOption{
			{Value: "0", Label: "Aria"},
			{Value: "1", Label: "b"},
		}, questions[0].Options)
	})
}
