package css

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/parse/v2/buffer"
	"github.com/tdewolff/test"
)

// commentEvent is a copied snapshot of one Parser.Next event so that the
// reused Parser buffers can be inspected after the stream finished.
type commentEvent struct {
	Grammar GrammarType
	Token   TokenType
	Data    string
	Values  []commentValue
}

type commentValue struct {
	Token TokenType
	Data  string
}

// collectCommentEvents drains p until the terminal ErrorGrammar (io.EOF).
// Valid inputs must not produce a parse error.
func collectCommentEvents(t *testing.T, p *Parser) []commentEvent {
	t.Helper()
	var events []commentEvent
	for {
		gt, tt, data := p.Next()
		ev := commentEvent{
			Grammar: gt,
			Token:   tt,
			Data:    string(data),
		}
		for _, v := range p.Values() {
			ev.Values = append(ev.Values, commentValue{Token: v.TokenType, Data: string(v.Data)})
		}
		events = append(events, ev)
		if gt == ErrorGrammar {
			if err := p.Err(); err != io.EOF {
				t.Fatalf("unexpected parse error while collecting events: %v", err)
			}
			return events
		}
	}
}

// commentSequence projects the events onto the grammar labels relevant for
// source-order checks, including the concatenated Values of declarations.
func commentSequence(events []commentEvent) []string {
	var seq []string
	for _, ev := range events {
		switch ev.Grammar {
		case CommentGrammar:
			seq = append(seq, "Comment:"+ev.Data)
		case BeginRulesetGrammar:
			seq = append(seq, "Rule")
		case EndRulesetGrammar:
			seq = append(seq, "EndRule")
		case BeginAtRuleGrammar:
			seq = append(seq, "AtRule")
		case EndAtRuleGrammar:
			seq = append(seq, "EndAtRule")
		case DeclarationGrammar:
			var val strings.Builder
			for _, v := range ev.Values {
				val.WriteString(v.Data)
			}
			seq = append(seq, "Declaration:"+ev.Data+":"+val.String())
		case CustomPropertyGrammar:
			seq = append(seq, "CustomProperty:"+ev.Data)
		}
	}
	return seq
}

func commentEventsOf(events []commentEvent, gt GrammarType) []commentEvent {
	var out []commentEvent
	for _, ev := range events {
		if ev.Grammar == gt {
			out = append(out, ev)
		}
	}
	return out
}

// byteAtATimeReader delivers one byte per Read call, exercising the
// io.Reader path of parse.NewInput with the smallest possible reads.
type byteAtATimeReader struct {
	data []byte
	pos  int
}

func (r *byteAtATimeReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	p[0] = r.data[r.pos]
	r.pos++
	return 1, nil
}

func newCommentInput(t *testing.T, kind int, src string) *parse.Input {
	t.Helper()
	switch kind {
	case 0: // whole input as a string
		return parse.NewInputString(src)
	case 1: // whole input as a byte slice
		return parse.NewInputBytes([]byte(src))
	case 2: // io.Reader over a byte slice
		return parse.NewInput(bytes.NewReader([]byte(src)))
	case 3: // io.Reader reading one byte at a time
		return parse.NewInput(&byteAtATimeReader{data: []byte(src)})
	case 4: // buffer.Reader implements Bytes and is used directly
		return parse.NewInput(buffer.NewReader([]byte(src)))
	}
	t.Fatalf("unknown input kind %d", kind)
	return nil
}

////////////////////////////////////////////////////////////////

