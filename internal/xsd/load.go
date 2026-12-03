package xsd

import (
	"archive/zip"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Options controls schema loading.
type Options struct {
	// SearchDirs are extra directories or .zip archives used to resolve
	// xs:include and xs:import locations that do not exist relative to the
	// including file. Lookup in these is by file name only.
	SearchDirs []string
}

type file struct {
	path     string
	raw      *rawSchema
	prefixes map[string]string // prefix -> namespace; "" is the default namespace
}

type loader struct {
	opts   Options
	files  []*file
	seen   map[string]bool
	byBase map[string]string // file name -> absolute path, from search dirs
	zipped map[string][]byte // virtual path "<abs zip>/<entry>" -> contents
	viol   []Violation

	schema *Schema
	raws   map[*Type]any // *rawComplex or *rawSimple
	ctx    map[*Type]*file
	state  map[*Type]int // 0 unresolved, 1 resolving, 2 done
}

// Load parses the given XSD files, directories and .zip archives (every *.xsd
// inside), follows their includes and imports, and returns the resolved model.
// A .zip is treated like a directory, so the official UCI schema release can
// be read without unpacking it.
func Load(inputs []string, opts Options) (*Schema, error) {
	l := &loader{
		opts:   opts,
		seen:   map[string]bool{},
		byBase: map[string]string{},
		zipped: map[string][]byte{},
		schema: &Schema{Types: map[QName]*Type{}, byName: map[string]*Message{}},
		raws:   map[*Type]any{},
		ctx:    map[*Type]*file{},
		state:  map[*Type]int{},
	}

	var paths []string
	dirs := append([]string(nil), opts.SearchDirs...)
	for _, in := range inputs {
		st, err := os.Stat(in)
		if err != nil {
			return nil, err
		}
		if st.IsDir() || isZip(in) {
			m, err := l.listXSD(in)
			if err != nil {
				return nil, err
			}
			if len(m) == 0 {
				return nil, fmt.Errorf("%s: no .xsd files", in)
			}
			paths = append(paths, m...)
			dirs = append(dirs, in)
		} else {
			paths = append(paths, in)
			dirs = append(dirs, filepath.Dir(in))
		}
	}
	for _, d := range dirs {
		m, err := l.listXSD(d)
		if err != nil {
			return nil, err
		}
		for _, p := range m {
			if _, ok := l.byBase[filepath.Base(p)]; !ok {
				l.byBase[filepath.Base(p)] = p
			}
		}
	}

	for _, p := range paths {
		if err := l.parse(p); err != nil {
			return nil, err
		}
	}
	l.declare()
	for _, t := range sortedTypes(l.schema.Types) {
		l.resolve(t)
	}
	l.messages()
	l.postChecks()

	if len(l.viol) > 0 {
		return nil, &ProfileError{Violations: l.viol}
	}
	return l.schema, nil
}

func (l *loader) parse(path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if l.seen[abs] {
		return nil
	}
	l.seen[abs] = true

	data, err := l.read(abs)
	if err != nil {
		return err
	}
	raw := &rawSchema{}
	if err := xml.Unmarshal(data, raw); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	f := &file{path: abs, raw: raw, prefixes: map[string]string{}}
	for _, a := range raw.Attrs {
		switch {
		case a.Name.Space == "xmlns":
			f.prefixes[a.Name.Local] = a.Value
		case a.Name.Space == "" && a.Name.Local == "xmlns":
			f.prefixes[""] = a.Value
		}
	}
	l.files = append(l.files, f)

	for _, o := range unexpected(raw.Other) {
		l.violate(f, "schema", "SCH-000751", "unsupported top-level construct xs:%s", o.XMLName.Local)
	}
	for _, a := range raw.Attributes {
		if a.Name != "version" {
			l.violate(f, "attribute "+a.Name, "SCH-000590", "only the global attribute 'version' is allowed")
		}
	}
	for _, inc := range append(append([]rawInclude(nil), raw.Includes...), raw.Imports...) {
		p, err := l.locate(abs, inc.SchemaLocation)
		if err != nil {
			return err
		}
		if err := l.parse(p); err != nil {
			return err
		}
	}
	return nil
}

// locate resolves a schemaLocation relative to the including file, then by
// file name in the search directories.
func (l *loader) locate(from, loc string) (string, error) {
	p := filepath.Join(filepath.Dir(from), filepath.FromSlash(loc))
	if l.exists(p) {
		return p, nil
	}
	if p, ok := l.byBase[filepath.Base(loc)]; ok {
		return p, nil
	}
	return "", fmt.Errorf("%s: cannot find included schema %q (pass its directory with -I)", from, loc)
}

func isZip(p string) bool { return strings.EqualFold(filepath.Ext(p), ".zip") }

// listXSD returns the absolute paths of the .xsd files in a directory or
// .zip archive, sorted. Zip entries get virtual paths under the archive path.
func (l *loader) listXSD(dir string) ([]string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if !isZip(abs) {
		m, _ := filepath.Glob(filepath.Join(abs, "*.xsd"))
		sort.Strings(m)
		return m, nil
	}
	zr, err := zip.OpenReader(abs)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	var out []string
	for _, zf := range zr.File {
		if zf.FileInfo().IsDir() || !strings.EqualFold(filepath.Ext(zf.Name), ".xsd") {
			continue
		}
		rc, err := zf.Open()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", dir, zf.Name, err)
		}
		vp := filepath.Join(abs, filepath.FromSlash(zf.Name))
		l.zipped[vp] = data
		out = append(out, vp)
	}
	sort.Strings(out)
	return out, nil
}

