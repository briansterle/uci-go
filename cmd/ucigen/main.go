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
	docs := fs.Bool("docs", true, "copy schema annotations into doc comments")
	fs.Parse(args)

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
	set := gen.Closure(selected)

	if *pkg == "" {
		abs, _ := filepath.Abs(*out)
		*pkg = strings.ToLower(strings.Map(func(r rune) rune {
			if r == '-' || r == '.' {
				return -1
			}
			return r
		}, filepath.Base(abs)))
	}
	files, err := gen.Generate(s, set, gen.Config{
		Package: *pkg,
		Docs:    *docs,
		Command: "ucigen " + strings.Join(genArgsForHeader(args), " "),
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
	fmt.Fprintf(os.Stderr, "ucigen: %d message(s), %d type(s), %d polymorphic slot(s) -> %s\n",
		len(set.Messages), len(set.Types), len(set.Slots), *out)
	return nil
}

// genArgsForHeader drops absolute schema paths from the recorded command so
// generated files do not depend on the machine they were built on.
func genArgsForHeader(args []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if (a == "-schema" || a == "-I" || a == "-out") && i+1 < len(args) {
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
	fs.Parse(args)
	s, err := sf.load()
	if err != nil {
		return err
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
