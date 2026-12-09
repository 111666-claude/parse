package xml

import (
	"bytes"
	"strings"

	"github.com/tdewolff/parse/v2"
)

// Predefined namespace URIs from the Namespaces in XML 1.0 specification.
const (
	// XMLNamespaceURI is the namespace bound to the reserved "xml" prefix.
	XMLNamespaceURI = "http://www.w3.org/XML/1998/namespace"
	// XMLNSNamespaceURI is the namespace bound to the reserved "xmlns" prefix.
	XMLNSNamespaceURI = "http://www.w3.org/2000/xmlns/"
)

// NamespaceEventType determines the type of a NamespaceEvent.
type NamespaceEventType uint32

// NamespaceEventType values.
const (
	// ErrorEvent is returned at EOF or when a namespace rule was violated. Use Err to distinguish.
	ErrorEvent NamespaceEventType = iota
	// StartElementEvent is emitted for an opening tag, including self-closing tags.
	StartElementEvent
	// EndElementEvent is emitted for a closing tag, and once for every self-closing tag.
	EndElementEvent
	// TextEvent is emitted for character data.
	TextEvent
	// CommentEvent is emitted for a comment, Data holds the text between the delimiters.
	CommentEvent
	// CDATAEvent is emitted for a CDATA section, Data holds the text between the delimiters.
	CDATAEvent
	// DOCTYPEEvent is emitted for a document type declaration.
	DOCTYPEEvent
	// PIEvent is emitted for a processing instruction, Data holds its target.
	PIEvent
)

// Name is an expanded XML name: the namespace URI it resolves to and its local part.
// An empty URI means the name is not in any namespace.
type Name struct {
	// URI is the namespace URI, empty when the name is unqualified.
	URI string
	// Local is the local part of a qualified name, or the whole name when it has no prefix.
	Local string
}

// Attribute is a namespace-resolved attribute of a start element.
// Namespace declarations (xmlns and xmlns:*) are not reported as attributes.
type Attribute struct {
	// Name is the expanded attribute name. Unprefixed attributes always have an empty URI.
	Name Name
	// Value is the attribute value with its surrounding quotes removed.
	Value []byte
	// HasValue reports whether the attribute had an explicit value assigned to it.
	HasValue bool
}

// NamespaceEvent is a single lexer event with namespace resolution applied.
// Byte slices alias the underlying input buffer and are only valid until the next call to Next.
type NamespaceEvent struct {
	// Type determines which of the fields below are valid.
	Type NamespaceEventType
	// Name is set for StartElementEvent and EndElementEvent.
	Name Name
	// Attrs is set for StartElementEvent in document order, namespace declarations excluded.
	// For PIEvent it holds the processing instruction's pseudo-attributes, which are not
	// namespace-resolved and therefore always have an empty URI.
	Attrs []Attribute
	// Data is set for TextEvent, CommentEvent, CDATAEvent, DOCTYPEEvent and PIEvent.
	Data []byte
	// SelfClosing is set for StartElementEvent when the tag closes itself, e.g. <r/>.
	SelfClosing bool
}

type rawAttribute struct {
	name       []byte
	value      []byte
	hasValue   bool
	nameOffset int
}

// binding records a namespace declaration introduced by a single start tag,
// together with the binding it overwrote so it can be restored on exit.
type binding struct {
	prefix  string
	uri     string
	prevURI string
	hadPrev bool
}

type nsFrame struct {
	bindings []binding
}

// NamespaceReader is an event reader on top of Lexer that resolves element and
// attribute names into namespace-expanded names. It maintains namespace
// declarations as nested scopes following the Namespaces in XML 1.0 specification.
type NamespaceReader struct {
	lexer *Lexer
	input *parse.Input
	err   error

	// scope maps a prefix to its URI; the empty prefix is the default namespace.
	scope  map[string]string
	frames []nsFrame

	// pending holds events already produced but not yet delivered, e.g. the
	// EndElementEvent that follows the StartElementEvent of a self-closing tag.
	pending []NamespaceEvent
}

