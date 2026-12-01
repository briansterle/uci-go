package xsd

import (
	"errors"
	"regexp"
	"strings"
	"testing"
)

func TestViolations(t *testing.T) {
	_, err := Load([]string{"testdata/violations.xsd"}, Options{})
	var pe *ProfileError
	if !errors.As(err, &pe) {
		t.Fatalf("want ProfileError, got %v", err)
	}
	got := map[string]bool{}
	for _, v := range pe.Violations {
		got[v.Where+" "+v.CERT] = true
	}
	want := []string{
		"MsgMT.Plain SCH-000876",          // xs:string used directly
		"MsgMT.Anon SCH-000564",           // anonymous type
		"MsgMT.Missing ",                  // unresolved reference
		"MsgMT.Decimal SCH-000752",        // disallowed built-in
		"WithAttr SCH-000751",             // xs:attribute
		"Simple SCH-000775",               // simpleContent
		"OptionalChoiceType.A SCH-000651", // optional choice item
		"OptionalChoiceType SCH-000685",   // extended choice
		"RepeatedSequenceType SCH-003081", // occurs on sequence
		"DuplicateFieldType SCH-002404",   // inherited name repeats
		"ListType SCH-000751",             // xs:list
	}
	for _, w := range want {
		if !got[w] {
			t.Errorf("missing violation %q", w)
		}
	}
	if t.Failed() {
		t.Log(err)
	}
}

func TestTranslatePattern(t *testing.T) {
	cases := []struct {
		xsd   string
		match []string
		miss  []string
	}{
		{`[A-Z]{2}`, []string{"AB"}, []string{"ABC", "A", "xAB"}},
		{`.+Z`, []string{"2026-01-01T00:00:00Z"}, []string{"a\rZ", "a\nZ"}},
		{`[A-Z0-9]{5}|UNKN|NONE`, []string{"AB123", "NONE"}, []string{"UNKNOWN", "none"}},
		{`(0{8}(-0{4}){3}-0{12})|([a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[1-5][a-fA-F0-9]{3}-[89abAB][a-fA-F0-9]{3}-[a-fA-F0-9]{12})`,
			[]string{"00000000-0000-0000-0000-000000000000", "6ba7b810-9dad-11d1-80b4-00c04fd430c8"},
			[]string{"6ba7b810-9dad-71d1-80b4-00c04fd430c8"}},
		{`[\-A-Z0-9 \.,\(\)&\?!@#$%\^\*=_\+\[\]\{\}\\"';>< ~` + "`" + `\|]{1,7}`, []string{"A$^", `\"`}, []string{"abc"}},
		{`a$b`, []string{"a$b"}, []string{"a"}},
	}
	for _, c := range cases {
		gp, err := TranslatePattern(c.xsd)
		if err != nil {
			t.Fatalf("%s: %v", c.xsd, err)
		}
		re := regexp.MustCompile(gp.Expr)
		for _, s := range c.match {
			if !re.MatchString(s) {
				t.Errorf("%s should match %q", c.xsd, s)
			}
		}
		for _, s := range c.miss {
			if re.MatchString(s) {
				t.Errorf("%s should not match %q", c.xsd, s)
			}
		}
	}
}

func TestTranslatePatternBigRepeat(t *testing.T) {
	gp, err := TranslatePattern("[ -~\n\r]{1,4096}")
	if err != nil {
		t.Fatal(err)
	}
	if gp.MinRunes != 1 || gp.MaxRunes != 4096 || !strings.Contains(gp.Expr, "{1,}") {
		t.Fatalf("got %+v", gp)
	}
}

func TestTranslatePatternUnsupported(t *testing.T) {
	for _, p := range []string{`\i\c*`, `[a-z-[aeiou]]`, `\p{IsBasicLatin}`} {
		if _, err := TranslatePattern(p); err == nil {
			t.Errorf("%s: want error", p)
		}
	}
}