func (l *loader) exists(p string) bool {
	if _, ok := l.zipped[p]; ok {
		return true
	}
	_, err := os.Stat(p)
	return err == nil
}

func (l *loader) read(p string) ([]byte, error) {
	if data, ok := l.zipped[p]; ok {
		return data, nil
	}
	return os.ReadFile(p)
}

func (l *loader) violate(f *file, where, cert, format string, args ...any) {
	l.viol = append(l.viol, Violation{File: filepath.Base(f.path), Where: where, CERT: cert, Msg: fmt.Sprintf(format, args...)})
}

func (l *loader) qname(f *file, s string) QName {
	prefix, local := "", s
	if i := strings.IndexByte(s, ':'); i >= 0 {
		prefix, local = s[:i], s[i+1:]
	}
	return QName{Space: f.prefixes[prefix], Local: local}
}

// splitAttrs returns the uci:version value and the names of attributes that
// are neither the version attribute nor namespace declarations.
func splitAttrs(attrs []xml.Attr) (version string, unknown []string) {
	for _, a := range attrs {
		switch {
		case a.Name.Local == "version" && a.Name.Space != "":
			version = a.Value
		case a.Name.Space == "xmlns" || a.Name.Local == "xmlns":
		default:
			unknown = append(unknown, a.Name.Local)
		}
	}
	return version, unknown
}

func (l *loader) declare() {
	for _, f := range l.files {
		tns := f.raw.TargetNamespace
		for i := range f.raw.ComplexTypes {
			rc := &f.raw.ComplexTypes[i]
			l.add(f, &Type{Name: QName{tns, rc.Name}, File: f.path}, rc)
		}
		for i := range f.raw.SimpleTypes {
			rs := &f.raw.SimpleTypes[i]
			l.add(f, &Type{Name: QName{tns, rs.Name}, Simple: true, File: f.path}, rs)
		}
	}
}

func (l *loader) add(f *file, t *Type, raw any) {
	if t.Name.Local == "" {
		l.violate(f, "type", "SCH-000220", "global type without a name")
		return
	}
	if prev, ok := l.schema.Types[t.Name]; ok {
		l.violate(f, t.Name.Local, "", "type declared twice (also in %s)", filepath.Base(prev.File))
		return
	}
	l.schema.Types[t.Name] = t
	l.raws[t] = raw
	l.ctx[t] = f
}

func (l *loader) resolve(t *Type) {
	switch l.state[t] {
	case 2:
		return
	case 1:
		l.violate(l.ctx[t], t.Name.Local, "", "circular type derivation")
		return
	}
	l.state[t] = 1
	defer func() { l.state[t] = 2 }()

	if t.Simple {
		l.resolveSimple(t, l.raws[t].(*rawSimple))
	} else {
		l.resolveComplex(t, l.raws[t].(*rawComplex))
	}
}

