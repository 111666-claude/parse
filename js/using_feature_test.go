package js

import (
	"io"
	"strings"
	"testing"

	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/test"
)

func TestUsingDecl(t *testing.T) {
	var tests = []struct {
		js       string
		expected string
	}{
		// The fixed inputs from the task: these used to fail at the binding.
		{"using x = make();", "Decl(using Binding(x = (make())))"},
		{"async function f(){ await using y = make(); }", "Decl(async function f Params() Stmt({ Decl(await using Binding(y = (make()))) }))"},

		// Multiple bindings, also separated by a line break.
		{"using a = 1, b = 2;", "Decl(using Binding(a = 1) Binding(b = 2))"},
		{"using a = 1,\nb = 2;", "Decl(using Binding(a = 1) Binding(b = 2))"},
		{"using a = make(), b = make2(c);", "Decl(using Binding(a = (make())) Binding(b = (make2(c))))"},

		// Module top-level and nested blocks.
		{"{ using x = 1; }", "Stmt({ Decl(using Binding(x = 1)) })"},
		{"function f() { using x = make(); }", "Decl(function f Params() Stmt({ Decl(using Binding(x = (make()))) }))"},
		{"{ using a = f(); { using b = g(); } }", "Stmt({ Decl(using Binding(a = (f()))) Stmt({ Decl(using Binding(b = (g()))) }) })"},
		{"function f(){\n\tusing x = 1;\n\t{ using y = 2; }\n}", "Decl(function f Params() Stmt({ Decl(using Binding(x = 1)) Stmt({ Decl(using Binding(y = 2)) }) }))"},
		{"switch (x) { case 1: using y = 1; }", "Stmt(switch x Clause(case 1 Decl(using Binding(y = 1))))"},
		{"try { using x = 1; } finally { using y = 2; }", "Stmt(try Stmt({ Decl(using Binding(x = 1)) }) finally Stmt({ Decl(using Binding(y = 2)) }))"},
		{"class A { async m() { await using x = make(); } }", "Decl(class A Method(async m Params() Stmt({ Decl(await using Binding(x = (make()))) })))"},

		// Binding patterns and defaults.
		{"using [a, b] = pair();", "Decl(using Binding([ Binding(a), Binding(b) ] = (pair())))"},
		{"using {a, b: c} = obj();", "Decl(using Binding({ Binding(a), b: Binding(c) } = (obj())))"},
		{"using [a = 2] = arr;", "Decl(using Binding([ Binding(a = 2) ] = arr))"},
		{"using {a: b = 3} = obj();", "Decl(using Binding({ a: Binding(b = 3) } = (obj())))"},

		// await using is allowed in module top-level and async contexts.
		{"await using y = make();", "Decl(await using Binding(y = (make())))"},
		{"async () => { await using y = make(); }", "Stmt(async Params() => Stmt({ Decl(await using Binding(y = (make()))) }))"},
		{"async function* g(){ await using y = make(); }", "Decl(async function* g Params() Stmt({ Decl(await using Binding(y = (make()))) }))"},
		{"export using x = make();", "Stmt(export Decl(using Binding(x = (make()))))"},
		{"export await using x = make();", "Stmt(export Decl(await using Binding(x = (make()))))"},

		// Same-line comments and whitespace are trivia and do not prevent the declaration.
		{"using /* comment */ x = make();", "Decl(using Binding(x = (make())))"},
		{"using\t x = make();", "Decl(using Binding(x = (make())))"},

		// `using` remains an ordinary contextual identifier in expression positions.
		{"using;", "Stmt(using)"},
		{"using", "Stmt(using)"},
		{"using = 5;", "Stmt(using=5)"},
		{"using.foo = 1;", "Stmt((using.foo)=1)"},
		{"using.foo().bar;", "Stmt(((using.foo)()).bar)"},
		{"using(foo);", "Stmt(using(foo))"},
		{"using: x = 1;", "Stmt(using : Stmt(x=1))"},
		{"class using {} new using();", "Decl(class using) Stmt(new using)"},
		{"class A { using() { return 1; } }", "Decl(class A Method(using Params() Stmt({ Stmt(return 1) })))"},
		{"class A { using = 1; }", "Decl(class A Field(using = 1))"},
		{"var o = { using: 1 };", "Decl(var Binding(o = {using: 1}))"},
		{"var o = { using };", "Decl(var Binding(o = {using}))"},
		{"function f(using) { return using; }", "Decl(function f Params(Binding(using)) Stmt({ Stmt(return using) }))"},
		{"try {} catch (using) { using; }", "Stmt(try Stmt({ }) catch Binding(using) Stmt({ Stmt(using) }))"},
		{"import { using } from 'm';", "Stmt(import { using } from 'm')"},

		// A line terminator after `using` forbids the declaration; ASI keeps the
		// ordinary identifier use and the following assignment as separate statements.
		{"using\nx = make();", "Stmt(using) Stmt(x=(make()))"},
		{"using // comment\nx = make();", "Stmt(using) Stmt(x=(make()))"},
		{"using /* line\nbreak */ x = 1;", "Stmt(using) Stmt(x=1)"},
	}
	for _, tt := range tests {
		t.Run(tt.js, func(t *testing.T) {
			ast, err := Parse(parse.NewInputString(tt.js), Options{})
			test.Error(t, err)
			test.String(t, ast.String(), tt.expected)
		})
	}
}

