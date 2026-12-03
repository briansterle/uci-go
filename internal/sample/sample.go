// Package sample writes schema-valid XML instances of UCI messages.
//
// Samples exercise generated code end to end. A sample is valid against the
// XSD, so a decode, validate and re-encode round trip must reproduce it.
// Different variants pick different choice branches, enum values and derived
// types for polymorphic elements.
package sample

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"math"
	"regexp"
	"regexp/syntax"
	"strconv"
	"strings"

	"github.com/briansterle/uci-go/internal/gen"
	"github.com/briansterle/uci-go/internal/xsd"
)

// Options controls sample generation.
type Options struct {
	// Variant rotates choice branches, enum values, derived types and list
	// lengths, so several variants cover more of a message.
	Variant int

	// MaxElements stops adding optional elements once the sample has this
	// many elements. Required elements are always written. Default 4000.
	MaxElements int
}

type sampler struct {
	set   *gen.Set
	ns    string
	opts  Options
	buf   bytes.Buffer
	stack map[*xsd.Type]int
	count int
}

// maxDepth guards against required recursion, which a valid schema cannot have.
const maxDepth = 80

// Generate returns a sample instance of message m. Polymorphic elements use
// only derived types inside set.
func Generate(m *xsd.Message, set *gen.Set, opts Options) ([]byte, error) {
	if opts.MaxElements == 0 {
		opts.MaxElements = 4000
	}
	s := &sampler{set: set, ns: m.Name.Space, opts: opts, stack: map[*xsd.Type]int{}}
	s.buf.WriteString(xml.Header)
	fmt.Fprintf(&s.buf, "<%s xmlns=%q>", m.Name.Local, s.ns)
	if err := s.body(m.Type, 1); err != nil {
		return nil, fmt.Errorf("%s: %w", m.Name.Local, err)
	}
	fmt.Fprintf(&s.buf, "\n</%s>\n", m.Name.Local)
	return s.buf.Bytes(), nil
}

func (s *sampler) indent(depth int) {
	s.buf.WriteByte('\n')
	s.buf.WriteString(strings.Repeat("  ", depth))
}

func (s *sampler) body(t *xsd.Type, depth int) error {
	if depth > maxDepth {
		return fmt.Errorf("required elements recurse deeper than %d levels at %s", maxDepth, t.Name.Local)
	}
	s.stack[t]++
	defer func() { s.stack[t]-- }()

	if t.Compositor == xsd.CompChoice {
		f := s.pickChoice(t)
		return s.field(f, max(f.Min, 1), depth)
	}
	for _, f := range t.AllFields() {
		if err := s.field(f, s.occurs(f), depth); err != nil {
			return err
		}
	}
	return nil
}

// occurs decides how many times to write a field.
func (s *sampler) occurs(f *xsd.Field) int {
	if f.Min == 0 && (s.count >= s.opts.MaxElements || s.recursive(f.Type)) {
		return 0
	}
	n := max(f.Min, 1)
	if f.IsList() && s.opts.Variant%2 == 1 && (f.Max == xsd.Unbounded || f.Max > n) && s.count < s.opts.MaxElements {
		n++
	}
	return n
}

// recursive reports whether writing t would re-enter a type already being
// written, either directly or through every derived type of a slot.
func (s *sampler) recursive(t *xsd.Type) bool {
	if t == nil || t.Simple {
		return false
	}
	if s.set.IsSlot(t) {
		for _, d := range s.set.Impls(t) {
			if s.stack[d] == 0 {
				return false
			}
		}
		return true
	}
	return s.stack[t] > 0
}

func (s *sampler) pickChoice(t *xsd.Type) *xsd.Field {
	n := len(t.Fields)
	for i := 0; i < n; i++ {
		f := t.Fields[(s.opts.Variant+i)%n]
		if !s.recursive(f.Type) {
			return f
		}
	}
	return t.Fields[s.opts.Variant%n]
}

func (s *sampler) field(f *xsd.Field, n, depth int) error {
	for i := 0; i < n; i++ {
		s.count++
		s.indent(depth)
		switch {
		case f.Type == nil:
			v, err := builtinValue(f.Builtin, s.opts.Variant)
			if err != nil {
				return err
			}
			s.leaf(f.Name, v)
		case f.Type.Simple:
			v, err := simpleValue(f.Type, s.opts.Variant)
			if err != nil {
				return fmt.Errorf("%s: %w", f.Name, err)
			}
			s.leaf(f.Name, v)
		case s.set.IsSlot(f.Type):
			impl := s.pickImpl(f.Type, i)
			if impl == nil {
				return fmt.Errorf("%s: no generated type derives from %s", f.Name, f.Type.Name.Local)
			}
			fmt.Fprintf(&s.buf, `<%s xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:uci=%q xsi:type="uci:%s">`,
				f.Name, s.ns, impl.Name.Local)
			before := s.count
			if err := s.body(impl, depth+1); err != nil {
				return err
			}
			if s.count > before {
				s.indent(depth)
			}
			fmt.Fprintf(&s.buf, "</%s>", f.Name)
		default:
			fmt.Fprintf(&s.buf, "<%s>", f.Name)
			before := s.count
			if err := s.body(f.Type, depth+1); err != nil {
				return err
			}
			if s.count > before {
				s.indent(depth)
			}
			fmt.Fprintf(&s.buf, "</%s>", f.Name)
		}
	}
	return nil
}

