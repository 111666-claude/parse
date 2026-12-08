package json

import (
	"io"
	"testing"

	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/test"
)

// result is the outcome of fully tokenizing one input.
type result struct {
	grammars []GrammarType
	data     []byte
	err      error
}

// collect tokenizes an input fully, returning the grammar types, the
// concatenation of every returned token's bytes, and the terminal error.
func collect(p *Parser) result {
	var grammars []GrammarType
	var out []byte
	for {
		grammar, data := p.Next()
		if grammar == ErrorGrammar {
			return result{grammars, out, p.Err()}
		}
		grammars = append(grammars, grammar)
		out = append(out, data...)
	}
}

// errCol extracts the 1-indexed column of a *parse.Error, or -1 for io.EOF.
func errCol(t *testing.T, err error) int {
	t.Helper()
	if err == io.EOF {
		return -1
	}
	perr, ok := err.(*parse.Error)
	test.That(t, ok, "expected parse error, got:", err)
	_, col, _ := perr.Position()
	return col
}

func TestStrictAccept(t *testing.T) {
	var acceptTests = []string{
		`[1,2]`,
		`{"a":1}`,
		`null`,
		`true`,
		`false`,
		`15.2`,
		`"abc"`,
		`[]`,
		`{}`,
		`[null, true, 1, "s", {"k": [2]}]`,
		`{"a": [1, 2], "b": {"c": 3}}`,
		`  {"a":1}  `,
		`"éé\\"`,
	}
	for _, tt := range acceptTests {
		t.Run(tt, func(t *testing.T) {
			in := parse.NewInputString(tt)
			p := NewParserOptions(in, Options{Strict: true})
			got := collect(p)
			test.T(t, got.err, io.EOF, "valid document must end cleanly at EOF")
			test.That(t, len(got.grammars) > 0, "at least one token expected")
			// the whole input must have been consumed, no byte left behind
			test.T(t, in.Offset(), in.Len(), "all bytes must be consumed")
			// token sequence and bytes must be identical to the lenient parser
			want := collect(NewParser(parse.NewInputString(tt)))
			test.T(t, want.err, io.EOF)
			test.T(t, len(got.grammars), len(want.grammars))
			for i := range want.grammars {
				test.T(t, got.grammars[i], want.grammars[i])
			}
			test.T(t, string(got.data), string(want.data))
		})
	}
}

func TestStrictRejectEmpty(t *testing.T) {
	emptyTests := []struct {
		json string
		col  int
	}{
		{``, 1},
		{`   `, 4}, // error at the first position past the whitespace
		{"\t\n\r ", 2},
	}
	for _, tt := range emptyTests {
		p := NewParserOptions(parse.NewInputString(tt.json), Options{Strict: true})
		got := collect(p)
		test.That(t, got.err != nil && got.err != io.EOF, "empty document must be rejected, got:", got.err)
		test.That(t, len(got.grammars) == 0, "no tokens expected for empty input")
		test.T(t, errCol(t, got.err), tt.col)
	}
}

func TestStrictReject(t *testing.T) {
	var rejectTests = []struct {
		json string
		col  int
	}{
		{`[1,]`, 4},       // trailing comma in array, error at ']'
		{`{"a":1,}`, 8},   // trailing comma in object, error at '}'
		{`{"a":`, 6},      // missing value at EOF (unclosed object)
		{`[1,`, 4},        // missing value after comma at EOF
		{`{"a":1}x`, 8},   // trailing content after root value
		{`[1,2] {}`, 7},   // second value after the first one
		{`1 2`, 3},        // trailing content after scalar root
		{`[1,,2]`, 4},     // missing value between commas
		{`{"a":1,,}`, 8},  // missing value after comma
		{`[,]`, 2},        // missing value at array start
		{`{"a" 1}`, 6},    // missing colon
		{`{"a":}`, 6},     // missing object value
		{`[1 2]`, 4},      // missing comma
		{`{`, 2},          // unclosed empty object
		{`[`, 2},          // unclosed empty array
		{`{"a":1`, 7},     // unclosed object: EOF reported one column past the last byte
		{`[[1]`, 5},       // unclosed outer array
		{`{"a":"b"`, 9},   // unclosed object after complete pair
		{`"abc`, 5},       // unterminated string
		{`{"a": "b"`, 10}, // unterminated string in object
		{`tru`, 1},        // truncated literal: nothing consumed, error at start
	}
	for _, tt := range rejectTests {
		t.Run(tt.json, func(t *testing.T) {
			p := NewParserOptions(parse.NewInputString(tt.json), Options{Strict: true})
			got := collect(p)
			test.That(t, got.err != nil && got.err != io.EOF, "must return a parse error, got:", got.err)
			test.T(t, errCol(t, got.err), tt.col, "deterministic error column")
		})
	}
}

