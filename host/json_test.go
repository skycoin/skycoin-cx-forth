package host

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/skycoin/skycoin-cx-forth/forth"
)

const updates = `{"ok":true,"result":[{"update_id":7,"message":{"chat":{"id":-42},"text":"hi \"you\" é😀"}},
 {"update_id":8 , "message" : { "chat":{"id":5}, "text":"two"} }]}`

// wordCall pushes the strings, runs one host word and pops the string it
// leaves, as a program in the VM would.
func wordCall(word string, args ...string) (string, error) {
	vm := forth.New(nil)
	Install(vm, &Env{})
	for _, a := range args {
		vm.PushString(a)
	}
	if err := vm.Interpret(word); err != nil {
		return "", err
	}
	return vm.PopString(), nil
}

func wordInt(word string, args ...string) int64 {
	vm := forth.New(nil)
	Install(vm, &Env{})
	for _, a := range args {
		vm.PushString(a)
	}
	if err := vm.Interpret(word); err != nil {
		return -1
	}
	return vm.PopInt()
}

func TestFunctionalJSONGet(t *testing.T) {
	cases := []struct{ path, want string }{
		{"", strings.TrimSpace(updates)},
		{"ok", "true"},
		{"result.0.update_id", "7"},
		{"result.1.message.text", `"two"`},
		{"result.0.message.chat.id", "-42"},
		{"result.2", ""},
		{"result.x", ""},
		{"nope", ""},
		{"ok.deeper", ""},
	}
	for _, c := range cases {
		if got, err := wordCall("json.get", updates, c.path); err != nil || got != c.want {
			t.Errorf("json.get %q = %q %v, want %q", c.path, got, err, c.want)
		}
	}
	if s, err := wordCall("json.str", updates, "result.0.message.text"); err != nil || s != "hi \"you\" é😀" {
		t.Errorf("json.str = %q %v", s, err)
	}
	if n := wordInt("json.len", updates, "result"); n != 2 {
		t.Errorf("json.len result = %d", n)
	}
	if n := wordInt("json.len", updates, "result.1.message"); n != 2 {
		t.Errorf("json.len object = %d", n)
	}
	if n := wordInt("json.int", updates, "result.0.message.chat.id"); n != -42 {
		t.Errorf("json.int = %d", n)
	}
	deep := strings.Repeat("[", 100) + strings.Repeat("]", 100)
	for _, bad := range []string{"", "{", `{"a":}`, `{"a" 1}`, `[1,]`, `"x`, "\"a\x01\"", "tru", deep, "1.", "1e", "[1.]", "[1e+]", "[-]", "[nul]"} {
		if got, _ := wordCall("json.get", bad, ""); got != "" {
			t.Errorf("json.get accepted malformed %q", bad)
		}
		if n := wordInt("json.len", bad, ""); n != 0 {
			t.Errorf("json.len accepted malformed %q", bad)
		}
	}
}

func TestFunctionalJSONSet(t *testing.T) {
	steps := []struct{ doc, path, raw, want string }{
		{"{}", "chat_id", "42", `{"chat_id":42}`},
		{`{"chat_id":42}`, "text", `"hi"`, `{"chat_id":42,"text":"hi"}`},
		{`{"a": {"b": 1}}`, "a.b", "[2]", `{"a": {"b": [2]}}`},
		{`{"a":1}`, "x.y.0", "true", `{"a":1,"x":{"y":[true]}}`},
		{"", "0", `{"r":1}`, `[{"r":1}]`},
		{"[1, 2]", "2", "3", "[1, 2,3]"},
		{"[1]", "0", "9", "[9]"},
		{"null", "k", "1", `{"k":1}`},
		{`{"a":1}`, "", "[]", "[]"},
	}
	for _, s := range steps {
		got, err := wordCall("json.set", s.doc, s.path, s.raw)
		if err != nil || got != s.want {
			t.Errorf("json.set(%q, %q, %q) = %q, %v; want %q", s.doc, s.path, s.raw, got, err, s.want)
		}
	}
	for _, s := range []struct{ doc, path, raw string }{
		{"[1]", "5", "1"}, {`{"a":1}`, "a.b", "1"}, {"{}", "a", "nope"}, {"{", "a", "1"}, {"{}", "a", "1 2"}, {`{"a":1} x`, "a", "2"},
	} {
		if got, err := wordCall("json.set", s.doc, s.path, s.raw); err == nil {
			t.Errorf("json.set(%q, %q, %q) = %q, want an error", s.doc, s.path, s.raw, got)
		}
	}
	msgs, _ := wordCall("json.push", "[]", "", `{"role":"user"}`)
	msgs, _ = wordCall("json.push", msgs, "", `{"role":"assistant"}`)
	if msgs != `[{"role":"user"},{"role":"assistant"}]` {
		t.Errorf("json.push = %q", msgs)
	}
	if got, _ := wordCall("json.push", `{}`, "m", "1"); got != `{"m":[1]}` {
		t.Errorf("json.push into missing = %q", got)
	}
}

