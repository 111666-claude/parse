package json

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/test"
)

////////////////////////////////////////////////////////////////
// helpers

// strictResult is the outcome of fully tokenizing one input.
type strictResult struct {
	grammars []GrammarType
	data     []byte
	err      error
}

// collectStrict tokenizes an input until ErrorGrammar, returning the grammar
// types, the concatenation of every token's bytes, and the terminal error.
func collectStrict(p *Parser) strictResult {
	var r strictResult
	for {
		gt, data := p.Next()
		if gt == ErrorGrammar {
			r.err = p.Err()
			return r
		}
		r.grammars = append(r.grammars, gt)
		r.data = append(r.data, data...)
	}
}

// position extracts the 1-indexed line and column of a *parse.Error, or -1, -1
// for any other error.
func position(err error) (int, int) {
	if perr, ok := err.(*parse.Error); ok {
		line, col, _ := perr.Position()
		return line, col
	}
	return -1, -1
}

func strictParser(r *parse.Input) *Parser {
	return NewParserOptions(r, Options{Strict: true})
}

func strictReader(r io.Reader) *Parser {
	return NewParserOptions(parse.NewInput(r), Options{Strict: true})
}

// chunkReader returns at most limit bytes per Read call. With shortReads it
// returns a single byte even when the input and caller buffer allow more,
// emulating a Reader that keeps producing short reads.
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
	if len(p) == 0 {
		return 0, nil
	}
	n := r.limit
	if r.shortReads && 1 < n {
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

// oneByteReader returns one byte per Read call, plus a final (0, io.EOF).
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

// sameStrictResult asserts two tokenizations agree on token sequence, bytes,
// EOF classification and error position.
func sameStrictResult(t *testing.T, got, want strictResult, ctx string) {
	t.Helper()
	test.T(t, len(got.grammars), len(want.grammars), "grammar count:", ctx)
	for i := range want.grammars {
		test.T(t, got.grammars[i], want.grammars[i], "grammar at", i, ctx)
	}
	test.T(t, string(got.data), string(want.data), "token bytes:", ctx)
	test.T(t, got.err == io.EOF, want.err == io.EOF, "EOF classification:", ctx)
	if want.err != io.EOF {
		gline, gcol := position(got.err)
		wline, wcol := position(want.err)
		test.T(t, gline, wline, "error line:", ctx)
		test.T(t, gcol, wcol, "error column:", ctx)
	}
}

////////////////////////////////////////////////////////////////
// required samples

func TestStrictDuplicateKeys(t *testing.T) {
	// The two required samples must be rejected with a duplicate key error.
	reject := []string{
		`{"a":1,"a":2}`,
		`{"a":1,"a":2}`,
	}
	for _, doc := range reject {
		t.Run(doc, func(t *testing.T) {
			got := collectStrict(strictParser(parse.NewInputString(doc)))
			test.That(t, got.err != nil && got.err != io.EOF, "duplicate key must be rejected, got:", got.err)
			test.That(t, strings.Contains(got.err.Error(), "duplicate object key 'a'"), "error must name the key, got:", got.err)
			// the error points at the duplicate key itself (1-indexed column)
			_, col := position(got.err)
			test.T(t, col, 8)
		})
	}

	// And this one must pass.
	in := parse.NewInputString(`{"a":1,"b":2}`)
	got := collectStrict(strictParser(in))
	test.T(t, got.err, io.EOF)
	test.T(t, in.Offset(), in.Len(), "all bytes must be consumed")
}

func TestStrictDuplicateKeyVariants(t *testing.T) {
	// Equivalent spellings of the same decoded key.
	reject := []struct {
		json string
		key  string
	}{
		{`{"a":1,"a":2}`, "a"},
		{`{"a":1,"a":2}`, "a"},
		{`{"a":1,"\u0061":2}`, "a"},
		{`{"\u0061":1,"a":2}`, "a"},
		{`{"A":1,"\u0041":2}`, "A"},
		{`{"\u00e9":1,"é":2}`, "é"},
		{`{"é":1,"\u00e9":2}`, "é"},
		{`{"\n":1,"\u000a":2}`, "\n"},
		{`{"\"":1,"\u0022":2}`, `"`},
		{`{"\\":1,"\u005c":2}`, `\`},
		{`{"\/":1,"/":2}`, "/"},
		{`{"\ud83d\ude00":1,"😀":2}`, "😀"},
		{`{"😀":1,"\ud83d\ude00":2}`, "😀"},
		{`{"\ud83d":1,"\ud83d":2}`, `\ud83d`},
		{`{"\ude00":1,"\ude00":2}`, `\ude00`},
		{`{"":1,"":2}`, ""},
	}
	for _, tt := range reject {
		t.Run(tt.json, func(t *testing.T) {
			got := collectStrict(strictParser(parse.NewInputString(tt.json)))
			test.That(t, got.err != nil && got.err != io.EOF, "must be rejected, got:", got.err)
			test.That(t, strings.Contains(got.err.Error(), "duplicate object key '"+tt.key+"'"), "error must name the decoded key", tt.key, "got:", got.err)
		})
	}

	// Escapes that decode to distinct keys must not be reported.
	accept := []string{
		`{"a":1,"A":2}`,
		`{"a":1,"a\"b":2}`,
		`{"a":1,"a\nb":2}`,
		`{"\u00e9":1,"e":2}`,
		`{"a":1,"aa":2}`,
		`{"":1,"a":2}`,
		`{"\u0061b":1,"a":2}`,
	}
	for _, doc := range accept {
		t.Run(doc, func(t *testing.T) {
			in := parse.NewInputString(doc)
			got := collectStrict(strictParser(in))
			test.T(t, got.err, io.EOF, "distinct keys must be accepted")
			test.T(t, in.Offset(), in.Len())
		})
	}
}

func TestStrictDuplicateKeyScopes(t *testing.T) {
	// Same key in sibling objects is allowed.
	accept := []string{
		`[{"a":1},{"a":2}]`,
		`{"x":{"a":1},"y":{"a":2}}`,
		`{"a":1,"b":{"a":2},"c":{"a":3}}`,
		`{"a":{"b":1},"b":2}`,
		`[{"a":1},{"b":{"a":2}}]`,
		`[{"a":1},[{"a":2}]]`,
		`{"x":[{"a":1},{"a":2}]}`,
	}
	for _, doc := range accept {
		t.Run(doc, func(t *testing.T) {
			in := parse.NewInputString(doc)
			got := collectStrict(strictParser(in))
			test.T(t, got.err, io.EOF, "reused key in a different object must be accepted")
			test.T(t, in.Offset(), in.Len())
		})
	}

	// Duplicates are detected at the right object scope.
	nestedReject := []struct {
		json string
		key  string
	}{
		{`{"a":{"b":1,"b":2}}`, "b"},
		{`[{"a":1,"a":2}]`, "a"},
		{`{"o":{"a":1,"a":2},"b":3}`, "a"},
		{`{"a":1,"o":{"a":2},"a":3}`, "a"},
		{`{"o":[{"a":1,"a":2}]}`, "a"},
		{`[[{"a":1,"a":2}]]`, "a"},
		{`{"o":{"o":{"a":1,"a":2}}}`, "a"},
	}
	for _, tt := range nestedReject {
		t.Run(tt.json, func(t *testing.T) {
			got := collectStrict(strictParser(parse.NewInputString(tt.json)))
			test.That(t, got.err != nil && got.err != io.EOF, "must be rejected")
			test.That(t, strings.Contains(got.err.Error(), "duplicate object key '"+tt.key+"'"), "error key:", got.err)
		})
	}

	// An object's keys stop being tracked once it is closed, so an outer key
	// may repeat the name of a key used in an object nested earlier.
	for _, doc := range []string{
		`{"inner":{"a":1},"a":2}`,
		`{"a":{"b":1},"b":{"c":2},"c":3}`,
	} {
		in := parse.NewInputString(doc)
		got := collectStrict(strictParser(in))
		test.T(t, got.err, io.EOF, "outer key may repeat a key from a nested object")
		test.T(t, in.Offset(), in.Len())
	}

	// Empty objects and arrays are fine and do not disturb nesting.
	for _, doc := range []string{`{}`, `[]`, `[{},{}]`, `{"a":{}}`, `{"a":[]}`, `[[],{}]`, `{"a":{},"b":{}}`} {
		got := collectStrict(strictParser(parse.NewInputString(doc)))
		test.T(t, got.err, io.EOF, doc)
	}
}

func TestStrictDuplicateKeyPosition(t *testing.T) {
	// Multiline document: the duplicate key must report its own line/column.
	doc := "{\n  \"a\": 1,\n  \"b\": 2,\n  \"a\": 3\n}"
	got := collectStrict(strictParser(parse.NewInputString(doc)))
	test.That(t, got.err != nil && got.err != io.EOF, "must reject")
	line, col := position(got.err)
	test.T(t, line, 4)
	test.T(t, col, 3)
}

func TestStrictDuplicateKeyDoesNotConsumeRest(t *testing.T) {
	// The duplicate key must be reported without consuming it or the input
	// after it: the lexeme still holds the key and the colon still follows.
	doc := `{"a":1,"a":2}`
	z := parse.NewInputString(doc)
	p := strictParser(z)
	got := collectStrict(p)
	test.That(t, got.err != nil && got.err != io.EOF, "must reject")
	// only the first pair was returned as tokens
	test.T(t, len(got.grammars), 3) // StartObject, "a", 1
	test.Bytes(t, p.r.Lexeme(), []byte(`"a"`), "duplicate key is not shifted away")
	test.T(t, p.r.Peek(0), byte(':'), "input after the duplicate key is untouched")
}

////////////////////////////////////////////////////////////////
// streaming

func TestStrictDuplicateKeysStreaming(t *testing.T) {
	// Every chunk size, including short reads, must produce the same result.
	docs := []string{
		`{"a":1,"a":2}`,
		`{"a":1,"a":2}`,
		`{"a":1,"b":2}`,
		`{"key":"é","key":"é"}`,
		`{"\u00e9":1,"é":2}`,
		`{"é":1,"\u00e9":2}`,
		`{"😀":1,"\ud83d\ude00":2}`,
		`{"a":"日本語","a":2}`,
		`{"a":1,"b":{"a":2}}`,
		`{"a":1,"b":{"a":2,"a":3}}`,
		`{"long key name":1,"long key name":2}`,
	}
	for _, doc := range docs {
		t.Run(doc, func(t *testing.T) {
			want := collectStrict(strictParser(parse.NewInputString(doc)))
			for size := 1; size <= len(doc)+1; size++ {
				for _, short := range []bool{false, true} {
					r := &chunkReader{buf: []byte(doc), limit: size, shortReads: short}
					got := collectStrict(strictReader(r))
					sameStrictResult(t, got, want, fmt.Sprint(doc, " size ", size, " short ", short))
				}
			}
			// and one byte at a time
			got := collectStrict(strictReader(&oneByteReader{buf: []byte(doc)}))
			sameStrictResult(t, got, want, doc+" byte-by-byte")
		})
	}
}

func TestStrictDuplicateKeysUTF8AndEscapesAcrossChunks(t *testing.T) {
	// A duplicate pair whose UTF-8 and escape sequences land on every possible
	// block boundary must still be detected with the same position.
	docs := []string{
		`{"日本語":1,"日本語":2}`,
		`{"é":1,"\u00e9":2}`,
		`{"\u00e9":1,"é":2}`,
		`{"😀":1,"\ud83d\ude00":2}`,
		`{"\ud83d\ude00":1,"😀":2}`,
		`{"a\\b":1,"a\\b":2}`,
		`{"a\"b":1,"a\"b":2}`,
	}
	for _, doc := range docs {
		want := collectStrict(strictParser(parse.NewInputString(doc)))
		test.That(t, want.err != nil && want.err != io.EOF, "duplicate must be rejected", doc)
		for size := 1; size <= len(doc); size++ {
			r := &chunkReader{buf: []byte(doc), limit: size}
			got := collectStrict(strictReader(r))
			sameStrictResult(t, got, want, fmt.Sprintf("%q size %d", doc, size))
		}
	}
}

////////////////////////////////////////////////////////////////
// compatibility and existing behaviour

func TestStrictDefaultParserAcceptsDuplicates(t *testing.T) {
	// The default Parser must not reject duplicate keys and must return the
	// tokens in the same order as before: keys, values, and structural tokens.
	docs := []string{
		`{"a":1,"a":2}`,
		`{"a":1,"a":2}`,
		`{"a":1,"a":2,"a":3}`,
	}
	for _, doc := range docs {
		t.Run(doc, func(t *testing.T) {
			got := collectStrict(NewParser(parse.NewInputString(doc)))
			test.T(t, got.err, io.EOF, "default parser accepts duplicate keys")
			pairs := strings.Count(doc, `"a"`)
			// per pair: key token and value token
			test.T(t, len(got.grammars), 2*pairs+2, "token count")
			test.T(t, got.grammars[0], StartObjectGrammar)
			test.T(t, got.grammars[len(got.grammars)-1], EndObjectGrammar)
			for i := 1; i < len(got.grammars)-1; i++ {
				if i%2 == 1 {
					test.T(t, got.grammars[i], StringGrammar, "key token", i)
				} else {
					test.T(t, got.grammars[i], NumberGrammar, "value token", i)
				}
			}
			// tokens do not include commas or colons; compare against the
			// input with its structural punctuation removed
			punctuation := strings.NewReplacer(",", "", ":", "")
			test.T(t, string(got.data), punctuation.Replace(doc), "tokens cover the input unchanged")
		})
	}
}

func TestStrictMatchesDefaultOnValidJSON(t *testing.T) {
	// On duplicate-free input the strict parser must produce exactly the same
	// tokens, bytes and order as the default parser.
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
		`{"x":{"y":1},"y":{"x":2}}`,
		`[{"a":1},{"a":2}]`,
		`{"a":1,"b":2}`,
	}
	for _, doc := range docs {
		t.Run(doc, func(t *testing.T) {
			want := collectStrict(NewParser(parse.NewInputString(doc)))
			test.T(t, want.err, io.EOF, "default must parse it")
			got := collectStrict(strictParser(parse.NewInputString(doc)))
			sameStrictResult(t, got, want, doc)
		})
	}
}

func TestStrictNonDuplicateErrorsUnchanged(t *testing.T) {
	// Syntax errors must be reported exactly like the default parser does.
	docs := []struct {
		json string
		col  int
	}{
		{`{0: 1}`, 2},
		{`{"a" 1}`, 6},
		{`1.`, 2},
		{`{"a":1 "b":2}`, 8},
		{`[1 2]`, 4},
	}
	for _, tt := range docs {
		t.Run(tt.json, func(t *testing.T) {
			want := collectStrict(NewParser(parse.NewInputString(tt.json)))
			test.That(t, want.err != nil && want.err != io.EOF, "default must error")
			got := collectStrict(strictParser(parse.NewInputString(tt.json)))
			test.That(t, got.err != nil && got.err != io.EOF, "strict must error")
			_, wcol := position(want.err)
			_, gcol := position(got.err)
			test.T(t, gcol, wcol, "same column as the default parser")
			test.T(t, gcol, tt.col)
		})
	}
}

func TestStrictDecodeKeyUnit(t *testing.T) {
	// Unit tests for the key decoder used for comparison.
	var decodeTests = []struct {
		lexeme string
		want   string
	}{
		{`""`, ""},
		{`"a"`, "a"},
		{`"\u0061"`, "a"},
		{`"\u00e9"`, "é"},
		{`"\ud83d\ude00"`, "😀"},
		{`"\ud83d"`, `\ud83d`}, // lone high surrogate kept verbatim
		{`"\ude00"`, `\ude00`}, // lone low surrogate kept verbatim
		{`"\uD83D\uDE00"`, "😀"},
		{`"\uZZZZ"`, `\uZZZZ`},
		{`"\u006"`, `\u006`},
		{`"a\nb"`, "a\nb"},
		{`"a\tb"`, "a\tb"},
		{`"a\rb"`, "a\rb"},
		{`"a\bb"`, "a\bb"},
		{`"a\fb"`, "a\fb"},
		{`"a\/b"`, "a/b"},
		{`"a\"b"`, `a"b`},
		{`"a\\b"`, `a\b`},
		{`"a\x"`, `a\x`}, // invalid escape kept verbatim
		{`"`, `"`},       // malformed lexeme without a closing quote
	}
	for _, tt := range decodeTests {
		t.Run(tt.lexeme, func(t *testing.T) {
			test.T(t, decodeKey([]byte(tt.lexeme)), tt.want)
		})
	}
}

func TestStrictDuplicateKeyNoScope(t *testing.T) {
	// A key can only be parsed inside an object, but the guard must stay safe
	// if duplicateKey is ever reached without an object scope.
	p := strictParser(parse.NewInputString(`"k"`))
	test.That(t, !p.duplicateKey([]byte(`"k"`)), "no object scope means no duplicate")
}

func TestStrictDuplicateKeysEmptyAndSingleKey(t *testing.T) {
	// Empty objects and single-key objects exercise the scope stack without
	// any key comparisons.
	docs := []string{`{}`, `{"a":1}`, `[]`, `[[]]`, `{"a":{"b":{}}}`, `{"a":1,"b":2,"c":3}`}
	for _, doc := range docs {
		got := collectStrict(strictParser(parse.NewInputString(doc)))
		test.T(t, got.err, io.EOF, doc)
	}
}

func TestStrictDuplicateKeysExisting(t *testing.T) {
	// All pre-existing JSON tests must keep passing with strict mode enabled
	// for documents that have no duplicate keys.
	var existing = []string{
		`{"a": "b", "c": "d"}`,
		`{"a": [1, 2], "b": {"c": 3}}`,
		`[null,]`,
		`{"":"null"}`,
		`{"key": [5, "string", null, true]}`,
	}
	for _, doc := range existing {
		got := collectStrict(strictParser(parse.NewInputString(doc)))
		test.T(t, got.err, io.EOF, doc, "no duplicate keys, must parse")
	}
}

func TestStrictShortReads(t *testing.T) {
	// io.Reader implementations that return short reads must not change the
	// result. NewInput reads the whole input up front, so short reads are
	// transparent.
	doc := `{"a":1,"a":2}`
	want := collectStrict(strictParser(parse.NewInputString(doc)))
	for _, r := range []io.Reader{
		&oneByteReader{buf: []byte(doc)},
		bytes.NewBufferString(doc),
		test.NewPlainReader(bytes.NewBufferString(doc)),
		&chunkReader{buf: []byte(doc), limit: 3, shortReads: true},
	} {
		got := collectStrict(strictReader(r))
		sameStrictResult(t, got, want, fmt.Sprintf("%T", r))
	}
}
