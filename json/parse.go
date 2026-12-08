// Package json is a JSON parser following the specifications at http://json.org/.
package json

import (
	"bytes"
	"strconv"
	"unicode/utf8"

	"github.com/tdewolff/parse/v2"
)

// GrammarType determines the type of grammar
type GrammarType uint32

// GrammarType values.
const (
	ErrorGrammar GrammarType = iota // extra grammar when errors occur
	WhitespaceGrammar
	LiteralGrammar
	NumberGrammar
	StringGrammar
	StartObjectGrammar // {
	EndObjectGrammar   // }
	StartArrayGrammar  // [
	EndArrayGrammar    // ]
)

// String returns the string representation of a GrammarType.
func (gt GrammarType) String() string {
	switch gt {
	case ErrorGrammar:
		return "Error"
	case WhitespaceGrammar:
		return "Whitespace"
	case LiteralGrammar:
		return "Literal"
	case NumberGrammar:
		return "Number"
	case StringGrammar:
		return "String"
	case StartObjectGrammar:
		return "StartObject"
	case EndObjectGrammar:
		return "EndObject"
	case StartArrayGrammar:
		return "StartArray"
	case EndArrayGrammar:
		return "EndArray"
	}
	return "Invalid(" + strconv.Itoa(int(gt)) + ")"
}

////////////////////////////////////////////////////////////////

// State determines the current state the parser is in.
type State uint32

// State values.
const (
	ValueState State = iota // extra token when errors occur
	ObjectKeyState
	ObjectValueState
	ArrayState
)

// String returns the string representation of a State.
func (state State) String() string {
	switch state {
	case ValueState:
		return "Value"
	case ObjectKeyState:
		return "ObjectKey"
	case ObjectValueState:
		return "ObjectValue"
	case ArrayState:
		return "Array"
	}
	return "Invalid(" + strconv.Itoa(int(state)) + ")"
}

////////////////////////////////////////////////////////////////

// Options is the set of options that can be passed to NewParserOptions.
type Options struct {
	// Strict enables strict decoding. Currently it rejects duplicate object
	// keys within the same object, comparing the decoded key text so that an
	// escaped spelling of an earlier key is rejected just like a plain repeat
	// of it (for example `{"a":1,"\u0061":2}`). Keys are only compared
	// within the same object, so sibling and nested objects may reuse key
	// names. The default (non-strict) parser accepts duplicates and keeps its
	// token order.
	Strict bool
}

// Parser is the state for the lexer.
type Parser struct {
	r     *parse.Input
	state []State
	err   error

	needComma bool
	strict    bool

	// objects holds the decoded keys already seen in every object currently
	// being parsed, innermost last. An entry is pushed on '{' and popped on
	// '}', so keys of sibling and nested objects are kept apart and the keys
	// of an object are released as soon as its closing brace is consumed.
	// Arrays do not need an entry, as only object keys are ever recorded.
	objects []map[string]struct{}
}

// NewParser returns a new Parser for a given io.Reader.
func NewParser(r *parse.Input) *Parser {
	return NewParserOptions(r, Options{})
}

// NewParserOptions returns a new Parser for a given io.Reader with the given options.
func NewParserOptions(r *parse.Input, o Options) *Parser {
	return &Parser{
		r:      r,
		state:  []State{ValueState},
		strict: o.Strict,
	}
}

// Err returns the error encountered during tokenization, this is often io.EOF but also other errors can be returned.
func (p *Parser) Err() error {
	if p.err != nil {
		return p.err
	}
	return p.r.Err()
}

// State returns the state the parser is currently in (ie. which token is expected).
func (p *Parser) State() State {
	return p.state[len(p.state)-1]
}

// pushObject starts a new duplicate-key scope for the object that is about to
// begin. The key set is allocated lazily on the first key.
func (p *Parser) pushObject() {
	p.objects = append(p.objects, nil)
}

// popObject ends the innermost object scope.
func (p *Parser) popObject() {
	if 0 < len(p.objects) {
		p.objects = p.objects[:len(p.objects)-1]
	}
}

// duplicateKey reports whether lexeme, the raw quoted key including the
// surrounding quotes, decodes to a key that has already been seen in the
// current object scope. A new key is recorded for later comparisons. When the
// key is a duplicate, the parser error is set to point at that key and
// everything from the key onwards is left unconsumed.
func (p *Parser) duplicateKey(lexeme []byte) bool {
	if len(p.objects) == 0 {
		return false
	}
	keys := p.objects[len(p.objects)-1]
	if keys == nil {
		keys = make(map[string]struct{})
		p.objects[len(p.objects)-1] = keys
	}
	key := decodeKey(lexeme)
	if _, ok := keys[key]; ok {
		// Report the position of the opening quote rather than the current
		// position, which is past the duplicate key. The lexeme still holds
		// the key and the value after the colon is not touched.
		p.err = parse.NewError(bytes.NewReader(p.r.Bytes()), p.r.Offset()-len(lexeme), "duplicate object key '%s'", key)
		return true
	}
	keys[key] = struct{}{}
	return false
}

