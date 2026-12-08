package xml

import (
	"bytes"
	"io"

	"github.com/tdewolff/parse/v2"
)

// parseError is aliased so the embedded field is not named Error, which would
// shadow the Error() method required by the error interface.
type parseError = parse.Error

// ValidationError is a document well-formedness error. It embeds the standard
// parse.Error (line, column, context) and additionally records the absolute
// byte Offset at which the violation was detected. Offsets are positions in
// the full document, so they are identical regardless of how the underlying
// reader chunks its reads.
type ValidationError struct {
	*parseError
	Offset int
}

// Validator wraps a Lexer and verifies the well-formedness of an XML 1.0
// document while streaming its tokens. It performs the checks that the Lexer
// itself deliberately leaves to the caller:
//
//   - start and end tags are paired with matching names and properly nested
//   - the document contains exactly one root element
//   - text outside the root element (prolog and epilog) is whitespace only
//   - no attribute name is repeated within a single start tag
//
// The legal positions of the other lexical constructs are enforced as well:
// comments and processing instructions may appear anywhere outside of a tag,
// CDATA sections only inside element content, the DOCTYPE declaration at most
// once and only before the root element, and self-closing tags are elements
// and therefore cannot appear in the epilog.
//
// DTD validation and entity expansion are not performed.
//
// The token stream itself, including token data, Text and AttrVal, is passed
// through unchanged from the underlying Lexer. On a violation Next returns
// ErrorToken and Err returns a *ValidationError.
type Validator struct {
	l *Lexer

	// phase tracks the document position relative to the root element.
	phase validationPhase
	// rootSeen reports whether the root element has already been opened,
	// including a self-closing one. It stays true in the epilog.
	rootSeen bool
	// doctypeSeen records that a DOCTYPE declaration has already been consumed.
	doctypeSeen bool

	// stack holds the names of the open elements, outermost first.
	stack [][]byte
	// attrs holds the attribute names of the element currently in a start tag.
	attrs [][]byte
	// inTag is true between a StartTag(PIToken) and its matching close token.
	inTag bool
	isPI  bool

	// offset is the absolute byte offset at which the current token starts.
	offset int

	err *ValidationError
}

type validationPhase uint8

const (
	phaseProlog validationPhase = iota // before the root element
	phaseBody                          // inside the root element
	phaseEpilog                        // after the root element
)

// NewValidator returns a new Validator wrapping l.
func NewValidator(l *Lexer) *Validator {
	return &Validator{l: l}
}

// Next returns the next token, exactly as Lexer.Next would, except that
// ErrorToken is also returned when the document is not well-formed. In that
// case Err returns a *ValidationError carrying the offset of the violation.
func (v *Validator) Next() (TokenType, []byte) {
	if v.err != nil {
		return ErrorToken, nil
	}
	v.offset = v.l.r.Offset()
	tt, data := v.l.Next()
	if tt == ErrorToken {
		return tt, data
	}

	switch tt {
	case StartTagToken:
		v.inTag, v.isPI = true, false
		v.attrs = v.attrs[:0]
		if v.phase == phaseEpilog {
			return v.fail("only one root element is allowed, but found second root element %q", v.l.Text())
		}
		if len(v.stack) == 0 {
			v.rootSeen = true
		}
		v.push(v.l.Text())
	case StartTagPIToken:
		v.inTag, v.isPI = true, true
	case StartTagCloseToken:
		v.inTag = false
		if len(v.stack) == 1 {
			// the outermost open element is the root, which starts the body
			v.phase = phaseBody
		}
	case StartTagCloseVoidToken:
		v.inTag = false
		// a self-closing element opens and closes at once
		n := len(v.stack)
		if n == 1 {
			// a self-closing root element also finishes the document
			v.phase = phaseEpilog
		}
		v.stack = v.stack[:n-1]
	case StartTagClosePIToken:
		v.inTag, v.isPI = false, false
	case AttributeToken:
		if !v.isPI { // PI pseudo-attributes are not constrained by this check
			name := v.l.Text()
			for _, attr := range v.attrs {
				if string(attr) == string(name) {
					return v.fail("duplicate attribute %q in start tag %q", name, v.topOrName())
				}
			}
			v.attrs = append(v.attrs, name)
		}
	case EndTagToken:
		name := v.l.Text()
		n := len(v.stack)
		if n == 0 {
			return v.fail("unexpected end tag %q without a matching start tag", name)
		}
		top := v.stack[n-1]
		if string(top) != string(name) {
			return v.fail("element %q closed by end tag %q", top, name)
		}
		v.stack = v.stack[:n-1]
		if len(v.stack) == 0 {
			v.phase = phaseEpilog
		}
	case TextToken:
		if v.phase != phaseBody && !isWhitespace(data) {
			return v.fail("non-whitespace text is not allowed outside the root element")
		}
	case CDATAToken:
		if v.phase != phaseBody {
			return v.fail("CDATA section is not allowed outside the root element")
		}
	case CommentToken:
		// comments are legal in the prolog, element content and the epilog
	case DOCTYPEToken:
		if v.phase != phaseProlog {
			return v.fail("DOCTYPE declaration is only allowed before the root element")
		}
		if v.doctypeSeen {
			return v.fail("only one DOCTYPE declaration is allowed")
		}
		v.doctypeSeen = true
	}
	return tt, data
}

