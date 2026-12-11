// Package gen turns a closure of UCI schema types into Go source.
package gen

import (
	"bytes"
	_ "embed"
	"fmt"
	"go/format"
	"slices"
	"sort"
	"strconv"
	"strings"
	"text/template"
	"unicode"

	"github.com/briansterle/uci-go/internal/xsd"
)

//go:embed runtime.go.tmpl
var runtimeSrc string

//go:embed validate.go.tmpl
var validateSrc string

//go:embed codec.go.tmpl
var codecSrc string

var codecTmpl = template.Must(template.New("codec").Parse(codecSrc))

var runtimeTmpl = template.Must(template.New("runtime").Parse(runtimeSrc))

// DocMode selects how much of the schema annotations become Go comments.
type DocMode int

const (
	DocsFull    DocMode = iota // every annotation
	DocsCompact                // first sentence, at most compactWidth characters
	DocsNone                   // no comments on generated declarations
)

// ParseDocMode reads full, compact or none. true and false mean full and none.
func ParseDocMode(s string) (DocMode, error) {
	switch s {
	case "full", "true", "1":
		return DocsFull, nil
	case "compact":
		return DocsCompact, nil
	case "none", "false", "0":
		return DocsNone, nil
	}
	return 0, fmt.Errorf("unknown docs mode %q; want full, compact or none", s)
}

// Config controls code generation.
type Config struct {
	Package string
	Docs    DocMode
	Command string // recorded in the file header

	// NoValidate omits Validate methods and the validation runtime.
	NoValidate bool

	// MaxEnumConsts omits the constants of enums with more values than this.
	// Negative means no limit.
	MaxEnumConsts int

	// FloatPlain writes floating-point values without exponents and writes
	// infinities as INF and -INF. Direct xs:double and xs:float elements use
	// the runtime types Double and Float.
	FloatPlain bool

	// Index adds TYPES.txt, a one-line-per-field index of the package.
	Index bool

	// NoCodec omits codec.go, the generated XML encoder and decoder.
	// DecodeMessage then uses encoding/xml, and EncodeMessage is absent.
	NoCodec bool
}

// codeListMin is the enum size from which constants go to codelists.go.
const codeListMin = 50

// compactWidth bounds a compact doc comment.
const compactWidth = 100

// builtinGo maps XSD built-ins to Go types.
var builtinGo = map[string]string{
	"boolean": "bool", "string": "string", "long": "int64", "int": "int32",
	"short": "int16", "byte": "int8", "unsignedInt": "uint32",
	"unsignedShort": "uint16", "unsignedByte": "uint8", "double": "float64",
	"float": "float32", "hexBinary": "HexBinary", "dateTime": "string",
	"duration": "string", "time": "string",
}

// runtimeIdents are exported names the runtime file declares.
var runtimeIdents = []string{
	"Message", "NewMessage", "DecodeMessage", "Poly", "NewPoly",
	"ValidationError", "HexBinary", "Namespace", "SchemaVersion",
	"Uint8List", "Ptr",
}

// reservedFields collide with generated methods or the root XMLName field.
var reservedFields = map[string]bool{
	"Validate": true, "MessageName": true, "XMLName": true,
	"MarshalXML": true, "UnmarshalXML": true, "MarshalText": true, "UnmarshalText": true,
}

type generator struct {
	cfg    Config
	schema *xsd.Schema
	set    *Set
	names  map[*xsd.Type]string
	owner  map[string]string // Go identifier -> what declared it
	errs   []string

	// typeName is the set of types that need a uciTypeName method: slots
	// and every descendant of a slot.
	typeName map[*xsd.Type]bool

	// embed is the embedded field name of each derived type's base. It is
	// an alias name when the base type name collides with an own field.
	embed   map[*xsd.Type]string
	aliases map[string]string // alias -> base type identifier

	// byteLists are uint8-kind element types used in repeated fields. Each
	// gets a named list type, because encoding/xml reads a plain []uint8-kind
	// slice as character data instead of repeated elements.
	byteLists map[string]bool

	// defaults names the generated type of each field with an XSD default.
	defaults map[*xsd.Field]string

	// enumTables names the sorted value table of each enum value set.
	enumTables map[string]string

	types, simple, codes, valid *goFile
}

