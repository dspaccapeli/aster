package lexer

import "aster-lang/internal/diag"

type Kind int

const (
	EOF Kind = iota
	Illegal
	Semi // explicit ';' or newline-inserted statement terminator

	// Literals & identifiers
	Ident
	IntLit
	StrLit

	// Keywords
	KwFn
	KwExtern
	KwLet
	KwVar
	KwReturn
	KwIf
	KwElse
	KwWhile
	KwTrue
	KwFalse
	KwVoid

	// Operators
	Plus      // +
	Minus     // -
	Star      // *
	Slash     // /
	Percent   // %
	Assign    // =
	PlusEq    // +=
	MinusEq   // -=
	StarEq    // *=
	SlashEq   // /=
	Eq        // ==
	NotEq     // !=
	Lt        // <
	LtEq      // <=
	Gt        // >
	GtEq      // >=
	AndAnd    // &&
	OrOr      // ||
	Bang      // !
	Arrow     // ->

	// Delimiters
	LParen // (
	RParen // )
	LBrace // {
	RBrace // }
	Comma  // ,
	Colon  // :
)

var keywords = map[string]Kind{
	"fn":     KwFn,
	"extern": KwExtern,
	"let":    KwLet,
	"var":    KwVar,
	"return": KwReturn,
	"if":     KwIf,
	"else":   KwElse,
	"while":  KwWhile,
	"true":   KwTrue,
	"false":  KwFalse,
	"void":   KwVoid,
}

func LookupKeyword(ident string) Kind {
	if k, ok := keywords[ident]; ok {
		return k
	}
	return Ident
}

// CanEndStmt reports whether a newline after this token inserts a synthetic Semi.
func (k Kind) CanEndStmt() bool {
	switch k {
	case Ident, IntLit, StrLit, KwTrue, KwFalse, KwVoid, KwReturn, RParen, RBrace:
		return true
	default:
		return false
	}
}

func (k Kind) String() string {
	switch k {
	case EOF:
		return "EOF"
	case Illegal:
		return "ILLEGAL"
	case Semi:
		return ";"
	case Ident:
		return "identifier"
	case IntLit:
		return "integer"
	case StrLit:
		return "string"
	case KwFn:
		return "fn"
	case KwExtern:
		return "extern"
	case KwLet:
		return "let"
	case KwVar:
		return "var"
	case KwReturn:
		return "return"
	case KwIf:
		return "if"
	case KwElse:
		return "else"
	case KwWhile:
		return "while"
	case KwTrue:
		return "true"
	case KwFalse:
		return "false"
	case KwVoid:
		return "void"
	case Plus:
		return "+"
	case Minus:
		return "-"
	case Star:
		return "*"
	case Slash:
		return "/"
	case Percent:
		return "%"
	case Assign:
		return "="
	case PlusEq:
		return "+="
	case MinusEq:
		return "-="
	case StarEq:
		return "*="
	case SlashEq:
		return "/="
	case Eq:
		return "=="
	case NotEq:
		return "!="
	case Lt:
		return "<"
	case LtEq:
		return "<="
	case Gt:
		return ">"
	case GtEq:
		return ">="
	case AndAnd:
		return "&&"
	case OrOr:
		return "||"
	case Bang:
		return "!"
	case Arrow:
		return "->"
	case LParen:
		return "("
	case RParen:
		return ")"
	case LBrace:
		return "{"
	case RBrace:
		return "}"
	case Comma:
		return ","
	case Colon:
		return ":"
	default:
		return "?"
	}
}

type Token struct {
	Kind Kind
	Text string
	Span diag.Span
}
