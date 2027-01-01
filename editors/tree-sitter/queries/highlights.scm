; Comments
(line_comment) @comment
(block_comment) @comment

; Literals
(string_literal) @string
(character_literal) @character
(escape_sequence) @string.escape
(integer_literal) @number
(float_literal) @number.float
(boolean_literal) @boolean

; Attributes
(attribute
  "@" @attribute
  name: (identifier) @attribute)

; Keywords
"import" @keyword.import

"as" @keyword.operator

[
  "extern"
  "unsafe"
  "struct"
  "enum"
  "trait"
  "impl"
  "const"
  "let"
  "var"
  "borrow"
] @keyword

(const_assertion
  "assert" @keyword)

"fn" @keyword.function

[
  "if"
  "else"
  "match"
] @keyword.conditional

[
  "while"
  "for"
  "in"
  (break_statement)
  (continue_statement)
] @keyword.repeat

"return" @keyword.return

(param_mode) @keyword.modifier
"sink" @keyword.modifier
(visibility_modifier) @keyword.modifier

; Built-in & User Types
((named_type
  !package
  name: (identifier) @type.builtin)
  (#any-of? @type.builtin
    "unit" "bool" "str" "f32" "f64"
    "i8" "i16" "i32" "i64" "isize"
    "u8" "u16" "u32" "u64" "usize"))
(self_type) @type.builtin
(self) @variable.builtin

(struct_declaration
  name: (identifier) @type.definition)
(enum_declaration
  name: (identifier) @type.definition)
(trait_declaration
  name: (identifier) @type.definition)
(type_parameter
  name: (identifier) @type.parameter)
(named_type
  name: (identifier) @type)
(struct_literal
  name: (identifier) @type)

; Enum variants
(enum_variant
  name: (identifier) @constant)
(variant_pattern
  package: (identifier) @module)
(variant_pattern
  enum: (identifier) @type)
(variant_pattern
  variant: (identifier) @constant)

; Constants
(const_declaration
  name: (identifier) @constant)
(const_statement
  name: (identifier) @constant)

; Functions & Methods
(function_declaration
  name: (identifier) @function)
(extern_function_declaration
  name: (identifier) @function)
(trait_method_signature
  name: (identifier) @function.method)
(borrow_method_declaration
  name: (identifier) @function.method)

(call_expression
  function: (identifier) @function.call)
(call_expression
  function: (field_expression
    field: (identifier) @function.method.call))

; Parameters & Fields
(parameter
  name: (identifier) @variable.parameter)
(argument
  name: (identifier) @variable.parameter)
(closure_parameter
  name: (identifier) @variable.parameter)
(field_declaration
  name: (identifier) @property)
(field_initializer
  name: (identifier) @property)
(field_expression
  field: (identifier) @property)

; Variables
(let_statement
  name: (identifier) @variable)
(var_statement
  name: (identifier) @variable)
(for_statement
  variable: (identifier) @variable)
(variant_pattern
  binding: (identifier) @variable)

(struct_pattern
  package: (identifier) @module)
(struct_pattern
  name: (identifier) @type)
(field_pattern
  field: (identifier) @property)
(field_pattern
  binding: (identifier) @variable)
(array_pattern
  binding: (identifier) @variable)

; Operators
[
  "+"
  "-"
  "*"
  "/"
  "%"
  "="
  "+="
  "-="
  "*="
  "/="
  "%="
  "&="
  "|="
  "^="
  "<<="
  ">>="
  "=="
  "!="
  "<"
  "<="
  ">"
  ">="
  "&&"
  "||"
  "|"
  "&"
  "^"
  "<<"
  ">>"
  "!"
  "->"
  "=>"
  ".."
  "?"
] @operator

; Punctuation
[
  "("
  ")"
  "{"
  "}"
  "["
  "]"
] @punctuation.bracket

[
  ","
  "."
  ":"
  ";"
] @punctuation.delimiter
