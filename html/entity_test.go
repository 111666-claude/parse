package html

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/test"
)

// uid166ChunkReader is an io.Reader that returns at most size bytes per Read, so a
// size of 1 models a strictly byte-by-byte Reader.
type uid166ChunkReader struct {
	data []byte
	pos  int
	size int
}

func (r *uid166ChunkReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	n := r.size
	if n > len(p) {
		n = len(p)
	}
	if rem := len(r.data) - r.pos; n > rem {
		n = rem
	}
	copy(p, r.data[r.pos:r.pos+n])
	r.pos += n
	return n, nil
}

// TestUID166EntityLexerFixedInput covers the acceptance input from the task: the
// optional event layer yields semantic attribute and text values while the
// original Lexer keeps delivering the raw references.
func TestUID166EntityLexerFixedInput(t *testing.T) {
	input := `<p title="&amp; &copycat">A &amp; B &#x1F600;</p>`

	// Optional character-reference event layer.
	l := NewEntityLexer(parse.NewInputString(input))
	var attrVal, textVal string
	for {
		tt, _ := l.Next()
		if tt == ErrorToken {
			test.T(t, l.Err(), io.EOF)
			break
		}
		switch tt {
		case AttributeToken:
			test.String(t, string(l.AttrKey()), "title")
			test.String(t, string(l.AttrVal()), "& &copycat")
			test.String(t, string(l.RawAttrVal()), `"&amp; &copycat"`)
			attrVal = string(l.AttrVal())
		case TextToken:
			textVal = string(l.Text())
		}
	}
	test.String(t, attrVal, "& &copycat")
	test.String(t, textVal, "A & B 😀")

	// The original Lexer is unchanged and still delivers raw bytes.
	raw := NewLexer(parse.NewInputString(input))
	var rawAttrVal, rawText string
	var rawTokens strings.Builder
	for {
		tt, data := raw.Next()
		if tt == ErrorToken {
			test.T(t, raw.Err(), io.EOF)
			break
		}
		rawTokens.Write(data)
		switch tt {
		case AttributeToken:
			rawAttrVal = string(raw.AttrVal())
		case TextToken:
			rawText = string(raw.Text())
		}
	}
	test.String(t, rawAttrVal, `"&amp; &copycat"`)
	test.String(t, rawText, "A &amp; B &#x1F600;")
	test.String(t, rawTokens.String(), input)

	// The embedded original Lexer is the raw token interface.
	el := NewEntityLexer(parse.NewInputString(input))
	for {
		tt, _ := el.Next()
		if tt == AttributeToken {
			test.Bytes(t, el.Lexer.AttrVal(), []byte(`"&amp; &copycat"`))
			break
		} else if tt == ErrorToken {
			test.Fail(t, "missing attribute token")
			break
		}
	}
}

