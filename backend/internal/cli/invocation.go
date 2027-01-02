package cli

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// ArgSpec is one positional argument that a Use line declares.
type ArgSpec struct {
	Name      string `json:"name"`
	Required  bool   `json:"required"`
	Variadic  bool   `json:"variadic"`
	AfterDash bool   `json:"after_dash,omitempty"`
	// Help is one sentence about the values that the argument accepts, from
	// Leaf.Args or DescribeArgs. ParseArgSpecs leaves it empty.
	Help string `json:"help,omitempty"`
}

// Usage formats the argument as it appears in a usage line and help tables:
// <name> when required, [name] when optional, with a trailing ... when variadic.
func (s ArgSpec) Usage() string {
	out := "[" + s.Name + "]"
	if s.Required {
		out = "<" + s.Name + ">"
	}
	if s.Variadic {
		out += "..."
	}
	return out
}

// ParseArgSpecs reads the positional arguments that a Use line declares.
// Arguments declared after "--" have AfterDash set to true.
func ParseArgSpecs(use string) []ArgSpec {
	pre, post, _ := SplitArgSpecs(use)
	if len(post) == 0 {
		return pre
	}
	out := make([]ArgSpec, 0, len(pre)+len(post))
	out = append(out, pre...)
	out = append(out, post...)
	return out
}

func parseArgSpecFields(fields []string, afterDash bool) []ArgSpec {
	var out []ArgSpec
	for _, f := range fields {
		// Cobra appends [flags] after the child arguments unless Use places it
		// explicitly before the delimiter. It is never a positional argument.
		if f == "[flags]" {
			continue
		}
		spec := ArgSpec{AfterDash: afterDash}
		// The repetition mark stands outside the brackets ("<agent>...") or
		// inside them ("[text...]"); both forms are common.
		if strings.HasSuffix(f, "...") {
			spec.Variadic = true
			f = strings.TrimSuffix(f, "...")
		}
		switch {
		case strings.HasPrefix(f, "<") && strings.HasSuffix(f, ">"):
			spec.Required = true
			spec.Name = f[1 : len(f)-1]
		case strings.HasPrefix(f, "[") && strings.HasSuffix(f, "]"):
			spec.Name = f[1 : len(f)-1]
		default:
			continue
		}
		if name, ok := strings.CutSuffix(spec.Name, "..."); ok {
			spec.Variadic = true
			spec.Name = name
		}
		out = append(out, spec)
	}
	return out
}

// SplitArgSpecs partitions the positional arguments declared by use into the
// ones before "--" and the ones after it. Each post-dash ArgSpec has AfterDash
// set to true. When use does not declare "--", hasDash is false, pre equals
// ParseArgSpecs(use), and post is nil.
func SplitArgSpecs(use string) (pre, post []ArgSpec, hasDash bool) {
	fields := strings.Fields(use)
	if len(fields) < 2 {
		return nil, nil, false
	}
	dash := slices.Index(fields[1:], "--")
	if dash < 0 {
		return parseArgSpecFields(fields[1:], false), nil, false
	}
	return parseArgSpecFields(fields[1:1+dash], false), parseArgSpecFields(fields[2+dash:], true), true
}

// specAt returns the declaration of the positional argument at index i.
func specAt(specs []ArgSpec, i int) (ArgSpec, bool) {
	if i < len(specs) {
		return specs[i], true
	}
	if len(specs) > 0 && specs[len(specs)-1].Variadic {
		return specs[len(specs)-1], true
	}
	return ArgSpec{}, false
}

func specArity(specs []ArgSpec) (minArgs, maxArgs int) {
	maxArgs = len(specs)
	for _, s := range specs {
		if s.Required {
			minArgs++
		}
		if s.Variadic {
			maxArgs = -1
		}
	}
	return minArgs, maxArgs
}

func validateSpecGroup(cmd *cobra.Command, specs []ArgSpec, minArgs, maxArgs int, args []string) error {
	if len(args) < minArgs {
		return Usagef("missing argument <%s>", specs[len(args)].Name).
			WithHint(`run "%s --help" for usage`, cmd.CommandPath())
	}
	if maxArgs >= 0 && len(args) > maxArgs {
		e := Usagef("unexpected argument %q", args[maxArgs])
		if hasPrivateInput(cmd) {
			e = Usagef("too many arguments: %s takes at most %d, and this command line has %d", cmd.CommandPath(), maxArgs, len(args)).
				WithHint("put quotes around an argument that contains spaces")
		}
		return e.WithHint(`run "%s --help" for usage`, cmd.CommandPath())
	}
	return nil
}

// argsValidator checks the count of positional arguments against pre and post.
// When hasDash is true, arguments before "--" validate against pre and
// arguments after "--" validate against post.
func argsValidator(pre, post []ArgSpec, hasDash bool) cobra.PositionalArgs {
	preMin, preMax := specArity(pre)
	if !hasDash {
		return func(cmd *cobra.Command, args []string) error {
			return validateSpecGroup(cmd, pre, preMin, preMax, args)
		}
	}
	postMin, postMax := specArity(post)
	return func(cmd *cobra.Command, args []string) error {
		dash := ArgsLenAtDash(cmd)
		if dash < 0 {
			if err := validateSpecGroup(cmd, pre, preMin, preMax, args); err != nil {
				return err
			}
			if postMin > 0 {
				return Usagef("missing -- and <%s>", post[0].Name).
					WithHint(`run "%s --help" for usage`, cmd.CommandPath())
			}
			return nil
		}
		split := min(dash, len(args))
		if err := validateSpecGroup(cmd, pre, preMin, preMax, args[:split]); err != nil {
			return err
		}
		return validateSpecGroup(cmd, post, postMin, postMax, args[split:])
	}
}