// decodeKey decodes a raw JSON string lexeme, quotes included, to its text.
// Its purpose is to compare keys, so all escapes that may appear in an object
// key are decoded: \", \\, \/, \b, \f, \n, \r, \t, and \uXXXX including
// surrogate pairs. Invalid escapes are kept verbatim; the parser does not
// otherwise validate escapes.
func decodeKey(lexeme []byte) string {
	if len(lexeme) < 2 {
		return string(lexeme)
	}
	if len(lexeme) == 2 {
		return ""
	}
	raw := lexeme[1 : len(lexeme)-1]
	// Fast path: without escapes the raw bytes already are the decoded text.
	if !bytes.ContainsRune(raw, '\\') {
		return string(raw)
	}
	buf := make([]byte, 0, len(raw))
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c != '\\' || i+1 == len(raw) {
			buf = append(buf, c)
			continue
		}
		i++
		switch raw[i] {
		case '"', '\\', '/':
			buf = append(buf, raw[i])
		case 'b':
			buf = append(buf, '\b')
		case 'f':
			buf = append(buf, '\f')
		case 'n':
			buf = append(buf, '\n')
		case 'r':
			buf = append(buf, '\r')
		case 't':
			buf = append(buf, '\t')
		case 'u':
			r, n := decodeUnicodeEscape(raw[i+1:])
			if n == 0 {
				buf = append(buf, '\\', 'u')
				continue
			}
			i += n
			if r < utf8.RuneSelf {
				buf = append(buf, byte(r))
			} else {
				buf = utf8.AppendRune(buf, r)
			}
		default:
			buf = append(buf, '\\', raw[i])
		}
	}
	return string(buf)
}

// Next returns the next Grammar. It returns ErrorGrammar when an error was encountered. Using Err() one can retrieve the error message.
func (p *Parser) Next() (GrammarType, []byte) {
	p.moveWhitespace()
	c := p.r.Peek(0)
	state := p.state[len(p.state)-1]
	if c == ',' {
		if state != ArrayState && state != ObjectKeyState {
			p.err = parse.NewErrorLexer(p.r, "unexpected comma character")
			return ErrorGrammar, nil
		}
		p.r.Move(1)
		p.moveWhitespace()
		p.needComma = false
		c = p.r.Peek(0)
	}
	p.r.Skip()

	if p.needComma && c != '}' && c != ']' && c != 0 {
		p.err = parse.NewErrorLexer(p.r, "expected comma character or an array or object ending")
		return ErrorGrammar, nil
	} else if c == '{' {
		p.state = append(p.state, ObjectKeyState)
		if p.strict {
			p.pushObject()
		}
		p.r.Move(1)
		return StartObjectGrammar, p.r.Shift()
	} else if c == '}' {
		if state != ObjectKeyState {
			p.err = parse.NewErrorLexer(p.r, "unexpected right brace character")
			return ErrorGrammar, nil
		}
		p.needComma = true
		p.state = p.state[:len(p.state)-1]
		if p.state[len(p.state)-1] == ObjectValueState {
			p.state[len(p.state)-1] = ObjectKeyState
		}
		if p.strict {
			p.popObject()
		}
		p.r.Move(1)
		return EndObjectGrammar, p.r.Shift()
	} else if c == '[' {
		p.state = append(p.state, ArrayState)
		p.r.Move(1)
		return StartArrayGrammar, p.r.Shift()
	} else if c == ']' {
		p.needComma = true
		if state != ArrayState {
			p.err = parse.NewErrorLexer(p.r, "unexpected right bracket character")
			return ErrorGrammar, nil
		}
		p.state = p.state[:len(p.state)-1]
		if p.state[len(p.state)-1] == ObjectValueState {
			p.state[len(p.state)-1] = ObjectKeyState
		}
		p.r.Move(1)
		return EndArrayGrammar, p.r.Shift()
	} else if state == ObjectKeyState {
		if c != '"' || !p.consumeStringToken() {
			p.err = parse.NewErrorLexer(p.r, "expected object key to be a quoted string")
			return ErrorGrammar, nil
		}
		n := p.r.Pos()
		if p.strict && p.duplicateKey(p.r.Lexeme()[:n]) {
			return ErrorGrammar, nil
		}
		p.moveWhitespace()

		if c := p.r.Peek(0); c != ':' {
			p.err = parse.NewErrorLexer(p.r, "expected colon character after object key")
			return ErrorGrammar, nil
		}
		p.r.Move(1)
		p.state[len(p.state)-1] = ObjectValueState
		return StringGrammar, p.r.Shift()[:n]
	} else {
		p.needComma = true
		if state == ObjectValueState {
			p.state[len(p.state)-1] = ObjectKeyState
		}
		if c == '"' && p.consumeStringToken() {
			return StringGrammar, p.r.Shift()
		} else if p.consumeNumberToken() {
			return NumberGrammar, p.r.Shift()
		} else if p.consumeLiteralToken() {
			return LiteralGrammar, p.r.Shift()
		}
		c := p.r.Peek(0) // pick up movement from consumeStringToken to detect NULL or EOF
		if c == 0 && p.r.Err() == nil {
			p.err = parse.NewErrorLexer(p.r, "unexpected NULL character")
			return ErrorGrammar, nil
		} else if c == 0 { // EOF
			return ErrorGrammar, nil
		}
	}
	p.err = parse.NewErrorLexer(p.r, "unexpected character '%c'", c)
	return ErrorGrammar, nil
}

