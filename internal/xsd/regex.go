package xsd

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// GoPattern is an XSD pattern facet translated to Go regexp syntax.
type GoPattern struct {
	// Expr is anchored, as XSD patterns always match the whole value.
	Expr string

	// MinRunes and MaxRunes bound the value length when the translation had to
	// drop a repetition bound above Go's limit of 1000. They are -1 otherwise.
	MinRunes, MaxRunes int
}

// goRepeatLimit is the largest repetition count Go's regexp accepts.
const goRepeatLimit = 1000

var bigRepeat = regexp.MustCompile(`^(\[(?:\\.|[^\]\\])*\])\{(\d+),(\d+)\}$`)

// TranslatePattern converts an XSD regular expression to Go syntax.
//
// XSD and RE2 agree on the constructs UCI uses. The differences handled here
// are implicit anchoring, '.' excluding CR as well as LF, and repetition
// counts above 1000. Constructs RE2 lacks (\i, \c, class subtraction,
// \p{Is...} blocks) are rejected.
func TranslatePattern(p string) (GoPattern, error) {
	gp := GoPattern{MinRunes: -1, MaxRunes: -1}

	// A whole pattern of the form [class]{m,n} with n > 1000 becomes
	// [class]{m,} plus an explicit length bound.
	if m := bigRepeat.FindStringSubmatch(p); m != nil {
		lo, _ := strconv.Atoi(m[2])
		hi, _ := strconv.Atoi(m[3])
		if hi > goRepeatLimit && lo <= goRepeatLimit {
			p = m[1] + "{" + m[2] + ",}"
			gp.MinRunes, gp.MaxRunes = lo, hi
		}
	}

	var b strings.Builder
	inClass := false
	for i := 0; i < len(p); i++ {
		c := p[i]
		switch {
		case c == '\\':
			if i+1 >= len(p) {
				return gp, fmt.Errorf("pattern %q: trailing backslash", p)
			}
			n := p[i+1]
			switch n {
			case 'i', 'I', 'c', 'C':
				return gp, fmt.Errorf("pattern %q: \\%c is not supported", p, n)
			case 'p', 'P':
				if strings.HasPrefix(p[i+2:], "{Is") {
					return gp, fmt.Errorf("pattern %q: Unicode block escapes are not supported", p)
				}
			}
			b.WriteByte(c)
			b.WriteByte(n)
			i++
		case inClass && c == '-' && i+1 < len(p) && p[i+1] == '[':
			return gp, fmt.Errorf("pattern %q: character class subtraction is not supported", p)
		case c == '[' && !inClass:
			inClass = true
			b.WriteByte(c)
		case c == ']' && inClass:
			inClass = false
			b.WriteByte(c)
		case c == '.' && !inClass:
			b.WriteString(`[^\n\r]`)
		case c == '^' && !inClass, c == '$' && !inClass:
			// XSD treats these as literals outside classes.
			b.WriteByte('\\')
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}
	gp.Expr = "^(?:" + b.String() + ")$"
	if _, err := regexp.Compile(gp.Expr); err != nil {
		return gp, fmt.Errorf("pattern %q: %v", p, err)
	}
	return gp, nil
}
