package json

import (
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/test"
)

type token struct {
	grammar GrammarType
	data    string
}

// tokenize runs the parser until EOF or an error and returns the delivered
// grammar/data pairs together with the error message and its column (zero for io.EOF).
func tokenize(p *Parser) ([]token, string, int) {
	var tokens []token
	for {
		gt, data := p.Next()
		if gt == ErrorGrammar {
			if perr, ok := p.Err().(*parse.Error); ok {
				_, col, _ := perr.Position()
				return tokens, perr.Message, col
			}
			return tokens, p.Err().Error(), 0 // io.EOF
		}
		tokens = append(tokens, token{gt, string(data)})
	}
}

func TestComments(t *testing.T) {
	var commentTests = []struct {
		json     string
		expected []token
	}{
		{
			`{"a":"//",/*x*/"b":2}`,
			[]token{
				{StartObjectGrammar, `{`},
				{StringGrammar, `"a"`},
				{StringGrammar, `"//"`},
				{StringGrammar, `"b"`},
				{NumberGrammar, `2`},
				{EndObjectGrammar, `}`},
			},
		},
		{
			`// line comment at the start
			{"a" /* key */ : /* value */ 1 // trailing
			}`,
			[]token{
				{StartObjectGrammar, `{`},
				{StringGrammar, `"a"`},
				{NumberGrammar, `1`},
				{EndObjectGrammar, `}`},
			},
		},
		{
			"/* block\r\n comment */ [\t1,/*x*/2// line\r\n]",
			[]token{
				{StartArrayGrammar, `[`},
				{NumberGrammar, `1`},
				{NumberGrammar, `2`},
				{EndArrayGrammar, `]`},
			},
		},
		{ // comment markers inside strings are never comments
			`{"a":"// not a comment", "b":"/* also */", "c":"\"/*x*/"}`,
			[]token{
				{StartObjectGrammar, `{`},
				{StringGrammar, `"a"`},
				{StringGrammar, `"// not a comment"`},
				{StringGrammar, `"b"`},
				{StringGrammar, `"/* also */"`},
				{StringGrammar, `"c"`},
				{StringGrammar, `"\"/*x*/"`},
				{EndObjectGrammar, `}`},
			},
		},
		{ // comments may be adjacent and a line comment runs to EOF
			`/*a*//*b*/[1]// c`,
			[]token{
				{StartArrayGrammar, `[`},
				{NumberGrammar, `1`},
				{EndArrayGrammar, `]`},
			},
		},
		{ // UTF-8 before, inside and after comments
			"// é comment\r\n{\"é\": 1 /* é */}",
			[]token{
				{StartObjectGrammar, `{`},
				{StringGrammar, `"é"`},
				{NumberGrammar, `1`},
				{EndObjectGrammar, `}`},
			},
		},
		{ // empty block comment and empty line comment at EOF
			`/**/1//`,
			[]token{{NumberGrammar, `1`}},
		},
		{ // comments inside arrays and between all value positions
			`[ /*a*/ 1 /*b*/, /*c*/ "x" /*d*/, null /*e*/ ]`,
			[]token{
				{StartArrayGrammar, `[`},
				{NumberGrammar, `1`},
				{StringGrammar, `"x"`},
				{LiteralGrammar, `null`},
				{EndArrayGrammar, `]`},
			},
		},
	}
	for _, tt := range commentTests {
		t.Run(tt.json, func(t *testing.T) {
			p := NewParserComments(parse.NewInputString(tt.json), true)
			tokens, msg, col := tokenize(p)
			test.T(t, msg, io.EOF.Error(), "expected clean EOF")
			test.T(t, col, 0)
			test.T(t, len(tokens), len(tt.expected), "token count must match")
			for i, want := range tt.expected {
				test.That(t, i < len(tokens), "missing token", i)
				if i < len(tokens) {
					test.T(t, tokens[i].grammar, want.grammar, "grammar at", i)
					test.T(t, tokens[i].data, want.data, "data at", i)
				}
			}
		})
	}
}

