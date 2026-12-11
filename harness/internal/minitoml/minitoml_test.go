package minitoml

import "testing"

func TestParse(t *testing.T) {
	kv, err := Parse("t", "a = \"x # y\" # c\nb = 1_024\nc = [\"p\", \"q\"]\n\n# only a comment\n")
	if err != nil {
		t.Fatal(err)
	}
	if kv["a"].Str != "x # y" || kv["b"].Int != 1024 || kv["b"].Kind != Int || len(kv["c"].Arr) != 2 || kv["b"].Line != 2 {
		t.Errorf("%+v", kv)
	}
	for _, bad := range []string{"a", "a = b", "a = 1\na = 2", "a = [1]", "a = _1", "a = 1.5", "[table]", `a = "x`} {
		if _, err := Parse("t", bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
