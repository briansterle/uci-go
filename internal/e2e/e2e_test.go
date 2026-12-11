package e2e

// End-to-end tests against the real UCI schema. For a message set they:
//
//  1. generate a Go package and compile it in a scratch module,
//  2. write sample XML for every message and check it with xmllint,
//  3. decode, Validate and re-encode each sample with the generated code,
//  4. check the re-encoded XML with xmllint, and
//  5. compare it element by element with the original sample.
//
// The schema comes from the open-arsenal/uci submodule. Set UCIGEN_SCHEMA to a
// schema directory or release zip to use another copy.

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/briansterle/uci-go/internal/gen"
	"github.com/briansterle/uci-go/internal/sample"
	"github.com/briansterle/uci-go/internal/xsd"
)

const xsiNS = "http://www.w3.org/2001/XMLSchema-instance"

// defaultSchema is the official release zip in the open-arsenal/uci submodule.
const defaultSchema = "../../third_party/uci/UCI Release Documentation - UCI Schema/03_UCI-STD-002_Rev6_UCI_Schema_v2_6-CDRL.zip"

var (
	extractOnce sync.Once
	extracted   string
	extractErr  error
)

// schemaDir returns a directory holding the UCI XSDs. A zip is unpacked once
// per test run, because xmllint needs the files on disk.
func schemaDir(t *testing.T) string {
	t.Helper()
	src := os.Getenv("UCIGEN_SCHEMA")
	if src == "" {
		src = defaultSchema
	}
	if _, err := os.Stat(src); err != nil {
		t.Skipf("UCI schema not found at %s; run: git submodule update --init", src)
	}
	if !strings.EqualFold(filepath.Ext(src), ".zip") {
		abs, _ := filepath.Abs(src)
		return abs
	}
	extractOnce.Do(func() { extracted, extractErr = unzip(src) })
	if extractErr != nil {
		t.Fatal(extractErr)
	}
	return extracted
}

func unzip(src string) (string, error) {
	dir, err := os.MkdirTemp("", "uci-schema-")
	if err != nil {
		return "", err
	}
	zr, err := zip.OpenReader(src)
	if err != nil {
		return "", err
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || strings.Contains(f.Name, "..") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", err
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return "", err
		}
		dst := filepath.Join(dir, filepath.Base(f.Name))
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			return "", err
		}
	}
	return dir, nil
}

func TestMain(m *testing.M) {
	code := m.Run()
	if extracted != "" {
		os.RemoveAll(extracted)
	}
	os.Exit(code)
}