// lookup resolves a type reference. It returns the built-in local name when
// the reference is to an XSD built-in.
func (l *loader) lookup(f *file, where, ref string) (*Type, string, bool) {
	if ref == "" {
		l.violate(f, where, "SCH-000564", "missing type attribute")
		return nil, "", false
	}
	q := l.qname(f, ref)
	if q.Space == XSNS {
		if !AllowedBuiltins[q.Local] {
			l.violate(f, where, "SCH-000752", "built-in type xs:%s is not allowed", q.Local)
			return nil, "", false
		}
		return nil, q.Local, true
	}
	t, ok := l.schema.Types[q]
	if !ok {
		l.violate(f, where, "", "unresolved type %s", ref)
		return nil, "", false
	}
	return t, "", true
}

func (l *loader) resolveSimple(t *Type, r *rawSimple) {
	f := l.ctx[t]
	where := t.Name.Local
	t.Doc = r.Annotation.docs()
	var unknown []string
	t.Version, unknown = splitAttrs(r.Attrs)
	for _, a := range unknown {
		if a != "name" {
			l.violate(f, where, "SCH-009995", "unexpected attribute %q", a)
		}
	}
	for _, o := range unexpected(r.Other) {
		l.violate(f, where, "SCH-000751", "xs:%s is not allowed in a simpleType", o.XMLName.Local)
	}
	rr := r.Restriction
	if rr == nil {
		return
	}
	for _, o := range unexpected(rr.Other) {
		l.violate(f, where, "SCH-003533", "facet xs:%s is not supported", o.XMLName.Local)
	}
	base, builtin, ok := l.lookup(f, where, rr.Base)
	if !ok {
		return
	}
	if base != nil {
		if !base.Simple {
			l.violate(f, where, "", "simpleType restricts complexType %s", base.Name.Local)
			return
		}
		l.resolve(base)
		t.SimpleBase = base
		t.Builtin = base.Builtin
	} else {
		t.Builtin = builtin
	}
	if rr.WhiteSpace != nil {
		switch v := rr.WhiteSpace.Value; v {
		case "preserve", "replace", "collapse":
			t.Facets.WhiteSpace = v
		default:
			l.violate(f, where, "", "bad whiteSpace value %q", v)
		}
	}
	for _, e := range rr.Enumerations {
		t.Enums = append(t.Enums, Enum{Value: e.Value, Doc: e.Annotation.docs()})
	}
	for _, p := range rr.Patterns {
		t.Facets.Patterns = append(t.Facets.Patterns, p.Value)
	}
	intFacet := func(name string, fc *rawFacet) *int {
		if fc == nil {
			return nil
		}
		n, err := strconv.Atoi(fc.Value)
		if err != nil || n < 0 {
			l.violate(f, where, "", "bad %s value %q", name, fc.Value)
			return nil
		}
		return &n
	}
	t.Facets.Length = intFacet("length", rr.Length)
	t.Facets.MinLength = intFacet("minLength", rr.MinLength)
	t.Facets.MaxLength = intFacet("maxLength", rr.MaxLength)
	numFacet := func(name string, fc *rawFacet) *string {
		if fc == nil {
			return nil
		}
		if _, err := strconv.ParseFloat(fc.Value, 64); err != nil {
			l.violate(f, where, "", "bad %s value %q", name, fc.Value)
			return nil
		}
		v := fc.Value
		return &v
	}
	t.Facets.MinInclusive = numFacet("minInclusive", rr.MinInclusive)
	t.Facets.MaxInclusive = numFacet("maxInclusive", rr.MaxInclusive)
	t.Facets.MinExclusive = numFacet("minExclusive", rr.MinExclusive)
	t.Facets.MaxExclusive = numFacet("maxExclusive", rr.MaxExclusive)
}

