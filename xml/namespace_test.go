package xml

import (
	"io"
	"testing"

	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/test"
)

// oneByteReader returns at most one byte per Read call and deliberately does not
// implement Bytes(), so parse.Input cannot bypass the streaming path.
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

func collectEvents(t *testing.T, r *parse.Input) []NamespaceEvent {
	t.Helper()
	l := NewNamespaceReader(r)
	var events []NamespaceEvent
	for {
		ev := l.Next()
		if ev.Type == ErrorEvent {
			test.That(t, l.Err() != nil, "error event must carry an error")
			if l.Err() == io.EOF {
				return events
			}
			t.Fatalf("unexpected namespace error: %v", l.Err())
		}
		events = append(events, ev)
	}
}

func collectError(t *testing.T, s string) error {
	t.Helper()
	l := NewNamespaceReader(parse.NewInputString(s))
	for {
		if ev := l.Next(); ev.Type == ErrorEvent {
			err := l.Err()
			test.That(t, err != io.EOF, "expected a namespace error, got EOF")
			return err
		}
	}
}

func TestNamespaceFixedInput(t *testing.T) {
	events := collectEvents(t, parse.NewInputString(`<r xmlns:p="urn:u"><p:x p:a="1"/></r>`))
	test.T(t, len(events), 4)

	test.T(t, events[0].Type, StartElementEvent)
	test.String(t, events[0].Name.URI, "")
	test.String(t, events[0].Name.Local, "r")
	test.T(t, events[0].SelfClosing, false)
	test.T(t, len(events[0].Attrs), 0) // namespace declarations are not attributes

	test.T(t, events[1].Type, StartElementEvent)
	test.String(t, events[1].Name.URI, "urn:u")
	test.String(t, events[1].Name.Local, "x")
	test.That(t, events[1].SelfClosing, "self-closing tag must be marked")
	test.T(t, len(events[1].Attrs), 1)
	test.String(t, events[1].Attrs[0].Name.URI, "urn:u")
	test.String(t, events[1].Attrs[0].Name.Local, "a")
	test.String(t, string(events[1].Attrs[0].Value), "1")

	test.T(t, events[2].Type, EndElementEvent)
	test.String(t, events[2].Name.URI, "urn:u")
	test.String(t, events[2].Name.Local, "x")

	test.T(t, events[3].Type, EndElementEvent)
	test.String(t, events[3].Name.URI, "")
	test.String(t, events[3].Name.Local, "r")
}

func TestNamespaceUndeclaredPrefix(t *testing.T) {
	err := collectError(t, `<r><p:x/></r>`)
	perr, ok := err.(*parse.Error)
	test.That(t, ok, "error must be a locatable *parse.Error, got", err)
	_, col, _ := perr.Position()
	test.T(t, col, 5) // the "p" of p:x at <r><p:x/></r>

	// an undeclared attribute prefix is an error as well
	collectError(t, `<r p:a="1"/>`)
}

func TestNamespaceRebindingAndRestore(t *testing.T) {
	events := collectEvents(t, parse.NewInputString(
		`<a xmlns:p="urn:one"><b xmlns:p="urn:two"><p:x/></b><p:y/></a>`))
	test.T(t, len(events), 8) // a, b, x, /x, /b, y, /y, /a

	test.String(t, events[0].Name.Local, "a")
	test.String(t, events[1].Name.Local, "b")
	test.String(t, events[2].Name.URI, "urn:two") // rebound inside b
	test.String(t, events[3].Name.URI, "urn:two")
	test.T(t, events[4].Type, EndElementEvent)
	test.String(t, events[4].Name.Local, "b")
	test.String(t, events[5].Name.URI, "urn:one") // restored after /b
	test.String(t, events[6].Name.URI, "urn:one")
	test.String(t, events[7].Name.Local, "a")

	// the outer scope is fully restored: p is unknown again past /a
	l := NewNamespaceReader(parse.NewInputString(`<a xmlns:p="urn:one"></a><p:x/>`))
	for {
		ev := l.Next()
		if ev.Type == ErrorEvent {
			test.That(t, l.Err() != io.EOF, "p must be unbound after the declaring element closed")
			break
		}
	}
}

