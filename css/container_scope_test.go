package css

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/test"
)

// uid171Event is one grammar event returned by Parser.Next, with the event data
// and the concatenated Values() tokens.
type uid171Event struct {
	Grammar string
	Token   string
	Data    string
	Values  string
}

func uid171Record(p *Parser) uid171Event {
	gt, tt, data := p.Next()
	ev := uid171Event{Grammar: gt.String(), Token: tt.String(), Data: string(data)}
	for _, tok := range p.Values() {
		ev.Values += string(tok.Data)
	}
	return ev
}

// uid171Drain drains the parser until the first ErrorGrammar. A non-EOF error is
// a test failure.
func uid171Drain(t *testing.T, in *parse.Input) []uid171Event {
	t.Helper()
	p := NewParser(in, false)
	var events []uid171Event
	for {
		ev := uid171Record(p)
		events = append(events, ev)
		if ev.Grammar == ErrorGrammar.String() {
			if err := p.Err(); err != io.EOF {
				t.Fatalf("unexpected parse error: %v", err)
			}
			return events
		}
	}
}

// uid171DrainError drains until the first ErrorGrammar and returns the events and
// the parser error (io.EOF for a clean end of input).
func uid171DrainError(in *parse.Input) ([]uid171Event, error) {
	p := NewParser(in, false)
	var events []uid171Event
	for {
		ev := uid171Record(p)
		events = append(events, ev)
		if ev.Grammar == ErrorGrammar.String() {
			return events, p.Err()
		}
	}
}

func uid171Grammars(events []uid171Event) []string {
	grammars := make([]string, len(events))
	for i, ev := range events {
		grammars[i] = ev.Grammar
	}
	return grammars
}

// uid171ByteReader returns one byte per Read call so that parsing cannot depend
// on how much data an io.Reader supplies at once.
type uid171ByteReader struct {
	src string
	pos int
}

func (r *uid171ByteReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.src) {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	p[0] = r.src[r.pos]
	r.pos++
	return 1, nil
}

// uid171Reconstruct replays the canonical TestParse event-to-CSS reconstruction.
func uid171Reconstruct(t *testing.T, src string) string {
	t.Helper()
	p := NewParser(parse.NewInputString(src), false)
	var out strings.Builder
	for {
		grammar, _, data := p.Next()
		data = parse.Copy(data)
		if grammar == ErrorGrammar {
			if err := p.Err(); err != io.EOF {
				t.Fatalf("unexpected parse error for %q: %v", src, err)
			}
			break
		} else if grammar == AtRuleGrammar || grammar == BeginAtRuleGrammar || grammar == QualifiedRuleGrammar || grammar == BeginRulesetGrammar || grammar == DeclarationGrammar || grammar == CustomPropertyGrammar {
			if grammar == DeclarationGrammar || grammar == CustomPropertyGrammar {
				data = append(data, ":"...)
			}
			for _, val := range p.Values() {
				data = append(data, val.Data...)
			}
			if grammar == BeginAtRuleGrammar || grammar == BeginRulesetGrammar {
				data = append(data, "{"...)
			} else if grammar == AtRuleGrammar || grammar == DeclarationGrammar || grammar == CustomPropertyGrammar {
				data = append(data, ";"...)
			} else if grammar == QualifiedRuleGrammar {
				data = append(data, ","...)
			}
		}
		out.WriteString(string(data))
	}
	return out.String()
}

////////////////////////////////////////////////////////////////

func TestParseContainerScopeUID171FixedEvents(t *testing.T) {
	// The exact fixed input from the task: the previously scattered tokens of
	// the nested rule must now be delivered as a structured rule list.
	events := uid171Drain(t, parse.NewInputString(`@container (width > 30em) { .card { color:red } }`))
	test.T(t, uid171Grammars(events), []string{
		"BeginAtRule",
		"BeginRuleset",
		"Declaration",
		"EndRuleset",
		"EndAtRule",
		"Error",
	})
	test.T(t, events[0].Data, "@container")
	test.T(t, events[0].Values, "(width > 30em)") // complete at-rule prelude
	test.T(t, events[1].Values, ".card")
	test.T(t, events[2].Data, "color") // Declaration(color)
	test.T(t, events[2].Values, "red")

	// @scope may mix direct declarations and sub-rules.
	scope := uid171Drain(t, parse.NewInputString(`@scope (.panel){color:red; .card{width:2px}}`))
	test.T(t, uid171Grammars(scope), []string{
		"BeginAtRule",
		"Declaration",
		"BeginRuleset",
		"Declaration",
		"EndRuleset",
		"EndAtRule",
		"Error",
	})
	test.T(t, scope[0].Data, "@scope")
	test.T(t, scope[0].Values, "(.panel)")
	test.T(t, scope[1].Data, "color")
	test.T(t, scope[1].Values, "red")
	test.T(t, scope[2].Values, ".card")
	test.T(t, scope[3].Data, "width")
	test.T(t, scope[3].Values, "2px")
}

