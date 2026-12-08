package xml

import (
	"io"
	"strings"
	"testing"

	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/test"
)

// shortReader returns at most n bytes per Read call and is backed by a
// strings.Reader, so multi-byte UTF-8 sequences can be split across chunks.
type shortReader struct {
	s *strings.Reader
	n int
}

func (r *shortReader) Read(p []byte) (int, error) {
	if len(p) > r.n {
		p = p[:r.n]
	}
	return r.s.Read(p)
}

func validationErr(t *testing.T, doc string) *ValidationError {
	t.Helper()
	err := Validate(NewLexer(parse.NewInputString(doc)))
	if err == nil {
		t.Fatal("expected validation error, got nil for", doc)
	}
	verr, ok := err.(*ValidationError)
	if !ok {
		t.Fatalf("expected *ValidationError, got %T: %v", err, err)
	}
	return verr
}

func TestValidateValid(t *testing.T) {
	var valid = []string{
		"<?x y?><a><b/></a>",
		"<a/>",
		"<a></a>",
		"<a>text</a>",
		"<a> <b>x</b> </a>",
		"<!-- prolog comment --><a/><!-- epilog comment -->",
		"<?pi data?><a><?pi again?></a><?pi tail?>",
		"<!DOCTYPE note><a/>",
		"<a><!-- comment --><![CDATA[cdata]]></a>",
		"  \n\t <a/>  \r\n ",
		`<a b="1" c="2"><d e="3"/></a>`,
		"<a>中文 κείμενο 文本</a>",
	}
	for _, doc := range valid {
		t.Run(doc, func(t *testing.T) {
			if err := Validate(NewLexer(parse.NewInputString(doc))); err != nil {
				test.Fail(t, "expected valid document, got:", err)
			}
		})
	}
}

func TestValidateMismatchedTag(t *testing.T) {
	doc := "<a><b></a></b>"
	verr := validationErr(t, doc)
	// the offending end tag </a> starts at byte 6
	test.T(t, verr.Offset, 6)
	line, col, _ := verr.Position()
	test.T(t, line, 1)
	test.T(t, col, 7)
	if !strings.Contains(verr.Message, "closed by end tag") {
		test.Fail(t, "unexpected message:", verr.Message)
	}
}

func TestValidateSecondRoot(t *testing.T) {
	verr := validationErr(t, "<a/><b/>")
	// the second root <b> starts at byte 4
	test.T(t, verr.Offset, 4)
	if !strings.Contains(verr.Message, "root element") {
		test.Fail(t, "unexpected message:", verr.Message)
	}

	verr = validationErr(t, "<a></a><b></b>")
	test.T(t, verr.Offset, 7)

	// nested elements must not be mistaken for a second root
	if err := Validate(NewLexer(parse.NewInputString("<a><b/></a>"))); err != nil {
		test.Fail(t, err)
	}
}

func TestValidateRequiredExamples(t *testing.T) {
	// the three cases from the task description
	validationErr(t, "<a><b></a></b>")
	validationErr(t, "<a/><b/>")
	if err := Validate(NewLexer(parse.NewInputString("<?x y?><a><b/></a>"))); err != nil {
		test.Fail(t, "expected valid document, got:", err)
	}
}

func TestValidateDuplicateAttribute(t *testing.T) {
	verr := validationErr(t, `<a b="1" b="2"/>`)
	// the second attribute b starts at byte 8
	test.T(t, verr.Offset, 8)
	if !strings.Contains(verr.Message, "duplicate attribute") {
		test.Fail(t, "unexpected message:", verr.Message)
	}

	// the same attribute name in different elements is allowed
	if err := Validate(NewLexer(parse.NewInputString(`<a b="1"><b b="2"/></a>`))); err != nil {
		test.Fail(t, err)
	}
	// PI pseudo-attributes are not element attributes
	if err := Validate(NewLexer(parse.NewInputString(`<?xml a="1" a="2"?><a/>`))); err != nil {
		test.Fail(t, err)
	}
}

