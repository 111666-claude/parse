package js_test

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/parse/v2/js"
)

// decoratorSignature describes the decorator positions and expression structure
// of a single class, independent of the pretty-printed source.
type decoratorSignature struct {
	Class   []string
	Members []decoratorMemberSignature
}

type decoratorMemberSignature struct {
	Kind string // "method", "getter", "setter", "field", or "static-block"
	Name string
	Decs []string
}

func decoratorSignatureOf(classDecl *js.ClassDecl) decoratorSignature {
	sig := decoratorSignature{Class: []string{}, Members: []decoratorMemberSignature{}}
	for _, d := range classDecl.Decorators {
		sig.Class = append(sig.Class, d.Expr.String())
	}
	for _, element := range classDecl.List {
		var member decoratorMemberSignature
		switch {
		case element.StaticBlock != nil:
			member.Kind = "static-block"
		case element.Method != nil:
			m := element.Method
			switch {
			case m.Get:
				member.Kind = "getter"
			case m.Set:
				member.Kind = "setter"
			default:
				member.Kind = "method"
			}
			member.Name = m.Name.String()
			member.Decs = []string{}
			for _, d := range m.Decorators {
				member.Decs = append(member.Decs, d.Expr.String())
			}
		default:
			f := element.Field
			member.Kind = "field"
			member.Name = f.Name.String()
			member.Decs = []string{}
			for _, d := range f.Decorators {
				member.Decs = append(member.Decs, d.Expr.String())
			}
		}
		sig.Members = append(sig.Members, member)
	}
	return sig
}

func firstClassDecl(t *testing.T, ast *js.AST) *js.ClassDecl {
	t.Helper()
	for _, stmt := range ast.List {
		switch node := stmt.(type) {
		case *js.ClassDecl:
			return node
		case *js.ExportStmt:
			if classDecl, ok := node.Decl.(*js.ClassDecl); ok {
				return classDecl
			}
		}
	}
	t.Fatal("expected a class declaration in AST")
	return nil
}

func parseDecoratorSrc(t *testing.T, src string, opts ...js.Options) *js.AST {
	t.Helper()
	o := js.Options{}
	if len(opts) != 0 {
		o = opts[0]
	}
	ast, err := js.Parse(parse.NewInputString(src), o)
	if err != nil {
		t.Fatalf("js.Parse(%q) returned unexpected error: %v", src, err)
	}
	return ast
}

func parseDecoratorError(t *testing.T, src string) (string, int, int) {
	t.Helper()
	_, err := js.Parse(parse.NewInputString(src), js.Options{})
	if err == nil {
		t.Fatalf("js.Parse(%q) expected an error, got none", src)
	}
	var parseErr *parse.Error
	if !errors.As(err, &parseErr) {
		t.Fatalf("js.Parse(%q) expected *parse.Error, got %T: %v", src, err, err)
	}
	return parseErr.Message, parseErr.Line, parseErr.Column
}

