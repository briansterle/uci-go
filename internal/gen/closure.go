package gen

import (
	"fmt"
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

	in   map[*xsd.Type]bool
	slot map[*xsd.Type]bool
}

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
	s := &Set{Messages: msgs, in: map[*xsd.Type]bool{}, slot: map[*xsd.Type]bool{}}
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
	for t := range s.in {
		s.Types = append(s.Types, t)
	}
	sort.Slice(s.Types, func(i, j int) bool { return s.Types[i].Name.Local < s.Types[j].Name.Local })
	for t := range s.slot {
		s.Slots = append(s.Slots, t)
	}
	sort.Slice(s.Slots, func(i, j int) bool { return s.Slots[i].Name.Local < s.Slots[j].Name.Local })
	return s
}
