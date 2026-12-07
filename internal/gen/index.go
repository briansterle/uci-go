package gen

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/briansterle/uci-go/internal/xsd"
)

// indexEnumMax is the largest enum whose values TYPES.txt lists.
const indexEnumMax = 12

// index renders TYPES.txt, a compact map of the package for readers that
// should not load the Go files.
func (g *generator) index() []byte {
	var b bytes.Buffer
	var msgs []string
	for _, m := range g.set.Messages {
		msgs = append(msgs, m.Name.Local)
	}
	fmt.Fprintf(&b, "# Package %s: UCI schema %s, messages %s.\n", g.cfg.Package, g.schema.Version, strings.Join(msgs, ", "))
	b.WriteString("# A field line is `Name Type`. *T is optional and []T repeats. Poly[XValue]\n")
	b.WriteString("# holds any type listed under X. RawXML holds a pruned element unparsed.\n")
	b.WriteString("# `T : Base` embeds Base. A choice struct needs exactly one field set.\n\n")

	for _, m := range g.set.Messages {
		fmt.Fprintf(&b, "message %s = %s\n", ident(m.Name.Local), g.names[m.Type])
	}
	b.WriteString("\n")

	for _, t := range g.set.Types {
		if t.Simple {
			continue
		}
		head := g.names[t]
		if t.Base != nil {
			head += " : " + g.names[t.Base]
		}
		var tags []string
		if t.Abstract {
			tags = append(tags, "abstract")
		}
		if t.Compositor == xsd.CompChoice {
			tags = append(tags, "choice")
		}
		if len(tags) > 0 {
			head += " (" + strings.Join(tags, ", ") + ")"
		}
		b.WriteString(head + "\n")
		if g.set.IsSlot(t) {
			var impls []string
			for _, d := range g.set.Impls(t) {
				impls = append(impls, g.names[d])
			}
			fmt.Fprintf(&b, "  = %s\n", strings.Join(impls, " | "))
		}
		for _, f := range t.Fields {
			et, _ := g.fieldType(f)
			switch {
			case f.IsList():
				et = g.listType(f)
			case f.Min == 0 || t.Compositor == xsd.CompChoice:
				et = "*" + et
			}
			fmt.Fprintf(&b, "  %s %s\n", ident(f.Name), et)
		}
	}
	b.WriteString("\n")

	for _, t := range g.set.Types {
		if !t.Simple {
			continue
		}
		line := g.names[t] + " " + g.underlying(t)
		switch n := len(t.Enums); {
		case n > indexEnumMax:
			line += fmt.Sprintf(" enum (%d values)", n)
		case n > 0:
			var vals []string
			for _, e := range t.Enums {
				vals = append(vals, e.Value)
			}
			line += " enum: " + strings.Join(vals, " ")
		}
		b.WriteString(line + "\n")
	}
	return b.Bytes()
}
