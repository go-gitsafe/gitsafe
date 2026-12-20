package msgfile

import (
	"fmt"
	"strings"
	"testing"

	"mvdan.cc/sh/v3/syntax"
)

// shRepeat is prefix, unit repeated to about total bytes, suffix.
func shRepeat(prefix, unit, suffix string, total int) string {
	n := max((total-len(prefix)-len(suffix))/len(unit), 0)
	return prefix + strings.Repeat(unit, n) + suffix
}

// shNest is prefix, open repeated, mid, close repeated, suffix, to about total bytes.
func shNest(prefix, open, mid, cl, suffix string, total int) string {
	n := max((total-len(prefix)-len(suffix)-len(mid))/(len(open)+len(cl)), 0)
	return prefix + strings.Repeat(open, n) + mid + strings.Repeat(cl, n) + suffix
}

// recursionShapes are the texts whose parse recurses one level per repetition,
// by CLASS: grouping openers; openers whose closer the parser ignores (quoted,
// escaped, in a comment, in a parameter default: the round-12 bypasses of a
// lexical depth); operator chains; reserved-word and prefix-keyword chains;
// arithmetic and test chains. Each is generated closed and unclosed at sizes
// from 8 KiB to past the largest the hook's input cap allows.
func recursionShapes() map[string]string {
	type sh struct{ id, pre, open, mid, cl, suf string }
	list := []sh{
		{"while", "eval a;", "while a;do ", "a;", "done;", ""},
		{"if", "eval a;", "if a;then ", "a;", "fi;", ""},
		{"for", "eval a;", "for a in a;do ", "a;", "done;", ""},
		{"elif-chain", "eval a;if a;then a;", "elif a;then a;", "", "", "fi"},
		{"bang", "eval a;", "! ", "a", "", ""},
		{"time", "eval a;", "time ", "a", "", ""},
		{"test-bang", "eval a;[[ ", "! ", "a", "", " ]]"},
		{"test-and", "eval a;[[ ", "a && ", "a", "", " ]]"},
		{"arith-bang", "eval a;echo $((", "!", "1", "", "))"},
		{"arith-tilde", "eval a;echo $((", "~", "1", "", "))"},
		{"arith-ternary", "eval a;echo $((", "1?", "1", ":1", "))"},
		{"arith-assign", "eval a;echo $((", "a=", "1", "", "))"},
		{"arith-power", "eval a;echo $((", "1**", "1", "", "))"},
		{"arith-plus", "eval a;echo $((", "1+", "1", "", "))"},
		{"case", "eval a;", "case a in a) ", "a", ";;esac;", ""},
		{"funcdecl", "eval a;", "a() ", "{ a; }", "", ""},
		{"pipe", "eval a;", "a|", "a", "", ""},
		{"andand", "eval a;", "a&&", "a", "", ""},
		{"semi-amp", "eval a;", "a&", "a", "", ""},
		{"paren", "eval a;", "(", "a", ")", ""},
		{"dollar-paren-arith", "eval a;", "$((", "1", "))", ""},
		{"bracket", "eval a;", "a[", "1", "]", ""},
		{"brace", "eval a;", "{ ", "a", "; }", ""},
		{"paren quoted-closer", "eval a;", "(\")\";", "a", ")", ""},
		{"paren escaped-closer", "eval a;", "(\\);", "a", ")", ""},
		{"paren comment-closer", "eval a;", "( #)\n", "a", "\n)", ""},
		{"brace quoted-closer", "eval a;", "{ \"}\";", "a", ";}", ""},
		{"cmdsubst quoted-closer", "eval a;", "$(: \")\";", "a", ")", ""},
		{"param quoted-closer", "eval a;echo ", "${a:-\"}\"", "a", "}", ""},
		{"param paren-default", "eval a;echo ", "${a:-)}", "a", "}", ""},
		{"test-paren quoted-closer", "eval a;[[ ", "( \")\" && ", "a", " )", " ]]"},
	}
	out := map[string]string{}
	for _, x := range list {
		for _, n := range []int{8 << 10, MaxCommand, MaxCommand + 64, 24 << 10, 150000} {
			if x.cl != "" {
				out[fmt.Sprintf("%s closed %d", x.id, n)] = shNest(x.pre, x.open, x.mid, x.cl, x.suf, n)
			}
			out[fmt.Sprintf("%s open %d", x.id, n)] = shRepeat(x.pre, x.open, x.mid+x.suf, n)
		}
	}
	// the flat text a deep one is hidden behind
	flat := "eval a;" + strings.Repeat("a;", 1000)
	for _, o := range []string{"(", "$((", "a[", "{ "} {
		out["prefixed "+o] = flat + strings.Repeat(o, (MaxCommand-len(flat)-8)/len(o))
		out["prefixed long "+o] = flat + strings.Repeat(o, 60000/len(o))
	}
	return out
}

// callShape is one call to Check: a text and the directory it is checked in.
type callShape struct{ cmd, dir string }