func TestDecoratorFixedSample(t *testing.T) {
	// The exact sample from the task specification: it used to fail at the
	// first '@' and must now produce the class and member AST.
	src := `@sealed class C { @logged method() {} @tracked x = 1; }`
	ast := parseDecoratorSrc(t, src)

	if got, want := ast.String(),
		`Decl(@sealed class C Method(@logged method Params() Stmt({ })) Field(@tracked x = 1))`; got != want {
		t.Fatalf("AST String mismatch:\n got: %s\nwant: %s", got, want)
	}

	classDecl := firstClassDecl(t, ast)
	if len(classDecl.Decorators) != 1 {
		t.Fatalf("class decorators = %d, want 1", len(classDecl.Decorators))
	}
	if expr, ok := classDecl.Decorators[0].Expr.(*js.Var); !ok || string(expr.Data) != "sealed" {
		t.Fatalf("class decorator expression = %#v, want identifier sealed", classDecl.Decorators[0].Expr)
	}
	if classDecl.Name == nil || string(classDecl.Name.Data) != "C" {
		t.Fatalf("class name = %#v, want C", classDecl.Name)
	}
	if len(classDecl.List) != 2 {
		t.Fatalf("class elements = %d, want 2", len(classDecl.List))
	}

	methodElem := classDecl.List[0]
	if methodElem.Method == nil {
		t.Fatal("first element is not a method")
	}
	method := methodElem.Method
	if !method.Name.IsIdent([]byte("method")) {
		t.Fatalf("method name = %s, want method", method.Name.String())
	}
	if len(method.Decorators) != 1 || method.Decorators[0].Expr.String() != "logged" {
		t.Fatalf("method decorators = %#v, want [@logged]", method.Decorators)
	}

	fieldElem := classDecl.List[1]
	if fieldElem.Method != nil {
		t.Fatal("second element is a method, want field")
	}
	field := fieldElem.Field
	if !field.Name.IsIdent([]byte("x")) {
		t.Fatalf("field name = %s, want x", field.Name.String())
	}
	if len(field.Decorators) != 1 || field.Decorators[0].Expr.String() != "tracked" {
		t.Fatalf("field decorators = %#v, want [@tracked]", field.Decorators)
	}
	lit, ok := field.Init.(*js.LiteralExpr)
	if !ok || lit.TokenType != js.IntegerToken || string(lit.Data) != "1" {
		t.Fatalf("field init = %#v, want literal 1", field.Init)
	}

	// The printed source must retain every decorator at its position.
	printed := ast.JSString()
	if strings.Count(printed, "@") != 3 {
		t.Fatalf("printed output has %d '@' signs, want 3:\n%s", strings.Count(printed, "@"), printed)
	}
	order := []string{"@sealed", "class C", "@logged", "method ()", "@tracked", "x = 1"}
	pos := -1
	for _, marker := range order {
		idx := strings.Index(printed, marker)
		if idx < 0 {
			t.Fatalf("printed output missing %q:\n%s", marker, printed)
		}
		if idx < pos {
			t.Fatalf("marker %q appears out of order in:\n%s", marker, printed)
		}
		pos = idx
	}

	// Printing and re-parsing must keep the decorator positions and counts and
	// reach the same canonical output again.
	reparsed := parseDecoratorSrc(t, printed)
	if got, want := reparsed.String(), ast.String(); got != want {
		t.Fatalf("reparsed AST differs:\n got: %s\nwant: %s", got, want)
	}
	if got := reparsed.JSString(); got != printed {
		t.Fatalf("reparse print is not a fixed point:\n got: %s\nwant: %s", got, printed)
	}
	reSig := decoratorSignatureOf(firstClassDecl(t, reparsed))
	wantSig := decoratorSignatureOf(classDecl)
	if !reflect.DeepEqual(reSig, wantSig) {
		t.Fatalf("round-trip signature mismatch:\n got: %+v\nwant: %+v", reSig, wantSig)
	}
}