func TestValidateTextOutsideRoot(t *testing.T) {
	verr := validationErr(t, "stray<a/>")
	test.T(t, verr.Offset, 0)
	if !strings.Contains(verr.Message, "outside the root element") {
		test.Fail(t, "unexpected message:", verr.Message)
	}
	validationErr(t, "<a/>tail")
	// whitespace is fine before and after the root
	if err := Validate(NewLexer(parse.NewInputString("  \n<a/>\r\n "))); err != nil {
		test.Fail(t, err)
	}
}

func TestValidateLegalPositions(t *testing.T) {
	// CDATA only inside element content
	verr := validationErr(t, "<![CDATA[x]]><a/>")
	test.T(t, verr.Offset, 0)
	if !strings.Contains(verr.Message, "CDATA") {
		test.Fail(t, "unexpected message:", verr.Message)
	}
	validationErr(t, "<a/><![CDATA[x]]>")

	// DOCTYPE only once and only in the prolog
	validationErr(t, "<!DOCTYPE a><!DOCTYPE b><a/>")
	validationErr(t, "<a/><!DOCTYPE a>")
	if err := Validate(NewLexer(parse.NewInputString("<!DOCTYPE a><a/>"))); err != nil {
		test.Fail(t, err)
	}

	// comments and PIs anywhere outside tags
	if err := Validate(NewLexer(parse.NewInputString("<!--c--><?p?><a><!--c--><?p?></a><!--c--><?p?>"))); err != nil {
		test.Fail(t, err)
	}

	// end tag without an open element
	verr = validationErr(t, "</a>")
	test.T(t, verr.Offset, 0)
}

func TestValidateTruncation(t *testing.T) {
	var truncated = []string{
		"<a",
		"<a ",
		`<a b="1"`,
		"<a><b></b>",
		"<a><b>",
		"<!-- unterminated comment",
		"<![CDATA[ unterminated",
		"",
	}
	for _, doc := range truncated {
		t.Run(doc, func(t *testing.T) {
			err := Validate(NewLexer(parse.NewInputString(doc)))
			if err == nil {
				test.Fail(t, "expected error for truncated document")
				return
			}
			if err == io.EOF {
				test.Fail(t, "truncated document must produce a validation error, not bare io.EOF")
			}
			verr, ok := err.(*ValidationError)
			if !ok {
				// the lexer's own errors (e.g. NULL bytes) may be non-validation errors
				return
			}
			// offset must stay within the document
			if verr.Offset < 0 || verr.Offset > len(doc) {
				test.Fail(t, "offset", verr.Offset, "out of range for length", len(doc))
			}
		})
	}

	// an end token lexically completed before EOF is balanced even without '>'
	if err := Validate(NewLexer(parse.NewInputString("<a><b/></a"))); err != nil {
		test.Fail(t, "balanced tags without final '>' must validate, got:", err)
	}

	// explicit EOF checks with exact offsets
	verr := validationErr(t, "<a><b>")
	test.T(t, verr.Offset, len("<a><b>"))
	if !strings.Contains(verr.Message, "not closed") {
		test.Fail(t, "unexpected message:", verr.Message)
	}

	verr = validationErr(t, "<a ")
	if !strings.Contains(verr.Message, "start tag is not closed") {
		test.Fail(t, "unexpected message:", verr.Message)
	}

	verr = validationErr(t, "")
	if !strings.Contains(verr.Message, "no root element") {
		test.Fail(t, "unexpected message:", verr.Message)
	}
}

// lex runs the plain Lexer over input and returns the token-type sequence and
// the absolute offset at which each token started.
func lex(t *testing.T, input *parse.Input) (TTs, []int) {
	t.Helper()
	var tts TTs
	var offsets []int
	l := NewLexer(input)
	for {
		tt, data := l.Next()
		if tt == ErrorToken {
			if l.Err() != io.EOF {
				t.Fatalf("unexpected lexer error: %v", l.Err())
			}
			return tts, offsets
		}
		tts = append(tts, tt)
		// the token started len(data) bytes before the current position
		offsets = append(offsets, input.Offset()-len(data))
	}
}

