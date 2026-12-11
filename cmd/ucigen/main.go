// Command ucigen generates Go types from the UCI XSD schema for a chosen set
// of messages (a UCI Message Set).
//
// Usage:
//
//	ucigen gen    -schema SCHEMA -messages Entity,OpZone -out ./gen/uci [-pkg uci] [-pairs]
//	ucigen list   -schema SCHEMA [-match Entity]
//	ucigen sample -schema SCHEMA -message Entity [-messages ...] [-variant N]
//
// SCHEMA is an XSD file, a directory of XSDs, or the official release .zip.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/briansterle/uci-go/internal/gen"
	"github.com/briansterle/uci-go/internal/sample"
	"github.com/briansterle/uci-go/internal/xsd"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "gen":
		err = runGen(os.Args[2:])
	case "list":
		err = runList(os.Args[2:])
	case "sample":
		err = runSample(os.Args[2:])
	case "-h", "-help", "--help", "help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", os.Args[1])
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "ucigen:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `ucigen generates Go types from the UCI XSD schema.

Commands:
  gen     generate a Go package for a set of messages
  list    list the messages in the schema
  sample  write a sample XML instance of a message

Run "ucigen <command> -h" for flags.
`)
	os.Exit(2)
}

// listFlag collects a repeatable, comma-separated flag.
type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }

func (l *listFlag) Set(v string) error {
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			*l = append(*l, s)
		}
	}
	return nil
}

type schemaFlags struct {
	schemas listFlag
	include listFlag
}

func (s *schemaFlags) register(fs *flag.FlagSet) {
	fs.Var(&s.schemas, "schema", "XSD file, directory of XSDs, or schema release .zip (repeatable)")
	fs.Var(&s.include, "I", "directory or .zip searched by file name for included schemas (repeatable)")
}

func (s *schemaFlags) load() (*xsd.Schema, error) {
	if len(s.schemas) == 0 {
		return nil, errors.New("-schema is required")
	}
	return xsd.Load(s.schemas, xsd.Options{SearchDirs: s.include})
}

// readMessageFile reads message names, one or more per line, with # comments.
func readMessageFile(path string, into *listFlag) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line, _, _ := strings.Cut(sc.Text(), "#")
		for _, w := range strings.FieldsFunc(line, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
			_ = into.Set(w)
		}
	}
	return sc.Err()
}

func runGen(args []string) error {
	fs := flag.NewFlagSet("gen", flag.ExitOnError)
	var sf schemaFlags
	sf.register(fs)
	var msgs listFlag
	fs.Var(&msgs, "messages", "comma-separated message names (repeatable)")
	msgFile := fs.String("messages-file", "", "file listing message names, one per line, # comments allowed")
	all := fs.Bool("all", false, "generate every message in the schema")
	pairs := fs.Bool("pairs", false, "add the partner of Command-2, ActionRequest-2 and DataRequest-2 messages")
	out := fs.String("out", "", "output directory (required)")
	pkg := fs.String("pkg", "", "Go package name (default: base name of -out)")
	docs := fs.String("docs", "full", "doc comments from schema annotations: full, compact or none (true and false also work)")
	validate := fs.String("validate", "full", "Validate methods: full or none")
	maxConsts := fs.Int("max-enum-consts", -1, "omit the constants of enums with more values than this; -1 keeps all")
	floatFmt := fs.String("float-format", "default", "float encoding: default (Go's %g) or plain (no exponents, INF for infinities)")
	codec := fs.Bool("codec", true, "generate the XML codec (codec.go); false falls back to encoding/xml")
	index := fs.Bool("index", false, "write TYPES.txt, a one-line-per-field index of the package")
	preset := fs.String("preset", "", "llm: -docs=none -max-enum-consts=40 -index, unless set explicitly")
	var exclude listFlag
	fs.Var(&exclude, "exclude-types", "glob patterns of complex types whose optional fields hold RawXML (repeatable)")
	pruneFile := fs.String("prune-file", "", "file of -exclude-types patterns, # comments allowed")
	fs.Parse(args)

	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	switch *preset {
	case "":
	case "llm":
		if !set["docs"] {
			*docs = "none"
		}
		if !set["max-enum-consts"] {
			*maxConsts = 40
		}
		if !set["index"] {
			*index = true
		}
	default:
		return fmt.Errorf("unknown preset %q; want llm", *preset)
	}
	docMode, err := gen.ParseDocMode(*docs)
	if err != nil {
		return err
	}
	if *validate != "full" && *validate != "none" {
		return fmt.Errorf("unknown validate mode %q; want full or none", *validate)
	}
	if *floatFmt != "default" && *floatFmt != "plain" {
		return fmt.Errorf("unknown float format %q; want default or plain", *floatFmt)
	}
	if *pruneFile != "" {
		if err := readMessageFile(*pruneFile, &exclude); err != nil {
			return err
		}
	}

	if *out == "" {
		return errors.New("-out is required")
	}
	if *msgFile != "" {
		if err := readMessageFile(*msgFile, &msgs); err != nil {
			return err
		}
	}
	s, err := sf.load()
	if err != nil {
		return err
	}
	if *all {
		msgs = nil
		for _, m := range s.Messages {
			msgs = append(msgs, m.Name.Local)
		}
	}
	if len(msgs) == 0 {
		return errors.New("no messages selected; use -messages, -messages-file or -all")
	}
	selected, err := gen.ResolveMessages(s, msgs, *pairs)
	if err != nil {
		return err
	}
	closure, err := gen.ClosureExcluding(selected, exclude)
	if err != nil {
		return err
	}

	if *pkg == "" {
		abs, _ := filepath.Abs(*out)
		*pkg = strings.ToLower(strings.Map(func(r rune) rune {
			if r == '-' || r == '.' {
				return -1
			}
			return r
		}, filepath.Base(abs)))
	}
	files, err := gen.Generate(s, closure, gen.Config{
		Package:       *pkg,
		Docs:          docMode,
		NoValidate:    *validate == "none",
		MaxEnumConsts: *maxConsts,
		FloatPlain:    *floatFmt == "plain",
		Index:         *index,
		NoCodec:       !*codec,
		Command:       "ucigen " + strings.Join(genArgsForHeader(args), " "),
	})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		return err
	}
	for name, src := range files {
		if err := os.WriteFile(filepath.Join(*out, name), src, 0o644); err != nil {
			return err
		}
	}
	if err := removeStale(*out, files); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "ucigen: %d message(s), %d type(s), %d polymorphic slot(s), %d pruned -> %s\n",
		len(closure.Messages), len(closure.Types), len(closure.Slots), len(closure.Pruned), *out)
	return nil
}

// generatedFiles are the files gen may write. Ones a run does not write are
// removed, so switching flags does not leave stale declarations behind.
var generatedFiles = []string{"messages.go", "types.go", "simple.go", "codelists.go", "validate.go", "codec.go", "poly.go", "runtime.go", "TYPES.txt"}

func removeStale(dir string, files map[string][]byte) error {
	for _, name := range generatedFiles {
		if _, ok := files[name]; ok {
			continue
		}
		err := os.Remove(filepath.Join(dir, name))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// genArgsForHeader drops absolute schema paths from the recorded command so
// generated files do not depend on the machine they were built on.
func genArgsForHeader(args []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if (a == "-schema" || a == "-I" || a == "-out" || a == "-prune-file") && i+1 < len(args) {
			out = append(out, a, filepath.Base(args[i+1]))
			i++
			continue
		}
		out = append(out, a)
	}
	return out
}

func runList(args []string) error {
	fs := flag.NewFlagSet("list", flag.ExitOnError)
	var sf schemaFlags
	sf.register(fs)
	match := fs.String("match", "", "only list messages whose name contains this text")
	var msgs listFlag
	fs.Var(&msgs, "messages", "with -closure-breakdown, the message set to analyze")
	breakdown := fs.Bool("closure-breakdown", false, "rank the types -exclude-types could prune from the -messages closure")
	top := fs.Int("top", 30, "with -closure-breakdown, how many types to show; 0 shows all")
	fs.Parse(args)
	s, err := sf.load()
	if err != nil {
		return err
	}
	if *breakdown {
		if len(msgs) == 0 {
			return errors.New("-closure-breakdown needs -messages")
		}
		selected, err := gen.ResolveMessages(s, msgs, false)
		if err != nil {
			return err
		}
		total := len(gen.Closure(selected).Types)
		cands := gen.PruneCandidates(selected)
		if *top > 0 && len(cands) > *top {
			cands = cands[:*top]
		}
		w := bufio.NewWriter(os.Stdout)
		defer w.Flush()
		fmt.Fprintf(w, "%d types in the closure. Excluding one type alone removes:\n", total)
		for _, c := range cands {
			fmt.Fprintf(w, "%5d  %s\n", c.Removed, c.Type.Name.Local)
		}
		return nil
	}
	w := bufio.NewWriter(os.Stdout)
	defer w.Flush()
	for _, m := range s.Messages {
		if *match != "" && !strings.Contains(strings.ToLower(m.Name.Local), strings.ToLower(*match)) {
			continue
		}
		set := gen.Closure([]*xsd.Message{m})
		fmt.Fprintf(w, "%-55s %-16s %5d types\n", m.Name.Local, m.Primitive, len(set.Types))
	}
	return nil
}

func runSample(args []string) error {
	fs := flag.NewFlagSet("sample", flag.ExitOnError)
	var sf schemaFlags
	sf.register(fs)
	msg := fs.String("message", "", "message to generate (required)")
	var msgs listFlag
	fs.Var(&msgs, "messages", "message set whose closure limits polymorphic choices (default: -message)")
	variant := fs.Int("variant", 0, "selects choice branches, enum values and derived types")
	out := fs.String("out", "", "output file (default: stdout)")
	fs.Parse(args)
	if *msg == "" {
		return errors.New("-message is required")
	}
	s, err := sf.load()
	if err != nil {
		return err
	}
	if len(msgs) == 0 {
		msgs = listFlag{*msg}
	}
	selected, err := gen.ResolveMessages(s, msgs, false)
	if err != nil {
		return err
	}
	m := s.Message(*msg)
	if m == nil {
		return fmt.Errorf("unknown message %q", *msg)
	}
	data, err := sample.Generate(m, gen.Closure(selected), sample.Options{Variant: *variant})
	if err != nil {
		return err
	}
	if *out == "" {
		_, err = os.Stdout.Write(data)
		return err
	}
	return os.WriteFile(*out, data, 0o644)
}