// callShapes are recursionShapes in a short directory, plus the shapes whose
// nested texts are GROWN from a long directory at every level (round 15): the
// directory is a prefix chain (a right-nested tree one level per word) ending in
// the next carrier, so each of up to MaxDepth nested texts is a deep tree. The
// walks must not stack: nested texts are read after the outer walk returns.
func callShapes() map[string]callShape {
	out := map[string]callShape{}
	for name, c := range recursionShapes() {
		out[name] = callShape{c, "/tmp"}
	}
	for _, w := range []string{"time ", "! ", "a&&", "a|"} {
		for _, carrier := range []string{`eval "$PWD"`, `sh -c "$PWD"`, `bash -c "$PWD"`} {
			for _, n := range []int{100, 300, 500, 800, 1000} {
				for _, levels := range []int{1, 4, 8} {
					out[fmt.Sprintf("grown %q chain %d x %d %s", w, n, levels, carrier)] = nestedByDirectory(w, carrier, n, levels)
				}
			}
		}
	}
	// the class the round-14 fable review reported at 16.4 MiB of stack (not
	// reproduced here: 0.8-1.4 MiB): a right-nested reserved-word prefix chain
	// grown from a long directory at each level, the next carrier at its deepest
	// leaf, 6 to 8 nested texts. Named explicitly so the stack assertion runs on it.
	for _, w := range []string{"time ", "! ", "time ! "} {
		for _, n := range []int{400, 600, 800, 1000} {
			for _, levels := range []int{6, 7, 8} {
				out[fmt.Sprintf("fable %q chain %d x %d", w, n, levels)] = nestedByDirectory(w, `eval "$PWD"`, n, levels)
			}
		}
	}
	// the STACKING class (round 16): the reviewers' generators, ported as they ran. A
	// directory of a deep prefix, pipe or operator chain is substituted at the start of
	// each nested text, and the next eval is that text's deepest leaf; if a nested
	// text were read inside the ancestor's walk, the stacks of 4 to 8 levels would
	// add up (16.8 MiB, 66 MiB measured with the nested check inlined).
	for _, c := range []struct{ id, head, unit, tail string }{
		{"bang", "/a;", "! ", ""},
		{"pipe", "/a", "|a", "|"},
		{"andand", "/a", "&&a", "&&"},
		{"oror", "/a", "||a", "||"},
		{"semi-amp", "/a", "&a", "&"},
		{"time", "/a;", "time ", ""},
		{"bangtime", "/a;", "! time ", ""},
	} {
		for _, k := range []int{4, 6, 7, 8} {
			for _, dl := range []int{1900, 2800, 3300, 4000} {
				dir := c.head + strings.Repeat(c.unit, (dl-len(c.head)-len(c.tail))/len(c.unit)) + c.tail
				out[fmt.Sprintf("stack chain %s levels=%d dir=%d", c.id, k, dl)] = callShape{"cd '" + dir + "';eval \"" + stackWord(k, "$PWD") + "\"", "/tmp"}
			}
		}
	}
	for _, st := range []int{1700, 1900, 2000} {
		out[fmt.Sprintf("stack first pipe %d x 7", st)] = callShape{stackFirst(st, 7), "/tmp"}
	}
	for _, lv := range []int{4, 8} {
		out[fmt.Sprintf("stack pipe last %d", lv)] = callShape{stackLast(1900, lv, "$PWD"), "/tmp"}
		out[fmt.Sprintf("stack pipe last x2 %d", lv)] = callShape{stackLast(1000, lv, "$PWD$PWD"), "/tmp"}
		out[fmt.Sprintf("stack time %d", lv)] = callShape{stackTimed(600, lv), "/tmp"}
	}
	return out
}

// stackWord is the body of a double-quoted word that the walk turns into
// "<dir> eval "<stackWord(k-1)>"".
func stackWord(k int, copies string) string {
	if k == 0 {
		return copies
	}
	return copies + ` eval \"` + escDQ(stackWord(k-1, copies)) + `\"`
}

// escDQ escapes s for a double-quoted shell word.
func escDQ(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "`", "\\`").Replace(s)
}

// stackFirst: the eval is the FIRST stage of each nested pipeline (left-deep).
func stackFirst(stages, levels int) string {
	d := strings.Repeat("a|", stages) + "a"
	arg := `"a"`
	for k := 0; k < levels; k++ {
		arg = `"eval ` + escDQ(arg) + `|$PWD|$PWD"`
	}
	return "cd '" + d + "'; eval " + arg
}

// stackLast: the eval is the LAST stage of the pipeline the directory spells.
func stackLast(stages, levels int, pw string) string {
	d := "/;" + strings.Repeat("a|", stages) + "a"
	arg := `"a"`
	for k := 0; k < levels; k++ {
		arg = `"` + pw + `|eval ` + escDQ(arg) + `"`
	}
	return "cd '" + d + "'; eval " + arg
}

// stackTimed: the directory is a run of `time` prefixes, the eval the deepest statement.
func stackTimed(n, levels int) string {
	d := "/;" + strings.Repeat("time ", n)
	arg := `"a"`
	for k := 0; k < levels; k++ {
		arg = `"$PWD eval ` + escDQ(arg) + `"`
	}
	return "cd '" + d + "'; eval " + arg
}