func loadSchema(t *testing.T) *xsd.Schema {
	t.Helper()
	src := os.Getenv("UCIGEN_SCHEMA")
	if src == "" {
		src = defaultSchema
	}
	schemaDir(t) // skips when the schema is missing
	s, err := xsd.Load([]string{src}, xsd.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

const roundtripMain = `package main

import (
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"

	"rt/uci"
)

func main() {
	files, _ := filepath.Glob(filepath.Join(os.Args[1], "*.xml"))
	failed := 0
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			panic(err)
		}
		m, err := uci.DecodeMessage(data)
		if err == nil {
			err = validate(m)
		}
		if err == nil {
			err = sameAsStd(data, m)
		}
		var out []byte
		if err == nil {
			out, err = xml.MarshalIndent(m, "", "  ")
		}
		if err != nil {
			fmt.Printf("%s: %v\n", filepath.Base(f), err)
			failed++
			continue
		}
		out = append([]byte(xml.Header), out...)
		if err := os.WriteFile(filepath.Join(os.Args[2], filepath.Base(f)), out, 0o644); err != nil {
			panic(err)
		}
	}
	fmt.Printf("round-tripped %d of %d\n", len(files)-failed, len(files))
	if failed > 0 {
		os.Exit(1)
	}
}
`

const validateOn = `package main

import "rt/uci"

func validate(m uci.Message) error { return m.Validate() }
`

const validateOff = `package main

import "rt/uci"

func validate(uci.Message) error { return nil }
`

// sameAsCodec checks the generated codec against encoding/xml: decoding must
// produce the same value and encoding the same bytes.
const sameAsCodec = `package main

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"reflect"

	"rt/uci"
)

func sameAsStd(data []byte, m uci.Message) error {
	std := uci.NewMessage(m.MessageName())
	if err := xml.Unmarshal(data, std); err != nil {
		return fmt.Errorf("encoding/xml: %w", err)
	}
	if !reflect.DeepEqual(m, std) {
		return fmt.Errorf("DecodeMessage and xml.Unmarshal disagree")
	}
	fast, err := uci.EncodeMessage(m)
	if err != nil {
		return err
	}
	slow, err := xml.Marshal(m)
	if err != nil {
		return err
	}
	if !bytes.Equal(fast, slow) {
		i := 0
		for i < len(fast) && i < len(slow) && fast[i] == slow[i] {
			i++
		}
		return fmt.Errorf("EncodeMessage and xml.Marshal differ at byte %d: %q vs %q", i, tailAt(fast, i), tailAt(slow, i))
	}
	for _, ind := range [][2]string{{"", "  "}, {"> ", "\t"}, {"#", ""}} {
		fast, err := uci.EncodeMessageIndent(m, ind[0], ind[1])
		if err != nil {
			return err
		}
		slow, err := xml.MarshalIndent(m, ind[0], ind[1])
		if err != nil {
			return err
		}
		if !bytes.Equal(fast, slow) {
			i := 0
			for i < len(fast) && i < len(slow) && fast[i] == slow[i] {
				i++
			}
			return fmt.Errorf("EncodeMessageIndent(%q, %q) and xml.MarshalIndent differ at byte %d: %q vs %q", ind[0], ind[1], i, tailAt(fast, i), tailAt(slow, i))
		}
	}
	return nil
}

func tailAt(b []byte, i int) []byte {
	return b[max(0, i-40):min(len(b), i+40)]
}
`

const sameAsNoCodec = `package main

import "rt/uci"

func sameAsStd([]byte, uci.Message) error { return nil }
`

type e2e struct {
	t      *testing.T
	schema *xsd.Schema
	dir    string // scratch module root

	// set is the full closure, used for samples. The generated package may
	// prune parts of it.
	set *gen.Set
}

func newE2E(t *testing.T, s *xsd.Schema, msgs []string) *e2e {
	t.Helper()
	return newE2EWith(t, s, msgs, gen.Config{Package: "uci", MaxEnumConsts: -1}, nil)
}

func newE2EWith(t *testing.T, s *xsd.Schema, msgs []string, cfg gen.Config, exclude []string) *e2e {
	t.Helper()
	selected, err := gen.ResolveMessages(s, msgs, false)
	if err != nil {
		t.Fatal(err)
	}
	set := gen.Closure(selected)
	genSet, err := gen.ClosureExcluding(selected, exclude)
	if err != nil {
		t.Fatal(err)
	}
	files, err := gen.Generate(s, genSet, cfg)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	must(t, os.MkdirAll(filepath.Join(dir, "uci"), 0o755))
	must(t, os.MkdirAll(filepath.Join(dir, "roundtrip"), 0o755))
	must(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module rt\n\ngo 1.24\n"), 0o644))
	must(t, os.WriteFile(filepath.Join(dir, "roundtrip", "main.go"), []byte(roundtripMain), 0o644))
	vsrc := validateOn
	if cfg.NoValidate {
		vsrc = validateOff
	}
	must(t, os.WriteFile(filepath.Join(dir, "roundtrip", "validate.go"), []byte(vsrc), 0o644))
	csrc := sameAsCodec
	if cfg.NoCodec {
		csrc = sameAsNoCodec
	}
	must(t, os.WriteFile(filepath.Join(dir, "roundtrip", "codec.go"), []byte(csrc), 0o644))
	for name, src := range files {
		must(t, os.WriteFile(filepath.Join(dir, "uci", name), src, 0o644))
	}
	t.Logf("generated %d messages, %d types, %d slots, %d pruned", len(genSet.Messages), len(genSet.Types), len(genSet.Slots), len(genSet.Pruned))
	return &e2e{t: t, schema: s, dir: dir, set: set}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (e *e2e) run(name string, args ...string) string {
	e.t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = e.dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		e.t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, tail(string(out), 60))
	}
	return string(out)
}

func tail(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = append([]string{fmt.Sprintf("... %d lines omitted", len(lines)-n)}, lines[len(lines)-n:]...)
	}
	return strings.Join(lines, "\n")
}

// samples writes variants of every message in the set into dir/in.
func (e *e2e) samples(variants int) string {
	in := filepath.Join(e.dir, "in")
	must(e.t, os.MkdirAll(in, 0o755))
	for _, m := range e.set.Messages {
		for v := range variants {
			data, err := sample.Generate(m, e.set, sample.Options{Variant: v})
			if err != nil {
				e.t.Fatal(err)
			}
			must(e.t, os.WriteFile(filepath.Join(in, fmt.Sprintf("%s-%d.xml", m.Name.Local, v)), data, 0o644))
		}
	}
	return in
}

// xmllint validates every XML file in dir against the message schema.
func (e *e2e) xmllint(dir string) {
	e.t.Helper()
	e.xmllintSchema(dir, filepath.Join(schemaDir(e.t), "UCI_MessageDefinitions_v2_6_0.xsd"))
}

func (e *e2e) xmllintSchema(dir, xsdPath string) {
	e.t.Helper()
	if _, err := exec.LookPath("xmllint"); err != nil {
		e.t.Log("xmllint not installed; skipping XSD validation")
		return
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.xml"))
	// Batch to stay under argument limits.
	for len(files) > 0 {
		n := min(len(files), 400)
		args := append([]string{"--noout", "--schema", xsdPath}, files[:n]...)
		cmd := exec.Command("xmllint", args...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			e.t.Fatalf("xmllint rejected files in %s:\n%s", filepath.Base(dir), tail(grepFails(string(out)), 40))
		}
		files = files[n:]
	}
}

func grepFails(s string) string {
	var keep []string
	for _, l := range strings.Split(s, "\n") {
		if !strings.HasSuffix(l, " validates") {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "\n")
}

func (e *e2e) roundTrip(in string) string {
	out := filepath.Join(e.dir, "out")
	must(e.t, os.MkdirAll(out, 0o755))
	e.t.Log(strings.TrimSpace(e.run("go", "run", "./roundtrip", in, out)))
	return out
}

func (e *e2e) compare(in, out string) {
	e.t.Helper()
	files, _ := filepath.Glob(filepath.Join(in, "*.xml"))
	for _, f := range files {
		a, err := os.ReadFile(f)
		must(e.t, err)
		b, err := os.ReadFile(filepath.Join(out, filepath.Base(f)))
		must(e.t, err)
		ta, err := parseTree(a)
		must(e.t, err)
		tb, err := parseTree(b)
		must(e.t, err)
		if diff := diffTree(ta, tb, ta.name); diff != "" {
			e.t.Errorf("%s: round trip changed the document: %s", filepath.Base(f), diff)
		}
	}
}

// node is a namespace-resolved XML element. Only xsi:type is kept among
// attributes, with its prefix dropped; namespace declarations may legitimately
// move between equivalent documents.
type node struct {
	name     string
	xsiType  string
	text     string
	children []*node
}

func parseTree(data []byte) (*node, error) {
	d := xml.NewDecoder(bytes.NewReader(data))
	var stack []*node
	var root *node
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return root, nil
		}
		if err != nil {
			return nil, err
		}
		switch tk := tok.(type) {
		case xml.StartElement:
			n := &node{name: "{" + tk.Name.Space + "}" + tk.Name.Local}
			for _, a := range tk.Attr {
				if a.Name.Space == xsiNS && a.Name.Local == "type" {
					_, local, _ := strings.Cut(a.Value, ":")
					n.xsiType = local
				}
			}
			if len(stack) > 0 {
				p := stack[len(stack)-1]
				p.children = append(p.children, n)
			} else {
				root = n
			}
			stack = append(stack, n)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].text += string(tk)
			}
		}
	}
}