// TestParseCommentPreserveFixed verifies the exact contract from the task:
// the fixed input yields two Comments and two Declarations in the order
// outer comment, rule, color declaration, inner comment, width declaration;
// the default mode still delivers only the outer comment.
func TestParseCommentPreserveFixed(t *testing.T) {
	const src = "/* outer */ h1 { color:red; /* inner */ width:2px }"

	// Default mode: only the rule-external comment is delivered.
	defEvents := collectCommentEvents(t, NewParser(parse.NewInputString(src), false))
	defComments := commentEventsOf(defEvents, CommentGrammar)
	test.T(t, len(defComments), 1, "default mode must deliver exactly one comment")
	test.T(t, defComments[0].Data, "/* outer */", "default mode comment must be the outer one")
	defDecls := commentEventsOf(defEvents, DeclarationGrammar)
	test.T(t, len(defDecls), 2, "default mode must still deliver both declarations")
	test.T(t, commentSequence(defEvents), []string{
		"Comment:/* outer */",
		"Rule",
		"Declaration:color:red",
		"Declaration:width:2px",
		"EndRule",
	})

	// Explicit preservation mode through NewParserOptions.
	events := collectCommentEvents(t, NewParserOptions(parse.NewInputString(src), Options{KeepComments: true}))
	comments := commentEventsOf(events, CommentGrammar)
	decls := commentEventsOf(events, DeclarationGrammar)
	rules := commentEventsOf(events, BeginRulesetGrammar)
	test.T(t, len(comments), 2, "preserve mode must deliver two comments")
	test.T(t, comments[0].Data, "/* outer */")
	test.T(t, comments[1].Data, "/* inner */")
	test.T(t, len(decls), 2, "preserve mode must deliver two declarations")
	test.T(t, len(rules), 1, "preserve mode must deliver one ruleset begin")

	// The required ordering, projected to the five headline units.
	var order []string
	for _, ev := range events {
		switch ev.Grammar {
		case CommentGrammar:
			order = append(order, "Comment:"+ev.Data)
		case BeginRulesetGrammar:
			order = append(order, "Rule")
		case DeclarationGrammar:
			order = append(order, "Declaration:"+ev.Data)
		}
	}
	test.T(t, order, []string{
		"Comment:/* outer */",
		"Rule",
		"Declaration:color",
		"Comment:/* inner */",
		"Declaration:width",
	}, "comment/rule/declaration order must follow input position")

	// Declaration names and value tokens keep their content and order.
	test.T(t, decls[0].Data, "color")
	test.T(t, decls[0].Values, []commentValue{{Token: IdentToken, Data: "red"}})
	test.T(t, decls[1].Data, "width")
	test.T(t, decls[1].Values, []commentValue{{Token: DimensionToken, Data: "2px"}})

	// The ruleset selector keeps h1 as its token.
	test.T(t, rules[0].Values, []commentValue{{Token: IdentToken, Data: "h1"}})

	// The same stream is available through the dedicated constructor and by
	// toggling the exported field on a default-constructed Parser.
	for _, p := range []*Parser{
		NewParserWithComments(parse.NewInputString(src), false),
		func() *Parser {
			p := NewParser(parse.NewInputString(src), false)
			p.KeepComments = true
			return p
		}(),
		NewParserOptions(parse.NewInputString(src), Options{Inline: false, KeepComments: true}),
	} {
		ev := collectCommentEvents(t, p)
		test.T(t, commentSequence(ev), commentSequence(events), "all preservation entry points must agree")
	}
}

// TestParseCommentPreserveZones checks delivery in every required zone:
// outside rules, inside rule blocks, between declarations and inside nested
// @media, as well as inline style lists and @font-face declaration lists.
func TestParseCommentPreserveZones(t *testing.T) {
	tests := []struct {
		name   string
		inline bool
		src    string
		want   []string
	}{
		{
			name: "comments outside rules",
			src:  "/* before */ h1{} /* after */",
			want: []string{"Comment:/* before */", "Rule", "EndRule", "Comment:/* after */"},
		},
		{
			name: "comments between declarations",
			src:  "h1{color:red;/* mid */width:2px}",
			want: []string{"Rule", "Declaration:color:red", "Comment:/* mid */", "Declaration:width:2px", "EndRule"},
		},
		{
			name: "comment right after block opening",
			src:  "h1{/* first */ color:red;}",
			want: []string{"Rule", "Comment:/* first */", "Declaration:color:red", "EndRule"},
		},
		{
			name: "comment right before block closing after semicolon",
			src:  "h1{color:red;/* last */}",
			want: []string{"Rule", "Declaration:color:red", "Comment:/* last */", "EndRule"},
		},
		{
			name: "nested media rule list",
			src:  "@media screen {/* m */ h1{color:red}}",
			want: []string{"AtRule", "Comment:/* m */", "Rule", "Declaration:color:red", "EndRule", "EndAtRule"},
		},
		{
			name: "nested media with comment after inner rule",
			src:  "@media screen { h1{color:red} /* m2 */ }",
			want: []string{"AtRule", "Rule", "Declaration:color:red", "EndRule", "Comment:/* m2 */", "EndAtRule"},
		},
		{
			name: "nested at-rule inside media",
			src:  "@media { @layer base { /* l */ a{color:red} } }",
			want: []string{"AtRule", "AtRule", "Comment:/* l */", "Rule", "Declaration:color:red", "EndRule", "EndAtRule", "EndAtRule"},
		},
		{
			name:   "inline declaration list",
			inline: true,
			src:    "color:red;/* inline */width:2px",
			want:   []string{"Declaration:color:red", "Comment:/* inline */", "Declaration:width:2px"},
		},
		{
			name: "font-face declaration list",
			src:  "@font-face { /* ff */ font:x; }",
			want: []string{"AtRule", "Comment:/* ff */", "Declaration:font:x", "EndAtRule"},
		},
		{
			name: "stray semicolon before comment",
			src:  "h1 { ; /* stray */ color:red; }",
			want: []string{"Rule", "Comment:/* stray */", "Declaration:color:red", "EndRule"},
		},
		{
			name: "multiple consecutive comments",
			src:  "/* a *//* b */ h1{}",
			want: []string{"Comment:/* a */", "Comment:/* b */", "Rule", "EndRule"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewParserWithComments(parse.NewInputString(tt.src), tt.inline)
			events := collectCommentEvents(t, p)
			test.T(t, commentSequence(events), tt.want)
		})
	}
}

