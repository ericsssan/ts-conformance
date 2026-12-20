package normalise

import (
	"strings"
	"testing"
)

// The tables of DESIGN.md 4.2.
var same = [][3]string{
	{"A | B", "B | A", "top-level union"},
	{"() => A | B", "() => B | A", "union inside the return type"},
	{"(() => A) | B", "B | (() => A)", "union of a function type and B"},
	{"(A | B)[]", "(B | A)[]", "union inside parentheses"},
	{"Promise<A | B>", "Promise<B | A>", "union in a type argument"},
	{"T extends U ? A | B : C", "T extends U ? B | A : C", "union in a conditional branch"},
	{"A & B | C", "C | B & A", "intersection inside a union member"},
	{`"a | b" | C`, `C | "a | b"`, "| inside a string literal is not a separator"},
	{"{ a: string; b: number; }", "{ a: string, b: number }", "rule 3"},
	{"Map<A | B, C>", "Map<B | A, C>", "union in one type argument"},
	{"<T extends A | B = C | D>() => T", "<T extends B | A = D | C>() => T", "constraint and default are type positions"},
	{"(x: A | B) => C", "(x: B | A) => C", "union in a parameter's type"},
	{"`a${B | A}`", "`a${A | B}`", "${...} is a type position"},
	{"A & B", "B & A", "intersection of non-function members"},
	{"{ a: A; } & { b: B; }", "{ b: B; } & { a: A; }", "object literals with no shared member name"},
	{"{ [K in A | B]: C }", "{ [K in B | A]: C }", "mapped type key constraint"},
	{"T extends (infer U extends A | B) ? U : C", "T extends (infer U extends B | A) ? U : C", "infer constraint inside a conditional is a type position"},
	{"(x: unknown) => x is A | B", "(x: unknown) => x is B | A", "type after is is a type position"},
}

var different = [][3]string{
	{"() => A | B", "(() => A) | B", "different types"},
	{`"a  b"`, `"a b"`, "whitespace inside a string literal"},
	{`{ a: "x;" }`, `{ a: "x," }`, "separators inside a string literal"},
	{"Map<B | A, C>", "Map<A, C | B>", ", separates type arguments"},
	{"[A | B, C]", "[A, B | C]", ", separates tuple elements"},
	{"(x: A | B, y: C) => D", "(x: A, y: B | C) => D", ", separates parameters"},
	{"(a: B, b: A) => C", "(b: A, a: B) => C", "parameter names are not types and order is kept"},
	{"T extends U ? A : B | C", "T extends U ? A | C : B", "? : binds looser than |"},
	{"keyof A | B", "keyof B | A", "keyof applies only to its operand"},
	{"keyof (A | B)", "keyof A | B", "parenthesised operand vs union"},
	{"readonly A[] | B", "readonly B[] | A", "readonly applies only to its operand"},
	{"<T extends A = B>() => T", "<T extends B = A>() => T", "constraint and default are different positions"},
	{"(a: A, b: B) => C", "(b: B, a: A) => C", "parameter list order is kept"},
	{"`a${B}c`", "`c${B}a`", "template literal text is kept"},
	{"((x: string) => 1) & ((x: number) => 2)", "((x: number) => 2) & ((x: string) => 1)", "overload order in an intersection matters"},
	{"{ (x: string): 1 } & { (x: number): 2 }", "{ (x: number): 2 } & { (x: string): 1 }", "call signatures in object literals are overloads too"},
	{"{ (x: number): 2 } & { (x: string): 1 }", "{ (x: string): 1 } & { (x: number): 2 }", "same, swapped"},
	{"{ f(x: string): 1; } & { f(x: number): 2; }", "{ f(x: number): 2; } & { f(x: string): 1; }", "methods of the same name in an intersection are overloads"},
	{"{ f: (x: string) => 1; } & { f: (x: number) => 2; }", "{ f: (x: number) => 2; } & { f: (x: string) => 1; }", "function-typed properties of the same name intersect in order"},
	{"{ \"f\"(x: string): 1; } & { f(x: number): 2; }", "{ f(x: number): 2; } & { \"f\"(x: string): 1; }", "a quoted member name is the same name"},
	{"{ f(x: number): 2; } & { 'f'(x: string): 1; }", "{ 'f'(x: string): 1; } & { f(x: number): 2; }", "same, single quotes, swapped"},
	{"{ 1(x: string): 1; } & { \"1\"(x: number): 2; }", "{ \"1\"(x: number): 2; } & { 1(x: string): 1; }", "a numeric name and its string form are the same name"},
	{"({ f(x: string): 1; }) & { f(x: number): 2; }", "{ f(x: number): 2; } & ({ f(x: string): 1; })", "a parenthesised object literal keeps its member names"},
	{"({ f(x: string): 1; } & A) & { f(x: number): 2; }", "{ f(x: number): 2; } & ({ f(x: string): 1; } & A)", "a parenthesised intersection keeps its member names"},
	{"{ f?: A; } & { f: B; }", "{ f: B; } & { f?: A; }", "a shared member name keeps order even when optional"},
	{"{ 0x10(x: string): 1; } & { 16(x: number): 2; }", "{ 16(x: number): 2; } & { 0x10(x: string): 1; }", "a hex numeric name is the same name as its decimal form"},
	{"{ 0b1(x: string): 1; } & { 0o1(x: number): 2; }", "{ 0o1(x: number): 2; } & { 0b1(x: string): 1; }", "binary and octal numeric names"},
	{"{ 0.000001(x: string): 1; } & { \"0.000001\"(x: number): 2; }", "{ \"0.000001\"(x: number): 2; } & { 0.000001(x: string): 1; }", "a small number prints as JavaScript does"},
	{"{ 1e21(x: string): 1; } & { \"1e+21\"(x: number): 2; }", "{ \"1e+21\"(x: number): 2; } & { 1e21(x: string): 1; }", "a large number prints in exponent form as JavaScript does"},
	{"{ \"\\u{66}\"(x: string): 1; } & { f(x: number): 2; }", "{ f(x: number): 2; } & { \"\\u{66}\"(x: string): 1; }", "an ES \\u{...} escape is unquoted"},
	{"{ [k](x: string): 1; } & { [ k ](x: number): 2; }", "{ [ k ](x: number): 2; } & { [k](x: string): 1; }", "computed names compare after whitespace normalisation"},
	{"{ 9007199254740993(x: string): 1; } & { \"9007199254740992\"(x: number): 2; }", "{ \"9007199254740992\"(x: number): 2; } & { 9007199254740993(x: string): 1; }", "an integer above 2^53 compares by its float64 value"},
	{"{ 0x10000000000000000(x: string): 1; } & { \"18446744073709552000\"(x: number): 2; }", "{ \"18446744073709552000\"(x: number): 2; } & { 0x10000000000000000(x: string): 1; }", "a hex name too big for int64 compares by its float64 value"},
	{"({ f(x: string): 1; } | B) & { f(x: number): 2; }", "{ f(x: number): 2; } & ({ f(x: string): 1; } | B)", "a parenthesised union keeps its member names"},
}