func TestDecoratorPositionsAndOrder(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want decoratorSignature
	}{
		{
			name: "multiple class decorators preserve order",
			src:  `@first @second @third class C {}`,
			want: decoratorSignature{Class: []string{"first", "second", "third"}, Members: []decoratorMemberSignature{}},
		},
		{
			name: "method accessor and field decorators",
			src:  `class C { @m1 @m2 method() {} @g get value() {} @s set value(v) {} @f field = 1; }`,
			want: decoratorSignature{
				Class: []string{},
				Members: []decoratorMemberSignature{
					{Kind: "method", Name: "method", Decs: []string{"m1", "m2"}},
					{Kind: "getter", Name: "value", Decs: []string{"g"}},
					{Kind: "setter", Name: "value", Decs: []string{"s"}},
					{Kind: "field", Name: "field", Decs: []string{"f"}},
				},
			},
		},
		{
			name: "static private and computed members",
			src:  `class C { @sm static #secret = 1; @pm #priv() {} @cm ['computed']() {} }`,
			want: decoratorSignature{
				Class: []string{},
				Members: []decoratorMemberSignature{
					{Kind: "field", Name: "#secret", Decs: []string{"sm"}},
					{Kind: "method", Name: "#priv", Decs: []string{"pm"}},
					{Kind: "method", Name: "['computed']", Decs: []string{"cm"}},
				},
			},
		},
		{
			name: "member dot chain and call expressions",
			src:  `class C { @ns.decorator @factory(1, 2) method() {} @obj.dec field; }`,
			want: decoratorSignature{
				Class: []string{},
				Members: []decoratorMemberSignature{
					// debug String wraps member/call expressions in parentheses
					{Kind: "method", Name: "method", Decs: []string{"(ns.decorator)", "(factory(1, 2))"}},
					{Kind: "field", Name: "field", Decs: []string{"(obj.dec)"}},
				},
			},
		},
		{
			name: "parenthesized decorator escape hatch",
			src:  `class C { @(makeDec()) method() {} @(obj['key']) field; }`,
			want: decoratorSignature{
				Class: []string{},
				Members: []decoratorMemberSignature{
					{Kind: "method", Name: "method", Decs: []string{"((makeDec()))"}},
					{Kind: "field", Name: "field", Decs: []string{"((obj['key']))"}},
				},
			},
		},
		{
			name: "decorated class extends clause",
			src:  `@dec class C extends Base { @m method() {} }`,
			want: decoratorSignature{
				Class:   []string{"dec"},
				Members: []decoratorMemberSignature{{Kind: "method", Name: "method", Decs: []string{"m"}}},
			},
		},
		{
			name: "decorators with comments and newlines",
			src:  "@a /* one */ @b\nclass C {\n\t@m // line\n\tmethod() {}\n}",
			want: decoratorSignature{
				Class:   []string{"a", "b"},
				Members: []decoratorMemberSignature{{Kind: "method", Name: "method", Decs: []string{"m"}}},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ast := parseDecoratorSrc(t, tt.src)
			classDecl := firstClassDecl(t, ast)
			got := decoratorSignatureOf(classDecl)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("signature mismatch:\n got: %+v\nwant: %+v", got, tt.want)
			}

			// The printed form must reparse to the same signature and be a
			// fixed point of the printer.
			printed := ast.JSString()
			reparsed := parseDecoratorSrc(t, printed)
			reSig := decoratorSignatureOf(firstClassDecl(t, reparsed))
			if !reflect.DeepEqual(reSig, got) {
				t.Fatalf("reparsed signature mismatch:\n got: %+v\nwant: %+v", reSig, got)
			}
			if again := reparsed.JSString(); again != printed {
				t.Fatalf("printer fixed point mismatch:\nfirst:\n%s\nsecond:\n%s", printed, again)
			}
		})
	}
}

type decoratorCollectVisitor struct {
	classes    int
	decorators int
}

func (v *decoratorCollectVisitor) Enter(n js.INode) js.IVisitor {
	switch n.(type) {
	case *js.ClassDecl:
		v.classes++
	case *js.Decorator:
		v.decorators++
	}
	return v
}

func (v *decoratorCollectVisitor) Exit(n js.INode) {}

func TestDecoratorClassExpressionAndExport(t *testing.T) {
	// Decorated class expressions are accepted in expression position.
	src := `const C = @dec class D { @m method() {} };`
	ast := parseDecoratorSrc(t, src)
	collector := &decoratorCollectVisitor{}
	js.Walk(collector, ast)
	if collector.classes != 1 {
		t.Fatalf("found %d class nodes, want 1", collector.classes)
	}
	if collector.decorators != 2 {
		t.Fatalf("found %d decorator nodes, want 2", collector.decorators)
	}
	printed := ast.JSString()
	reparsed := parseDecoratorSrc(t, printed)
	if reparsed.JSString() != printed {
		t.Fatalf("class expression round-trip is not a fixed point:\n%s", printed)
	}

	// Decorators around exported classes in either surface order attach to the
	// same ClassDecl and survive printing/reparsing.
	for _, src := range []string{
		`export @dec class E {}`,
		`@dec export class F {}`,
		`export default @dec class G {}`,
		`@dec export default class H {}`,
	} {
		t.Run(src, func(t *testing.T) {
			ast := parseDecoratorSrc(t, src)
			classDecl := firstClassDecl(t, ast)
			if len(classDecl.Decorators) != 1 || classDecl.Decorators[0].Expr.String() != "dec" {
				t.Fatalf("exported class decorators = %#v, want [@dec]", classDecl.Decorators)
			}
			printed := ast.JSString()
			reparsed := parseDecoratorSrc(t, printed)
			got := decoratorSignatureOf(firstClassDecl(t, reparsed))
			want := decoratorSignatureOf(classDecl)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("export round-trip mismatch:\n got: %+v\nwant: %+v", got, want)
			}
		})
	}

	// Inline parsing mode must support decorators too.
	ast = parseDecoratorSrc(t, `@sealed class C { @m method() {} }`, js.Options{Inline: true})
	classDecl := firstClassDecl(t, ast)
	if len(classDecl.Decorators) != 1 || len(classDecl.List) != 1 {
		t.Fatalf("inline parse lost decorators/elements: %#v", classDecl)
	}
}