func TestStrictRequiredExamples(t *testing.T) {
	// explicit requirement: these are rejected
	for _, s := range []string{`[1,]`, `{"a":1,}`, `{"a":`} {
		got := collect(NewParserOptions(parse.NewInputString(s), Options{Strict: true}))
		test.That(t, got.err != nil && got.err != io.EOF, s, "must be rejected")
	}
	// explicit requirement: these are accepted
	for _, s := range []string{`[1,2]`, `{"a":1}`} {
		in := parse.NewInputString(s)
		got := collect(NewParserOptions(in, Options{Strict: true}))
		test.T(t, got.err, io.EOF)
		test.T(t, in.Offset(), in.Len())
	}
}

// oneByteReader returns one byte per Read call, plus a final (0, EOF).
type oneByteReader struct {
	buf []byte
	pos int
}

func (r *oneByteReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.buf) {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	p[0] = r.buf[r.pos]
	r.pos++
	return 1, nil
}

// chunkReader returns at most n bytes per Read and, with shortReads, always
// returns a single byte even when the caller's buffer and the input allow more.
type chunkReader struct {
	buf        []byte
	pos        int
	limit      int
	shortReads bool
}

func (r *chunkReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.buf) {
		return 0, io.EOF
	}
	n := r.limit
	if r.shortReads && n > 1 {
		n = 1
	}
	if n > len(p) {
		n = len(p)
	}
	if n > len(r.buf)-r.pos {
		n = len(r.buf) - r.pos
	}
	copy(p[:n], r.buf[r.pos:r.pos+n])
	r.pos += n
	return n, nil
}

// sameResult compares two full tokenization outcomes.
func sameResult(t *testing.T, got, want result, ctx string) {
	t.Helper()
	test.T(t, len(got.grammars), len(want.grammars), "grammar count:", ctx)
	for i := range want.grammars {
		test.T(t, got.grammars[i], want.grammars[i], "grammar at", i, ctx)
	}
	test.T(t, string(got.data), string(want.data), "token bytes:", ctx)
	test.T(t, got.err == io.EOF, want.err == io.EOF, "EOF-vs-error classification:", ctx)
	if want.err != io.EOF {
		test.T(t, errCol(t, got.err), errCol(t, want.err), "error column:", ctx)
	}
}

// TestStrictByteByByte compares feeding the input one byte at a time against
// handing over the whole input at once, for valid and invalid documents.
func TestStrictByteByByte(t *testing.T) {
	docs := []string{
		`{"a":1}`,
		`[1,2]`,
		`[1,]`,
		`{"a":1,}`,
		`{"a":`,
		`{"a": [1, 2], "b": {"c": "déé"}}`,
		`"éé\\"`,
		`[1,{"k":["v",null,true,false,1e-3]}]`,
		`  [ 1 , 2 ]  `,
		`{"é":"日本語","z":[true,null]}`,
		`"unterminated`,
		`[1,,2]`,
		`{"a":1} garbage`,
	}
	for _, doc := range docs {
		t.Run(doc, func(t *testing.T) {
			want := collect(NewParserOptions(parse.NewInputString(doc), Options{Strict: true}))
			got := collect(NewParserOptions(parse.NewInput(&oneByteReader{buf: []byte(doc)}), Options{Strict: true}))
			sameResult(t, got, want, doc)
		})
	}
}

// TestStrictChunkedReads repeats each document over readers with every chunk
// size from 1 to the input length, including short reads, and checks the
// result is identical to whole-input parsing. This exercises escapes and
// multi-byte UTF-8 sequences landing on every possible block boundary.
func TestStrictChunkedReads(t *testing.T) {
	docs := []string{
		`{"é":"日本語","esc":"a\"b\\cA","n":[1,2,3]}`,
		`["😀é", "é", "line\nbreak", {"k":true}]`,
		`{"a":1,}`,
		`[1,]`,
		`{"a":`,
		`"unterminated é😀`,
		`[{"x":1},{"y":2},null] trailing`,
	}
	for _, doc := range docs {
		for size := 1; size <= len(doc)+1; size++ {
			for _, short := range []bool{false, true} {
				want := collect(NewParserOptions(parse.NewInputString(doc), Options{Strict: true}))
				r := &chunkReader{buf: []byte(doc), limit: size, shortReads: short}
				got := collect(NewParserOptions(parse.NewInput(r), Options{Strict: true}))
				sameResult(t, got, want, doc)
			}
		}
	}
}