// Generate returns the Go files for the set, keyed by file name.
func Generate(s *xsd.Schema, set *Set, cfg Config) (map[string][]byte, error) {
	if cfg.Package == "" {
		cfg.Package = "uci"
	}

	g := &generator{
		cfg: cfg, schema: s, set: set,
		names:      map[*xsd.Type]string{},
		owner:      map[string]string{},
		typeName:   map[*xsd.Type]bool{},
		embed:      map[*xsd.Type]string{},
		aliases:    map[string]string{},
		byteLists:  map[string]bool{},
		defaults:   map[*xsd.Field]string{},
		enumTables: map[string]string{},
	}
	g.assignNames()
	if len(g.errs) > 0 {
		return nil, fmt.Errorf("naming conflicts:\n  %s", strings.Join(g.errs, "\n  "))
	}

	g.types, g.simple, g.codes = g.newFile(), g.newFile(), g.newFile()
	if !cfg.NoValidate {
		g.valid = g.newFile()
	}
	files := map[string]*goFile{
		"messages.go":  g.messagesFile(),
		"types.go":     g.typesFile(),
		"simple.go":    g.simpleFile(),
		"poly.go":      g.polyFile(),
		"codelists.go": g.codes,
	}
	if g.valid != nil {
		g.valid.imports["errors"] = true
		g.valid.imports["fmt"] = true
		g.valid.imports["regexp"] = true
		g.valid.imports["slices"] = true
		g.valid.imports["strings"] = true
		g.valid.imports["sync"] = true
		g.valid.p("%s", validateSrc)
		files["validate.go"] = g.valid
	}
	if !cfg.NoCodec {
		cf, err := g.codecFile()
		if err != nil {
			return nil, err
		}
		files["codec.go"] = cf
	}
	if g.codes.body.Len() == 0 {
		delete(files, "codelists.go")
	}
	if len(g.errs) > 0 {
		return nil, fmt.Errorf("generation failed:\n  %s", strings.Join(g.errs, "\n  "))
	}

	out := map[string][]byte{}
	for name, f := range files {
		src, err := f.render(g.header())
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		out[name] = src
	}
	var rt bytes.Buffer
	rt.WriteString(g.header() + "\n")
	err := runtimeTmpl.Execute(&rt, map[string]any{
		"Package":    cfg.Package,
		"Validate":   !cfg.NoValidate,
		"Raw":        len(set.Pruned) > 0,
		"FloatPlain": cfg.FloatPlain,
		"Codec":      !cfg.NoCodec,
	})
	if err != nil {
		return nil, err
	}
	src, err := format.Source(rt.Bytes())
	if err != nil {
		return nil, fmt.Errorf("runtime.go: %w", err)
	}
	out["runtime.go"] = src
	if cfg.Index {
		out["TYPES.txt"] = g.index()
	}
	return out, nil
}

func (g *generator) header() string {
	var names []string
	for _, m := range g.set.Messages {
		names = append(names, m.Name.Local)
	}
	h := fmt.Sprintf("// Code generated by ucigen from UCI schema %s. DO NOT EDIT.\n", g.schema.Version)
	h += "//\n// The UCI standard and schema are published by the U.S. Air Force at\n// https://github.com/open-arsenal/uci (Distribution Statement A).\n"
	if g.cfg.Command != "" {
		h += "//\n// Command: " + g.cfg.Command + "\n"
	}
	h += "//\n" + wrapComment("", "Messages: "+strings.Join(names, ", ")) + "\n"
	return h
}

// --- naming ---------------------------------------------------------------