func TestParseContainerScopeUID171Reconstruct(t *testing.T) {
	tests := []struct {
		src  string
		want string
	}{
		{`@container (width > 30em) { .card { color:red } }`, `@container(width > 30em){.card{color:red;}}`},
		{`@scope (.panel){color:red; .card{width:2px}}`, `@scope(.panel){color:red;.card{width:2px;}}`},
		{`@container (width > 30em) { @media (min-width: 100px) { .a { color: red } } }`, `@container(width > 30em){@media(min-width:100px){.a{color:red;}}}`},
	}
	for _, tt := range tests {
		t.Run(tt.src, func(t *testing.T) {
			test.T(t, uid171Reconstruct(t, tt.src), tt.want)
		})
	}
}

func TestParseContainerScopeUID171NestedAndEdgeCases(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "container-media-scope nesting",
			src:  `@container (width > 30em) { @media screen { @scope (.a) { .x { color: red } } } }`,
			want: []string{"BeginAtRule", "BeginAtRule", "BeginAtRule", "BeginRuleset", "Declaration", "EndRuleset", "EndAtRule", "EndAtRule", "EndAtRule", "Error"},
		},
		{
			name: "scope-container-media nesting",
			src:  `@scope (.a) { @container (x) { @media y { .b { z: q } } } }`,
			want: []string{"BeginAtRule", "BeginAtRule", "BeginAtRule", "BeginRuleset", "Declaration", "EndRuleset", "EndAtRule", "EndAtRule", "EndAtRule", "Error"},
		},
		{
			name: "empty container block",
			src:  `@container {}`,
			want: []string{"BeginAtRule", "EndAtRule", "Error"},
		},
		{
			name: "empty scope block with whitespace",
			src:  `@scope { }`,
			want: []string{"BeginAtRule", "EndAtRule", "Error"},
		},
		{
			name: "empty container with prelude",
			src:  `@container (width > 1em) { }`,
			want: []string{"BeginAtRule", "EndAtRule", "Error"},
		},
		{
			name: "comments do not change hierarchy",
			src:  `@container /*c*/ (width>1em) { /*in*/ .card /*x*/ { color:red /*v*/; } }`,
			want: []string{"BeginAtRule", "BeginRuleset", "Declaration", "EndRuleset", "EndAtRule", "Error"},
		},
		{
			name: "braces inside comments are not structure",
			src:  `@container (width>1em) { /* } { */ .card { color:red } }`,
			want: []string{"BeginAtRule", "BeginRuleset", "Declaration", "EndRuleset", "EndAtRule", "Error"},
		},
		{
			name: "braces inside strings",
			src:  `@container (width > 30em) { .card { content: "}"; color:red } }`,
			want: []string{"BeginAtRule", "BeginRuleset", "Declaration", "Declaration", "EndRuleset", "EndAtRule", "Error"},
		},
		{
			name: "braces inside string in scope prelude",
			src:  `@scope (.panel[data-x="}"]) { .card { width:2px } }`,
			want: []string{"BeginAtRule", "BeginRuleset", "Declaration", "EndRuleset", "EndAtRule", "Error"},
		},
		{
			name: "braces inside string in declaration value",
			src:  `@scope (.panel) { .card { background: url("x{y}.png"); color:red } }`,
			want: []string{"BeginAtRule", "BeginRuleset", "Declaration", "Declaration", "EndRuleset", "EndAtRule", "Error"},
		},
		{
			name: "mixed declarations and sibling sub-rules in scope",
			src:  `@scope (.panel){color:red; .card{width:2px} .other{height:1px}}`,
			want: []string{"BeginAtRule", "Declaration", "BeginRuleset", "Declaration", "EndRuleset", "BeginRuleset", "Declaration", "EndRuleset", "EndAtRule", "Error"},
		},
		{
			name: "nested at-rule and sibling rule in container",
			src:  `@container (width>1em) { @media print { .a{color:red} } .b{color:blue} }`,
			want: []string{"BeginAtRule", "BeginAtRule", "BeginRuleset", "Declaration", "EndRuleset", "EndAtRule", "BeginRuleset", "Declaration", "EndRuleset", "EndAtRule", "Error"},
		},
		{
			name: "vendor-prefixed container",
			src:  `@-webkit-container (width>1em) { .a { color:red } }`,
			want: []string{"BeginAtRule", "BeginRuleset", "Declaration", "EndRuleset", "EndAtRule", "Error"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			events := uid171Drain(t, parse.NewInputString(tt.src))
			test.T(t, uid171Grammars(events), tt.want)
		})
	}
}