////////////////////////////////////////////////////////////////

/*
The following functions follow the specifications at http://json.org/
*/

func (p *Parser) moveWhitespace() {
	for {
		if c := p.r.Peek(0); c != ' ' && c != '\n' && c != '\r' && c != '\t' {
			break
		}
		p.r.Move(1)
	}
}

func (p *Parser) consumeLiteralToken() bool {
	c := p.r.Peek(0)
	if c == 't' && p.r.Peek(1) == 'r' && p.r.Peek(2) == 'u' && p.r.Peek(3) == 'e' {
		p.r.Move(4)
		return true
	} else if c == 'f' && p.r.Peek(1) == 'a' && p.r.Peek(2) == 'l' && p.r.Peek(3) == 's' && p.r.Peek(4) == 'e' {
		p.r.Move(5)
		return true
	} else if c == 'n' && p.r.Peek(1) == 'u' && p.r.Peek(2) == 'l' && p.r.Peek(3) == 'l' {
		p.r.Move(4)
		return true
	}
	return false
}

func (p *Parser) consumeNumberToken() bool {
	mark := p.r.Pos()
	if p.r.Peek(0) == '-' {
		p.r.Move(1)
	}
	c := p.r.Peek(0)
	if c >= '1' && c <= '9' {
		p.r.Move(1)
		for {
			if c := p.r.Peek(0); c < '0' || c > '9' {
				break
			}
			p.r.Move(1)
		}
	} else if c != '0' {
		p.r.Rewind(mark)
		return false
	} else {
		p.r.Move(1) // 0
	}
	if c := p.r.Peek(0); c == '.' {
		p.r.Move(1)
		if c := p.r.Peek(0); c < '0' || c > '9' {
			p.r.Move(-1)
			return true
		}
		for {
			if c := p.r.Peek(0); c < '0' || c > '9' {
				break
			}
			p.r.Move(1)
		}
	}
	mark = p.r.Pos()
	if c := p.r.Peek(0); c == 'e' || c == 'E' {
		p.r.Move(1)
		if c := p.r.Peek(0); c == '+' || c == '-' {
			p.r.Move(1)
		}
		if c := p.r.Peek(0); c < '0' || c > '9' {
			p.r.Rewind(mark)
			return true
		}
		for {
			if c := p.r.Peek(0); c < '0' || c > '9' {
				break
			}
			p.r.Move(1)
		}
	}
	return true
}

func (p *Parser) consumeStringToken() bool {
	// assume to be on "
	p.r.Move(1)
	for {
		c := p.r.Peek(0)
		if c == '"' {
			escaped := false
			for i := p.r.Pos() - 1; i >= 0; i-- {
				if p.r.Lexeme()[i] == '\\' {
					escaped = !escaped
				} else {
					break
				}
			}
			if !escaped {
				p.r.Move(1)
				break
			}
		} else if c == 0 {
			return false
		}
		p.r.Move(1)
	}
	return true
}

// decodeUnicodeEscape parses four hexadecimal digits at the start of b and
// returns the rune they encode together with the number of bytes consumed. A
// \uXXXX escape may be part of a surrogate pair, in which case the following
// \uXXXX low surrogate is consumed as well and the combined code point is
// returned. A lone surrogate is treated as a malformed escape and kept verbatim
// by the caller, so it never compares equal to an unrelated key. On a malformed
// escape it returns 0, 0.
func decodeUnicodeEscape(b []byte) (rune, int) {
	if len(b) < 4 {
		return 0, 0
	}
	r, ok := hex4(b[:4])
	if !ok {
		return 0, 0
	}
	if 0xD800 <= r && r <= 0xDFFF {
		// A surrogate is only valid as a pair; a lone one is kept verbatim so
		// that distinct lone surrogates do not compare equal.
		if 0xD800 <= r && r <= 0xDBFF && 6 <= len(b) && b[4] == '\\' && b[5] == 'u' && 10 <= len(b) {
			if low, ok := hex4(b[6:10]); ok && 0xDC00 <= low && low <= 0xDFFF {
				return 0x10000 + (r-0xD800)<<10 + low - 0xDC00, 10
			}
		}
		return 0, 0
	}
	return r, 4
}

func hex4(b []byte) (rune, bool) {
	var r rune
	for _, c := range b {
		r <<= 4
		switch {
		case '0' <= c && c <= '9':
			r |= rune(c - '0')
		case 'a' <= c && c <= 'f':
			r |= rune(c - 'a' + 10)
		case 'A' <= c && c <= 'F':
			r |= rune(c - 'A' + 10)
		default:
			return 0, false
		}
	}
	return r, true
}