// TestParseCommentPreserveAdjacency verifies that comments glued to property
// names, colons, values and closing braces remain distinct tokens and stay
// in the right token stream position instead of merging into neighboring
// tokens.
func TestParseCommentPreserveAdjacency(t *testing.T) {
	// Lexer level: every adjacency shape must produce a standalone Comment
	// token with its exact lexeme and unchanged neighbors.
	lexTests := []struct {
		src    string
		ttypes []TokenType
		lexes  []string
	}{
		{"color/*p*/:red", []TokenType{IdentToken, CommentToken, ColonToken, IdentToken}, []string{"color", "/*p*/", ":", "red"}},
		{"color:/*c*/red", []TokenType{IdentToken, ColonToken, CommentToken, IdentToken}, []string{"color", ":", "/*c*/", "red"}},
		{"color:red/*v*/", []TokenType{IdentToken, ColonToken, IdentToken, CommentToken}, []string{"color", ":", "red", "/*v*/"}},
		{"color:red/*b*/}", []TokenType{IdentToken, ColonToken, IdentToken, CommentToken, RightBraceToken}, []string{"color", ":", "red", "/*b*/", "}"}},
		{"h1/*s*/{color:red}", []TokenType{IdentToken, CommentToken, LeftBraceToken, IdentToken, ColonToken, IdentToken, RightBraceToken}, []string{"h1", "/*s*/", "{", "color", ":", "red", "}"}},
	}
	for _, tt := range lexTests {
		t.Run("lexer/"+tt.src, func(t *testing.T) {
			l := NewLexer(parse.NewInputString(tt.src))
			var gotTypes []TokenType
			var gotLexes []string
			for {
				gt, data := l.Next()
				if gt == ErrorToken {
					test.T(t, l.Err(), io.EOF)
					break
				}
				if gt == WhitespaceToken {
					continue
				}
				gotTypes = append(gotTypes, gt)
				gotLexes = append(gotLexes, string(data))
			}
			test.T(t, gotTypes, tt.ttypes)
			test.T(t, gotLexes, tt.lexes)
		})
	}

	// Parser level: no parse error, declarations keep their name/value and
	// the comment survives inside the declaration/rule Values in position.
	parseTests := []struct {
		src        string
		prop       string
		wantValues []commentValue
	}{
		{"h1{color/*p*/:red;}", "color", []commentValue{{CommentToken, "/*p*/"}, {IdentToken, "red"}}},
		{"h1{color:/*c*/red;}", "color", []commentValue{{CommentToken, "/*c*/"}, {IdentToken, "red"}}},
		{"h1{color:red/*v*/;}", "color", []commentValue{{IdentToken, "red"}, {WhitespaceToken, " "}, {CommentToken, "/*v*/"}}},
		{"h1{color:red/*b*/}", "color", []commentValue{{IdentToken, "red"}, {WhitespaceToken, " "}, {CommentToken, "/*b*/"}}},
	}
	for _, tt := range parseTests {
		t.Run("parser/"+tt.src, func(t *testing.T) {
			events := collectCommentEvents(t, NewParserWithComments(parse.NewInputString(tt.src), false))
			decls := commentEventsOf(events, DeclarationGrammar)
			test.T(t, len(decls), 1, "one declaration expected")
			test.T(t, decls[0].Data, tt.prop)
			test.T(t, decls[0].Values, tt.wantValues)
			// The closing brace is still delivered as EndRuleset.
			ends := commentEventsOf(events, EndRulesetGrammar)
			test.T(t, len(ends), 1)
		})
	}

	// A comment-like sequence inside a string is never a comment.
	events := collectCommentEvents(t, NewParserWithComments(parse.NewInputString(`a{content:"x/*notcomment*/";}`), false))
	test.T(t, len(commentEventsOf(events, CommentGrammar)), 0)
	decls := commentEventsOf(events, DeclarationGrammar)
	test.T(t, decls[0].Values, []commentValue{{Token: StringToken, Data: `"x/*notcomment*/"`}})
}