func TestDesignTables(t *testing.T) {
	for _, c := range same {
		l, lok := Parse(c[0])
		r, rok := Parse(c[1])
		if !lok || !rok {
			t.Errorf("%s: grammar did not apply (%v %v)", c[2], lok, rok)
		}
		if l != r {
			t.Errorf("%s: %q -> %q, %q -> %q; want equal", c[2], c[0], l, c[1], r)
		}
	}
	for _, c := range different {
		l, lok := Parse(c[0])
		r, rok := Parse(c[1])
		if !lok || !rok {
			t.Errorf("%s: grammar did not apply (%v %v)", c[2], lok, rok)
		}
		if l == r {
			t.Errorf("%s: %q and %q both -> %q; want different", c[2], c[0], c[1], l)
		}
	}
}

func TestTsgoShapes(t *testing.T) {
	// Forms tsgo prints that the grammar must accept.
	for _, s := range []string{
		"typeof import(\"./a\")",
		"import(\"./a\").Foo<string>",
		"{ [x: string]: any; readonly [i: number]: string; }",
		"{ get x(): number; set x(arg: number); m?<T>(a: T, ...rest: T[]): void; new (): A; }",
		"{ -readonly [K in keyof T]-?: T[K]; }",
		"abstract new () => any",
		"(this: Window, ev: Event) => any",
		"(x: any) => asserts x is string",
		"(x: any) => asserts x",
		"unique symbol",
		"[a: string, b?: number, ...rest: boolean[]]",
		"readonly [string, number?]",
		"-1 | 1n | 0x10",
		"`${Uppercase<T>}-x`",
		"typeof E.A",
		"T[K][]",
		"{ \"quoted-name\": 1; 0: 2; [Symbol.iterator](): Iterator<any>; }",
		"({ a }: { a: number; }) => void",
		"{}",
		"| A | B",
	} {
		if _, ok := Parse(s); !ok {
			t.Errorf("grammar did not apply to %q", s)
		}
	}
}

func TestFallback(t *testing.T) {
	// Not in the grammar: only whitespace is normalised.
	got, ok := Parse("  A   ~  B ")
	if ok || got != "A ~ B" {
		t.Errorf("got %q %v", got, ok)
	}
	if got := Normalise(`"unterminated  `); got != `"unterminated` {
		t.Errorf("got %q", got)
	}
}

