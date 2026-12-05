package forth

import (
	"slices"
	"strings"
	"testing"
)

const structABD = "StructDefineStart AtomicTypeInt32 StructDefineFieldAdd AtomicTypeInt32 StructDefineFieldAdd " +
	"AtomicTypeInt32 StructDefineFieldAdd StructDefineEnd CONSTANT abd "

func TestFunctionalStructDefine(t *testing.T) {
	var b strings.Builder
	vm := New(&b)
	if err := vm.Interpret(structABD + "abd . StructTypeCount . StructTypeIDStructOrdinal ."); err != nil {
		t.Fatal(err)
	}
	if b.String() != "3 4 2 " {
		t.Fatalf("got %q", b.String())
	}
	want := []AtomicType{AtomicTypeInt32, AtomicTypeInt32, AtomicTypeInt32}
	if got := vm.StructTypeOrdinalTypes(3); !slices.Equal(got, want) {
		t.Fatalf("abd ordinals %v", got)
	}
}

// The built-in structs describe the struct model, including themselves.
// Each descriptor is walked with the cursor words, reading only struct cells.
func TestFunctionalStructSelfDescribing(t *testing.T) {
	walk := ": WALK StructTypeDescriptorRef DUP StructRefTypeID . StructCursorOpen StructCursorFieldGet DUP . " +
		"StructCursorNext DROP StructCursorFieldGet SWAP 0 DO DUP StructRefTypeID . StructCursorOpen StructCursorFieldGet " +
		"AtomicTypeNameOf TYPE SPACE StructCursorNext DROP StructCursorFieldGet LOOP DROP ; "
	cases := []struct{ src, want string }{
		{"0 WALK", "1 2 2 Int64 2 Int64 "},
		{"1 WALK", "1 2 2 Int64 2 StructRef "},
		{"2 WALK", "1 2 2 Int64 2 StructRef "},
		{structABD + "abd WALK", "1 3 2 Int32 2 Int32 2 Int32 "},
	}
	for _, c := range cases {
		if got := run(t, walk+c.src); got != c.want {
			t.Errorf("%s: got %q want %q", c.src, got, c.want)
		}
	}
}

func TestFunctionalStructInstanceNew(t *testing.T) {
	src := "StructDefineStart AtomicTypeString StructDefineFieldAdd AtomicTypeStructRef StructDefineFieldAdd " +
		"AtomicTypeFloat32 StructDefineFieldAdd StructDefineEnd StructInstanceNew DUP . StructRefTypeID ."
	if got := run(t, src); got != "StructRef(3,27) 3 " {
		t.Fatalf("got %q", got)
	}
}

func TestFunctionalStructMarkRestore(t *testing.T) {
	var b strings.Builder
	vm := New(&b)
	const state = "StructTypeCount . StructSpaceTop . "
	if err := vm.Interpret(state); err != nil {
		t.Fatal(err)
	}
	before := b.String()
	m := vm.Mark()
	if err := vm.Interpret(structABD + "abd StructInstanceNew DROP"); err != nil {
		t.Fatal(err)
	}
	vm.Restore(m)
	b.Reset()
	if err := vm.Interpret(state); err != nil {
		t.Fatal(err)
	}
	if b.String() != before || !strings.HasPrefix(before, "3 ") {
		t.Fatalf("before %q after %q", before, b.String())
	}
}

func TestFunctionalStructErrors(t *testing.T) {
	cases := []struct{ src, want string }{
		{"StructDefineStart StructDefineStart", "already being defined"},
		{"AtomicTypeInt8 StructDefineFieldAdd", "without StructDefineStart"},
		{"StructDefineEnd", "without StructDefineStart"},
		{"StructDefineStart StructDefineEnd", "struct with no fields"},
		{"StructDefineStart 99 StructDefineFieldAdd", "bad atomic type"},
		{"7 StructInstanceNew", "bad struct type id 7"},
		{"1 StructRefTypeID", "StructRefTypeID wants StructRef, got Int64"},
		{": T 200 0 DO 2 StructInstanceNew DROP LOOP ; T", "struct space full"},
	}
	for _, c := range cases {
		_, err := Run(c.src)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v want %q", c.src, err, c.want)
		}
	}
	// A failed definition does not leave the next one open.
	vm := New(nil)
	_ = vm.Interpret("StructDefineStart 99 StructDefineFieldAdd")
	if err := vm.Interpret(structABD); err != nil {
		t.Fatal(err)
	}
}