func diffTree(a, b *node, path string) string {
	if a.name != b.name {
		return fmt.Sprintf("%s: element %s became %s", path, a.name, b.name)
	}
	if a.xsiType != b.xsiType {
		return fmt.Sprintf("%s: xsi:type %q became %q", path, a.xsiType, b.xsiType)
	}
	if len(a.children) == 0 && len(b.children) == 0 && a.text != b.text {
		return fmt.Sprintf("%s: text %q became %q", path, a.text, b.text)
	}
	if len(a.children) != len(b.children) {
		return fmt.Sprintf("%s: %d children became %d", path, len(a.children), len(b.children))
	}
	for i := range a.children {
		if d := diffTree(a.children[i], b.children[i], path+"/"+localName(a.children[i].name)); d != "" {
			return d
		}
	}
	return ""
}

func localName(n string) string {
	_, l, _ := strings.Cut(n, "}")
	return l
}

func TestRoundTripSelectedMessages(t *testing.T) {
	s := loadSchema(t)
	e := newE2E(t, s, []string{"Entity", "PositionReport", "OpZone"})
	e.run("go", "vet", "./...")
	in := e.samples(4)
	e.xmllint(in)
	out := e.roundTrip(in)
	e.xmllint(out)
	e.compare(in, out)

	// Behavioral tests against the generated API.
	for _, f := range []string{"api_test.go", "codec_test.go"} {
		src, err := os.ReadFile(filepath.Join("testdata", f+".txt"))
		must(t, err)
		must(t, os.WriteFile(filepath.Join(e.dir, "uci", f), src, 0o644))
	}
	handbuilt := filepath.Join(e.dir, "handbuilt")
	must(t, os.MkdirAll(handbuilt, 0o755))
	cmd := exec.Command("go", "test", "./uci/")
	cmd.Dir = e.dir
	cmd.Env = append(os.Environ(), "SAMPLES="+in, "HANDBUILT="+handbuilt)
	if outp, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated API tests failed: %v\n%s", err, tail(string(outp), 60))
	}
	if files, _ := filepath.Glob(filepath.Join(handbuilt, "*.xml")); len(files) == 0 {
		t.Fatal("hand-built message was not written")
	}
	e.xmllint(handbuilt)
}