// Err returns the validation error, or the underlying Lexer's error
// (typically io.EOF) when no well-formedness violation was detected. A
// truncated document reaches io.EOF with open constructs and is reported as a
// validation error instead.
func (v *Validator) Err() error {
	if v.err != nil {
		return v.err
	}
	err := v.l.Err()
	if err == io.EOF {
		if v.inTag {
			return v.failEOF("unexpected EOF: start tag is not closed")
		} else if len(v.stack) > 0 {
			return v.failEOF("unexpected EOF: element %q is not closed", v.stack[len(v.stack)-1])
		} else if !v.rootSeen {
			return v.failEOF("unexpected EOF: document has no root element")
		}
	}
	return err
}

// Text returns the textual representation of a token, delegating to the
// underlying Lexer.
func (v *Validator) Text() []byte {
	return v.l.Text()
}

// AttrVal returns the attribute value of the current AttributeToken,
// delegating to the underlying Lexer.
func (v *Validator) AttrVal() []byte {
	return v.l.AttrVal()
}

// Offset returns the absolute byte offset at which the current token starts.
func (v *Validator) Offset() int {
	return v.offset
}

func (v *Validator) push(name []byte) {
	// copy because the Lexer reuses its buffer for later tokens
	cp := make([]byte, len(name))
	copy(cp, name)
	v.stack = append(v.stack, cp)
}

func (v *Validator) topOrName() []byte {
	if n := len(v.stack); n > 0 {
		return v.stack[n-1]
	}
	return nil
}

func (v *Validator) fail(message string, args ...interface{}) (TokenType, []byte) {
	v.err = v.makeError(v.offset, message, args...)
	return ErrorToken, nil
}

// failEOF reports a violation at the end of the document.
func (v *Validator) failEOF(message string, args ...interface{}) error {
	v.err = v.makeError(v.l.r.Len(), message, args...)
	return v.err
}

func (v *Validator) makeError(offset int, message string, args ...interface{}) *ValidationError {
	return &ValidationError{
		parseError: parse.NewError(bytes.NewReader(v.l.r.Bytes()), offset, message, args...),
		Offset:     offset,
	}
}

func isWhitespace(b []byte) bool {
	for _, c := range b {
		if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
			return false
		}
	}
	return true
}

// Validate consumes all tokens from l and returns nil when the document is
// well-formed, otherwise the first error encountered. Well-formedness
// violations are *ValidationError values; a clean io.EOF is turned into nil,
// while the lexer's own errors other than io.EOF are returned unchanged.
func Validate(l *Lexer) error {
	v := NewValidator(l)
	for {
		if tt, _ := v.Next(); tt == ErrorToken {
			if err := v.Err(); err != io.EOF {
				return err
			}
			return nil
		}
	}
}