func TestCanonicalName(t *testing.T) {
	for _, c := range [][2]string{
		{`"\u{66}"`, "f"},
		{`"\\u{66}"`, `\u{66}`},
		{`"\\\u{66}"`, `\f`},
		{"0x10", "16"},
		{"9007199254740993", "9007199254740992"},
		{"0x10000000000000000", "18446744073709552000"},
		{"0.000001", "0.000001"},
		{"1e-7", "1e-7"},
		{".5", "0.5"},
		{"-1", "-1"},
		{"1e+", "1e+"},
		{"1e+400", "Infinity"},
		{"-1e-400", "0"},
		{"inf", "inf"},
		{"Infinity", "Infinity"},
		{"NaN", "NaN"},
		{"_1", "_1"},
	} {
		if got := canonicalName(c[0]); got != c[1] {
			t.Errorf("canonicalName(%s) = %q, want %q", c[0], got, c[1])
		}
	}
}

func TestNumericMemberNames(t *testing.T) {
	overflowingHex := "0x1" + strings.Repeat("0", 256)
	for _, c := range []struct {
		name, numeric, quoted string
		shared                bool
	}{
		{"legacy octal", "010", `"8"`, true},
		{"legacy octal is not decimal", "010", `"10"`, false},
		{"leading zero with non-octal digit", "018", `"18"`, true},
		{"decimal with separator", "1_000", `"1000"`, true},
		{"hex overflow", overflowingHex, `"Infinity"`, true},
		{"negative hex overflow", "-" + overflowingHex, `"-Infinity"`, true},
		{"decimal overflow", "1e400", `"Infinity"`, true},
		{"negative decimal overflow", "-1e400", `"-Infinity"`, true},
		{"opposite infinities", "-1e400", `"Infinity"`, false},
		{"negative zero", "-0", `"0"`, true},
		{"quoted negative zero", "-0", `"-0"`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			left := "{ " + c.numeric + "(x: string): 1; }"
			right := "{ " + c.quoted + "(x: number): 2; }"
			forward, forwardOK := Parse(left + " & " + right)
			reverse, reverseOK := Parse(right + " & " + left)
			if !forwardOK || !reverseOK {
				t.Fatal("grammar did not apply to both intersections")
			}
			if c.shared {
				if forward != left+" & "+right || reverse != right+" & "+left {
					t.Errorf("shared names must preserve spelling and order, got %q and %q", forward, reverse)
				}
			} else if forward != reverse {
				t.Errorf("distinct names must sort, got %q and %q", forward, reverse)
			}
		})
	}
}

func TestSurrogateMemberNames(t *testing.T) {
	for _, c := range []struct {
		name, first, second string
		shared              bool
	}{
		{"distinct lone units", `"\u{D800}"`, `"\u{DC00}"`, false},
		{"distinct fixed-width units", `"\uD800"`, `"\uD801"`, false},
		{"lone unit and replacement character", `"\u{DC00}"`, `"�"`, false},
		{"same lone unit across escape forms", `"p\uD800x"`, `'p\u{d800}x'`, true},
		{"same low unit across escape forms", `"\u{DC00}"`, `'\uDC00'`, true},
		{"escaped backslash", `"\\uD800"`, `"\uD800"`, false},
		{"real replacement character", `"\uFFFD"`, `"�"`, true},
		{"paired units and scalar escape", `"\uD83D\uDE00"`, `"\u{1F600}"`, true},
		{"mixed pair and literal scalar", `"\u{D83D}\uDE00"`, `"😀"`, true},
		{"lone unit with NUL and escaped slash", `"\uD800\0x\/"`, `'\u{D800}\x00x/'`, true},
		{"lone unit with escaped slash", `"\/\uDC00"`, `'/\u{DC00}'`, true},
		{"hex and Unicode NUL with lone unit", `"\x00\uD800"`, `'\u0000\u{D800}'`, true},
		{"literal backslash before zero", `"\uD800\\0x"`, `'\u{D800}\0x'`, false},
		{"literal backslash before slash", `"\uD800\\/"`, `'\u{D800}\/'`, false},
		{"zero followed by a digit", `"\uD800\01"`, `'\u{D800}\x001'`, false},
		{"zero followed by a non-octal digit", `"\uD800\09"`, `'\u{D800}\x009'`, false},
		{"trailing NUL", `"\uD800\0"`, `'\u{D800}\x00'`, true},
		{"scalar escape and literal scalar with NUL", `"\u{1F600}\0x"`, `'😀\x00x'`, true},
		{"scalar escape and paired units with NUL", `"\u{1F600}\0x"`, `'\uD83D\uDE00\u0000x'`, true},
		{"literal scalar and paired units with NUL", `"😀\0x"`, `'\uD83D\uDE00\x00x'`, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			left := "{ " + c.first + "(x: string): 1; }"
			right := "{ " + c.second + "(x: number): 2; }"
			forward := left + " & " + right
			reverse := right + " & " + left
			wantForward, wantReverse := forward, reverse
			if !c.shared {
				wantForward = min(forward, reverse)
				wantReverse = wantForward
			}
			for _, order := range [][2]string{{forward, wantForward}, {reverse, wantReverse}} {
				if got, ok := Parse(order[0]); !ok || got != order[1] {
					t.Errorf("Parse(%s) = %q, %v; want %q, true", order[0], got, ok, order[1])
				}
			}
		})
	}
}
