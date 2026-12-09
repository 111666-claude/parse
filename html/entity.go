package html

import (
	"bytes"
	"io"
	"unicode/utf8"

	"github.com/tdewolff/parse/v2"
)

// This file adds an optional character-reference resolution event layer on top
// of the raw Lexer. The original Lexer and its token interface are unchanged:
// NewLexer keeps delivering the raw source bytes, including verbatim
// "&amp;", "&#x1F600;" and friends. NewEntityLexer wraps a Lexer and exposes
// semantic Text/AttrVal values with HTML character references decoded
// according to the WHATWG HTML tokenization rules:
//
//	https://html.spec.whatwg.org/multipage/parsing.html#character-reference-state
//
// The named reference table in entities_data.go is the complete WHATWG named
// character references table (both the identifiers with and without the
// trailing semicolon).

// htmlNumericRefReplacement implements the numeric character reference
// replacement table for code points in the 0x80..0x9F range (the legacy
// Windows-1252 compatibility mappings). Index 0 corresponds to U+0080.
var htmlNumericRefReplacement = [32]rune{
	'€',      // 0x80 -> €
	'\u0081', // 0x81
	'‚',      // 0x82 -> ‚
	'ƒ',      // 0x83 -> ƒ
	'„',      // 0x84 -> „
	'…',      // 0x85 -> …
	'†',      // 0x86 -> †
	'‡',      // 0x87 -> ‡
	'ˆ',      // 0x88 -> ˆ
	'‰',      // 0x89 -> ‰
	'Š',      // 0x8A -> Š
	'‹',      // 0x8B -> ‹
	'Œ',      // 0x8C -> Œ
	'\u008D', // 0x8D
	'Ž',      // 0x8E -> Ž
	'\u008F', // 0x8F
	'\u0090', // 0x90
	'‘',      // 0x91 -> ‘
	'’',      // 0x92 -> ’
	'“',      // 0x93 -> “
	'”',      // 0x94 -> ”
	'•',      // 0x95 -> •
	'–',      // 0x96 -> –
	'—',      // 0x97 -> —
	'˜',      // 0x98 -> ˜
	'™',      // 0x99 -> ™
	'š',      // 0x9A -> š
	'›',      // 0x9B -> ›
	'œ',      // 0x9C -> œ
	'\u009D', // 0x9D
	'ž',      // 0x9E -> ž
	'Ÿ',      // 0x9F -> Ÿ
}

const (
	charRefLiteral = iota
	charRefDecoded
	charRefIncomplete
)

func isHTMLNameAlnum(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9'
}

// isHTMLAttributeRefNext reports whether c is an ASCII alphanumeric or '='.
// A named reference matched without a trailing semicolon inside an attribute
// must not be decoded when such a character immediately follows it, for
// historical reasons (see the named character reference state).
func isHTMLAttributeRefNext(c byte) bool {
	return isHTMLNameAlnum(c) || c == '='
}

// htmlLongestTableName returns the longest alphanumeric prefix of
// b[start:start+runLen] that is an identifier in the named reference table,
// together with its decoded value. The search is bounded by
// htmlMaxEntityNameLen.
func htmlLongestTableName(b []byte, start, runLen int) (int, string) {
	maxLen := runLen
	if maxLen > htmlMaxEntityNameLen {
		maxLen = htmlMaxEntityNameLen
	}
	for length := maxLen; length >= 1; length-- {
		if value, ok := htmlEntityTable[string(b[start:start+length])]; ok {
			return length, value
		}
	}
	return 0, ""
}

