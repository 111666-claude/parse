# HTML [![API reference](https://img.shields.io/badge/godoc-reference-5272B4)](https://pkg.go.dev/github.com/tdewolff/parse/v2/html?tab=doc)

This package is an HTML5 lexer written in [Go][1]. It follows the specification at [The HTML syntax](http://www.w3.org/TR/html5/syntax.html). The lexer takes an io.Reader and converts it into tokens until the EOF.

## Installation
Run the following command

	go get -u github.com/tdewolff/parse/v2/html

or add the following import and run project with `go get`

	import "github.com/tdewolff/parse/v2/html"

## Lexer
### Usage
The following initializes a new Lexer with io.Reader `r`:
``` go
l := html.NewLexer(parse.NewInput(r))
```

To tokenize until EOF an error, use:
``` go
for {
	tt, data := l.Next()
	switch tt {
	case html.ErrorToken:
		// error or EOF set in l.Err()
		return
	case html.StartTagToken:
		// ...
		for {
			ttAttr, dataAttr := l.Next()
			if ttAttr != html.AttributeToken {
				break
			}
			// ...
		}
	// ...
	}
}
```

All tokens:
``` go
ErrorToken TokenType = iota // extra token when errors occur
CommentToken
DoctypeToken
StartTagToken
StartTagCloseToken
StartTagVoidToken
EndTagToken
AttributeToken
TextToken
```

### Examples
``` go
package main

import (
	"os"

	"github.com/tdewolff/parse/v2/html"
)

// Tokenize HTML from stdin.
func main() {
	l := html.NewLexer(parse.NewInput(os.Stdin))
	for {
		tt, data := l.Next()
		switch tt {
		case html.ErrorToken:
			if l.Err() != io.EOF {
				fmt.Println("Error on line", l.Line(), ":", l.Err())
			}
			return
		case html.StartTagToken:
			fmt.Println("Tag", string(data))
			for {
				ttAttr, dataAttr := l.Next()
				if ttAttr != html.AttributeToken {
					break
				}

				key := dataAttr
				val := l.AttrVal()
				fmt.Println("Attribute", string(key), "=", string(val))
			}
		// ...
		}
	}
}
```

## Character references

The raw `Lexer` never decodes character references: `Text` and `AttrVal` keep
`&amp;`, `&#x1F600;` and other references as in the source. Use the optional
`EntityLexer` event layer when callers need the semantic text. It emits the same
token types and raw token bytes as `Lexer`, while `Text` and `AttrVal` return
decoded values (quote delimiters are stripped from attribute values):

``` go
l := html.NewEntityLexer(parse.NewInputString(`<p title="&amp; &copycat">A &amp; B &#x1F600;</p>`))
for {
	tt, _ := l.Next()
	if tt == html.ErrorToken {
		break
	}
	switch tt {
	case html.AttributeToken:
		fmt.Println(string(l.AttrKey()), string(l.AttrVal())) // title & &copycat
	case html.TextToken:
		fmt.Println(string(l.Text()))                          // A & B 😀
	}
}
```

Decoding follows the HTML character reference rules: the full named reference
table (including the legacy semicolon-less identifiers) and decimal/hexadecimal
numeric references, with the numeric replacement table and U+FFFD substitution
for illegal code points. In attributes, a semicolon-less named reference
followed by an ASCII alphanumeric or `=` is left literal (so `&copycat` stays
intact), while quoted and unquoted attributes are handled alike. Text inside
`script`/`style`/`xmp`/`iframe`/`plaintext`, CDATA sections and comments is not
decoded. The raw values remain available through `l.Lexer.Text`,
`l.Lexer.AttrVal`, `l.RawText` and `l.RawAttrVal`.

For decoding a standalone segment there is `DecodeCharacterReferences(b, attribute)`,
and `EntityDecoder` / `NewEntityReader` provide chunk-safe streaming decoding so
that byte-at-a-time readers and references or UTF-8 sequences split across
chunks yield the same result as decoding the whole segment.

## License
Released under the [MIT license](https://github.com/tdewolff/parse/blob/master/LICENSE.md).

[1]: http://golang.org/ "Go Language"
