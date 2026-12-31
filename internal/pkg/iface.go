package pkg

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"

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
	// Generics are the generic functions compiled here, private ones too, in a release build: it makes a version of each
	// per type in the packages that call them, which need to know what they call in turn (codegen/pertype.go).
	Generics []GenericIface `json:"generics,omitempty"`
	// Mentions are the other packages that this interface or the package's C header names something of, in order. A
	// package that imports this one sees these as well, and what they mention, and is rebuilt when one of them changes.
	Mentions []string `json:"mentions,omitempty"`
	// Imports are those of the Mentions that this package imports and that the source in Templates names, by the last part
	// of their path or by a trait of theirs. The others can have the same last part, and it does not name them.
	Imports []string `json:"imports,omitempty"`
	// Deps are the interfaces of the packages in Mentions, set by the driver. Types from them are
	// written qualified ("pkg/path.Name") in this interface.
	Deps []*Interface `json:"-"`
}

// Mention notes that the interface names something of package path.
func (iface *Interface) Mention(path string) {
	if path != "" && path != iface.PkgPath {
		iface.Mentions = insertSorted(iface.Mentions, path)
	}
}

// MentionImport notes that the source in Templates names something of package path, which this package imports.
func (iface *Interface) MentionImport(path string) {
	if path != "" && path != iface.PkgPath {
		iface.Mention(path)
		iface.Imports = insertSorted(iface.Imports, path)
	}
}

// insertSorted adds s to the sorted list, unless it is there.
func insertSorted(list []string, s string) []string {
	if i, found := slices.BinarySearch(list, s); !found {
		return slices.Insert(list, i, s)
	}
	return list
}

// GenericIface is a generic function that packages can make a version of per type. Sym is its C symbol.
type GenericIface struct {
	Sym    string           `json:"sym"`
	Params []TypeParamIface `json:"params"`
	Uses   []GenericUse     `json:"uses,omitempty"`
}

// GenericUse is a call of a generic function by another, whose type parameters Args can mention.
type GenericUse struct {
	Sym  string   `json:"sym"`
	Args []string `json:"args"`
}

type TemplateIface struct {
	Name   string         `json:"name"`
	IsCopy bool           `json:"is_copy,omitempty"`
	Linear bool           `json:"linear,omitempty"`
	Source []diag.Excerpt `json:"source"`
	// Inferred are the structural traits it has without an impl block in Source, and Lacks says why it does not have
	// the others, by trait. Importers take both as they are.
	Inferred []InferredIface   `json:"inferred,omitempty"`
	Lacks    map[string]string `json:"lacks,omitempty"`
	// Defaults are the default values of its pub fields. Source leaves the expressions out: they may use what is private.
	Defaults []ConstIface `json:"defaults,omitempty"`
}

// InferredIface is an inferred impl of a generic type: for the instances whose type arguments all have Bounds.
type InferredIface struct {
	Trait  string   `json:"trait"`
	Bounds []string `json:"bounds"`
}

type FieldIface struct {
	Pub  bool   `json:"pub"`
	Name string `json:"name"`
	Type string `json:"type"`
	// Default is the value of a pub field that a struct literal can leave out. Like a constant's, it is used directly, so
	// importers are rebuilt when it changes. A private field's is left out: only its own package can use it.
	Default *ConstIface `json:"default,omitempty"`
}

type StructIface struct {
	Name        string            `json:"name"`
	IsCopy      bool              `json:"is_copy,omitempty"`
	HasDrop     bool              `json:"has_drop,omitempty"`    // it has a Drop of its own
	DropsParts  bool              `json:"drops_parts,omitempty"` // something it holds needs to be dropped
	NotSendable string            `json:"not_sendable,omitempty"`
	Linear      bool              `json:"linear,omitempty"`
	Lacks       map[string]string `json:"lacks,omitempty"` // the structural traits it does not have, and why
	Fields      []FieldIface      `json:"fields,omitempty"`
	Methods     []FnIface         `json:"methods,omitempty"`

	ConstEligible     bool `json:"const_eligible,omitempty"`
	ConstStructuralEq bool `json:"const_structural_eq,omitempty"`
}

type VariantIface struct {
	Name    string `json:"name"`
	Payload string `json:"payload,omitempty"`
}

type EnumIface struct {
	Name        string            `json:"name"`
	IsCopy      bool              `json:"is_copy,omitempty"`
	HasDrop     bool              `json:"has_drop,omitempty"`    // it has a Drop of its own
	DropsParts  bool              `json:"drops_parts,omitempty"` // a payload needs to be dropped
	NotSendable string            `json:"not_sendable,omitempty"`
	Linear      bool              `json:"linear,omitempty"`
	Lacks       map[string]string `json:"lacks,omitempty"` // the structural traits it does not have, and why
	Variants    []VariantIface    `json:"variants,omitempty"`
	Methods     []FnIface         `json:"methods,omitempty"`

	ConstEligible     bool `json:"const_eligible,omitempty"`
	ConstStructuralEq bool `json:"const_structural_eq,omitempty"`
}

type TypeParamIface struct {
	Name   string   `json:"name"`
	Linear bool     `json:"linear,omitempty"`
	Bound  string   `json:"bound,omitempty"`
	More   []string `json:"more,omitempty"` // further bounds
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
	Panics     bool             `json:"panics,omitempty"` // calls `panic` itself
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
	Synthesized bool      `json:"synthesized,omitempty"` // inferred, not written in the package
	Methods     []FnIface `json:"methods,omitempty"`     // left out if it is inferred: they are the trait's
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