func TestFunctionalJSONQuote(t *testing.T) {
	for _, s := range []string{"", "plain", "a\"b\\c\nd\te\x01f", "é😀", "\x7f"} {
		quoted, err := wordCall("json.quote", s)
		if err != nil {
			t.Fatal(err)
		}
		var back string
		if err := json.Unmarshal([]byte(quoted), &back); err != nil || back != s {
			t.Errorf("json.quote(%q) = %s, decodes to %q %v", s, quoted, back, err)
		}
		if got, err := wordCall("json.str", "["+quoted+"]", "0"); err != nil || got != s {
			t.Errorf("json.str of quoted %q = %q %v", s, got, err)
		}
	}
}

// Every value of a document, found by path through json.get, agrees with
// encoding/json, and json.set followed by json.get reads the value back.
func TestFunctionalJSONAgreesWithEncodingJSON(t *testing.T) {
	docs := []string{
		updates,
		`{"a":[1,2,{"b":null}],"c":{"d":[[],{}],"e":"xé\n\"q\""},"f":-1.5e3}`,
		`[true,false,null,0,-0,12345678901234567890,"",[[[]]]]`,
		` { "k" : [ 1 , 2 ] , "s" : "a\\b" } `,
		"{\t\"t\"\r:\n[\t1\r,\n2 ]\t}",
		`["\b\f\u00e9\ud83d\ude00\/\u0041\\",-0.5e-2,1E+2,0.25]`,
	}
	var walk func(t *testing.T, doc, path string, v any)
	walk = func(t *testing.T, doc, path string, v any) {
		got, err := wordCall("json.get", doc, path)
		if err != nil {
			t.Fatal(err)
		}
		var g any
		if json.Unmarshal([]byte(got), &g) != nil || !reflect.DeepEqual(g, v) {
			t.Errorf("json.get(%q) = %q, encoding/json says %v", path, got, v)
		}
		join := func(seg string) string {
			if path == "" {
				return seg
			}
			return path + "." + seg
		}
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				walk(t, doc, join(k), e)
			}
			if n := wordInt("json.len", doc, path); n != int64(len(x)) {
				t.Errorf("json.len(%q) = %d, want %d", path, n, len(x))
			}
		case []any:
			for i, e := range x {
				walk(t, doc, join(strconv.Itoa(i)), e)
			}
			if n := wordInt("json.len", doc, path); n != int64(len(x)) {
				t.Errorf("json.len(%q) = %d, want %d", path, n, len(x))
			}
		}
	}
	for _, doc := range docs {
		var v any
		if err := json.Unmarshal([]byte(doc), &v); err != nil {
			t.Fatalf("%q: %v", doc, err)
		}
		walk(t, doc, "", v)
	}
	for _, doc := range docs[:2] {
		for _, path := range []string{"a.1", "c.d.0", "0", "new", "result.1.message.text"} {
			out, err := wordCall("json.set", doc, path, `{"n":[1,"x"]}`)
			if err != nil {
				continue
			}
			if !json.Valid([]byte(out)) {
				t.Fatalf("json.set(%q, %q) = %q, not valid", doc, path, out)
			}
			if got, _ := wordCall("json.get", out, path); got != `{"n":[1,"x"]}` {
				t.Errorf("json.set(%q, %q) = %q reads back %q", doc, path, out, got)
			}
		}
	}
}

func TestFunctionalHostWords(t *testing.T) {
	var out strings.Builder
	vm := forth.New(&out)
	pins := MemPins{}
	Install(vm, &Env{Pins: pins, Now: func() int64 { return 1234 }, Sleep: func(int64) {}})
	src := `S\" {\"a\":[1,{\"b\":\"x\\ny\"}]}" DUP S" a.1.b" json.str TYPE
DUP S" a" json.len . DUP S" a.0" json.int . S" a.2" S" 7" json.set TYPE
S" k" S" v" kv.set S" k" kv.get TYPE S" zz" kv.get TYPE
3 1 gpio.set 3 gpio.get . time.now . S\" q\"" json.quote TYPE`
	if err := vm.Interpret(src); err != nil {
		t.Fatal(err)
	}
	want := "x\ny2 1 {\"a\":[1,{\"b\":\"x\\ny\"},7]}v1 1234 \"q\\\"\""
	if out.String() != want {
		t.Fatalf("got %q\nwant %q", out.String(), want)
	}
	if err := vm.Interpret(`S" GET" S" x" S" " net.request`); err == nil {
		t.Fatal("net.request without a Net worked")
	}
	if err := vm.Interpret(`S" [1]" S" 9" S" 1" json.set`); err == nil {
		t.Fatal("bad json.set worked")
	}
}

// json.str decodes every escape of RFC 8259 section 7, including a
// surrogate pair for a character outside the basic plane.
func TestFunctionalJSONStringEscapes(t *testing.T) {
	doc := `["\b\f\n\r\t\"\\\/\u0041\u00e9\ud83d\ude00"]`
	if got, err := wordCall("json.str", doc, "0"); err != nil || got != "\b\f\n\r\t\"\\/Aé😀" {
		t.Errorf("json.str = %q %v", got, err)
	}
}