// NewNamespaceReader returns a new NamespaceReader for a given parse.Input.
func NewNamespaceReader(r *parse.Input) *NamespaceReader {
	return &NamespaceReader{
		lexer: NewLexer(r),
		input: r,
		scope: map[string]string{
			"xml": XMLNamespaceURI,
		},
	}
}

// Lexer returns the underlying Lexer, whose token and error interfaces remain unchanged.
func (l *NamespaceReader) Lexer() *Lexer {
	return l.lexer
}

// Err returns the error encountered while reading, this is often io.EOF but also
// a *parse.Error with a line and column for namespace violations.
func (l *NamespaceReader) Err() error {
	return l.err
}

// Next returns the next namespace event. It returns an ErrorEvent at EOF or when a
// namespace rule is violated, use Err to retrieve the underlying error.
func (l *NamespaceReader) Next() NamespaceEvent {
	if l.err != nil {
		return NamespaceEvent{Type: ErrorEvent}
	}
	if len(l.pending) > 0 {
		ev := l.pending[0]
		l.pending = l.pending[1:]
		return ev
	}
	offset := l.input.Offset()
	tt, data := l.lexer.Next()
	switch tt {
	case ErrorToken:
		l.err = l.lexer.Err()
		return NamespaceEvent{Type: ErrorEvent}
	case StartTagToken, StartTagPIToken:
		return l.startElement(tt, data, offset)
	case EndTagToken:
		return l.endElement(data, offset)
	case TextToken:
		return NamespaceEvent{Type: TextEvent, Data: l.lexer.Text()}
	case CommentToken:
		return NamespaceEvent{Type: CommentEvent, Data: l.lexer.Text()}
	case CDATAToken:
		return NamespaceEvent{Type: CDATAEvent, Data: l.lexer.Text()}
	case DOCTYPEToken:
		return NamespaceEvent{Type: DOCTYPEEvent, Data: l.lexer.Text()}
	case AttributeToken:
		// Attributes belong to the start element that consumes them; reaching here
		// means an attribute appeared outside of any start tag.
		return *l.errorEvent(offset, "unexpected token %s", tt)
	case StartTagCloseToken, StartTagCloseVoidToken, StartTagClosePIToken:
		// Tag close tokens are consumed by startElement; reaching here means an
		// end-tag close appeared outside of a start tag.
		return *l.errorEvent(offset, "unexpected token %s", tt)
	}
	// Every Lexer token type is handled above.
	return *l.errorEvent(offset, "unexpected token %s", tt)
}

func (l *NamespaceReader) startElement(tt TokenType, data []byte, offset int) NamespaceEvent {
	rawName := l.lexer.Text()
	nameOffset := l.nameOffset(offset, data, rawName)

	attrs, closeTT, ok := l.readTagAttributes()
	if !ok {
		return NamespaceEvent{Type: ErrorEvent}
	}

	if tt == StartTagPIToken {
		// Processing instructions live outside namespace scope, pass them through unresolved.
		ev := NamespaceEvent{Type: PIEvent, Data: rawName, Attrs: make([]Attribute, 0, len(attrs))}
		for _, a := range attrs {
			ev.Attrs = append(ev.Attrs, Attribute{
				Name:     Name{Local: string(a.name)},
				Value:    unquote(a.value),
				HasValue: a.hasValue,
			})
		}
		return ev
	}

	frame, errEvent := l.collectBindings(attrs)
	if errEvent != nil {
		return *errEvent
	}

	// Apply the whole declaration set only after it validated, so a failed tag
	// never leaves the scope in a partially updated state.
	for i := range frame.bindings {
		b := &frame.bindings[i]
		b.prevURI, b.hadPrev = l.scope[b.prefix]
		if b.uri == "" {
			delete(l.scope, b.prefix)
		} else {
			l.scope[b.prefix] = b.uri
		}
	}
	l.frames = append(l.frames, frame)

	name, ev := l.resolveName(rawName, nameOffset, false)
	if ev != nil {
		return *ev
	}

	seen := make(map[Name]struct{}, len(attrs))
	event := NamespaceEvent{Type: StartElementEvent, Name: name, Attrs: make([]Attribute, 0, len(attrs))}
	for _, a := range attrs {
		if isNamespaceDeclaration(a.name) {
			continue
		}
		aname, ev := l.resolveName(a.name, a.nameOffset, true)
		if ev != nil {
			return *ev
		}
		if _, dup := seen[aname]; dup {
			return *l.errorEvent(a.nameOffset, "duplicate attribute %s in element %s", aname.Local, name.Local)
		}
		seen[aname] = struct{}{}
		event.Attrs = append(event.Attrs, Attribute{
			Name:     aname,
			Value:    unquote(a.value),
			HasValue: a.hasValue,
		})
	}

	if closeTT == StartTagCloseVoidToken {
		// A self-closing tag opens and closes its scope immediately, but still
		// delivers a matching EndElementEvent after the start event.
		event.SelfClosing = true
		l.popFrame()
		l.pending = append(l.pending, NamespaceEvent{Type: EndElementEvent, Name: name})
	}
	return event
}