func TestParseContainerScopeUID171UnknownAtRuleKeepsTokens(t *testing.T) {
	// Unknown at-rules keep the legacy raw-token handling: after BeginAtRule the
	// block is delivered as Token events, with EndAtRule closing the at-rule.
	events, err := uid171DrainError(parse.NewInputString(`@unknown abc { .card { color:red } }`))
	test.T(t, err, io.EOF)

	begin, end := -1, -1
	for i, ev := range events {
		switch ev.Grammar {
		case "BeginAtRule":
			begin = i
		case "EndAtRule":
			end = i
		}
	}
	test.That(t, begin != -1 && end > begin, "expected BeginAtRule and EndAtRule")
	for i := begin + 1; i < end; i++ {
		test.T(t, events[i].Grammar, "Token", "unknown at-rule body must stay a token stream")
	}

	// A statement-form unknown at-rule without a block remains an AtRule event.
	stmt := uid171Drain(t, parse.NewInputString(`@unknown foo;`))
	test.T(t, uid171Grammars(stmt), []string{"AtRule", "Error"})
}

func TestParseContainerScopeUID171TruncationErrors(t *testing.T) {
	tests := []struct {
		src  string
		want []string
	}{
		{`@container (width > 30em) { .card { color:red }`, []string{"BeginAtRule", "BeginRuleset", "Declaration", "EndRuleset", "Error"}},
		{`@scope (.panel){color:red; .card{width:2px}`, []string{"BeginAtRule", "Declaration", "BeginRuleset", "Declaration", "EndRuleset", "Error"}},
		{`@container {`, []string{"BeginAtRule", "Error"}},
		{`@scope (.p){ color: red`, []string{"BeginAtRule", "Declaration", "Error"}},
		{`@container { .card`, []string{"BeginAtRule", "Error"}},
	}
	for _, tt := range tests {
		t.Run(tt.src, func(t *testing.T) {
			events, err := uid171DrainError(parse.NewInputString(tt.src))
			test.T(t, uid171Grammars(events), tt.want)
			var perr *parse.Error
			if !errors.As(err, &perr) {
				t.Fatalf("expected *parse.Error for truncated input, got %T: %v", err, err)
			}
			test.That(t, perr.Column > 0, "error must carry a position")
		})
	}
}

func TestParseContainerScopeUID171DrainTerminates(t *testing.T) {
	// A drain loop in the style of TestParse (continuing after recoverable
	// errors) must always reach io.EOF and never spin on truncated input.
	sources := []string{
		`@container (width > 30em) { .card { color:red }`,
		`@scope (.panel){color:red; .card{width:2px}`,
		`@container { .card`,
		`@scope (.p){ color: red`,
		`.foo{color:red);display:none}`,
		`@unknown abc { {} lala }`,
	}
	for _, src := range sources {
		t.Run(src, func(t *testing.T) {
			p := NewParser(parse.NewInputString(src), false)
			for i := 0; i < 10000; i++ {
				gt, _, _ := p.Next()
				if gt == ErrorGrammar {
					if err := p.Err(); err == io.EOF {
						return
					}
				}
			}
			t.Fatal("parser stream did not terminate")
		})
	}
}

func TestParseContainerScopeUID171ByteReader(t *testing.T) {
	src := `@container (width > 30em) { .card { color:red } } @scope (.panel){color:red; .card{width:2px}}`
	fromString := uid171Drain(t, parse.NewInputString(src))
	fromBytes := uid171Drain(t, parse.NewInput(&uid171ByteReader{src: src}))
	test.T(t, fromBytes, fromString)
}