// TestCompactPruned generates a lean package (no validation, no docs, capped
// enum constants, plain floats, pruned subtrees) and round-trips samples
// built from the full closure through it.
func TestCompactPruned(t *testing.T) {
	s := loadSchema(t)
	cfg := gen.Config{Package: "uci", Docs: gen.DocsNone, NoValidate: true, MaxEnumConsts: 0, FloatPlain: true, Index: true}
	exclude := []string{"KinematicsType", "RelativePositionType", "EntitySignalSummaryType", "StrengthType", "DataLinkIdentifierPET", "OpZoneWeatherType", "PlatformStatusType", "IFF_*"}
	e := newE2EWith(t, s, []string{"Entity", "PositionReport", "OpZone"}, cfg, exclude)
	e.run("go", "vet", "./...")
	in := e.samples(4)
	e.xmllint(in)
	out := e.roundTrip(in)
	e.xmllint(out)
	e.compare(in, out)

	src, err := os.ReadFile("testdata/compact_test.go.txt")
	must(t, err)
	must(t, os.WriteFile(filepath.Join(e.dir, "uci", "compact_test.go"), src, 0o644))
	e.run("go", "test", "./uci/")
}

// TestCompactDocs checks that compact docs, validation and the encoding/xml
// fallback without codec.go still compile and round-trip.
func TestCompactDocs(t *testing.T) {
	s := loadSchema(t)
	cfg := gen.Config{Package: "uci", Docs: gen.DocsCompact, MaxEnumConsts: 40, Index: true, NoCodec: true}
	e := newE2EWith(t, s, []string{"Entity", "OpZone"}, cfg, nil)
	e.run("go", "vet", "./...")
	in := e.samples(2)
	out := e.roundTrip(in)
	e.compare(in, out)
}

