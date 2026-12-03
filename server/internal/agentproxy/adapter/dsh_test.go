package adapter

import "testing"

func TestForDSH(t *testing.T) {
	a := For(TypeDSH)
	if _, ok := a.(DshAdapter); !ok {
		t.Fatalf("For(TypeDSH) = %T", a)
	}
	if a.Type() != TypeDSH {
		t.Fatalf("Type() = %q", a.Type())
	}
}