func (s *sampler) pickImpl(slot *xsd.Type, i int) *xsd.Type {
	impls := s.set.Impls(slot)
	n := len(impls)
	for j := 0; j < n; j++ {
		d := impls[(s.opts.Variant+i+j)%n]
		if s.stack[d] == 0 {
			return d
		}
	}
	if n == 0 {
		return nil
	}
	return impls[(s.opts.Variant+i)%n]
}

func (s *sampler) leaf(name, value string) {
	fmt.Fprintf(&s.buf, "<%s>", name)
	xml.EscapeText(&s.buf, []byte(value))
	fmt.Fprintf(&s.buf, "</%s>", name)
}

// --- simple values ----------------------------------------------------------

func builtinValue(b string, variant int) (string, error) {
	switch b {
	case "boolean":
		if variant%2 == 1 {
			return "false", nil
		}
		return "true", nil
	case "long", "int", "short", "byte", "unsignedInt", "unsignedShort", "unsignedByte":
		return "1", nil
	case "double":
		return "1.5", nil
	case "float":
		return "1.5", nil
	case "string":
		return "AAA", nil
	case "dateTime":
		return "2026-07-08T12:00:00Z", nil
	case "time":
		return "12:00:00Z", nil
	case "duration":
		return "PT1H30M", nil
	case "hexBinary":
		return "AB", nil
	}
	return "", fmt.Errorf("no sample for xs:%s", b)
}

// chain returns t and its simpleType bases, most derived first.
func chain(t *xsd.Type) []*xsd.Type {
	var out []*xsd.Type
	for x := t; x != nil; x = x.SimpleBase {
		out = append(out, x)
	}
	return out
}

func simpleValue(t *xsd.Type, variant int) (string, error) {
	types := chain(t)
	for _, x := range types {
		if len(x.Enums) > 0 {
			return x.Enums[variant%len(x.Enums)].Value, nil
		}
	}
	switch t.Builtin {
	case "boolean":
		return builtinValue("boolean", variant)
	case "hexBinary":
		n := lengthRange(types)
		return strings.Repeat("AB", n.pick(1)), nil
	case "string", "dateTime", "time", "duration":
		return stringValue(t, types, variant)
	default:
		return numericValue(t.Builtin, types)
	}
}

type lenRange struct{ lo, hi int } // hi < 0: unbounded

func lengthRange(types []*xsd.Type) lenRange {
	r := lenRange{0, -1}
	for _, x := range types {
		fc := x.Facets
		if fc.Length != nil {
			r.lo = max(r.lo, *fc.Length)
			r.hi = minBound(r.hi, *fc.Length)
		}
		if fc.MinLength != nil {
			r.lo = max(r.lo, *fc.MinLength)
		}
		if fc.MaxLength != nil {
			r.hi = minBound(r.hi, *fc.MaxLength)
		}
	}
	return r
}

func minBound(hi, v int) int {
	if hi < 0 || v < hi {
		return v
	}
	return hi
}

func (r lenRange) pick(want int) int {
	n := max(want, r.lo)
	if r.hi >= 0 && n > r.hi {
		n = r.hi
	}
	return n
}

func (r lenRange) ok(n int) bool { return n >= r.lo && (r.hi < 0 || n <= r.hi) }

type compiled struct {
	alts []*regexp.Regexp
	gps  []xsd.GoPattern
}