// TestStrictMatchesLenientOnValidJSON checks the strict token stream and byte
// output are identical to the default lenient parser for valid documents.
func TestStrictMatchesLenientOnValidJSON(t *testing.T) {
	docs := []string{
		`null`,
		`15.2`,
		`"abc"`,
		`[]`,
		`{}`,
		`[null, true, 1, "s"]`,
		`{"a": [1, 2], "b": {"c": 3}}`,
		`  { "a" : [1,2] , "b": {"c": 3} }  `,
		`{"é":"😀","esc":"a\"b\\cA"}`,
	}
	for _, doc := range docs {
		t.Run(doc, func(t *testing.T) {
			want := collect(NewParser(parse.NewInputString(doc)))
			test.T(t, want.err, io.EOF)
			got := collect(NewParserOptions(parse.NewInputString(doc), Options{Strict: true}))
			sameResult(t, got, want, doc)
		})
	}
}

// TestStrictLineAndColumn checks that line and column are both reported
// deterministically and independently of how the Reader chunks its data.
func TestStrictLineAndColumn(t *testing.T) {
	docs := []struct {
		json string
		line int
		col  int
	}{
		{"[\n  1,\n]", 3, 1},                 // trailing comma, error at ']' on line 3
		{"{\n \"a\": 1,\n}", 3, 1},           // trailing comma in object
		{"{\n \"a\":\n 1\n \"b\": 2}", 4, 2}, // missing comma
		{"null\ngarbage", 2, 1},              // trailing content on a new line
	}
	for _, tt := range docs {
		t.Run(tt.json, func(t *testing.T) {
			check := func(err error) {
				t.Helper()
				perr, ok := err.(*parse.Error)
				test.That(t, ok, "expected parse error, got:", err)
				line, col, _ := perr.Position()
				test.T(t, line, tt.line)
				test.T(t, col, tt.col)
			}
			whole := collect(NewParserOptions(parse.NewInputString(tt.json), Options{Strict: true}))
			test.That(t, whole.err != nil && whole.err != io.EOF, "must error")
			check(whole.err)

			stream := collect(NewParserOptions(parse.NewInput(&oneByteReader{buf: []byte(tt.json)}), Options{Strict: true}))
			test.That(t, stream.err != nil && stream.err != io.EOF, "must error when streamed")
			check(stream.err)
		})
	}
}

// TestStrictNestedTrailingComma makes sure comma rules apply at every depth.
func TestStrictNestedTrailingComma(t *testing.T) {
	reject := []string{
		`{"a":[1,2,]}`,
		`{"a":{"b":1,}}`,
		`[[1,],2]`,
		`[{"a":1,}]`,
		`[1,2,]`,
	}
	for _, s := range reject {
		got := collect(NewParserOptions(parse.NewInputString(s), Options{Strict: true}))
		test.That(t, got.err != nil && got.err != io.EOF, s, "nested trailing comma must be rejected")
	}
	accept := []string{
		`{"a":[1,2]}`,
		`{"a":{"b":1}}`,
		`[[1],2]`,
		`[{"a":1}]`,
	}
	for _, s := range accept {
		got := collect(NewParserOptions(parse.NewInputString(s), Options{Strict: true}))
		test.T(t, got.err, io.EOF, s)
	}
}

// TestStrictUnicodeEscapeSplitPoint feeds a document with a multi-byte UTF-8
// rune and an escape sequence at every possible chunk boundary and requires
// identical grammar output, bytes and error classification each time.
func TestStrictUnicodeEscapeSplitPoint(t *testing.T) {
	docs := []string{
		`["日本語"]`,
		`["😀"]`,
		`["a\"b\\c"]`,
		`["é", "😀", "é"]`,
		`{"kéy":"valAue"}`,
		`["é"]x`,
		`["é`,
	}
	for _, doc := range docs {
		want := collect(NewParserOptions(parse.NewInputString(doc), Options{Strict: true}))
		for size := 1; size <= len(doc); size++ {
			r := &chunkReader{buf: []byte(doc), limit: size}
			got := collect(NewParserOptions(parse.NewInput(r), Options{Strict: true}))
			sameResult(t, got, want, doc)
		}
	}
}

// TestLenientUnchanged pins the default behavior: trailing commas accepted and
// unterminated arrays/strings surface as io.EOF rather than a parse error.
func TestLenientUnchanged(t *testing.T) {
	// trailing comma still accepted by the default parser
	got := collect(NewParser(parse.NewInputString(`[null,]`)))
	test.T(t, got.err, io.EOF)
	test.T(t, len(got.grammars), 3)
	test.T(t, got.grammars[2], EndArrayGrammar)

	for _, doc := range []string{`{"a":`, `[1,`, `[`, `"abc`} {
		got := collect(NewParser(parse.NewInputString(doc)))
		test.T(t, got.err, io.EOF, doc, "lenient parser leaves EOF to the caller")
	}
	// a lone '{' already produced a parse error in the original lenient parser
	got = collect(NewParser(parse.NewInputString(`{`)))
	test.That(t, got.err != nil && got.err != io.EOF, "lone '{' keeps its original error")
}
