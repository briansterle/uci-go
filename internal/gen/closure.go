package gen

import (
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/briansterle/uci-go/internal/xsd"
)

// messageBase is the abstract base of every message type. Fields typed with
// it expand only to the messages being generated, not to all 700+ messages.
const messageBase = "MessageType"

// Set is the closure of types needed by a list of messages.
type Set struct {
	Messages []*xsd.Message
	Types    []*xsd.Type // sorted by name

	// Slots are abstract types used as element types. Their values travel
	// with xsi:type and decode polymorphically.
	Slots []*xsd.Type

	// Pruned lists the excluded types that fields refer to. Those fields
	// hold RawXML instead of a generated type.
	Pruned []*xsd.Type

	in   map[*xsd.Type]bool
	slot map[*xsd.Type]bool
	raw  map[*xsd.Field]bool
}

// IsRaw reports whether field f was pruned and holds RawXML.
func (s *Set) IsRaw(f *xsd.Field) bool { return s.raw[f] }

// Has reports whether t is in the set.
func (s *Set) Has(t *xsd.Type) bool { return s.in[t] }

// IsSlot reports whether t is an abstract type used as an element type.
func (s *Set) IsSlot(t *xsd.Type) bool { return s.slot[t] }

// Impls returns the concrete types in the set that can fill slot t.
func (s *Set) Impls(t *xsd.Type) []*xsd.Type {
	var out []*xsd.Type
	for _, d := range t.Descendants() {
		if !d.Abstract && s.in[d] {
			out = append(out, d)
		}
	}
	return out
}

// ResolveMessages looks up message names. With pairs, it adds the partner of
// each two-message primitive pattern (XCommand and XCommandStatus, XRequest
// and XRequestStatus, XDataRequest and XDataRequestStatus).
func ResolveMessages(s *xsd.Schema, names []string, pairs bool) ([]*xsd.Message, error) {
	seen := map[string]bool{}
	var out []*xsd.Message
	var missing []string
	add := func(n string) {
		if seen[n] {
			return
		}
		m := s.Message(n)
		if m == nil {
			missing = append(missing, n)
			return
		}
		seen[n] = true
		out = append(out, m)
	}
	for _, n := range names {
		add(n)
	}
	if pairs {
		for _, m := range append([]*xsd.Message(nil), out...) {
			if p := partner(s, m); p != "" {
				add(p)
			}
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("unknown message(s): %s", strings.Join(missing, ", "))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name.Local < out[j].Name.Local })
	return out, nil
}

func partner(s *xsd.Schema, m *xsd.Message) string {
	switch m.Primitive {
	case "Command-2", "ActionRequest-2", "DataRequest-2":
	default:
		return ""
	}
	n := m.Name.Local
	if base, ok := strings.CutSuffix(n, "Status"); ok && s.Message(base) != nil {
		return base
	}
	if s.Message(n+"Status") != nil {
		return n + "Status"
	}
	return ""
}

// Closure computes every type the messages need. When an abstract type is
// used as an element type, all of its concrete descendants join the set,
// because any of them may arrive on the wire.
func Closure(msgs []*xsd.Message) *Set {
	s, _ := ClosureExcluding(msgs, nil)
	return s
}