func TestUID166DecodeCharacterReferences(t *testing.T) {
	textCases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"no entities", "no entities"},
		{"&amp;", "&"},
		{"&lt;", "<"},
		{"&gt;", ">"},
		{"&quot;", `"`},
		{"&apos;", "'"},
		{"&AMP;", "&"}, // identifiers are case-sensitive
		{"&#x1F600;", "😀"},
		{"&#x1F600", "😀"}, // numeric reference without trailing semicolon
		{"&#X1F600;", "😀"},
		{"&#128512;", "😀"},
		{"&#128512", "😀"},
		{"&#x80;", "€"}, // legacy Windows-1252 mapping
		{"&#128;", "€"},
		{"&#x82;", "‚"},
		{"&#130;", "‚"},
		{"&#x9F;", "Ÿ"},
		{"&#0;", "�"},
		{"&#x0;", "�"},
		{"&#xD800;", "�"}, // surrogate
		{"&#xDFFF;", "�"},
		{"&#x110000;", "�"},               // above maximum code point
		{"&#999999999999999999999;", "�"}, // overflow
		{"&#1;", "\x01"},                  // C0 control is kept (parse error only)
		{"&#9;", "\t"},                    // ASCII whitespace control is kept
		{"&#10;", "\n"},
		{"&#xFFFE;", "￾"}, // noncharacter is kept
		{"&copy;", "©"},
		{"&copy", "©"}, // semicolon-less legacy identifier in text
		{"&copycat", "©cat"},
		{"&notit;", "¬it;"}, // spec example: longest prefix "not" in text
		{"&notin;", "∉"},
		{"&NotEqualTilde;", "≂̸"}, // two code points
		{"&unknown;", "&unknown;"},
		{"&unknown", "&unknown"},
		{"&", "&"},
		{"& ", "& "},
		{"&#;", "&#;"},
		{"&#x;", "&#x;"},
		{"&#abc;", "&#abc;"},
		{"&#xZZ;", "&#xZZ;"},
		{"a&amp;b&#x1F600;c", "a&b😀c"},
		{"é😀&amp;", "é😀&"}, // UTF-8 bytes pass through
		{"&amp&amp;", "&&"},
	}
	for _, tc := range textCases {
		got := string(DecodeCharacterReferences([]byte(tc.in), false))
		test.String(t, got, tc.want, fmt.Sprintf("text decode for %q", tc.in))
	}

	attrCases := []struct {
		in   string
		want string
	}{
		{"&amp;", "&"},
		{"&amp; &copycat", "& &copycat"}, // the task's attribute fixture
		{"&copycat", "&copycat"},         // legacy prefix followed by letter
		{"&notit;", "&notit;"},           // spec attribute example stays intact
		{"&copy", "©"},                   // no following character: decodes
		{"&copy ", "© "},                 // followed by space: decodes
		{"&copy;", "©"},
		{"&copy=", "&copy="}, // followed by '=': blocked
		{"&copy1", "&copy1"}, // followed by digit: blocked
		{"&copyc", "&copyc"},
		{"&amp=1", "&amp=1"},
		{"&amp1", "&amp1"},
		{"&amp;x", "&x"},
		{"&#x1F600", "😀"},
		{"a&amp;b", "a&b"},
		{"&unknown;", "&unknown;"},
		{"é&copycat😀", "é&copycat😀"},
	}
	for _, tc := range attrCases {
		got := string(DecodeCharacterReferences([]byte(tc.in), true))
		test.String(t, got, tc.want, fmt.Sprintf("attribute decode for %q", tc.in))
	}
}

// TestUID166EntityLexerAttributeQuoting checks quoted (single and double) and
// unquoted attribute values through the event layer.
func TestUID166EntityLexerAttributeQuoting(t *testing.T) {
	doc := `<p a="&amp;x" b='&copycat' c=&amp;y d=&copycat e="&#x1F600;" f='&copy; &copy'></p>`
	l := NewEntityLexer(parse.NewInputString(doc))
	attrs := map[string]string{}
	for {
		tt, _ := l.Next()
		if tt == ErrorToken {
			test.T(t, l.Err(), io.EOF)
			break
		}
		if tt == AttributeToken {
			attrs[string(l.AttrKey())] = string(l.AttrVal())
		}
	}
	test.T(t, attrs, map[string]string{
		"a": "&x",
		"b": "&copycat",
		"c": "&y",
		"d": "&copycat",
		"e": "😀",
		"f": "© ©",
	})
}

// TestUID166EntityLexerRawContentNotDecoded ensures script/style raw text, comments
// and CDATA sections are delivered verbatim, while RCDATA title/textarea and
// ordinary text are decoded.
func TestUID166EntityLexerRawContentNotDecoded(t *testing.T) {
	doc := `<script>if (a &amp; b) { x = "&lt;"; }</script>` +
		`<style>.a::before { content: "&amp;"; }</style>` +
		`<!-- &amp; --><![CDATA[&amp;]]>` +
		`<title>&amp;</title><textarea>&amp;</textarea>`
	l := NewEntityLexer(parse.NewInputString(doc))

	var lastTag, commentText, cdataText string
	textByTag := map[string]string{}
	for {
		tt, data := l.Next()
		if tt == ErrorToken {
			test.T(t, l.Err(), io.EOF)
			break
		}
		switch tt {
		case StartTagToken:
			lastTag = string(l.Text())
		case EndTagToken:
			lastTag = ""
		case CommentToken:
			commentText = string(l.Text())
		case TextToken:
			if bytes.HasPrefix(data, []byte("<![CDATA[")) {
				cdataText = string(l.Text())
			} else {
				textByTag[lastTag] = string(l.Text())
			}
		}
	}
	test.String(t, textByTag["script"], `if (a &amp; b) { x = "&lt;"; }`)
	test.String(t, textByTag["style"], `.a::before { content: "&amp;"; }`)
	test.String(t, textByTag["title"], "&")
	test.String(t, textByTag["textarea"], "&")
	test.String(t, commentText, " &amp; ")
	test.String(t, cdataText, "&amp;")
}