// parseHTMLCharRef parses the character reference starting at b[i], where
// b[i] must be '&'.
//
// attribute selects the attribute-value rule for semicolon-less named
// references. When final is false the caller may be feeding chunks of a
// stream: a reference that might be completed by a later chunk reports
// charRefIncomplete so the caller can retain b[i:] and retry.
//
// On charRefDecoded, n is the total consumed length including the leading
// '&'. A named reference returns its table value in named; a numeric
// reference returns the decoded rune in r (the caller encodes it as UTF-8).
// On charRefLiteral the reference is not decoded and the caller advances past
// the '&' only, leaving the surrounding bytes untouched.
func parseHTMLCharRef(b []byte, i int, attribute, final bool) (status int, n int, named string, r rune) {
	if i+1 >= len(b) {
		if final {
			return charRefLiteral, 1, "", 0
		}
		return charRefIncomplete, 0, "", 0
	}

	first := b[i+1]
	if first == '#' {
		j := i + 2
		hexadecimal := false
		if j < len(b) && (b[j] == 'x' || b[j] == 'X') {
			hexadecimal = true
			j++
		}

		digits := 0
		var code uint64
		base := uint64(10)
		if hexadecimal {
			base = 16
		}
		for j < len(b) {
			c := b[j]
			var digit uint64
			switch {
			case '0' <= c && c <= '9':
				digit = uint64(c - '0')
			case hexadecimal && 'a' <= c && c <= 'f':
				digit = uint64(c-'a') + 10
			case hexadecimal && 'A' <= c && c <= 'F':
				digit = uint64(c-'A') + 10
			default:
				goto numericDigitsDone
			}
			digits++
			if code > 0x10FFFF {
				code = 0x110001 // saturate: remains an invalid code point
			} else {
				code = code*base + digit
			}
			j++
		}
	numericDigitsDone:
		if digits == 0 {
			// "&#" or "&#x" with no digit: not a numeric reference. At a chunk
			// boundary more input might still arrive, otherwise it is literal.
			if !final && j == len(b) {
				return charRefIncomplete, 0, "", 0
			}
			return charRefLiteral, 1, "", 0
		}

		hasSemicolon := false
		if j < len(b) && b[j] == ';' {
			hasSemicolon = true
			j++
		}
		if !hasSemicolon && !final && j == len(b) {
			// A semicolon may still arrive in the next chunk; buffering keeps
			// the streamed result identical to decoding the whole segment.
			return charRefIncomplete, 0, "", 0
		}

		switch {
		case 0x80 <= code && code <= 0x9F:
			r = htmlNumericRefReplacement[code-0x80]
		case code == 0 || 0xD800 <= code && code <= 0xDFFF || code > 0x10FFFF:
			r = utf8.RuneError
		default:
			r = rune(code)
		}
		return charRefDecoded, j - i, "", r
	}

	// Named character reference state (the spec also routes ASCII digits here;
	// no table identifier starts with a digit, so they fall through as literal).
	if !isHTMLNameAlnum(first) {
		return charRefLiteral, 1, "", 0
	}

	start := i + 1
	runEnd := start
	for runEnd < len(b) && isHTMLNameAlnum(b[runEnd]) {
		runEnd++
	}
	runLen := runEnd - start

	// In a chunked stream an alphanumeric name run reaching the end of the
	// available bytes may grow in the next chunk (a longer identifier, or the
	// trailing ';'). Retain the whole candidate and retry once more input
	// arrives instead of settling a shorter prefix.
	if !final && runEnd == len(b) {
		return charRefIncomplete, 0, "", 0
	}

	// Prefer the explicit semicolon identifier when present.
	if runEnd < len(b) && b[runEnd] == ';' {
		if value, ok := htmlEntityTable[string(b[start:runEnd+1])]; ok {
			return charRefDecoded, runEnd + 1 - i, value, 0
		}
	}

	length, value := htmlLongestTableName(b, start, runLen)
	if length == 0 {
		return charRefLiteral, 1, "", 0
	}

	refLen := 1 + length // leading '&' plus the matched identifier bytes
	matchEnd := i + refLen
	if attribute && matchEnd < len(b) && isHTMLAttributeRefNext(b[matchEnd]) {
		// Historical attribute rule: a semicolon-less match followed by an
		// ASCII alphanumeric or '=' is not a character reference at all; the
		// consumed characters are flushed literally.
		return charRefLiteral, 1, "", 0
	}
	return charRefDecoded, refLen, value, 0
}

// decodeCharRefs scans b and returns the decoded prefix output together with a
// tail that must be retained for a future chunk when final is false. When
// final is true every reference is settled and tail is nil. Plain bytes,
// including split UTF-8 sequences, are copied through untouched.
func decodeCharRefs(b []byte, attribute, final bool) (out []byte, tail []byte) {
	var dst []byte
	segment := 0
	i := 0
	for i < len(b) {
		if b[i] != '&' {
			i++
			continue
		}
		status, n, named, r := parseHTMLCharRef(b, i, attribute, final)
		switch status {
		case charRefDecoded:
			dst = append(dst, b[segment:i]...)
			if named != "" {
				dst = append(dst, named...)
			} else {
				var encoded [utf8.UTFMax]byte
				size := utf8.EncodeRune(encoded[:], r)
				dst = append(dst, encoded[:size]...)
			}
			i += n
			segment = i
		case charRefLiteral:
			i++
		case charRefIncomplete:
			dst = append(dst, b[segment:i]...)
			return dst, b[i:]
		}
	}
	dst = append(dst, b[segment:]...)
	return dst, nil
}

