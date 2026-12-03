// Package xsd loads UCI XSD files into a resolved type model.
//
// It accepts only the XSD subset that the UCI Schema Style and Design
// Specification (USSDS) permits. Any construct outside that subset is reported
// as a Violation that names the USSDS CERT it breaks.
package xsd

import (
	"fmt"
	"sort"
	"strings"
)

// QName is a namespace-qualified name.
type QName struct {
	Space string
	Local string
}

func (q QName) String() string { return "{" + q.Space + "}" + q.Local }

// Compositor is the content model of a complex type.
type Compositor int

const (
	CompNone Compositor = iota
	CompSequence
	CompChoice
)

// Unbounded is the Max value of a field with maxOccurs="unbounded".
const Unbounded = -1

// Schema is the resolved model of one or more XSD files.
type Schema struct {
	// Namespace is the target namespace of the schema that declares messages.
	Namespace string

	// Version is the xs:schema version attribute of that schema.
	Version string

	Types    map[QName]*Type
	Messages []*Message // sorted by name
	byName   map[string]*Message
}

// Message is a global element: one UCI message.
type Message struct {
	Name      QName
	Type      *Type
	Doc       []string
	Primitive string // e.g. "Command-2", from the UCI_PRIMITIVE annotation
	Version   string
	File      string
}

// Type is a global complexType or simpleType.
type Type struct {
	Name    QName
	Simple  bool
	Doc     []string
	Version string
	File    string

	// Complex types.
	Abstract   bool
	Base       *Type
	Compositor Compositor
	Fields     []*Field // own fields only, in document order
	Derived    []*Type  // direct extensions, sorted by name

	// Simple types. Builtin is the XSD built-in at the root of the
	// restriction chain; SimpleBase is the restricted UCI simpleType, if any.
	Builtin    string
	SimpleBase *Type
	Enums      []Enum
	Facets     Facets
}

// Field is a local element of a complex type.
type Field struct {
	Name    string
	Type    *Type  // nil when the element uses an XSD built-in directly
	Builtin string // set when Type is nil
	Min     int
	Max     int // Unbounded for maxOccurs="unbounded"

	// Default is the value an empty element takes. An absent element stays
	// absent.
	Default *string

	Doc []string
}

// Enum is one enumeration value.
type Enum struct {
	Value string
	Doc   []string
}

// Facets holds the restriction facets declared on one simpleType. Numeric
// bounds keep their lexical form.
type Facets struct {
	Length, MinLength, MaxLength *int

	MinInclusive, MaxInclusive, MinExclusive, MaxExclusive *string

	// Patterns declared in one restriction step are alternatives (ORed).
	Patterns []string

	// WhiteSpace is "preserve", "replace", "collapse", or "" when undeclared.
	WhiteSpace string
}

// AllowedBuiltins are the XSD built-in types USSDS CERT SCH-000752 permits.
var AllowedBuiltins = map[string]bool{
	"boolean": true, "string": true, "long": true, "int": true, "short": true,
	"byte": true, "unsignedInt": true, "unsignedShort": true, "unsignedByte": true,
	"double": true, "float": true, "hexBinary": true, "dateTime": true,
	"duration": true, "time": true,
}

// WhiteSpace returns the effective whiteSpace facet of a string simpleType,
// inherited through its restriction chain.
func (t *Type) WhiteSpace() string {
	for x := t; x != nil; x = x.SimpleBase {
		if x.Facets.WhiteSpace != "" {
			return x.Facets.WhiteSpace
		}
	}
	return "preserve"
}

// Message returns the message with the given local name.
func (s *Schema) Message(name string) *Message { return s.byName[name] }

// IsList reports whether the field can repeat.
func (f *Field) IsList() bool { return f.Max == Unbounded || f.Max > 1 }

// Ancestors returns the base chain, root first, excluding t.
func (t *Type) Ancestors() []*Type {
	var out []*Type
	for b := t.Base; b != nil; b = b.Base {
		out = append([]*Type{b}, out...)
	}
	return out
}

// AllFields returns inherited fields followed by own fields, in XML order.
func (t *Type) AllFields() []*Field {
	var out []*Field
	for _, a := range t.Ancestors() {
		out = append(out, a.Fields...)
	}
	return append(out, t.Fields...)
}

// Descendants returns every type that extends t directly or indirectly,
// sorted by name.
func (t *Type) Descendants() []*Type {
	var out []*Type
	var walk func(*Type)
	walk = func(x *Type) {
		for _, d := range x.Derived {
			out = append(out, d)
			walk(d)
		}
	}
	walk(t)
	sort.Slice(out, func(i, j int) bool { return out[i].Name.Local < out[j].Name.Local })
	return out
}

// Violation is a USSDS profile violation or an unresolved reference.
type Violation struct {
	File  string
	Where string
	CERT  string
	Msg   string
}

func (v Violation) String() string {
	cert := ""
	if v.CERT != "" {
		cert = " [" + v.CERT + "]"
	}
	return fmt.Sprintf("%s: %s: %s%s", v.File, v.Where, v.Msg, cert)
}

// ProfileError lists every violation found while loading.
type ProfileError struct{ Violations []Violation }

func (e *ProfileError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d schema violation(s):", len(e.Violations))
	for i, v := range e.Violations {
		if i == 50 {
			fmt.Fprintf(&b, "\n  ... and %d more", len(e.Violations)-50)
			break
		}
		b.WriteString("\n  " + v.String())
	}
	return b.String()
}