// ident converts an XSD name to an exported Go identifier.
func ident(s string) string {
	var b strings.Builder
	for i, r := range s {
		ok := r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r)
		if !ok || r > unicode.MaxASCII {
			r = '_'
		}
		if i == 0 {
			if unicode.IsDigit(r) || r == '_' {
				b.WriteByte('X')
			}
			r = unicode.ToUpper(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

func (g *generator) claim(id, who string) {
	if prev, ok := g.owner[id]; ok {
		g.errs = append(g.errs, fmt.Sprintf("Go identifier %s is used by both %s and %s", id, prev, who))
		return
	}
	g.owner[id] = who
}

func (g *generator) assignNames() {
	ids := runtimeIdents
	if len(g.set.Pruned) > 0 {
		ids = append(ids, "RawXML")
	}
	if g.cfg.FloatPlain {
		ids = append(ids, "Double", "Float")
	}
	if !g.cfg.NoCodec {
		ids = append(ids, "EncodeMessage", "AppendMessage", "EncodeMessageIndent", "AppendMessageIndent")
	}
	for _, id := range ids {
		g.claim(id, "the runtime")
	}
	for _, t := range g.set.Types {
		id := ident(t.Name.Local)
		g.names[t] = id
		g.claim(id, "type "+t.Name.Local)
		if g.enumConsts(t) {
			for _, e := range t.Enums {
				g.claim(enumConst(id, e.Value), "enum "+t.Name.Local+"."+e.Value)
			}
		}
	}
	for _, m := range g.set.Messages {
		g.claim(ident(m.Name.Local), "message "+m.Name.Local)
	}
	for _, s := range g.set.Slots {
		g.claim(g.iface(s), "interface for "+s.Name.Local)
		g.typeName[s] = true
		for _, d := range s.Descendants() {
			if g.set.Has(d) {
				g.typeName[d] = true
			}
		}
	}

	// Own fields must not collide with each other, with generated methods,
	// or with the embedded base. A base whose name equals an own field is
	// embedded through an alias, because Go names an embedded alias field
	// after the alias.
	for _, t := range g.set.Types {
		if t.Simple {
			continue
		}
		seen := map[string]bool{}
		for _, f := range t.Fields {
			if f.Default != nil {
				g.defaults[f] = g.names[t] + "_" + ident(f.Name)
				g.claim(g.defaults[f], "default type for "+t.Name.Local+"."+f.Name)
			}
			if et, _ := g.fieldType(f); f.IsList() && g.isByteKind(f) && et != "uint8" && !g.byteLists[et] {
				g.byteLists[et] = true
				g.claim(et+"List", "list type for "+et)
			}
			id := ident(f.Name)
			if reservedFields[id] {
				g.errs = append(g.errs, fmt.Sprintf("%s.%s collides with a generated method or field", t.Name.Local, f.Name))
			}
			if seen[id] {
				g.errs = append(g.errs, fmt.Sprintf("%s: field %s appears twice", t.Name.Local, id))
			}
			seen[id] = true
		}
		if t.Base == nil {
			continue
		}
		base := g.names[t.Base]
		g.embed[t] = base
		if seen[base] {
			alias := base + "_Base"
			if _, done := g.aliases[alias]; !done {
				g.claim(alias, "embedding alias for "+t.Base.Name.Local)
				g.aliases[alias] = base
			}
			g.embed[t] = alias
		}
	}
}

func enumConst(typeIdent, value string) string {
	return typeIdent + "_" + strings.TrimPrefix(ident("x"+value), "X")
}

func (g *generator) iface(t *xsd.Type) string { return g.names[t] + "Value" }

// enumConsts reports whether t's enum values get Go constants.
func (g *generator) enumConsts(t *xsd.Type) bool {
	return len(t.Enums) > 0 && (g.cfg.MaxEnumConsts < 0 || len(t.Enums) <= g.cfg.MaxEnumConsts)
}

// isFloat reports whether builtin is an XSD floating-point type.
func isFloat(builtin string) bool { return builtin == "double" || builtin == "float" }

// floatBits is the precision of a floating-point builtin.
func floatBits(builtin string) int {
	if builtin == "float" {
		return 32
	}
	return 64
}

// rootBuiltin is the XSD built-in under a field.
func rootBuiltin(f *xsd.Field) string {
	if f.Type == nil {
		return f.Builtin
	}
	return f.Type.Builtin
}

// fieldType returns the Go element type of a field (before pointer or slice
// decoration) and whether that type has a Validate method.
func (g *generator) fieldType(f *xsd.Field) (string, bool) {
	if id, ok := g.defaults[f]; ok {
		return id, f.Type != nil
	}
	return g.baseType(f)
}

// baseType is fieldType without the wrapper for XSD defaults.
func (g *generator) baseType(f *xsd.Field) (string, bool) {
	if g.set.IsRaw(f) {
		return "RawXML", false
	}
	if f.Type == nil {
		if g.cfg.FloatPlain && isFloat(f.Builtin) {
			return map[string]string{"double": "Double", "float": "Float"}[f.Builtin], false
		}
		return builtinGo[f.Builtin], false
	}
	if g.set.IsSlot(f.Type) {
		return "Poly[" + g.iface(f.Type) + "]", true
	}
	return g.names[f.Type], true
}

// isByteKind reports whether the field's Go element type has kind uint8.
func (g *generator) isByteKind(f *xsd.Field) bool {
	if g.set.IsRaw(f) {
		return false
	}
	if f.Type == nil {
		return f.Builtin == "unsignedByte"
	}
	return f.Type.Simple && f.Type.Builtin == "unsignedByte"
}

// listType returns the Go type of a repeated field.
func (g *generator) listType(f *xsd.Field) string {
	et, _ := g.fieldType(f)
	if g.isByteKind(f) {
		if et == "uint8" {
			return "Uint8List"
		}
		return et + "List"
	}
	return "[]" + et
}

// --- files ----------------------------------------------------------------

type goFile struct {
	pkg     string
	imports map[string]bool
	body    bytes.Buffer
}

func (g *generator) newFile() *goFile {
	return &goFile{pkg: g.cfg.Package, imports: map[string]bool{}}
}

func (f *goFile) p(format string, args ...any) { fmt.Fprintf(&f.body, format, args...) }

func (f *goFile) render(header string) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString(header)
	b.WriteString("\npackage " + f.pkg + "\n\n")
	if len(f.imports) > 0 {
		var imps []string
		for i := range f.imports {
			imps = append(imps, strconv.Quote(i))
		}
		sort.Strings(imps)
		b.WriteString("import (\n" + strings.Join(imps, "\n") + "\n)\n\n")
	}
	b.Write(f.body.Bytes())
	src, err := format.Source(b.Bytes())
	if err != nil {
		return b.Bytes(), err
	}
	return src, nil
}

// doc writes a declaration's comment. lead names the declaration, note adds
// usage the reader needs, and docs are the XSD annotations. Compact mode
// writes note and the first sentence of docs on one line.
func (g *generator) doc(f *goFile, indent, lead, note string, docs []string) {
	switch g.cfg.Docs {
	case DocsNone:
		return
	case DocsCompact:
		text := strings.TrimSpace(summary(docs) + " " + note)
		if text != "" {
			f.p("%s\n", wrapComment(indent, text))
		}
		return
	}
	lead = strings.TrimSpace(lead + " " + note)
	if lead != "" {
		f.p("%s\n", wrapComment(indent, lead))
	}
	first := lead == ""
	for _, d := range docs {
		d = strings.Join(strings.Fields(d), " ")
		if boilerplate(d) {
			continue
		}
		if !first {
			f.p("%s//\n", indent)
		}
		first = false
		f.p("%s\n", wrapComment(indent, d))
	}
}

// boilerplate reports annotation text that carries no information.
func boilerplate(d string) bool {
	return d == "" || d == "No annotation will be provided." ||
		strings.HasPrefix(d, "UCI_PRIMITIVE:") ||
		strings.HasPrefix(d, "See annotations in child elements")
}

// summary returns the first sentence of the first informative annotation,
// cut to compactWidth characters.
func summary(docs []string) string {
	for _, d := range docs {
		d = strings.Join(strings.Fields(d), " ")
		if boilerplate(d) {
			continue
		}
		if i := strings.Index(d, ". "); i >= 0 {
			d = d[:i+1]
		}
		if len(d) > compactWidth {
			cut := strings.LastIndexByte(d[:compactWidth-3], ' ')
			if cut <= 0 {
				cut = compactWidth - 3
			}
			d = d[:cut] + "..."
		}
		return d
	}
	return ""
}

func wrapComment(indent, text string) string {
	const width = 100
	var lines []string
	line := indent + "//"
	for _, w := range strings.Fields(text) {
		if len(line)+1+len(w) > width && line != indent+"//" {
			lines = append(lines, line)
			line = indent + "//"
		}
		line += " " + w
	}
	return strings.Join(append(lines, line), "\n")
}

func versionNote(v string) string {
	if v == "" {
		return ""
	}
	return " (version " + v + ")"
}

// --- messages.go ----------------------------------------------------------

func (g *generator) messagesFile() *goFile {
	f := g.newFile()
	f.imports["encoding/xml"] = true
	f.p("// Namespace is the UCI XML namespace.\nconst Namespace = %q\n\n", g.schema.Namespace)
	f.p("// SchemaVersion is the version of the UCI schema these types were generated from.\nconst SchemaVersion = %q\n\n", g.schema.Version)

	for _, m := range g.set.Messages {
		id := ident(m.Name.Local)
		mt := g.names[m.Type]
		var notes []string
		if m.Primitive != "" {
			notes = append(notes, m.Primitive+" primitive")
		}
		if m.Version != "" {
			notes = append(notes, "version "+m.Version)
		}
		lead := fmt.Sprintf("%s is the UCI message %s", id, m.Name.Local)
		if len(notes) > 0 {
			lead += " (" + strings.Join(notes, ", ") + ")"
		}
		g.doc(f, "", lead+".", "", m.Doc)
		f.p("type %s struct {\n\tXMLName xml.Name `xml:\"%s %s\"`\n\t%s\n}\n\n", id, m.Name.Space, m.Name.Local, mt)
		f.p("// MessageName returns %q.\nfunc (*%s) MessageName() string { return %q }\n\n", m.Name.Local, id, m.Name.Local)
		if g.valid != nil {
			g.valid.p("// Validate checks the message against the schema's constraints.\n")
			g.valid.p("func (x *%s) Validate() error { return wrapErr(%q, x.%s.Validate()) }\n\n", id, m.Name.Local, mt)
		}
	}

	f.p("var messageTypes = map[string]func() Message{\n")
	for _, m := range g.set.Messages {
		f.p("\t%q: func() Message { return new(%s) },\n", m.Name.Local, ident(m.Name.Local))
	}
	f.p("}\n")
	return f
}

// --- types.go -------------------------------------------------------------

func (g *generator) typesFile() *goFile {
	f := g.types
	var aliases []string
	for a := range g.aliases {
		aliases = append(aliases, a)
	}
	sort.Strings(aliases)
	for _, a := range aliases {
		f.p("// %s lets a derived type embed %s when it also has a field named %s.\n", a, g.aliases[a], g.aliases[a])
		f.p("type %s = %s\n\n", a, g.aliases[a])
	}
	for _, t := range g.set.Types {
		if !t.Simple {
			g.complexType(f, t)
		}
	}
	return f
}

func (g *generator) complexType(f *goFile, t *xsd.Type) {
	id := g.names[t]
	lead := fmt.Sprintf("%s is the XSD complexType %s%s.", id, t.Name.Local, versionNote(t.Version))
	var note string
	switch {
	case t.Abstract && g.set.IsSlot(t):
		note = "It is abstract; elements of this type hold a derived type through " + g.iface(t) + "."
	case t.Abstract:
		note = "It is abstract and only used as a base."
	case t.Compositor == xsd.CompChoice:
		note = "It is a choice; set exactly one field."
	}
	g.doc(f, "", lead, note, t.Doc)

	f.p("type %s struct {\n", id)
	if t.Base != nil {
		f.p("\t%s\n", g.embed[t])
	}
	for i, fl := range t.Fields {
		if g.cfg.Docs == DocsFull && (i > 0 || t.Base != nil) && summary(fl.Doc) != "" {
			f.p("\n")
		}
		note := ""
		if g.set.IsRaw(fl) {
			note = "Pruned " + fl.Type.Name.Local + "."
		}
		g.doc(f, "\t", "", note, fl.Doc)
		et, _ := g.fieldType(fl)
		switch {
		case fl.IsList():
			et = g.listType(fl)
		case fl.Min == 0 || t.Compositor == xsd.CompChoice:
			et = "*" + et
		}
		if ident(fl.Name) == fl.Name {
			f.p("\t%s %s\n", fl.Name, et) // encoding/xml uses the field name
		} else {
			f.p("\t%s %s `xml:\"%s\"`\n", ident(fl.Name), et, fl.Name)
		}
	}
	f.p("}\n\n")

	if g.valid != nil {
		g.validateComplex(g.valid, t)
	}
	for _, fl := range t.Fields {
		if fl.Default != nil {
			g.defaultType(f, t, fl)
		}
	}
}

// defaultType emits the named type that applies a field's XSD default.
func (g *generator) defaultType(f *goFile, t *xsd.Type, fl *xsd.Field) {
	id := g.defaults[fl]
	base, validates := g.baseType(fl)
	f.p("// %s is the type of %s.%s. An empty element decodes as %q.\n", id, g.names[t], ident(fl.Name), *fl.Default)
	f.p("type %s %s\n\n", id, base)
	f.p("// UnmarshalText decodes the value, applying the default to empty text.\n")
	f.p("func (x *%s) UnmarshalText(b []byte) error {\n\treturn decodeText(b, %q, (*%s)(x))\n}\n\n", id, *fl.Default, base)
	if validates && g.valid != nil {
		g.valid.p("// Validate checks the value against %s.\n", base)
		g.valid.p("func (x %s) Validate() error { return %s(x).Validate() }\n\n", id, base)
	}
	if b := rootBuiltin(fl); g.cfg.FloatPlain && isFloat(b) {
		f.p("// MarshalText encodes the value without an exponent.\n")
		f.p("func (x %s) MarshalText() ([]byte, error) { return formatFloat(float64(x), %d), nil }\n\n", id, floatBits(b))
	}
	if fl.Builtin == "hexBinary" || fl.Type != nil && fl.Type.Builtin == "hexBinary" {
		f.p("// MarshalText encodes the value as xs:hexBinary.\n")
		f.p("func (x %s) MarshalText() ([]byte, error) { return hexMarshal(x) }\n\n", id)
	}
}

// validateComplex emits one helper call per field, so the method has a
// single branch however many fields the type has.
func (g *generator) validateComplex(f *goFile, t *xsd.Type) {
	id := g.names[t]
	var checks []string
	if t.Base != nil {
		checks = append(checks, "x."+g.embed[t]+".Validate()")
	}
	choice := t.Compositor == xsd.CompChoice
	var present []string
	for _, fl := range t.Fields {
		name := ident(fl.Name)
		_, validates := g.fieldType(fl)
		switch {
		case fl.IsList():
			present = append(present, fmt.Sprintf("len(x.%s) > 0", name))
			switch {
			case choice && (fl.Min > 1 || fl.Max != xsd.Unbounded):
				checks = append(checks, fmt.Sprintf("checkCountIfAny(%q, len(x.%s), %d, %d)", fl.Name, name, fl.Min, fl.Max))
			case !choice && (fl.Min > 0 || fl.Max != xsd.Unbounded):
				checks = append(checks, fmt.Sprintf("checkCount(%q, len(x.%s), %d, %d)", fl.Name, name, fl.Min, fl.Max))
			}
			if validates {
				checks = append(checks, fmt.Sprintf("validEach(%q, x.%s)", fl.Name, name))
			}
		case fl.Min == 0 || choice:
			present = append(present, fmt.Sprintf("x.%s != nil", name))
			if validates {
				checks = append(checks, fmt.Sprintf("wrapErr(%q, validOpt(x.%s))", fl.Name, name))
			}
		default:
			if validates {
				checks = append(checks, fmt.Sprintf("wrapErr(%q, x.%s.Validate())", fl.Name, name))
			}
		}
	}
	if choice {
		var opts []string
		for _, fl := range t.Fields {
			opts = append(opts, fl.Name)
		}
		checks = append(checks, fmt.Sprintf("checkChoice(%q, %s)", strings.Join(opts, ", "), strings.Join(present, ", ")))
	}

	f.p("// Validate checks %s against the schema's constraints.\n", id)
	f.p("func (x *%s) Validate() error {\n\tif x == nil {\n\t\treturn nil\n\t}\n", id)
	switch len(checks) {
	case 0:
		f.p("\treturn nil\n")
	case 1:
		f.p("\treturn %s\n", checks[0])
	default:
		f.p("\treturn firstErr(\n\t\t%s,\n\t)\n", strings.Join(checks, ",\n\t\t"))
	}
	f.p("}\n\n")
}

// --- simple.go ------------------------------------------------------------

func (g *generator) simpleFile() *goFile {
	f := g.simple
	for _, t := range g.set.Types {
		if t.Simple {
			g.simpleType(f, t)
		}
	}
	var lists []string
	for et := range g.byteLists {
		lists = append(lists, et)
	}
	sort.Strings(lists)
	if len(lists) > 0 {
		f.imports["encoding/xml"] = true
	}
	for _, et := range lists {
		id := et + "List"
		f.p("// %s is a repeated %s element. encoding/xml would read a plain []%s as\n", id, et, et)
		f.p("// character data, so this type encodes and decodes one element per item.\n")
		f.p("type %s []%s\n\n", id, et)
		f.p("// MarshalXML writes one element per item.\n")
		f.p("func (l %s) MarshalXML(e *xml.Encoder, start xml.StartElement) error {\n", id)
		f.p("\tfor _, v := range l {\n\t\tif err := e.EncodeElement(v, start); err != nil {\n\t\t\treturn err\n\t\t}\n\t}\n\treturn nil\n}\n\n")
		f.p("// UnmarshalXML appends one decoded element.\n")
		f.p("func (l *%s) UnmarshalXML(d *xml.Decoder, start xml.StartElement) error {\n", id)
		f.p("\tvar v %s\n\tif err := d.DecodeElement(&v, &start); err != nil {\n\t\treturn err\n\t}\n\t*l = append(*l, v)\n\treturn nil\n}\n\n", et)
	}
	return f
}

func (g *generator) underlying(t *xsd.Type) string {
	if t.SimpleBase != nil {
		return g.names[t.SimpleBase]
	}
	if t.Builtin == "hexBinary" {
		return "[]byte"
	}
	return builtinGo[t.Builtin]
}

func isString(builtin string) bool {
	switch builtin {
	case "string", "dateTime", "duration", "time":
		return true
	}
	return false
}

func (g *generator) simpleType(f *goFile, t *xsd.Type) {
	id := g.names[t]
	note := ""
	if n := len(t.Enums); n > 0 && !g.enumConsts(t) {
		note = fmt.Sprintf("It has %d values; constants are omitted.", n)
	}
	g.doc(f, "", fmt.Sprintf("%s is the XSD simpleType %s%s.", id, t.Name.Local, versionNote(t.Version)), note, t.Doc)
	f.p("type %s %s\n\n", id, g.underlying(t))

	if g.enumConsts(t) {
		cf := f
		if len(t.Enums) > codeListMin {
			cf = g.codes
		}
		if g.cfg.Docs != DocsNone {
			cf.p("// %s values.\n", id)
		}
		cf.p("const (\n")
		for _, e := range t.Enums {
			if g.cfg.Docs == DocsCompact {
				c := ""
				if sum := summary(e.Doc); sum != "" {
					c = " // " + sum
				}
				cf.p("\t%s %s = %q%s\n", enumConst(id, e.Value), id, e.Value, c)
				continue
			}
			g.doc(cf, "\t", "", "", e.Doc)
			cf.p("\t%s %s = %q\n", enumConst(id, e.Value), id, e.Value)
		}
		cf.p(")\n\n")
	}

	norm := ""
	if t.Builtin == "string" {
		norm = map[string]string{"replace": "replaceSpace", "collapse": "collapseSpace"}[t.WhiteSpace()]
	}
	if norm != "" {
		f.p("// UnmarshalText applies the whiteSpace=%q facet.\n", t.WhiteSpace())
		f.p("func (x *%s) UnmarshalText(b []byte) error {\n\t*x = %s(%s(string(b)))\n\treturn nil\n}\n\n", id, id, norm)
	}
	if t.Builtin == "hexBinary" {
		f.p("// MarshalText encodes the value as xs:hexBinary.\n")
		f.p("func (x %s) MarshalText() ([]byte, error) { return hexMarshal(x) }\n\n", id)
		f.p("// UnmarshalText decodes xs:hexBinary text.\n")
		f.p("func (x *%s) UnmarshalText(b []byte) error { return hexUnmarshal((*[]byte)(x), b) }\n\n", id)
	}
	if g.cfg.FloatPlain && isFloat(t.Builtin) {
		f.p("// MarshalText encodes the value without an exponent.\n")
		f.p("func (x %s) MarshalText() ([]byte, error) { return formatFloat(float64(x), %d), nil }\n\n", id, floatBits(t.Builtin))
	}
	if g.valid != nil {
		g.validateSimple(g.valid, t, norm)
	}
}

// enumTable returns the name of the sorted table holding t's enum values.
// Enums with the same values share one table.
func (g *generator) enumTable(t *xsd.Type) string {
	var vals []string
	for _, e := range t.Enums {
		vals = append(vals, e.Value)
	}
	sort.Strings(vals)
	vals = slices.Compact(vals)
	key := strings.Join(vals, "\x00")
	if name, ok := g.enumTables[key]; ok {
		return name
	}
	name := "values" + g.names[t]
	g.enumTables[key] = name
	f := g.valid
	f.p("var %s = []string{", name)
	line := 0
	for _, v := range vals {
		q := strconv.Quote(v) + ","
		if line == 0 || line+len(q) > 96 {
			f.p("\n\t")
			line = 8
		} else {
			f.p(" ")
			line++
		}
		f.p("%s", q)
		line += len(q)
	}
	f.p("\n}\n\n")
	return name
}

func (g *generator) validateSimple(f *goFile, t *xsd.Type, norm string) {
	id := g.names[t]
	var pats []xsd.GoPattern
	for _, p := range t.Facets.Patterns {
		gp, err := xsd.TranslatePattern(p)
		if err != nil {
			g.errs = append(g.errs, t.Name.Local+": "+err.Error())
			continue
		}
		pats = append(pats, gp)
	}
	table := ""
	if len(t.Enums) > 0 {
		table = g.enumTable(t)
	}

	hex := t.Builtin == "hexBinary"
	str := isString(t.Builtin)
	fc := t.Facets

	f.p("// Validate checks the value against the facets of %s.\n", t.Name.Local)
	f.p("func (x %s) Validate() error {\n", id)
	if norm != "" {
		f.p("\tx = %s(%s(string(x)))\n", id, norm)
	}
	if t.SimpleBase != nil {
		f.p("\tif err := %s(x).Validate(); err != nil {\n\t\treturn err\n\t}\n", g.names[t.SimpleBase])
	}
	if table != "" {
		f.p("\tif !inList(%s, string(x)) {\n\t\treturn invalidf(\"%%q is not a valid %s value\", string(x))\n\t}\n", table, t.Name.Local)
	}

	if fc.Length != nil || fc.MinLength != nil || fc.MaxLength != nil {
		unit := "character(s)"
		lenExpr := "utf8.RuneCountInString(string(x))"
		if hex {
			unit, lenExpr = "byte(s)", "len(x)"
		} else {
			f.imports["unicode/utf8"] = true
		}
		f.p("\tn := %s\n", lenExpr)
		if fc.Length != nil {
			f.p("\tif n != %d {\n\t\treturn invalidf(\"length is %%d %s, must be %d\", n)\n\t}\n", *fc.Length, unit, *fc.Length)
		}
		if fc.MinLength != nil {
			f.p("\tif n < %d {\n\t\treturn invalidf(\"length is %%d %s, minimum is %d\", n)\n\t}\n", *fc.MinLength, unit, *fc.MinLength)
		}
		if fc.MaxLength != nil {
			f.p("\tif n > %d {\n\t\treturn invalidf(\"length is %%d %s, maximum is %d\", n)\n\t}\n", *fc.MaxLength, unit, *fc.MaxLength)
		}
	}

	if len(pats) > 0 {
		if !str {
			g.errs = append(g.errs, t.Name.Local+": pattern facet on non-string type xs:"+t.Builtin)
		}
		var conds []string
		for _, gp := range pats {
			conds = append(conds, fmt.Sprintf("matchPattern(%q, string(x))", gp.Expr))
		}
		f.p("\tif !(%s) {\n\t\treturn invalidf(\"%%q does not match the pattern for %s\", string(x))\n\t}\n",
			strings.Join(conds, " || "), t.Name.Local)
		for _, gp := range pats {
			if gp.MaxRunes >= 0 {
				f.imports["unicode/utf8"] = true
				f.p("\tif n := utf8.RuneCountInString(string(x)); n < %d || n > %d {\n\t\treturn invalidf(\"length is %%d character(s), pattern allows %d to %d\", n)\n\t}\n",
					gp.MinRunes, gp.MaxRunes, gp.MinRunes, gp.MaxRunes)
			}
		}
	}

	bound := func(v *string, op, desc string) {
		if v == nil {
			return
		}
		f.p("\tif !(x %s %s) {\n\t\treturn invalidf(\"%%v %s %s\", x)\n\t}\n", op, *v, desc, *v)
	}
	bound(fc.MinInclusive, ">=", "is below the minimum")
	bound(fc.MaxInclusive, "<=", "is above the maximum")
	bound(fc.MinExclusive, ">", "must be greater than")
	bound(fc.MaxExclusive, "<", "must be less than")
	f.p("\treturn nil\n}\n\n")
}

// --- poly.go --------------------------------------------------------------

func (g *generator) polyFile() *goFile {
	f := g.newFile()
	for _, s := range g.set.Slots {
		id := g.names[s]
		var impls []string
		for _, d := range g.set.Impls(s) {
			impls = append(impls, "*"+g.names[d])
		}
		lead := fmt.Sprintf("%s holds the value of an element whose type is the abstract %s.", g.iface(s), s.Name.Local)
		if len(impls) > 0 {
			lead += " Implementations: " + strings.Join(impls, ", ") + "."
		} else {
			lead += " No implementations were generated; add messages that use a derived type."
		}
		g.doc(f, "", "", lead, nil)
		f.p("type %s interface {\n\tpolyValue\n\tis%s()\n}\n\n", g.iface(s), id)
		f.p("func (*%s) is%s() {}\n\n", id, id)
	}

	var named []*xsd.Type
	for _, t := range g.set.Types {
		if g.typeName[t] {
			named = append(named, t)
		}
	}
	for _, t := range named {
		f.p("func (*%s) uciTypeName() string { return %q }\n", g.names[t], t.Name.Local)
	}
	if len(named) > 0 {
		f.p("\n")
	}

	f.p("// concreteTypes maps xsi:type names to constructors for polymorphic decoding.\n")
	f.p("var concreteTypes = map[string]func() any{\n")
	for _, t := range named {
		if !t.Abstract {
			f.p("\t%q: func() any { return new(%s) },\n", t.Name.Local, g.names[t])
		}
	}
	f.p("}\n")
	return f
}

// --- codec.go -------------------------------------------------------------

func (g *generator) codecFile() (*goFile, error) {
	f := g.newFile()
	for _, imp := range []string{"encoding", "encoding/xml", "errors", "fmt", "strconv", "strings", "unicode/utf8"} {
		f.imports[imp] = true
	}
	if len(g.set.Pruned) > 0 {
		f.imports["bytes"] = true
	}
	err := codecTmpl.Execute(&f.body, map[string]any{"Raw": len(g.set.Pruned) > 0})
	if err != nil {
		return nil, err
	}
	f.p("\n")

	for _, m := range g.set.Messages {
		id, mt := ident(m.Name.Local), g.names[m.Type]
		f.p("func (x *%s) encodeRoot(e *encoder) {\n\te.openRoot(%q)\n\tx.%s.encodeXML(e)\n\te.close(%q)\n}\n\n", id, m.Name.Local, mt, m.Name.Local)
		f.p("func (x *%s) decodeRoot(d *decoder, space string) {\n\tx.XMLName = xml.Name{Space: space, Local: %q}\n\tdecodeChildren(d, &x.%s)\n}\n\n", id, m.Name.Local, mt)
	}
	for _, t := range g.set.Types {
		if t.Simple {
			continue
		}
		id := g.names[t]
		f.p("func (x *%s) encodeXML(e *encoder) {\n", id)
		if t.Base != nil {
			f.p("\tx.%s.encodeXML(e)\n", g.embed[t])
		}
		for _, fl := range t.Fields {
			kind, _, shape := g.codecKind(t, fl)
			arg := "x." + ident(fl.Name)
			if shape == "" && (kind == "Elem" || kind == "Poly" || kind == "Raw") {
				arg = "&" + arg
			}
			f.p("\tenc%s%s(e, %q, %q, %s)\n", kind, shape, "<"+fl.Name+">", "</"+fl.Name+">", arg)
		}
		f.p("}\n\n")

		f.p("func (x *%s) decodeField(d *decoder, name string) bool {\n", id)
		fallback := "false"
		if t.Base != nil {
			fallback = "x." + g.embed[t] + ".decodeField(d, name)"
		}
		if len(t.Fields) == 0 {
			f.p("\treturn %s\n}\n\n", fallback)
			continue
		}
		f.p("\tswitch name {\n")
		for _, fl := range t.Fields {
			_, kind, shape := g.codecKind(t, fl)
			f.p("\tcase %q:\n\t\tdec%s%s(d, &x.%s)\n", fl.Name, kind, shape, ident(fl.Name))
		}
		f.p("\tdefault:\n\t\treturn %s\n\t}\n\treturn true\n}\n\n", fallback)
	}
	return f, nil
}

// codecKind names the runtime helpers that encode and decode a field, and
// the shape suffix: "" for a required value, "Opt" for a pointer, "s" for a
// slice.
func (g *generator) codecKind(t *xsd.Type, f *xsd.Field) (enc, dec, shape string) {
	switch {
	case f.IsList():
		shape = "s"
	case f.Min == 0 || t.Compositor == xsd.CompChoice:
		shape = "Opt"
	}
	switch {
	case g.set.IsRaw(f):
		return "Raw", "Raw", shape
	case f.Type != nil && g.set.IsSlot(f.Type):
		return "Poly", "Poly", shape
	case f.Type != nil && !f.Type.Simple:
		return "Elem", "Elem", shape
	}
	b := rootBuiltin(f)
	var kind string
	switch b {
	case "string", "dateTime", "duration", "time":
		kind = "Str"
	case "boolean":
		kind = "Bool"
	case "long", "int", "short", "byte":
		kind = "Int"
	case "unsignedLong", "unsignedInt", "unsignedShort", "unsignedByte":
		kind = "Uint"
	case "double":
		kind = "Float64"
	case "float":
		kind = "Float32"
	case "hexBinary":
		kind = "Text"
	}
	enc, dec = kind, kind
	_, isDefault := g.defaults[f]
	if b == "hexBinary" || g.cfg.FloatPlain && isFloat(b) {
		enc = "Text"
	}
	ws := f.Type != nil && f.Type.Builtin == "string" && f.Type.WhiteSpace() != "preserve"
	if b == "hexBinary" || isDefault || ws {
		dec = "Text"
	}
	return enc, dec, shape
}