// TestUID166EntityDecoderChunkEquivalence feeds the same segments through the
// streaming decoder and reader in every chunk size, including one byte at a
// time and splits inside references and UTF-8 sequences, and requires the
// result to equal the whole-segment decode.
func TestUID166EntityDecoderChunkEquivalence(t *testing.T) {
	segments := []struct {
		attr bool
		s    string
	}{
		{false, `A &amp; B &#x1F600`},
		{true, `&amp; &copycat`},
		{true, `&copycat`},
		{false, `&copycat`},
		{false, `&notit; I tell you &notin;`},
		{true, `&notit; &copy= &amp1 &#x1F600;`},
		{false, "é😀&amp;😀"},
		{true, `a&amp;b&#x80;c&#0;d`},
		{false, `&amp&#x1F600;&copy;`},
		{false, strings.Repeat("&amp;", 100) + "😀"},
		{false, `&#` + strings.Repeat("0", 50) + `1;`},
		{true, `title="x" &copycat &amp;`},
	}
	for _, seg := range segments {
		want := DecodeCharacterReferences([]byte(seg.s), seg.attr)
		for _, chunk := range []int{1, 2, 3, 5, 7, 64} {
			d := NewEntityDecoder(seg.attr)
			_, err := io.Copy(d, &uid166ChunkReader{data: []byte(seg.s), size: chunk})
			test.T(t, err, nil, fmt.Sprintf("feed decoder chunk=%d", chunk))
			got := d.Flush()
			test.Bytes(t, got, want, fmt.Sprintf("EntityDecoder chunk=%d attr=%v segment=%q", chunk, seg.attr, seg.s))

			er := NewEntityReader(&uid166ChunkReader{data: []byte(seg.s), size: chunk}, seg.attr)
			gotAll, err := io.ReadAll(er)
			test.T(t, err, nil, fmt.Sprintf("read entity reader chunk=%d", chunk))
			test.Bytes(t, gotAll, want, fmt.Sprintf("EntityReader chunk=%d attr=%v segment=%q", chunk, seg.attr, seg.s))
		}
	}
}

// TestUID166EntityLexerByteReader drives the event lexer from a strictly
// byte-at-a-time Reader; parse.Input reads it all internally, but this guards
// the end-to-end path used by callers with streaming sources.
func TestUID166EntityLexerByteReader(t *testing.T) {
	input := `<p title="&amp; &copycat">A &amp; B &#x1F600;</p>`
	l := NewEntityLexer(parse.NewInput(&uid166ChunkReader{data: []byte(input), size: 1}))
	var attrVal, textVal string
	for {
		tt, _ := l.Next()
		if tt == ErrorToken {
			test.T(t, l.Err(), io.EOF)
			break
		}
		switch tt {
		case AttributeToken:
			attrVal = string(l.AttrVal())
		case TextToken:
			textVal = string(l.Text())
		}
	}
	test.String(t, attrVal, "& &copycat")
	test.String(t, textVal, "A & B 😀")
}

// TestUID166EntityDecoderReuse checks Reset allows reusing a decoder.
func TestUID166EntityDecoderReuse(t *testing.T) {
	d := NewEntityDecoder(false)
	_, _ = d.Write([]byte("&amp;"))
	test.String(t, string(d.Flush()), "&")
	d.Reset()
	_, _ = d.Write([]byte("&lt;"))
	test.String(t, string(d.Flush()), "<")
}
