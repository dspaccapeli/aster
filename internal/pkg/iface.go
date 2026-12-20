package pkg

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"aster-lang/internal/ast"
	"aster-lang/internal/diag"
)

// Interface is the serialized `.iface` summary of a package's `pub` declarations. Function bodies are left out, except
// those of generic structs.
type Interface struct {
	PkgPath string        `json:"pkg_path"`
	Structs []StructIface `json:"structs,omitempty"`
	Enums   []EnumIface   `json:"enums,omitempty"`
	Traits  []TraitIface  `json:"traits,omitempty"`
	Fns     []FnIface     `json:"fns,omitempty"`
	Consts  []ConstIface  `json:"consts,omitempty"`
	Impls   []ImplIface   `json:"impls,omitempty"`
	// Templates are generic structs. Each is exported as the source of the struct and of its impl blocks without method
	// bodies, which are compiled once here: importers need the fields and the method signatures.
	Templates []TemplateIface `json:"templates,omitempty"`
	// Deps are the interfaces of the packages this one imports, set by the driver. Types from them are
	// written qualified ("pkg/path.Name") in this interface.
	Deps []*Interface `json:"-"`
}

type TemplateIface struct {
	Name   string         `json:"name"`
	IsCopy bool           `json:"is_copy,omitempty"`
	Source []diag.Excerpt `json:"source"`
}

type FieldIface struct {
	Pub  bool   `json:"pub"`
	Name string `json:"name"`
	Type string `json:"type"`
}

type StructIface struct {
	Name        string       `json:"name"`
	IsCopy      bool         `json:"is_copy,omitempty"`
	HasDrop     bool         `json:"has_drop,omitempty"`
	NotSendable string       `json:"not_sendable,omitempty"`
	Fields      []FieldIface `json:"fields,omitempty"`
	Methods     []FnIface    `json:"methods,omitempty"`
}

type VariantIface struct {
	Name    string `json:"name"`
	Payload string `json:"payload,omitempty"`
}

type EnumIface struct {
	Name        string         `json:"name"`
	IsCopy      bool           `json:"is_copy,omitempty"`
	HasDrop     bool           `json:"has_drop,omitempty"`
	NotSendable string         `json:"not_sendable,omitempty"`
	Variants    []VariantIface `json:"variants,omitempty"`
	Methods     []FnIface      `json:"methods,omitempty"`
}

type TypeParamIface struct {
	Name  string   `json:"name"`
	Bound string   `json:"bound,omitempty"`
	More  []string `json:"more,omitempty"` // further bounds
}

type ParamIface struct {
	Mode   ast.ParamMode `json:"mode"`
	IsSelf bool          `json:"is_self,omitempty"`
	Name   string        `json:"name"`
	Type   string        `json:"type"`
}

type FnIface struct {
	Name       string           `json:"name"`
	TypeParams []TypeParamIface `json:"type_params,omitempty"`
	Params     []ParamIface     `json:"params,omitempty"`
	Return     string           `json:"return"`
	Unsafe     bool             `json:"unsafe,omitempty"`
	Extern     bool             `json:"extern,omitempty"`
	Borrow     bool             `json:"borrow,omitempty"` // a `borrow [i]` accessor
	View       bool             `json:"view,omitempty"`   // a `borrow name` accessor
}

type TraitIface struct {
	Name    string    `json:"name"`
	Methods []FnIface `json:"methods,omitempty"`
}

type ImplIface struct {
	Trait       string    `json:"trait"`
	Target      string    `json:"target"`
	Synthesized bool      `json:"synthesized,omitempty"`
	Methods     []FnIface `json:"methods,omitempty"`
}

func EncodeInterface(iface *Interface) ([]byte, error) {
	return json.MarshalIndent(iface, "", "  ")
}

func DecodeInterface(data []byte) (*Interface, error) {
	var iface Interface
	if err := json.Unmarshal(data, &iface); err != nil {
		return nil, err
	}
	return &iface, nil
}

func HashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