// TestParseCommentReaderParity asserts that the grammar sequence produced
// from a byte-at-a-time Reader is identical to the one produced from the
// whole input (string / bytes / reader / buffer.Reader).
func TestParseCommentReaderParity(t *testing.T) {
	corpus := []string{
		"/* outer */ h1 { color:red; /* inner */ width:2px }",
		"h1 { color:red/*adj*/; width:2px }",
		"h1 { color/*p*/:red; color:/*c*/red; color:red/*v*/ }",
		"@media screen { /* m */ h1 { color:red } /* m2 */ }",
		"@media /*pre*/ screen { @layer base { /* l */ a{color:red} } }",
		"/* a *//* b */ h1{} /* c */",
		"h1 { ; /* stray */ color:red; }",
		"@font-face { /* ff */ font:x; }",
		"/* unclosed",
		"h1{color:red;/* unclosed inner",
		`a{content:"x/*notcomment*/";}`,
	}
	for _, src := range corpus {
		t.Run(src, func(t *testing.T) {
			baseline := collectCommentEvents(t, NewParserWithComments(newCommentInput(t, 0, src), false))
			for kind := 1; kind <= 4; kind++ {
				got := collectCommentEvents(t, NewParserWithComments(newCommentInput(t, kind, src), false))
				test.T(t, got, baseline, "reader input construction must yield the same grammar sequence (kind)")
			}
		})
	}

	// Inline mode through the byte-at-a-time reader as well.
	src := "color:red;/* inline */width:2px"
	baseline := collectCommentEvents(t, NewParserWithComments(parse.NewInputString(src), true))
	got := collectCommentEvents(t, NewParserWithComments(newCommentInput(t, 3, src), true))
	test.T(t, got, baseline)
}

// TestParseCommentUnclosed verifies that an unterminated comment is delivered
// with its exact bytes and the stream ends with the existing EOF semantics:
// no parser error is synthesized.
func TestParseCommentUnclosed(t *testing.T) {
	tests := []struct {
		name string
		src  string
		last string
	}{
		{name: "top level", src: "/* unclosed", last: "/* unclosed"},
		{name: "inside rule block", src: "h1 { color:red; /* unclosed inner", last: "/* unclosed inner"},
		{name: "with trailing bytes", src: "/* still going ; { }", last: "/* still going ; { }"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := NewParserWithComments(parse.NewInputString(tt.src), false)
			events := collectCommentEvents(t, p)
			test.T(t, p.HasParseError(), false, "unterminated comments keep the existing EOF semantics")
			comments := commentEventsOf(events, CommentGrammar)
			test.T(t, len(comments), 1)
			test.T(t, comments[0].Data, tt.last)
			// The terminal event is the EOF ErrorGrammar used by the collector.
			test.T(t, events[len(events)-1].Grammar, ErrorGrammar)
		})
	}

	// Default mode keeps swallowing the in-block unclosed comment (only the
	// top-level comment is delivered, as before).
	p := NewParser(parse.NewInputString("h1 { color:red; /* unclosed inner"), false)
	events := collectCommentEvents(t, p)
	test.T(t, len(commentEventsOf(events, CommentGrammar)), 0)
}

// grammarTuple is the observable Next() triple minus the reusable buffer.
type grammarTuple struct {
	Grammar GrammarType
	Token   TokenType
	Data    string
}

func grammarTuples(events []commentEvent, dropComments bool) []grammarTuple {
	var out []grammarTuple
	for _, ev := range events {
		if dropComments && ev.Grammar == CommentGrammar {
			continue
		}
		out = append(out, grammarTuple{ev.Grammar, ev.Token, ev.Data})
	}
	return out
}