// DecodeCharacterReferences returns b with all HTML character references
// resolved to their semantic UTF-8 text. Named and decimal/hexadecimal numeric
// references are handled per the HTML tokenization rules; unknown or malformed
// references are preserved verbatim and illegal numeric code points are
// replaced with U+FFFD (with the legacy 0x80..0x9F Windows-1252 mappings).
//
// When attribute is true the historical attribute rule is applied: a named
// reference matched without a trailing semicolon and immediately followed by
// an ASCII alphanumeric or '=' is left untouched (for example &copycat in an
// attribute stays "&copycat", whereas &amp; is decoded). In text context the
// ordinary longest-match rule applies.
//
// The result is identical to decoding the same segment fed byte-by-byte or in
// arbitrary chunks through EntityDecoder or NewEntityReader. The returned
// slice may alias b when it contains no ampersand.
func DecodeCharacterReferences(b []byte, attribute bool) []byte {
	if len(b) == 0 || bytes.IndexByte(b, '&') < 0 {
		return b
	}
	out, tail := decodeCharRefs(b, attribute, true)
	if tail != nil {
		// final=true never leaves a tail; this keeps the contract explicit.
		out = append(out, tail...)
	}
	return out
}

// UnescapeCharacterReferences is an alias for DecodeCharacterReferences,
// using the verb common in Go's html package.
func UnescapeCharacterReferences(b []byte, attribute bool) []byte {
	return DecodeCharacterReferences(b, attribute)
}

// UnescapeEntities decodes HTML character references in b. The attribute
// argument selects attribute-value rules (see DecodeCharacterReferences).
func UnescapeEntities(b []byte, attribute bool) []byte {
	return DecodeCharacterReferences(b, attribute)
}

// EntityDecoder is a streaming HTML character-reference decoder. Feed it
// arbitrary byte chunks with Write — a source that returns one byte per Read
// works unchanged — and retrieve the decoded output with Bytes after Flush.
// References or UTF-8 sequences split across chunk boundaries are buffered
// until they are complete, so the accumulated result equals
// DecodeCharacterReferences over the whole input.
type EntityDecoder struct {
	attribute bool
	tail      []byte
	output    []byte
}

// NewEntityDecoder returns a streaming character-reference decoder. Set
// attribute to true when decoding an attribute value rather than text.
func NewEntityDecoder(attribute bool) *EntityDecoder {
	return &EntityDecoder{attribute: attribute}
}

// Write feeds a chunk of the raw segment to the decoder. It always reports
// len(p) and nil error; decoded bytes accumulate in Bytes.
func (d *EntityDecoder) Write(p []byte) (int, error) {
	d.tail = append(d.tail, p...)
	out, tail := decodeCharRefs(d.tail, d.attribute, false)
	d.output = append(d.output, out...)
	d.tail = tail
	return len(p), nil
}

// Flush signals the end of the segment and resolves any buffered suffix. It
// returns the complete decoded output accumulated so far.
func (d *EntityDecoder) Flush() []byte {
	out, _ := decodeCharRefs(d.tail, d.attribute, true)
	d.output = append(d.output, out...)
	d.tail = nil
	return d.output
}

// Bytes returns the decoded bytes produced so far. Call Flush after the final
// chunk to settle an unterminated reference at end of input.
func (d *EntityDecoder) Bytes() []byte {
	return d.output
}

// Reset discards all buffered and decoded state so the decoder can be reused.
func (d *EntityDecoder) Reset() {
	d.tail = nil
	d.output = nil
}

// EntityReader is an io.Reader that decodes HTML character references from r
// on the fly. Reads from r may deliver arbitrary chunk sizes (including one
// byte at a time); references and multi-byte UTF-8 sequences crossing reads are
// handled transparently, and io.ReadAll of the returned reader equals
// DecodeCharacterReferences over the complete input.
type EntityReader struct {
	r         io.Reader
	attribute bool

	readBuf [4096]byte
	tail    []byte
	out     []byte
	eof     bool
}

// NewEntityReader wraps r with character-reference decoding. Set attribute to
// true when the stream is a single attribute value rather than text.
func NewEntityReader(r io.Reader, attribute bool) *EntityReader {
	return &EntityReader{r: r, attribute: attribute}
}

// Read implements io.Reader.
func (er *EntityReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for len(er.out) == 0 && !er.eof {
		n, err := er.r.Read(er.readBuf[:])
		if n > 0 {
			er.tail = append(er.tail, er.readBuf[:n]...)
			var out []byte
			out, er.tail = decodeCharRefs(er.tail, er.attribute, false)
			er.out = append(er.out, out...)
		}
		if err == io.EOF {
			er.eof = true
			out, tail := decodeCharRefs(er.tail, er.attribute, true)
			er.out = append(er.out, out...)
			er.tail = tail
		} else if err != nil {
			return 0, err
		}
	}
	if len(er.out) == 0 {
		return 0, io.EOF
	}
	n := copy(p, er.out)
	er.out = er.out[n:]
	return n, nil
}

////////////////////////////////////////////////////////////////

