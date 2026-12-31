package lexer

import "aster-lang/internal/diag"

type Kind int

const (
	EOF Kind = iota
	Illegal
	Semi // explicit ';' or newline-inserted statement terminator

	// Literals & identifiers
	Ident
	IntLit   // decimal digits
	FloatLit // decimal digits with a fraction or exponent
	StrLit
	Lifetime // 'a, of Rust: only there so that the parser can say that Aster has none
	Hash     // the # of a Rust attribute, #[...] or #![...], likewise
	IncDec   // ++ or -- after an operand, likewise

	// Keywords
	KwPub
	KwImport
	KwStruct
	KwEnum
	KwTrait
	KwImpl
	KwFn
	KwExtern
	KwUnsafe
	KwBorrow
	KwLet
	KwVar
	KwInout
	KwSink
	KwSelf
	KwSelfType
	KwReturn
	KwIf
	KwElse
	KwWhile
	KwFor
	KwIn
	KwMatch
	KwBreak
	KwContinue
	KwAs
	KwTrue
	KwFalse
	KwConst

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
	Pipe      // | (also delimits closure parameters)
	Amp       // &
	Caret     // ^
	Shl       // <<
	Shr       // >> (the lexer emits two Gt, which may close nested type arguments; the parser joins them)
	PercentEq // %=
	AmpEq     // &=
	PipeEq    // |=
	CaretEq   // ^=
	ShlEq     // <<=
	ShrEq     // >>= (joined by the parser)
	Bang      // !
	Arrow     // ->
	FatArrow  // =>
	Dot       // .
	DotDot    // ..
	Question  // ?

	// Delimiters
	LParen   // (
	RParen   // )
	LBrace   // {
	RBrace   // }
	LBracket // [
	RBracket // ]
	Comma    // ,
	Colon    // :
	At       // @
)

var keywords = map[string]Kind{
	"pub":      KwPub,
	"import":   KwImport,
	"struct":   KwStruct,
	"enum":     KwEnum,
	"trait":    KwTrait,
	"impl":     KwImpl,
	"fn":       KwFn,
	"extern":   KwExtern,
	"unsafe":   KwUnsafe,
	"borrow":   KwBorrow,
	"let":      KwLet,
	"var":      KwVar,
	"inout":    KwInout,
	"sink":     KwSink,
	"self":     KwSelf,
	"Self":     KwSelfType,
	"return":   KwReturn,
	"if":       KwIf,
	"else":     KwElse,
	"while":    KwWhile,
	"for":      KwFor,
	"in":       KwIn,
	"match":    KwMatch,
	"break":    KwBreak,
	"continue": KwContinue,
	"as":       KwAs,
	"true":     KwTrue,
	"false":    KwFalse,
	"const":    KwConst,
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
	case Ident, IntLit, FloatLit, StrLit, KwTrue, KwFalse, KwSelf, KwSelfType,
		KwReturn, KwBreak, KwContinue,
		RParen, RBrace, RBracket, Question, IncDec:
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
	case FloatLit:
		return "float"
	case StrLit:
		return "string"
	case Lifetime:
		return "lifetime"
	case Hash:
		return "#"
	case IncDec:
		return "++ or --"
	case KwPub:
		return "pub"
	case KwImport:
		return "import"
	case KwStruct:
		return "struct"
	case KwEnum:
		return "enum"
	case KwTrait:
		return "trait"
	case KwImpl:
		return "impl"
	case KwFn:
		return "fn"
	case KwExtern:
		return "extern"
	case KwUnsafe:
		return "unsafe"
	case KwBorrow:
		return "borrow"
	case KwLet:
		return "let"
	case KwVar:
		return "var"
	case KwInout:
		return "inout"
	case KwSink:
		return "sink"
	case KwSelf:
		return "self"
	case KwSelfType:
		return "Self"
	case KwReturn:
		return "return"
	case KwIf:
		return "if"
	case KwElse:
		return "else"
	case KwWhile:
		return "while"
	case KwFor:
		return "for"
	case KwIn:
		return "in"
	case KwMatch:
		return "match"
	case KwBreak:
		return "break"
	case KwContinue:
		return "continue"
	case KwAs:
		return "as"
	case KwTrue:
		return "true"
	case KwFalse:
		return "false"
	case KwConst:
		return "const"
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
	case Pipe:
		return "|"
	case Amp:
		return "&"
	case Caret:
		return "^"
	case Shl:
		return "<<"
	case Shr:
		return ">>"
	case PercentEq:
		return "%="
	case AmpEq:
		return "&="
	case PipeEq:
		return "|="
	case CaretEq:
		return "^="
	case ShlEq:
		return "<<="
	case ShrEq:
		return ">>="
	case Bang:
		return "!"
	case Arrow:
		return "->"
	case FatArrow:
		return "=>"
	case Dot:
		return "."
	case DotDot:
		return ".."
	case Question:
		return "?"
	case LParen:
		return "("
	case RParen:
		return ")"
	case LBrace:
		return "{"
	case RBrace:
		return "}"
	case LBracket:
		return "["
	case RBracket:
		return "]"
	case Comma:
		return ","
	case Colon:
		return ":"
	case At:
		return "@"
	default:
		return "?"
	}
}

type Token struct {
	Kind Kind
	Text string
	Span diag.Span
}