func (l *NamespaceReader) endElement(data []byte, offset int) NamespaceEvent {
	rawName := l.lexer.Text()
	name, ev := l.resolveName(rawName, l.nameOffset(offset, data, rawName), false)
	if ev != nil {
		return *ev
	}
	l.popFrame()
	return NamespaceEvent{Type: EndElementEvent, Name: name}
}

// readTagAttributes consumes the tokens following a start tag up to and including
// its close token. It returns false after recording the lexer's own error.
func (l *NamespaceReader) readTagAttributes() ([]rawAttribute, TokenType, bool) {
	var attrs []rawAttribute
	for {
		offset := l.input.Offset()
		tt, data := l.lexer.Next()
		if tt == AttributeToken {
			name := l.lexer.Text()
			attrs = append(attrs, rawAttribute{
				name:       name,
				value:      l.lexer.AttrVal(),
				hasValue:   l.lexer.AttrVal() != nil,
				nameOffset: l.nameOffset(offset, data, name),
			})
			continue
		}
		if tt == ErrorToken {
			l.err = l.lexer.Err()
			return nil, ErrorToken, false
		}
		return attrs, tt, true
	}
}

// collectBindings validates every namespace declaration in a start tag and returns
// the frame recording them. Declarations are not applied to the scope yet.
func (l *NamespaceReader) collectBindings(attrs []rawAttribute) (nsFrame, *NamespaceEvent) {
	frame := nsFrame{}
	declared := make(map[string]struct{})
	for _, a := range attrs {
		prefix, isDecl := declarationPrefix(a.name)
		if !isDecl {
			continue
		}
		uri := string(unquote(a.value))
		if _, dup := declared[prefix]; dup {
			if prefix == "" {
				return frame, l.errorEvent(a.nameOffset, "default namespace declared more than once in the same start tag")
			}
			return frame, l.errorEvent(a.nameOffset, "namespace prefix %q declared more than once in the same start tag", prefix)
		}
		declared[prefix] = struct{}{}

		if prefix == "xml" && uri != XMLNamespaceURI {
			return frame, l.errorEvent(a.nameOffset, "the xml prefix must be bound to %s", XMLNamespaceURI)
		} else if prefix == "xmlns" {
			// Binding anything to the reserved xmlns prefix is illegal.
			return frame, l.errorEvent(a.nameOffset, "the xmlns prefix cannot be rebound")
		} else if prefix == "xml" {
			// xmlns:xml="<XML namespace>" is legal and simply redundant.
			frame.bindings = append(frame.bindings, binding{prefix: prefix, uri: uri})
		} else if uri == XMLNamespaceURI {
			return frame, l.errorEvent(a.nameOffset, "the XML namespace must only be bound to the xml prefix")
		} else if uri == XMLNSNamespaceURI {
			return frame, l.errorEvent(a.nameOffset, "the xmlns namespace cannot be bound to prefix %q", prefix)
		} else if uri == "" {
			if prefix == "" {
				// Undeclaring the default namespace is legal.
				frame.bindings = append(frame.bindings, binding{prefix: prefix, uri: ""})
				continue
			}
			return frame, l.errorEvent(a.nameOffset, "namespace prefix %q cannot be undeclared", prefix)
		}
		frame.bindings = append(frame.bindings, binding{prefix: prefix, uri: uri})
	}
	return frame, nil
}