// EntityLexer is the optional character-reference resolution event layer on
// top of Lexer. It emits the same token types and the same raw token bytes as
// the underlying Lexer (accessible through the embedded Lexer or Next's return
// value), while Text and AttrVal return semantic, decoded content:
//
//   - TextToken values are decoded as ordinary HTML text, except the raw text
//     of script/style/xmp/iframe/plaintext elements and CDATA sections, which
//     are delivered verbatim (comments already arrive as CommentToken).
//   - AttributeToken values are decoded with the attribute-specific rules and
//     the surrounding quote delimiters are removed; the raw quoted value is
//     still available through EntityLexer.Lexer.AttrVal.
//
// The original NewLexer and Lexer API are untouched and always deliver raw
// bytes.
type EntityLexer struct {
	*Lexer

	text    []byte // resolved value returned by Text
	attrVal []byte // resolved attribute value returned by AttrVal

	// contextTag is the lower-cased name of the start tag whose element content
	// is currently being read, used to exempt raw-text elements.
	contextTag []byte
}

// NewEntityLexer returns an EntityLexer wrapping a new raw Lexer over r.
func NewEntityLexer(r *parse.Input) *EntityLexer {
	return &EntityLexer{Lexer: NewLexer(r)}
}

// NewEntityLexerWith wraps an existing Lexer with the character-reference
// resolution event layer. This is useful when the Lexer was created with
// NewTemplateLexer or otherwise configured.
func NewEntityLexerWith(l *Lexer) *EntityLexer {
	return &EntityLexer{Lexer: l}
}

// Next returns the next token event exactly as the underlying Lexer does. The
// returned byte slice is the raw token lexeme; use Text and AttrVal for the
// resolved semantic values.
func (l *EntityLexer) Next() (TokenType, []byte) {
	l.text = nil
	l.attrVal = nil

	tt, data := l.Lexer.Next()
	switch tt {
	case AttributeToken:
		l.text = l.Lexer.AttrKey()
		l.attrVal = decodeEntityAttrVal(l.Lexer.AttrVal())
	case TextToken:
		raw := l.Lexer.Text()
		if entityLexerDecodesText(data, l.contextTag) {
			l.text = DecodeCharacterReferences(raw, false)
		} else {
			l.text = raw
		}
	case StartTagToken:
		l.contextTag = append(l.contextTag[:0], l.Lexer.Text()...)
		l.text = l.Lexer.Text()
	case EndTagToken:
		l.contextTag = l.contextTag[:0]
		l.text = l.Lexer.Text()
	default:
		l.text = l.Lexer.Text()
	}
	return tt, data
}

// Text returns the resolved textual content of the current token. For
// TextToken this is the decoded element text (except raw-text elements and
// CDATA); for AttributeToken it is the lower-cased attribute key; for tag and
// markup tokens it mirrors Lexer.Text.
func (l *EntityLexer) Text() []byte {
	return l.text
}

// AttrVal returns the resolved attribute value of the current AttributeToken:
// HTML character references are decoded with attribute rules and the quote
// delimiters of quoted attributes are stripped. It is nil for other tokens.
// The raw value (including quotes and original references) remains available
// as l.Lexer.AttrVal.
func (l *EntityLexer) AttrVal() []byte {
	return l.attrVal
}

// RawText returns the underlying Lexer's raw Text value for the current token.
func (l *EntityLexer) RawText() []byte {
	return l.Lexer.Text()
}

// RawAttrVal returns the underlying Lexer's raw AttrVal value for the current
// AttributeToken, including any surrounding quotes and undecoded references.
func (l *EntityLexer) RawAttrVal() []byte {
	return l.Lexer.AttrVal()
}

// entityLexerDecodesText reports whether a TextToken's content goes through
// character-reference decoding. CDATA sections and the RAWTEXT/script/plaintext
// element contents are raw in HTML and must not be decoded. title and textarea
// are RCDATA and therefore do decode references.
func entityLexerDecodesText(tokenData []byte, contextTag []byte) bool {
	if bytes.HasPrefix(tokenData, []byte("<![CDATA[")) {
		return false
	}
	switch string(contextTag) {
	case "script", "style", "xmp", "iframe", "plaintext":
		return false
	}
	return true
}

// decodeEntityAttrVal strips the quote delimiters from the raw AttrVal slice
// (the Lexer includes the opening and, when present, closing quote) and
// decodes the inner value with attribute rules. Unquoted values are decoded
// as-is.
func decodeEntityAttrVal(raw []byte) []byte {
	if len(raw) == 0 {
		return raw
	}
	if quote := raw[0]; quote == '"' || quote == '\'' {
		inner := raw[1:]
		if n := len(inner); n > 0 && inner[n-1] == quote {
			inner = inner[:n-1]
		}
		return DecodeCharacterReferences(inner, true)
	}
	return DecodeCharacterReferences(raw, true)
}