func TestNamespaceDefaultScope(t *testing.T) {
	events := collectEvents(t, parse.NewInputString(
		`<r xmlns="urn:d"><x a="1" p:b="2" xmlns:p="urn:u"/></r>`))
	test.String(t, events[0].Name.URI, "urn:d") // default applies to elements
	test.String(t, events[1].Name.URI, "urn:d")
	test.T(t, len(events[1].Attrs), 2)

	// unprefixed attributes never take the default namespace
	test.String(t, events[1].Attrs[0].Name.Local, "a")
	test.String(t, events[1].Attrs[0].Name.URI, "")
	test.String(t, events[1].Attrs[1].Name.Local, "b")
	test.String(t, events[1].Attrs[1].Name.URI, "urn:u")

	// default namespace can be undeclared, and comes back when that element closes
	events = collectEvents(t, parse.NewInputString(`<r xmlns="urn:d"><x xmlns=""><y/></x><z/></r>`))
	test.String(t, events[0].Name.URI, "urn:d") // r
	test.String(t, events[1].Name.URI, "")      // x undeclares the default
	test.String(t, events[2].Name.URI, "")      // y inherits no default
	test.String(t, events[5].Name.URI, "urn:d") // z sees the restored default
}

func TestNamespaceDuplicateAttributes(t *testing.T) {
	// two prefixes bound to the same URI produce the same expanded name
	collectError(t, `<r xmlns:p="urn:u" xmlns:q="urn:u" p:a="1" q:a="2"/>`)
	// plain duplicate attributes collide in the empty namespace
	collectError(t, `<r a="1" a="2"/>`)
	// distinct URIs with the same local name are legal
	events := collectEvents(t, parse.NewInputString(
		`<r xmlns:p="urn:one" xmlns:q="urn:two" p:a="1" q:a="2"/>`))
	test.T(t, len(events[0].Attrs), 2)
}

func TestNamespaceIllegalRebinding(t *testing.T) {
	for _, s := range []string{
		`<r xmlns:xml="bad"/>`,                                // xml must stay on its URI
		`<r xmlns:xmlns="x"/>`,                                // xmlns cannot be rebound
		`<r xmlns:p="u" xmlns:p="v"/>`,                        // same prefix twice in one tag
		`<r xmlns="urn:a" xmlns="urn:b"/>`,                    // default declared twice in one tag
		`<r xmlns:p=""/>`,                                     // prefixed namespaces cannot be undeclared
		`<r xmlns:q="http://www.w3.org/XML/1998/namespace"/>`, // XML namespace needs the xml prefix
		`<r xmlns:p="http://www.w3.org/2000/xmlns/"/>`,        // xmlns namespace cannot be bound
	} {
		collectError(t, s)
	}
}

func TestNamespacePredefinedXMLPrefix(t *testing.T) {
	events := collectEvents(t, parse.NewInputString(`<xml:root xml:lang="en"/>`))
	test.String(t, events[0].Name.URI, XMLNamespaceURI)
	test.String(t, events[0].Name.Local, "root")
	test.T(t, len(events[0].Attrs), 1)
	test.String(t, events[0].Attrs[0].Name.URI, XMLNamespaceURI)
	test.String(t, events[0].Attrs[0].Name.Local, "lang")
	test.String(t, string(events[0].Attrs[0].Value), "en")

	// an explicit declaration matching the predefined URI is legal and redundant
	collectEvents(t, parse.NewInputString(`<r xmlns:xml="`+XMLNamespaceURI+`"/>`))
}