func TestDecoratorIllegalPositions(t *testing.T) {
	tests := []struct {
		name      string
		src       string
		errPrefix string
		line      int
		column    int
	}{
		{name: "bare at sign", src: `@`, errPrefix: "unexpected @", line: 1, column: 1},
		{name: "bare at sign with newline", src: "@\n", errPrefix: "unexpected @", line: 1, column: 1},
		{name: "decorator without class at EOF", src: `@sealed`, errPrefix: "decorators are only allowed", line: 1, column: 1},
		{name: "decorated function declaration", src: `@x function f(){}`, errPrefix: "decorators are only allowed", line: 1, column: 1},
		{name: "decorated var declaration", src: `@x var y = 1;`, errPrefix: "decorators are only allowed", line: 1, column: 1},
		{name: "decorator before binary expression", src: `@a + b class C {}`, errPrefix: "decorators are only allowed", line: 1, column: 1},
		{name: "computed member in decorator chain", src: `@a[b] class C {}`, errPrefix: "decorators are only allowed", line: 1, column: 1},
		{name: "numeric decorator expression", src: `@123 class C {}`, errPrefix: "expected Identifier", line: 1, column: 2},
		{name: "function parameter decorator", src: `function f(@x a){}`, errPrefix: "unexpected @ in binding", line: 1, column: 12},
		{name: "second function parameter decorator", src: `function f(a, @x b){}`, errPrefix: "unexpected @ in binding", line: 1, column: 15},
		{name: "arrow parameter decorator", src: `(@x) => {}`, errPrefix: "decorators are only allowed", line: 1, column: 2},
		{name: "call argument decorator", src: `f(@x)`, errPrefix: "decorators are only allowed", line: 1, column: 3},
		{name: "array element decorator", src: `[@x]`, errPrefix: "decorators are only allowed", line: 1, column: 2},
		{name: "decorator on static block", src: `class C { @dec static { x(); } }`, errPrefix: "decorators are not allowed on static class blocks", line: 1, column: 11},
		{name: "decorator after static modifier", src: `class C { static @dec method() {} }`, errPrefix: "expected", line: 1, column: 18},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg, line, column := parseDecoratorError(t, tt.src)
			if !strings.HasPrefix(msg, tt.errPrefix) {
				t.Fatalf("error message = %q, want prefix %q", msg, tt.errPrefix)
			}
			if line != tt.line || column != tt.column {
				t.Fatalf("error position = line %d column %d, want line %d column %d (message: %s)", line, column, tt.line, tt.column, msg)
			}
		})
	}
}

func TestDecoratorDoesNotBreakPlainClasses(t *testing.T) {
	// Existing class syntax must keep parsing and printing unchanged.
	tests := []string{
		`class A {}`,
		`class A extends B { constructor() {} a(b) {} get x() { return 1; } set x(v) {} field = 5; static s = 1; #priv; }`,
		`export class A {}`,
		`export default class {}`,
	}
	for _, src := range tests {
		ast := parseDecoratorSrc(t, src)
		printed := ast.JSString()
		reparsed := parseDecoratorSrc(t, printed)
		if reparsed.JSString() != printed {
			t.Fatalf("plain class round-trip mismatch for %q:\n%s", src, printed)
		}
	}
}