func TestValidateShortReads(t *testing.T) {
	docs := []string{
		"<?x y?><a><b/></a>",
		"<a><b></a></b>",
		"<a/><b/>",
		"<!--c--><a b=\"1\" b=\"2\">中文 κείμενο 文本</a>tail",
		"<a><b>truncated",
		"  \n\t <root><child/></root>  \r\n ",
	}
	for _, doc := range docs {
		// reference result on the whole document
		refTTs, refOffsets := lex(t, parse.NewInputString(doc))
		refErr := Validate(NewLexer(parse.NewInputString(doc)))

		for chunk := 1; chunk <= len(doc)+1; chunk++ {
			r := &shortReader{s: strings.NewReader(doc), n: chunk}
			input := parse.NewInput(r)
			v := NewValidator(NewLexer(input))

			var gotTTs TTs
			var gotOffsets []int
			var gotErr error
			for {
				tt, data := v.Next()
				if tt == ErrorToken {
					gotErr = v.Err()
					break
				}
				gotTTs = append(gotTTs, tt)
				gotOffsets = append(gotOffsets, input.Offset()-len(data))
			}

			if (refErr == nil || refErr == io.EOF) != (gotErr == nil || gotErr == io.EOF) {
				t.Fatalf("doc %q chunk %d: error mismatch ref=%v got=%v", doc, chunk, refErr, gotErr)
			}
			if refErr != nil && refErr != io.EOF {
				refV, refOK := refErr.(*ValidationError)
				gotV, gotOK := gotErr.(*ValidationError)
				if refOK != gotOK {
					t.Fatalf("doc %q chunk %d: error type mismatch ref=%T got=%T", doc, chunk, refErr, gotErr)
				}
				if refOK && refV.Offset != gotV.Offset {
					t.Fatalf("doc %q chunk %d: offset mismatch ref=%d got=%d", doc, chunk, refV.Offset, gotV.Offset)
				}
			} else {
				test.T(t, gotTTs, refTTs)
				test.T(t, gotOffsets, refOffsets)
			}
		}
	}
}

func TestValidateTokenPassthrough(t *testing.T) {
	doc := `<?xml version="1.0"?><!DOCTYPE note><a b="1" c='2'>text<!--c--><![CDATA[d]]><b/></a>`
	l := NewLexer(parse.NewInputString(doc))
	v := NewValidator(NewLexer(parse.NewInputString(doc)))
	for {
		ttL, dataL := l.Next()
		ttV, dataV := v.Next()
		test.T(t, ttV, ttL)
		test.String(t, string(dataV), string(dataL))
		if ttL == ErrorToken {
			test.T(t, l.Err(), io.EOF)
			test.T(t, v.Err(), io.EOF)
			break
		}
		test.String(t, string(v.Text()), string(l.Text()))
		test.String(t, string(v.AttrVal()), string(l.AttrVal()))
	}
}

func TestValidateOffsetAcrossMultibyte(t *testing.T) {
	// four multibyte characters (3 bytes each) before the offending second root
	doc := "<a>中文文本</a><b/>"
	verr := validationErr(t, doc)
	// <a> = 3, 4 runes * 3 bytes = 12, </a> = 4 => second root at 19
	test.T(t, verr.Offset, 19)
}

// errReader fails with a non-EOF error after delivering prefix bytes.
type errReader struct {
	prefix []byte
	err    error
}

func (r *errReader) Read(p []byte) (int, error) {
	if len(r.prefix) == 0 {
		return 0, r.err
	}
	n := copy(p, r.prefix)
	r.prefix = r.prefix[n:]
	return n, nil
}

func TestValidateReaderError(t *testing.T) {
	myErr := io.ErrUnexpectedEOF
	v := NewValidator(NewLexer(parse.NewInput(&errReader{
		prefix: []byte("<a><b>"),
		err:    myErr,
	})))
	for {
		if tt, _ := v.Next(); tt == ErrorToken {
			// a reader error other than io.EOF must surface unchanged
			test.T(t, v.Err(), myErr)
			return
		}
	}
}

func TestValidateOffsetMethod(t *testing.T) {
	v := NewValidator(NewLexer(parse.NewInputString("<a><b/></a>")))
	tt, _ := v.Next()
	test.T(t, tt, StartTagToken)
	test.T(t, v.Offset(), 0)
	tt, _ = v.Next()
	test.T(t, tt, StartTagCloseToken)
	test.T(t, v.Offset(), 2)
	tt, _ = v.Next()
	test.T(t, tt, StartTagToken)
	test.T(t, v.Offset(), 3)
}