// dq is s as one double-quoted word.
func dq(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", "$", `\$`).Replace(s) + `"`
}

// nestedByDirectory is a text of `levels` nested texts, each a prefix chain of
// about n bytes (a right-nested tree, one level per word) that changes the directory
// to the next level's text and runs it: cd "<next>"; eval "$PWD".
func nestedByDirectory(word, carrier string, n, levels int) callShape {
	chain := strings.Repeat(word, max(n/len(word), 1))
	// the carrier must sit at the DEEPEST leaf of its text: after a prefix chain
	// (time time ... carrier), or first of a left-nested operator chain
	// (carrier && a && a ...), so each level's walk is at full depth when the
	// next text is read.
	step := func(next string) string {
		if strings.HasSuffix(word, " ") {
			return "cd " + dq(next) + "; " + chain + carrier
		}
		op := strings.TrimPrefix(word, "a")
		return "cd " + dq(next) + " && " + carrier + strings.Repeat(" "+op+" a", max(n/len(word), 1))
	}
	text := "a" // the innermost text
	for i := 1; i < levels; i++ {
		text = step(text)
	}
	return callShape{step(text), "/"}
}

// astDepth is the depth of the tree the parser built: what its recursion, and the
// walk's, paid a stack for.
func astDepth(f *syntax.File) int {
	d, deepest := 0, 0
	syntax.Walk(f, func(n syntax.Node) bool {
		if n == nil {
			d--
			return true
		}
		d++
		deepest = max(deepest, d)
		return true
	})
	return deepest
}

// maxTreeDepth is the deepest tree (in nodes, as syntax.Walk counts them) an
// admitted text can build: a node costs at least one byte of text.
const maxTreeDepth = MaxCommand + MaxNest

func parseBoth(t *testing.T, cmd string) (deepest int, parsed int) {
	t.Helper()
	for _, v := range variants {
		f, err := syntax.NewParser(syntax.Variant(v)).Parse(strings.NewReader(cmd), "")
		if err != nil {
			continue
		}
		parsed++
		deepest = max(deepest, astDepth(f))
	}
	return
}

// ⛔ The gate is a PROPERTY of what the parser builds, not of a lexical count: for
// every input the guard ADMITS, the tree the real parser builds is no deeper than
// maxTreeDepth, a stack the bomb test measures. A text the guard admits and the
// tree exceeds fails here.
func TestAdmittedTextBuildsABoundedTree(t *testing.T) {
	admitted := 0
	for name, cmd := range recursionShapes() {
		if f := Check(cmd, "/tmp", "/h"); f.Found() {
			continue // refused: nothing is built
		}
		admitted++
		if d, _ := parseBoth(t, cmd); d > maxTreeDepth {
			t.Errorf("%s (%d bytes) is admitted and builds a tree %d deep, over %d", name, len(cmd), d, maxTreeDepth)
		}
	}
	if admitted == 0 {
		t.Fatal("no shape was admitted: the property tested nothing")
	}
	t.Logf("%d shapes admitted, every tree within %d levels", admitted, maxTreeDepth)
}

// the control: the property is red for the shapes the guard exists to stop. The
// same texts, parsed without the guard, build trees far over the bound; and the
// guard refuses every one by its size or its opener count, never by luck.
func TestTreeBoundControlGoesRedWithoutTheGuard(t *testing.T) {
	for _, c := range []struct{ name, text string }{
		{"pipe chain", shRepeat("eval a;", "a|", "a", 14000+100)},
		{"and-list", shRepeat("eval a;", "a&&", "a", 21000)},
		{"quoted-closer groups", shNest("eval a;", "(\")\";", "a", ")", "", 6000)},
		{"escaped-closer groups", shNest("eval a;", "(\\);", "a", ")", "", 6000)},
		{"comment-closer groups", shNest("eval a;", "( #)\n", "a", "\n)", "", 6000)},
		{"param default groups", shNest("eval a;echo ", "${a:-)}", "a", "}", "", 6000)},
	} {
		d, parsed := parseBoth(t, c.text)
		if parsed == 0 {
			t.Logf("%s: the parser refuses it itself (%d bytes)", c.name, len(c.text))
		} else if d <= maxTreeDepth && len(c.text) > MaxCommand {
			// a shape under the bound without the guard is no control: say so
			t.Logf("%s: %d bytes build only %d levels", c.name, len(c.text), d)
		}
		if len(c.text) > MaxCommand {
			if f := Check(c.text, "/tmp", "/h"); !f.Found() {
				t.Errorf("%s (%d bytes) is admitted", c.name, len(c.text))
			}
		}
	}
	// a weakened guard (no size bound) lets a tree over the bound through: the
	// property would have been red.
	if d, parsed := parseBoth(t, shRepeat("eval a;", "a|", "a", 16000)); parsed == 0 || d <= maxTreeDepth {
		t.Errorf("control: a 16 KB pipe chain builds %d levels (parsed %d), not over %d", d, parsed, maxTreeDepth)
	}
}