func (l *loader) resolveComplex(t *Type, r *rawComplex) {
	f := l.ctx[t]
	where := t.Name.Local
	t.Doc = r.Annotation.docs()
	t.Abstract = r.Abstract == "true"
	var unknown []string
	t.Version, unknown = splitAttrs(r.Attrs)
	for _, a := range unknown {
		if a == "mixed" {
			l.violate(f, where, "SCH-000769", "mixed content is not allowed")
		} else {
			l.violate(f, where, "SCH-009995", "unexpected attribute %q", a)
		}
	}
	for _, o := range unexpected(r.Other) {
		cert := "SCH-000751"
		if o.XMLName.Local == "simpleContent" {
			cert = "SCH-000775"
		}
		l.violate(f, where, cert, "xs:%s is not allowed in a complexType", o.XMLName.Local)
	}

	seq, choice := r.Sequence, r.Choice
	if cc := r.ComplexContent; cc != nil {
		if seq != nil || choice != nil {
			l.violate(f, where, "", "complexContent mixed with a direct compositor")
		}
		if _, unk := splitAttrs(cc.Attrs); len(unk) > 0 {
			l.violate(f, where, "SCH-000769", "unexpected complexContent attributes %v", unk)
		}
		for _, o := range unexpected(cc.Other) {
			l.violate(f, where, "SCH-000781", "complexContent xs:%s is not allowed", o.XMLName.Local)
		}
		ext := cc.Extension
		if ext == nil {
			return
		}
		if _, unk := splitAttrs(ext.Attrs); len(unk) > 0 {
			l.violate(f, where, "SCH-009997", "unexpected extension attributes %v", unk)
		}
		for _, o := range unexpected(ext.Other) {
			l.violate(f, where, "SCH-000751", "xs:%s is not allowed in an extension", o.XMLName.Local)
		}
		base, _, ok := l.lookup(f, where, ext.Base)
		if ok {
			if base == nil || base.Simple {
				l.violate(f, where, "SCH-000775", "complexType extends a simple type")
			} else {
				l.resolve(base)
				t.Base = base
				base.Derived = append(base.Derived, t)
			}
		}
		seq, choice = ext.Sequence, ext.Choice
	}

	var g *rawGroup
	switch {
	case seq != nil && choice != nil:
		l.violate(f, where, "SCH-000744", "both sequence and choice")
		return
	case seq != nil:
		t.Compositor, g = CompSequence, seq
	case choice != nil:
		t.Compositor, g = CompChoice, choice
	default:
		return
	}
	if len(g.Attrs) > 0 {
		cert := "SCH-003081"
		if t.Compositor == CompChoice {
			cert = "SCH-000651"
		}
		l.violate(f, where, cert, "compositor must not have attributes")
	}
	for _, o := range unexpected(g.Other) {
		l.violate(f, where, "SCH-000744", "nested xs:%s is not allowed", o.XMLName.Local)
	}
	for i := range g.Elements {
		if fl := l.field(f, t, &g.Elements[i]); fl != nil {
			t.Fields = append(t.Fields, fl)
		}
	}
}

func (l *loader) field(f *file, t *Type, e *rawElement) *Field {
	where := t.Name.Local + "." + e.Name
	if e.Name == "" {
		l.violate(f, t.Name.Local, "SCH-000215", "unnamed element")
		return nil
	}
	_, unknown := splitAttrs(e.Attrs)
	for _, a := range unknown {
		l.violate(f, where, "SCH-009996", "unexpected element attribute %q", a)
	}
	if len(e.Other) > 0 {
		l.violate(f, where, "SCH-000564", "anonymous type definitions are not allowed")
		return nil
	}
	fl := &Field{Name: e.Name, Doc: e.Annotation.docs(), Min: 1, Max: 1}
	if e.MinOccurs != "" {
		n, err := strconv.Atoi(e.MinOccurs)
		if err != nil || n < 0 {
			l.violate(f, where, "", "bad minOccurs %q", e.MinOccurs)
			return nil
		}
		fl.Min = n
	}
	switch e.MaxOccurs {
	case "":
	case "unbounded":
		fl.Max = Unbounded
	default:
		n, err := strconv.Atoi(e.MaxOccurs)
		if err != nil || n < 1 {
			l.violate(f, where, "", "bad maxOccurs %q", e.MaxOccurs)
			return nil
		}
		fl.Max = n
	}
	if fl.Max != Unbounded && fl.Min > fl.Max {
		l.violate(f, where, "", "minOccurs > maxOccurs")
	}
	if t.Compositor == CompChoice && fl.Min == 0 {
		l.violate(f, where, "SCH-000651", "choice items must not be optional")
	}
	typ, builtin, ok := l.lookup(f, where, e.Type)
	if !ok {
		return nil
	}
	if typ != nil {
		l.resolve(typ)
		if e.Default != nil && !typ.Simple {
			l.violate(f, where, "SCH-009996", "default on an element with complex content")
		}
	}
	fl.Default = e.Default
	fl.Type, fl.Builtin = typ, builtin
	return fl
}