// TestParseCommentModeKeepsGrammarStream proves that enabling preservation
// only inserts CommentGrammar events: the sequence of every other grammar
// tuple (grammar type, token type and data) is identical to the default
// mode over a broad corpus of valid stylesheets and inline declarations.
func TestParseCommentModeKeepsGrammarStream(t *testing.T) {
	corpus := []struct {
		inline bool
		src    string
	}{
		{false, "/* outer */ h1 { color:red; /* inner */ width:2px }"},
		{false, "/*a*/\n/*b*/\n@media print,screen {/*c*/ .x/*d*/:hover { color:/*e*/red/*f*/; width:2px/*g*/ } /*h*/}\n/*i*/"},
		{false, "a,b/*c*/,.d { x:y; /*z*/ }"},
		{false, "a,.b/*comment*/ {x:y;}"},
		{false, "a,.b/*comment*/.c {x:y;}"},
		{false, ".cla /*a*/ /*b*/ .ss{}"},
		{true, "margin: 10px/*comment*/50px;"},
		{true, "/*a*/\n/*c*/\nkey: value;"},
		{true, "color: red;;"},
		{false, "@layer typography { :root { font-size: 1.618rem } }"},
		{false, "@media print, screen { }"},
		{false, "@media (max-width:400px) { }"},
		{false, "@media all and ( max-width:400px ) { }"},
		{false, "@media { @viewport ; }"},
		{false, "@keyframes movingbox{0%{left:90%;}50%{left:10%;}100%{left:90%;}}"},
		{false, "@font-face { ; font:x; }"},
		{false, "@unknown abc { {} lala }"},
		{false, "a[x={}]{x:y;}"},
		{false, "a{x:f(a(),b);}"},
		{false, "a{& :is(b) { }}"},
		{false, "a{b: 2   ,,  =   3}"},
		{false, "/* c ; { } */ h1 { a:b; }"},
		{false, "h1 { /* c ; { } */ a:b; }"},
		{false, "h1 { a: /* c ; { } */ b; }"},
		{false, "h1 { a:b /* c ; { } */ ; }"},
		{false, "h1 { a:b; /* c ; { } */"},
		{false, `a{content:"/*x*/"; background:url(x.png)/*u*/}`},
		{true, "width/**/:/**/ 40em;"},
		{true, "color/*\\**/: blue\\9;"},
		{false, "@media/*x*/(/*y*/max-width:1px/*z*/){/*q*/a{/*r*/b:c/*s*/;}}"},
		{true, "color: red !important;"},
		{true, "x: calc(100%/2 - 1em);"},
		{false, ":root { --x: red /*cv*/; --y:/*d*/ blue; }"},
		{true, "--custom-variable:  (0;)  ;"},
		{false, "   \n\t /* only comments and ws */ \n"},
		{false, "a{}"},
		{false, "a{color:red}/*tail1*//*tail2*/"},
		{false, "/*head1*//*head2*/a{color:red}/*tail*/"},
		{false, "@media screen{/*a*/}/*b*/"},
		{false, "a[b~=c]d { x:y; }"},
		{false, `[class*="column"]+[class*="column"]:last-child{a:b;}`},
		{false, ".cla .ss > #id { x:y; }"},
		{false, "table { @unknown }"},
		{false, "@media { @viewport }"},
		{false, ".class{width:calc((50% + 2em)/2 + 14px);}"},
	}
	for _, tc := range corpus {
		t.Run(tc.src, func(t *testing.T) {
			def := collectCommentEvents(t, NewParser(parse.NewInputString(tc.src), tc.inline))
			keep := collectCommentEvents(t, NewParserWithComments(parse.NewInputString(tc.src), tc.inline))
			test.T(t, grammarTuples(def, true), grammarTuples(keep, true), "preserve mode must not change the non-comment grammar stream")
		})
	}
}

// ExampleNewParserWithComments shows comment-preservation mode delivering the
// outer comment, the ruleset, both declarations and the inner comment in
// input order.
func ExampleNewParserWithComments() {
	src := "/* outer */ h1 { color:red; /* inner */ width:2px }"
	p := NewParserWithComments(parse.NewInputString(src), false)
	for {
		gt, _, data := p.Next()
		if gt == ErrorGrammar {
			break
		}
		switch gt {
		case CommentGrammar:
			fmt.Println("Comment:", string(data))
		case BeginRulesetGrammar:
			var sel strings.Builder
			for _, tok := range p.Values() {
				sel.Write(tok.Data)
			}
			fmt.Println("Rule:", sel.String())
		case DeclarationGrammar:
			var val strings.Builder
			for _, tok := range p.Values() {
				val.Write(tok.Data)
			}
			fmt.Printf("Declaration: %s:%s\n", data, val.String())
		case EndRulesetGrammar:
			fmt.Println("EndRule")
		}
	}
	// Output:
	// Comment: /* outer */
	// Rule: h1
	// Declaration: color:red
	// Comment: /* inner */
	// Declaration: width:2px
	// EndRule
}