func TestNamespaceSelfClosingRestoresScope(t *testing.T) {
	// the self-closing declaration must not leak into the following element
	events := collectEvents(t, parse.NewInputString(
		`<r xmlns:p="urn:u"><p:x/></r>`))
	test.That(t, events[1].SelfClosing, "p:x is self-closing")
	test.T(t, events[2].Type, EndElementEvent)
	test.String(t, events[2].Name.URI, "urn:u")
	test.String(t, events[3].Name.Local, "r")

	collectError(t, `<r xmlns:p="urn:u"><p:x/></r><p:y/>`)
}

func TestNamespacePassthroughEvents(t *testing.T) {
	events := collectEvents(t, parse.NewInputString(
		`<?xml version="1.0"?><r><!-- c --><![CDATA[d]]>text</r>`))
	test.T(t, events[0].Type, PIEvent)
	test.String(t, string(events[0].Data), "xml")
	test.T(t, len(events[0].Attrs), 1)
	test.String(t, events[0].Attrs[0].Name.Local, "version")
	test.String(t, events[0].Attrs[0].Name.URI, "") // PI pseudo-attributes are not namespace resolved
	test.String(t, string(events[0].Attrs[0].Value), "1.0")

	test.T(t, events[1].Type, StartElementEvent)
	test.T(t, events[2].Type, CommentEvent)
	test.String(t, string(events[2].Data), " c ")
	test.T(t, events[3].Type, CDATAEvent)
	test.String(t, string(events[3].Data), "d")
	test.T(t, events[4].Type, TextEvent)
	test.String(t, string(events[4].Data), "text")
	test.T(t, events[5].Type, EndElementEvent)
}

func TestNamespaceEOF(t *testing.T) {
	l := NewNamespaceReader(parse.NewInputString(""))
	ev := l.Next()
	test.T(t, ev.Type, ErrorEvent)
	test.T(t, l.Err(), io.EOF)
	// the underlying lexer stays accessible through its original interface
	test.That(t, l.Lexer() != nil, "Lexer() must expose the wrapped Lexer")
}

func TestNamespaceByteByByteReader(t *testing.T) {
	input := `<r xmlns:p="urn:u"><p:x p:a="1"/></r>`
	l := NewNamespaceReader(parse.NewInput(&oneByteReader{buf: []byte(input)}))

	var events []NamespaceEvent
	for {
		ev := l.Next()
		if ev.Type == ErrorEvent {
			test.T(t, l.Err(), io.EOF)
			break
		}
		events = append(events, ev)
	}
	test.T(t, len(events), 4)
	test.String(t, events[1].Name.URI, "urn:u")
	test.String(t, events[1].Name.Local, "x")
	test.String(t, events[1].Attrs[0].Name.URI, "urn:u")
	test.String(t, events[1].Attrs[0].Name.Local, "a")
}

func TestNamespaceIllegalQName(t *testing.T) {
	for _, s := range []string{
		`<p:x:y/>`,
		`<:x/>`,
		`<p:/>`,
	} {
		collectError(t, s)
	}
}

func TestNamespaceHelpers(t *testing.T) {
	prefix, local, ok := splitName([]byte("p:x"))
	test.That(t, ok)
	test.String(t, prefix, "p")
	test.String(t, local, "x")

	_, _, ok = splitName([]byte("p:x:y"))
	test.That(t, !ok)

	prefix, local, ok = splitName([]byte("r"))
	test.That(t, ok)
	test.String(t, prefix, "")
	test.String(t, local, "r")

	prefix, ok = declarationPrefix([]byte("xmlns"))
	test.That(t, ok)
	test.String(t, prefix, "")
	prefix, ok = declarationPrefix([]byte("xmlns:p"))
	test.That(t, ok)
	test.String(t, prefix, "p")
	_, ok = declarationPrefix([]byte("p"))
	test.That(t, !ok)

	test.String(t, string(unquote([]byte(`"v"`))), "v")
	test.String(t, string(unquote([]byte(`'v'`))), "v")
	test.String(t, string(unquote([]byte("v"))), "v")
}