func (l *loader) messages() {
	s := l.schema
	for _, f := range l.files {
		for i := range f.raw.Elements {
			e := &f.raw.Elements[i]
			version, unknown := splitAttrs(e.Attrs)
			for _, a := range unknown {
				l.violate(f, e.Name, "SCH-009994", "unexpected message attribute %q", a)
			}
			if len(e.Other) > 0 {
				l.violate(f, e.Name, "SCH-000564", "anonymous message type")
				continue
			}
			typ, _, ok := l.lookup(f, e.Name, e.Type)
			if !ok {
				continue
			}
			if typ == nil || typ.Simple {
				l.violate(f, e.Name, "SCH-000802", "message type must be a complexType")
				continue
			}
			m := &Message{
				Name:    QName{f.raw.TargetNamespace, e.Name},
				Type:    typ,
				Doc:     e.Annotation.docs(),
				Version: version,
				File:    f.path,
			}
			for _, d := range m.Doc {
				d = strings.TrimSpace(d)
				if p, ok := strings.CutPrefix(d, "UCI_PRIMITIVE:"); ok {
					m.Primitive = strings.TrimSuffix(strings.TrimSpace(p), ".")
				}
			}
			if prev, dup := s.byName[e.Name]; dup {
				l.violate(f, e.Name, "", "message declared twice (also in %s)", filepath.Base(prev.File))
				continue
			}
			s.byName[e.Name] = m
			s.Messages = append(s.Messages, m)
			if s.Namespace == "" {
				s.Namespace, s.Version = f.raw.TargetNamespace, f.raw.Version
			}
		}
	}
	sort.Slice(s.Messages, func(i, j int) bool { return s.Messages[i].Name.Local < s.Messages[j].Name.Local })
}

func (l *loader) postChecks() {
	for _, t := range sortedTypes(l.schema.Types) {
		f := l.ctx[t]
		sort.Slice(t.Derived, func(i, j int) bool { return t.Derived[i].Name.Local < t.Derived[j].Name.Local })
		if t.Simple {
			continue
		}
		if t.Compositor == CompChoice {
			if len(t.Derived) > 0 {
				l.violate(f, t.Name.Local, "SCH-000685", "choice types must not be extended")
			}
			for _, a := range t.Ancestors() {
				if !a.Abstract || len(a.Fields) > 0 {
					l.violate(f, t.Name.Local, "SCH-000687", "choice type derives from non-empty or concrete %s", a.Name.Local)
				}
			}
		}
		names := map[string]bool{}
		for _, fl := range t.AllFields() {
			if names[fl.Name] {
				l.violate(f, t.Name.Local, "SCH-002404", "element name %q repeats (including inherited elements)", fl.Name)
			}
			names[fl.Name] = true
		}
	}
}

// unexpected drops xs:annotation, which XSD allows inside every construct.
func unexpected(others []rawAny) []rawAny {
	var out []rawAny
	for _, o := range others {
		if o.XMLName.Local != "annotation" {
			out = append(out, o)
		}
	}
	return out
}

func sortedTypes(m map[QName]*Type) []*Type {
	out := make([]*Type, 0, len(m))
	for _, t := range m {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name.Local != out[j].Name.Local {
			return out[i].Name.Local < out[j].Name.Local
		}
		return out[i].Name.Space < out[j].Name.Space
	})
	return out
}