func TestUsingDeclError(t *testing.T) {
	var tests = []struct {
		js  string
		err string
	}{
		// Missing initializer: every UsingBinding requires one.
		{"using x;", "expected = instead of ; in using declaration"},
		{"using x", "expected = instead of EOF in using declaration"},
		{"using a = 1, b;", "expected = instead of ; in using declaration"},
		{"async function f(){ await using y; }", "expected = instead of ; in await using declaration"},
		{"using [a];", "expected = instead of ; in using declaration"},

		// Illegal bindings.
		{"using 123 = 1;", "unexpected 123 in expression"},
		{"using[0] = 1;", "unexpected 0 in binding"},
		{"using a.b = 1;", "expected = instead of . in using declaration"},
		{"using a = ;", "unexpected ; in expression"},

		// `await using` is only allowed in async functions and modules.
		{"function f(){ await using y = make(); }", "await using declaration is only allowed in an async function or module"},
		{"() => { await using y = make(); }", "await using declaration is only allowed in an async function or module"},
		{"function* g(){ await using y = make(); }", "await using declaration is only allowed in an async function or module"},
		{"async function f(){ () => { await using y = make(); } }", "await using declaration is only allowed in an async function or module"},

		// Declarations are not allowed as a single-statement body.
		{"if (a) using x = 1;", "unexpected using in statement"},
		{"if (a) await using x = 1;", "unexpected using in statement"},

		// Duplicate lexical bindings follow the normal scope rules.
		{"using x = 1; using x = 2;", "identifier x has already been declared"},
		{"{ using x = 1; const x = 2; }", "identifier x has already been declared"},
		{"using {a, a} = o;", "identifier a has already been declared"},
	}
	for _, tt := range tests {
		t.Run(tt.js, func(t *testing.T) {
			_, err := Parse(parse.NewInputString(tt.js), Options{})
			test.That(t, err != nil, tt.js)
			if tt.err != "" {
				e := err.Error()
				if len(tt.err) < len(e) {
					e = e[:len(tt.err)]
				}
				test.String(t, e, tt.err)
			}
		})
	}

	// `using {a,} = o;` is a valid object binding with a trailing comma (allowed
	// in binding patterns), so it must parse.
	ast, err := Parse(parse.NewInputString("using {a,} = o;"), Options{})
	test.Error(t, err)
	test.String(t, ast.String(), "Decl(using Binding({ Binding(a) } = o))")
}

func TestUsingDeclErrorPosition(t *testing.T) {
	var tests = []struct {
		js        string
		line, col int
		msg       string
	}{
		{"using x;", 1, 8, "expected = instead of ; in using declaration"},
		{"\nusing x;", 2, 8, "expected = instead of ; in using declaration"},
		{"using a = 1, b;", 1, 15, "expected = instead of ; in using declaration"},
		{"async function f(){\n  await using y;\n}", 2, 16, "expected = instead of ; in await using declaration"},
		{"function f(){ await using y = make(); }", 1, 21, "await using declaration is only allowed in an async function or module"},
		{"\n\nfunction f(){ await using y = 1; }", 3, 21, "await using declaration is only allowed in an async function or module"},
	}
	for _, tt := range tests {
		t.Run(tt.js, func(t *testing.T) {
			_, err := Parse(parse.NewInputString(tt.js), Options{})
			test.That(t, err != nil, tt.js)
			perr, ok := err.(*parse.Error)
			if !ok {
				t.Fatalf("%s: expected *parse.Error, got %T (%v)", tt.js, err, err)
			}
			test.T(t, perr.Line, tt.line, tt.js)
			test.T(t, perr.Column, tt.col, tt.js)
			test.That(t, strings.HasPrefix(perr.Message, tt.msg), perr.Message)
		})
	}
}