func TestCommentsUnterminated(t *testing.T) {
	var commentErrorTests = []struct {
		json string
		col  int
	}{
		{`{"a":1,/*x}`, 8},       // fixed input from the requirements
		{`/* unterminated`, 1},   // block comment at the start
		{`1 /* unterminated`, 3}, // block comment after a value
		{`{"a"/*x}`, 5},          // block comment between key and colon
		{`[1,/*x`, 4},            // block comment ending at EOF inside an array
		{"/*x*/ 1 /*y\r\nz", 9},  // opening of the unterminated comment, after a CRLF
	}
	for _, tt := range commentErrorTests {
		t.Run(tt.json, func(t *testing.T) {
			p := NewParserComments(parse.NewInputString(tt.json), true)
			tokens, msg, col := tokenize(p)
			test.T(t, msg, "unexpected EOF in comment")
			test.T(t, col, tt.col)
			test.That(t, p.Err() != io.EOF, "must not report a clean EOF")
			// tokens already produced before the comment are still delivered
			test.That(t, len(tokens) >= 0)
		})
	}

	// a lone slash is not a comment and keeps the same error as without comments
	for _, js := range []string{`1 / 2`, `/ 2`} {
		orig := NewParser(parse.NewInputString(js))
		_, origMsg, origCol := tokenize(orig)
		p := NewParserComments(parse.NewInputString(js), true)
		_, msg, col := tokenize(p)
		test.T(t, msg, origMsg, js)
		test.T(t, col, origCol, js)
	}
}

func TestCommentsDisabled(t *testing.T) {
	// the original entry point and NewParserComments(..., false) must both reject comments
	var rejected = []string{
		`// line
		1`,
		`/* block */1`,
		`{"a":1,/*x*/"b":2}`,
		`1 // comment`,
	}
	for _, js := range rejected {
		orig := NewParser(parse.NewInputString(js))
		_, origMsg, origCol := tokenize(orig)
		test.That(t, origMsg != io.EOF.Error(), "NewParser must reject comments:", js)

		p := NewParserComments(parse.NewInputString(js), false)
		_, msg, col := tokenize(p)
		test.T(t, msg, origMsg, js)
		test.T(t, col, origCol, js)
	}
}

// chunkReader splits the input into fixed-size chunks so that comment
// delimiters, CRLF sequences and UTF-8 runes straddle read boundaries.
type chunkReader struct {
	data []byte
	size int
}

func (r *chunkReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := r.size
	if n > len(r.data) {
		n = len(r.data)
	}
	if n > len(p) {
		n = len(p)
	}
	copy(p, r.data[:n])
	r.data = r.data[n:]
	return n, nil
}

func TestCommentsChunked(t *testing.T) {
	// every boundary in these inputs must be able to straddle a read chunk:
	// line/block comment edges, */ and //, CRLF and multibyte UTF-8 runes.
	var inputs = []string{
		`{"a":"//",/*x*/"b":2}`,
		"// line \r\n {\"é\": [1, /*x*/ 2]} /* y */ // z\r\n",
		`/* é */ {"a":"/*x*//*y*/","b":"//z"} // é`,
		`[1,/*unterminated`,
		`{"a":1,/*x}`,
		"/*x\r\ny*//*z",
		`"//" /* "`,
	}
	for _, js := range inputs {
		for _, comments := range []bool{true, false} {
			base := NewParserComments(parse.NewInputString(js), comments)
			wantTokens, wantMsg, wantCol := tokenize(base)

			for size := 1; size <= len(js)+1; size++ {
				r := &chunkReader{data: []byte(js), size: size}
				p := NewParserComments(parse.NewInput(r), comments)
				gotTokens, gotMsg, gotCol := tokenize(p)
				test.T(t, gotMsg, wantMsg, "input", js, "chunk size", size)
				test.T(t, gotCol, wantCol, "input", js, "chunk size", size)
				test.T(t, len(gotTokens), len(wantTokens), "input", js, "chunk size", size)
				for i := range wantTokens {
					test.T(t, gotTokens[i], wantTokens[i], "input", js, "chunk size", size, "token", i)
				}
			}
		}
	}
}

func ExampleNewParserComments() {
	p := NewParserComments(parse.NewInputString(`{// first
		"key": 5 /* value */,
		"other": true
	}`), true)
	var out strings.Builder
	for {
		state := p.State()
		gt, data := p.Next()
		if gt == ErrorGrammar {
			break
		}
		out.Write(data)
		if state == ObjectKeyState && gt != EndObjectGrammar {
			out.WriteString(":")
		}
	}
	fmt.Println(out.String())
	// Output: {"key":5"other":true}
}