// ClosureExcluding is Closure with pruning. A field whose complex type
// matches one of the glob patterns holds RawXML, and the closure does not
// descend into it. Only optional fields and choice branches can be pruned,
// and every pattern must match at least one field.
func ClosureExcluding(msgs []*xsd.Message, patterns []string) (*Set, error) {
	for _, p := range patterns {
		if _, err := path.Match(p, ""); err != nil {
			return nil, fmt.Errorf("bad exclude pattern %q: %w", p, err)
		}
	}
	matched := map[string]bool{}
	excluded := func(t *xsd.Type) bool {
		if t.Simple {
			return false
		}
		hit := false
		for _, p := range patterns {
			if ok, _ := path.Match(p, t.Name.Local); ok {
				matched[p] = true
				hit = true
			}
		}
		return hit
	}

	s := &Set{Messages: msgs, in: map[*xsd.Type]bool{}, slot: map[*xsd.Type]bool{}, raw: map[*xsd.Field]bool{}}
	pruned := map[*xsd.Type]bool{}
	var required []string
	var visit func(t *xsd.Type)
	visit = func(t *xsd.Type) {
		if t == nil || s.in[t] {
			return
		}
		s.in[t] = true
		visit(t.Base)
		visit(t.SimpleBase)
		for _, f := range t.Fields {
			ft := f.Type
			if ft == nil {
				continue
			}
			if excluded(ft) {
				if f.Min > 0 && t.Compositor != xsd.CompChoice {
					required = append(required, fmt.Sprintf("%s.%s (%s)", t.Name.Local, f.Name, ft.Name.Local))
					continue
				}
				s.raw[f] = true
				pruned[ft] = true
				continue
			}
			visit(ft)
			if ft.Abstract && !ft.Simple && !s.slot[ft] {
				s.slot[ft] = true
				if ft.Name.Local != messageBase {
					for _, d := range ft.Descendants() {
						visit(d)
					}
				}
			}
		}
	}
	for _, m := range msgs {
		visit(m.Type)
	}
	if len(required) > 0 {
		sort.Strings(required)
		return nil, fmt.Errorf("cannot prune required fields:\n  %s", strings.Join(required, "\n  "))
	}
	var unused []string
	var full *Set
	for _, p := range patterns {
		if matched[p] {
			continue
		}
		// A pattern may only match types inside another pruned subtree.
		if full == nil {
			full = Closure(msgs)
		}
		if !slices.ContainsFunc(full.Types, func(t *xsd.Type) bool {
			ok, _ := path.Match(p, t.Name.Local)
			return ok && !t.Simple
		}) {
			unused = append(unused, p)
		}
	}
	if len(unused) > 0 {
		return nil, fmt.Errorf("exclude pattern(s) match no complex type in the closure: %s", strings.Join(unused, ", "))
	}

	for t := range s.in {
		s.Types = append(s.Types, t)
	}
	sort.Slice(s.Types, func(i, j int) bool { return s.Types[i].Name.Local < s.Types[j].Name.Local })
	for t := range s.slot {
		s.Slots = append(s.Slots, t)
	}
	sort.Slice(s.Slots, func(i, j int) bool { return s.Slots[i].Name.Local < s.Slots[j].Name.Local })
	for t := range pruned {
		s.Pruned = append(s.Pruned, t)
	}
	sort.Slice(s.Pruned, func(i, j int) bool { return s.Pruned[i].Name.Local < s.Pruned[j].Name.Local })
	return s, nil
}

// Saving is how many types excluding one type would remove from a closure.
type Saving struct {
	Type    *xsd.Type
	Removed int
}

// PruneCandidates ranks the complex types that only optional fields or choice
// branches refer to by how many types excluding each would remove.
func PruneCandidates(msgs []*xsd.Message) []Saving {
	full := Closure(msgs)
	roots := map[*xsd.Type]bool{}
	for _, m := range msgs {
		roots[m.Type] = true
	}
	seen := map[*xsd.Type]bool{}
	var out []Saving
	for _, t := range full.Types {
		for _, f := range t.Fields {
			ft := f.Type
			if ft == nil || ft.Simple || roots[ft] || seen[ft] {
				continue
			}
			seen[ft] = true
			s, err := ClosureExcluding(msgs, []string{ft.Name.Local})
			if err != nil {
				continue
			}
			if n := len(full.Types) - len(s.Types); n > 0 {
				out = append(out, Saving{ft, n})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Removed != out[j].Removed {
			return out[i].Removed > out[j].Removed
		}
		return out[i].Type.Name.Local < out[j].Type.Name.Local
	})
	return out
}