// resolveName splits a raw qualified name and expands it against the current scope.
// Unprefixed elements use the default namespace; unprefixed attributes never do.
func (l *NamespaceReader) resolveName(raw []byte, offset int, isAttribute bool) (Name, *NamespaceEvent) {
	prefix, local, ok := splitName(raw)
	if !ok {
		return Name{}, l.errorEvent(offset, "illegal qualified name %q", string(raw))
	}
	if prefix == "" {
		if isAttribute {
			// Unprefixed attributes are always in no namespace.
			return Name{Local: local}, nil
		}
		// A missing default namespace resolves to the empty URI.
		return Name{URI: l.scope[""], Local: local}, nil
	}
	uri, ok := l.scope[prefix]
	if !ok {
		return Name{}, l.errorEvent(offset, "unbound namespace prefix %q", prefix)
	}
	return Name{URI: uri, Local: local}, nil
}

func (l *NamespaceReader) popFrame() {
	if len(l.frames) == 0 {
		// Malformed input with an unmatched end tag, nothing to restore.
		return
	}
	frame := l.frames[len(l.frames)-1]
	l.frames = l.frames[:len(l.frames)-1]
	for i := len(frame.bindings) - 1; i >= 0; i-- {
		b := frame.bindings[i]
		if b.hadPrev {
			l.scope[b.prefix] = b.prevURI
		} else {
			delete(l.scope, b.prefix)
		}
	}
}

// nameOffset locates the start of a token's name in the input. Lexeme returned by
// the Lexer may contain leading delimiters and whitespace, locate the name inside it.
func (l *NamespaceReader) nameOffset(tokenOffset int, token, name []byte) int {
	if i := bytes.Index(token, name); i >= 0 {
		return tokenOffset + i
	}
	return tokenOffset
}

func (l *NamespaceReader) errorEvent(offset int, message string, args ...interface{}) *NamespaceEvent {
	l.err = parse.NewError(bytes.NewBuffer(l.input.Bytes()), offset, message, args...)
	return &NamespaceEvent{Type: ErrorEvent}
}

// splitName splits a qualified name at its first colon. It returns ok=false for
// empty parts or names containing more than one colon, which are illegal QNames.
func splitName(name []byte) (prefix, local string, ok bool) {
	i := bytes.IndexByte(name, ':')
	if i < 0 {
		return "", string(name), true
	}
	if i == 0 || i == len(name)-1 || bytes.IndexByte(name[i+1:], ':') >= 0 {
		return "", "", false
	}
	return string(name[:i]), string(name[i+1:]), true
}

// declarationPrefix returns the prefix bound by a namespace declaration attribute.
// The empty prefix denotes a default namespace declaration.
func declarationPrefix(name []byte) (prefix string, ok bool) {
	if bytes.Equal(name, []byte("xmlns")) {
		return "", true
	}
	if bytes.HasPrefix(name, []byte("xmlns:")) {
		prefix = string(name[len("xmlns:"):])
		if strings.ContainsRune(prefix, ':') {
			return "", false
		}
		return prefix, true
	}
	return "", false
}

func isNamespaceDeclaration(name []byte) bool {
	_, ok := declarationPrefix(name)
	return ok
}

// unquote removes the surrounding single or double quotes of an attribute value.
func unquote(value []byte) []byte {
	if len(value) >= 2 {
		first, last := value[0], value[len(value)-1]
		if (first == '"' || first == '\'') && first == last {
			return value[1 : len(value)-1]
		}
	}
	return value
}
