package diag

// Code names the kind of mistake that a diagnostic is about, for programs that read `--json` output. Unlike the message, it
// does not change when the wording does. A diagnostic without a code of its own has its stage's: Syntax, Type or Ownership.
type Code string

const (
	// The stages.
	Syntax    Code = "syntax"
	Type      Code = "type"
	Ownership Code = "ownership"

	// Names.
	UndefinedName Code = "undefined-name"
	NotExported   Code = "not-exported"
	NoSuchMember  Code = "no-such-member"
	DuplicateName Code = "duplicate-name"
	AmbiguousName Code = "ambiguous-name" // only of `aster query`, which takes names that are not complete

	// Types.
	TypeMismatch       Code = "type-mismatch"
	ArgumentCount      Code = "argument-count"
	ArgumentMode       Code = "argument-mode"
	ArgumentName       Code = "argument-name"
	CannotInfer        Code = "cannot-infer"
	NotImplemented     Code = "not-implemented"
	ImplMismatch       Code = "impl-mismatch"
	Coherence          Code = "coherence"
	MissingField       Code = "missing-field"
	MissingReturn      Code = "missing-return"
	MissingCapture     Code = "missing-capture"
	OutOfRange         Code = "out-of-range"
	UnusedResult       Code = "unused-result"
	NonExhaustiveMatch Code = "non-exhaustive-match"
	Immutable          Code = "immutable"
	NeedsUnsafe        Code = "needs-unsafe"
	NotSendable        Code = "not-sendable"
	ConstAssertFailed  Code = "const-assertion-failed"

	// Ownership.
	UseAfterMove    Code = "use-after-move"
	ConditionalMove Code = "conditional-move"
	MoveOutOfBorrow Code = "move-out-of-borrow"
	Aliasing        Code = "aliasing"
	BorrowEscapes   Code = "borrow-escapes"
	NotConsumed     Code = "not-consumed"

	// Warnings.
	UnusedImport   Code = "unused-import"
	UnusedVariable Code = "unused-variable"
	Todo           Code = "todo"

	// What goes wrong around the source files. These have no position, except for an import that is not found and a capability
	// that is not allowed.
	Import               Code = "import"
	Manifest             Code = "manifest"
	CapabilityNotAllowed Code = "capability-not-allowed"
	CCompiler            Code = "c-compiler"
	Linker               Code = "linker"
	Other                Code = "other"
)
