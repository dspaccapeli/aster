package types

import "testing"

func TestReaches(t *testing.T) {
	callable := &Type{Kind: KindFnOwned}
	field := &Type{Kind: KindStruct, Name: "Field", Fields: []FieldInfo{{Name: "f", Type: callable}}}
	list := &Type{Kind: KindStruct, Name: "List", InstArgs: []*Type{field}}
	node := &Type{Kind: KindStruct, Name: "Node"}
	node.Fields = []FieldInfo{{Name: "next", Type: &Type{Kind: KindPtr, Elem: node}}}
	isCallable := func(x *Type) bool { return x.Kind == KindFnOwned }
	for _, tc := range []struct {
		name string
		typ  *Type
		want bool
	}{
		{"itself", callable, true},
		{"field", field, true},
		{"type argument", list, true},
		{"array", &Type{Kind: KindArray, Elem: list}, true},
		{"pointer", &Type{Kind: KindPtr, Elem: field}, true},
		{"payload", &Type{Kind: KindEnum, Variants: []VariantInfo{{Name: "None"}, {Name: "Some", Payload: field}}}, true},
		{"recursive", node, false},
		{"no type", nil, false},
	} {
		if got := tc.typ.Reaches(isCallable); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}