// TestBenchmarks runs serialization benchmarks in a generated package when
// UCIGEN_BENCH names an output file. UCIGEN_BENCH_COUNT sets -count.
//
//	UCIGEN_BENCH=$PWD/bench.txt go test ./internal/e2e -run Benchmarks -v
func TestBenchmarks(t *testing.T) {
	outFile := os.Getenv("UCIGEN_BENCH")
	if outFile == "" {
		t.Skip("set UCIGEN_BENCH to an output file to run")
	}
	count := os.Getenv("UCIGEN_BENCH_COUNT")
	if count == "" {
		count = "1"
	}
	s := loadSchema(t)
	e := newE2E(t, s, []string{"Entity", "PositionReport", "OpZone"})
	in := e.samples(2)
	for _, f := range []string{"bench_test.go.txt", "bench_fast_test.go.txt"} {
		src, err := os.ReadFile(filepath.Join("testdata", f))
		if os.IsNotExist(err) {
			src, err = os.ReadFile("testdata/bench_none_test.go.txt")
		}
		must(t, err)
		must(t, os.WriteFile(filepath.Join(e.dir, "uci", strings.TrimSuffix(f, ".txt")), src, 0o644))
	}
	cmd := exec.Command("go", "test", "-run=^$", "-bench=.", "-benchmem", "-count="+count, "./uci/")
	cmd.Dir = e.dir
	cmd.Env = append(os.Environ(), "SAMPLES="+in)
	out, err := cmd.CombinedOutput()
	must(t, os.WriteFile(outFile, out, 0o644))
	if err != nil {
		t.Fatalf("benchmarks failed: %v\n%s", err, tail(string(out), 40))
	}
	t.Log("\n" + string(out))
}

// TestLegacySchema covers constructs outside the USSDS that are still valid XSD: element
// defaults, whiteSpace facets and direct xs:string elements.
func TestLegacySchema(t *testing.T) {
	const path = "testdata/legacy.xsd"
	s, err := xsd.Load([]string{path}, xsd.Options{})
	must(t, err)
	e := newE2E(t, s, []string{"Legacy"})
	in := e.samples(2)
	e.xmllintSchema(in, path)
	out := e.roundTrip(in)
	e.xmllintSchema(out, path)
	e.compare(in, out)

	src, err := os.ReadFile("testdata/legacy_test.go.txt")
	must(t, err)
	must(t, os.WriteFile(filepath.Join(e.dir, "uci", "legacy_test.go"), src, 0o644))
	e.run("go", "vet", "./...")
	e.run("go", "test", "./uci/")
}

// TestRoundTripAllMessages generates the entire schema (every message and
// type) and round-trips two variants of every message.
func TestRoundTripAllMessages(t *testing.T) {
	if testing.Short() {
		t.Skip("slow: compiles the whole schema")
	}
	s := loadSchema(t)
	var all []string
	for _, m := range s.Messages {
		all = append(all, m.Name.Local)
	}
	e := newE2E(t, s, all)
	in := e.samples(2)
	e.xmllint(in)
	out := e.roundTrip(in)
	e.xmllint(out)
	e.compare(in, out)
}