func stringValue(t *xsd.Type, types []*xsd.Type, variant int) (string, error) {
	lr := lengthRange(types)
	var steps []compiled
	for _, x := range types {
		if len(x.Facets.Patterns) == 0 {
			continue
		}
		var c compiled
		for _, p := range x.Facets.Patterns {
			gp, err := xsd.TranslatePattern(p)
			if err != nil {
				return "", err
			}
			c.alts = append(c.alts, regexp.MustCompile(gp.Expr))
			c.gps = append(c.gps, gp)
		}
		steps = append(steps, c)
	}
	valid := func(v string) bool {
		// Stay clear of whitespace that a replace or collapse facet would alter.
		if t.WhiteSpace() != "preserve" && v != strings.Join(strings.Fields(v), " ") {
			return false
		}
		n := len([]rune(v))
		if !lr.ok(n) {
			return false
		}
		for _, c := range steps {
			matched := false
			for i, re := range c.alts {
				gp := c.gps[i]
				if re.MatchString(v) && (gp.MaxRunes < 0 || (n >= gp.MinRunes && n <= gp.MaxRunes)) {
					matched = true
				}
			}
			if !matched {
				return false
			}
		}
		return true
	}

	var cands []string
	if t.Builtin != "string" {
		def, _ := builtinValue(t.Builtin, variant)
		cands = append(cands, def)
	}
	targets := []int{3, 1, 2, lr.lo, lr.lo + 1, 8, 16, 64}
	if lr.hi >= 0 {
		targets = append(targets, lr.hi)
	}
	for _, c := range steps {
		for _, gp := range c.gps {
			re, err := syntax.Parse(gp.Expr, syntax.Perl)
			if err != nil {
				return "", err
			}
			for k := 0; k < 4; k++ {
				for _, tg := range targets {
					cands = append(cands, render(re, tg, variant+k))
				}
			}
		}
	}
	if len(steps) == 0 {
		cands = append(cands, strings.Repeat("A", lr.pick(3)))
	}
	for _, c := range cands {
		if valid(c) {
			return c, nil
		}
	}
	return "", fmt.Errorf("could not build a value for %s", t.Name.Local)
}

// render builds a string matching re. Repetitions aim for target occurrences
// and alternations take branch alt modulo their count.
func render(re *syntax.Regexp, target, alt int) string {
	var b strings.Builder
	var walk func(r *syntax.Regexp)
	repeat := func(r *syntax.Regexp, lo, hi int) {
		n := max(target, lo)
		if hi >= 0 && n > hi {
			n = hi
		}
		for i := 0; i < n; i++ {
			walk(r.Sub[0])
		}
	}
	walk = func(r *syntax.Regexp) {
		switch r.Op {
		case syntax.OpLiteral:
			b.WriteString(string(r.Rune))
		case syntax.OpCharClass:
			b.WriteRune(niceRune(r.Rune))
		case syntax.OpAnyCharNotNL, syntax.OpAnyChar:
			b.WriteByte('A')
		case syntax.OpCapture:
			walk(r.Sub[0])
		case syntax.OpConcat:
			for _, sub := range r.Sub {
				walk(sub)
			}
		case syntax.OpAlternate:
			walk(r.Sub[alt%len(r.Sub)])
		case syntax.OpStar:
			repeat(r, 0, -1)
		case syntax.OpPlus:
			repeat(r, 1, -1)
		case syntax.OpQuest:
			repeat(r, 0, 1)
		case syntax.OpRepeat:
			repeat(r, r.Min, r.Max)
		}
	}
	walk(re)
	return b.String()
}

// niceRune picks a readable rune from a class given as [lo, hi] pairs.
func niceRune(ranges []rune) rune {
	for _, want := range "AaB1" {
		for i := 0; i+1 < len(ranges); i += 2 {
			if want >= ranges[i] && want <= ranges[i+1] {
				return want
			}
		}
	}
	return ranges[0]
}

type numRange struct {
	lo, hi         float64
	loExcl, hiExcl bool
}

func numericValue(builtin string, types []*xsd.Type) (string, error) {
	r := numRange{lo: math.Inf(-1), hi: math.Inf(1)}
	tighten := func(v *string, isLo, excl bool) {
		if v == nil {
			return
		}
		f, _ := strconv.ParseFloat(*v, 64)
		if isLo && (f > r.lo || (f == r.lo && excl)) {
			r.lo, r.loExcl = f, excl
		}
		if !isLo && (f < r.hi || (f == r.hi && excl)) {
			r.hi, r.hiExcl = f, excl
		}
	}
	for _, x := range types {
		tighten(x.Facets.MinInclusive, true, false)
		tighten(x.Facets.MinExclusive, true, true)
		tighten(x.Facets.MaxInclusive, false, false)
		tighten(x.Facets.MaxExclusive, false, true)
	}

	integer := builtin != "double" && builtin != "float"
	step := 1.0
	v := 1.5
	if integer {
		v = 1
	}
	if r.lo > math.Inf(-1) && (v < r.lo || (v == r.lo && r.loExcl)) {
		v = r.lo
		if r.loExcl {
			v += step
		}
	}
	if r.hi < math.Inf(1) && (v > r.hi || (v == r.hi && r.hiExcl)) {
		v = r.hi
		if r.hiExcl {
			v -= step
		}
		if v < r.lo || (v == r.lo && r.loExcl) {
			v = (r.lo + r.hi) / 2
		}
	}
	if integer {
		return strconv.FormatInt(int64(math.Ceil(v)), 10), nil
	}
	if builtin == "float" {
		return strconv.FormatFloat(float64(float32(v)), 'g', -1, 32), nil
	}
	return strconv.FormatFloat(v, 'g', -1, 64), nil
}