func TestUsingDeclKind(t *testing.T) {
	// The declaration node keeps the exact kind: const/let/var vs using vs await using.
	ast, err := Parse(parse.NewInputString("using u = 1; const c = 2; let l = 3; var v = 4;"), Options{})
	test.Error(t, err)
	decls := ast.List
	test.T(t, decls[0].(*VarDecl).TokenType, UsingToken)
	test.T(t, decls[1].(*VarDecl).TokenType, ConstToken)
	test.T(t, decls[2].(*VarDecl).TokenType, LetToken)
	test.T(t, decls[3].(*VarDecl).TokenType, VarToken)
	test.String(t, string(decls[0].(*VarDecl).List[0].Binding.(*Var).Name()), "u")
	test.That(t, decls[0].(*VarDecl).Scope.Declared[0].Decl == LexicalDecl)

	ast, err = Parse(parse.NewInputString("async function f(){ await using y = make(); }"), Options{})
	test.Error(t, err)
	fn := ast.List[0].(*FuncDecl)
	vd := fn.Body.List[0].(*VarDecl)
	test.T(t, vd.TokenType, AwaitUsingToken)
	test.String(t, string(vd.List[0].Binding.(*Var).Name()), "y")
	// The declaration is block-scoped to the function body scope.
	test.That(t, vd.Scope == &fn.Body.Scope)
	test.T(t, len(fn.Body.Scope.Declared), 1)
	test.String(t, string(fn.Body.Scope.Declared[0].Data), "y")
}

func TestUsingRoundTrip(t *testing.T) {
	srcs := []string{
		"using x = make();",
		"using a = 1, b = 2;",
		"using [a, b] = pair();",
		"using {a, b: c} = obj();",
		"{ using a = f(); { using b = g(); } }",
		"async function f(){ await using y = make(); }",
		"async () => { await using y = make(); }",
		"await using y = make();",
		"export using x = make();",
		"export await using x = make();",
		"using; using.foo = 1; using(bar);",
		"using\nx = make();",
		"using /* c */ x = 1;",
		"using: x = 1;",
	}
	for _, src := range srcs {
		t.Run(src, func(t *testing.T) {
			ast, err := Parse(parse.NewInputString(src), Options{})
			test.Error(t, err)
			printed := ast.JSString()

			ast2, err := Parse(parse.NewInputString(printed), Options{})
			test.Error(t, err)
			// Reprinting and re-parsing preserves the kinds, bindings and nesting.
			test.String(t, ast2.String(), ast.String())

			printed2 := ast2.JSString()
			test.String(t, printed2, printed)
		})
	}

	// Explicit kind preservation through print -> reparse for the fixed cases.
	ast, err := Parse(parse.NewInputString("using x = make();"), Options{})
	test.Error(t, err)
	ast2, err := Parse(parse.NewInputString(ast.JSString()), Options{})
	test.Error(t, err)
	vd := ast2.List[0].(*VarDecl)
	test.T(t, vd.TokenType, UsingToken)
	test.String(t, string(vd.List[0].Binding.(*Var).Data), "x")

	ast, err = Parse(parse.NewInputString("async function f(){ await using y = make(); }"), Options{})
	test.Error(t, err)
	ast2, err = Parse(parse.NewInputString(ast.JSString()), Options{})
	test.Error(t, err)
	fn := ast2.List[0].(*FuncDecl)
	vd = fn.Body.List[0].(*VarDecl)
	test.T(t, vd.TokenType, AwaitUsingToken)
	test.String(t, string(vd.List[0].Binding.(*Var).Data), "y")
}

// usingShortReader returns input one (or a small chunk of) byte at a time, so
// that detection through the token stream is independent of read boundaries.
type usingShortReader struct {
	data  []byte
	pos   int
	chunk int
}

func (r *usingShortReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	n := r.chunk
	if n > len(p) {
		n = len(p)
	}
	if n > len(r.data)-r.pos {
		n = len(r.data) - r.pos
	}
	copy(p, r.data[r.pos:r.pos+n])
	r.pos += n
	return n, nil
}

func TestUsingShortReads(t *testing.T) {
	srcs := []string{
		"using x = make();",
		"async function f(){ await using y = make(); }",
		"using a = 1, b = 2;",
		"using\nx = make();",
		"using /* comment */ x = 1;",
		"using {a, b} = o;",
	}
	for _, src := range srcs {
		want, err := Parse(parse.NewInputString(src), Options{})
		test.Error(t, err)
		for _, chunk := range []int{1, 2, 3, 7} {
			got, err := Parse(parse.NewInput(&usingShortReader{data: []byte(src), chunk: chunk}), Options{})
			test.Error(t, err, "chunk", chunk)
			test.String(t, got.String(), want.String(), "chunk", chunk)
		}
	}
}

func TestUsingLexerTokens(t *testing.T) {
	l := NewLexer(parse.NewInputString("using await using"))
	var tokens []TokenType
	for {
		tt, _ := l.Next()
		if tt == ErrorToken {
			break
		} else if tt == WhitespaceToken {
			continue
		}
		tokens = append(tokens, tt)
	}
	test.T(t, tokens, []TokenType{UsingToken, AwaitToken, UsingToken})
	test.String(t, UsingToken.String(), "using")
	test.String(t, AwaitUsingToken.String(), "await using")
}