// Invocation is what a leaf's Run receives.
type Invocation struct {
	Context   context.Context
	Command   *cobra.Command
	Args      []string
	Printer   *Printer
	Stdin     io.Reader
	specs     []ArgSpec
	preSpecs  []ArgSpec
	postSpecs []ArgSpec
	hasDash   bool
}

func (inv *Invocation) segmentArgs(afterDash bool) []string {
	if !inv.hasDash {
		return inv.Args
	}
	dash := ArgsLenAtDash(inv.Command)
	if dash < 0 {
		if afterDash {
			return nil
		}
		return inv.Args
	}
	split := min(dash, len(inv.Args))
	if afterDash {
		return inv.Args[split:]
	}
	return inv.Args[:split]
}

func (inv *Invocation) lookupSpec(name string) (spec ArgSpec, idx int, seg []string, ok bool) {
	if !inv.hasDash {
		for i, s := range inv.specs {
			if s.Name == name {
				return s, i, inv.Args, true
			}
		}
		return ArgSpec{}, 0, nil, false
	}
	for i, s := range inv.preSpecs {
		if s.Name == name {
			return s, i, inv.segmentArgs(false), true
		}
	}
	for i, s := range inv.postSpecs {
		if s.Name == name {
			return s, i, inv.segmentArgs(true), true
		}
	}
	return ArgSpec{}, 0, nil, false
}

// Arg returns the positional argument that the Use line declares as name,
// or "" when the command line omitted it. For a variadic argument it
// returns the first value; use Variadic for all of them.
func (inv *Invocation) Arg(name string) string {
	_, i, seg, ok := inv.lookupSpec(name)
	if !ok {
		panic(fmt.Sprintf("cli: %s declares no argument %q", inv.Command.CommandPath(), name))
	}
	if i < len(seg) {
		return seg[i]
	}
	return ""
}

// HasArg reports whether the command line supplied the positional argument
// name.
func (inv *Invocation) HasArg(name string) bool {
	_, i, seg, ok := inv.lookupSpec(name)
	if !ok {
		panic(fmt.Sprintf("cli: %s declares no argument %q", inv.Command.CommandPath(), name))
	}
	return i < len(seg)
}

// Variadic returns every value of the variadic argument name.
func (inv *Invocation) Variadic(name string) []string {
	spec, i, seg, ok := inv.lookupSpec(name)
	if !ok {
		panic(fmt.Sprintf("cli: %s declares no argument %q", inv.Command.CommandPath(), name))
	}
	if !spec.Variadic {
		panic(fmt.Sprintf("cli: argument %q of %s is not variadic", name, inv.Command.CommandPath()))
	}
	if i < len(seg) {
		return seg[i:]
	}
	return nil
}

// Changed reports whether the command line set the flag name.
func (inv *Invocation) Changed(name string) bool {
	f := inv.Command.Flags().Lookup(name)
	return f != nil && f.Changed
}

// StringArray returns each value of the repeated flag name, exactly as the
// command line gave it, or an empty list when it gave none. The flag must be
// a StringArray flag.
//
// pflag's GetStringArray is impossible here: it reads the values back from
// their CSV form, which states one empty value as "[]", so `--x ""` would
// come back as no value at all, and a script whose variable is unset would
// run as if it had omitted the flag instead of failing.
func (inv *Invocation) StringArray(name string) []string {
	flag := inv.Command.Flags().Lookup(name)
	if flag == nil {
		panic(fmt.Sprintf("cli: %s declares no flag %q", inv.Command.CommandPath(), name))
	}
	values, ok := flag.Value.(pflag.SliceValue)
	if !ok {
		panic(fmt.Sprintf("cli: flag %q of %s is not a list", name, inv.Command.CommandPath()))
	}
	return append([]string{}, values.GetSlice()...)
}

// durationValuer is implemented by custom duration flags (such as
// internal/config.DurationFlag) whose String() emits units that stdlib
// time.ParseDuration does not accept (e.g. "7d").
type durationValuer interface {
	Get() time.Duration
}

// Duration returns the parsed duration value of flag name. It reads custom
// duration flags via Get() directly before falling back to pflag's GetDuration,
// avoiding pflag's stdlib time.ParseDuration re-parse on extended units like "d".
func (inv *Invocation) Duration(name string) time.Duration {
	flag := inv.Command.Flags().Lookup(name)
	if flag == nil {
		panic(fmt.Sprintf("cli: %s declares no flag %q", inv.Command.CommandPath(), name))
	}
	if dv, ok := flag.Value.(durationValuer); ok {
		return dv.Get()
	}
	d, err := inv.Command.Flags().GetDuration(name)
	if err != nil {
		panic(fmt.Sprintf("cli: flag %q of %s is not a duration: %v", name, inv.Command.CommandPath(), err))
	}
	return d
}
