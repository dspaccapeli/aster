/**
 * @file Tree-sitter grammar for the Aster programming language
 * @license MIT OR Apache-2.0
 */

/// <reference types="tree-sitter-cli/dsl" />
// @ts-check

// From the loosest to the tightest, as in binaryPrec of internal/parser/parser_expr.go: the bitwise operators bind like
// the arithmetic ones.
const PREC = {
  CLOSURE: 1,
  RANGE: 2,
  OR: 3,
  AND: 4,
  EQUALITY: 5,
  COMPARE: 6,
  ADD: 7, // + - | ^
  MUL: 8, // * / % << >> &
  CAST: 9,
  UNARY: 10,
  POSTFIX: 11,
};

function commaSep(rule) {
  return optional(commaSep1(rule));
}

function commaSep1(rule) {
  return seq(rule, repeat(seq(',', rule)), optional(','));
}

// The members of a type or of a struct literal. A new line, a `;` or nothing at all separates them as well as a `,`.
function members(rule) {
  return seq(repeat(';'), repeat(seq(rule, optional(','), repeat(';'))));
}

// A new line ends a statement. Where that is possible, the new line is a token; anywhere else, as after an operator or in
// parentheses, it is white space.
function terminator($) {
  return choice($._newline, ';');
}

module.exports = grammar({
  name: 'aster',

  extras: $ => [
    /\s/,
    $.line_comment,
    $.block_comment,
  ],

  // What src/scanner.c finds, in its order.
  externals: $ => [
    $._newline,
    $.block_comment, // they nest
    $._shift_right, // `>>`, as opposed to the end of nested type arguments
    $._string_text, // or a `/*` in a text would start a comment
  ],

  word: $ => $.identifier,

  conflicts: $ => [
    [$.capture_list, $.slice_literal],
    [$._expression, $.capture_item],
    [$._expression, $._qualified_name, $.struct_literal],
    [$._expression, $.struct_literal],
    [$._expression, $.field_expression, $.struct_literal],
    [$._qualified_name, $.struct_literal],
  ],

  rules: {
    source_file: $ => repeat($._item),

    _item: $ => choice(
      $.import_declaration,
      $.function_declaration,
      $.extern_function_declaration,
      $.struct_declaration,
      $.enum_declaration,
      $.trait_declaration,
      $.impl_declaration,
      $.const_declaration,
      $.const_assertion,
      ';',
    ),

    // --- Imports & Attributes ---

    import_declaration: $ => seq(
      'import',
      field('path', $.string_literal),
    ),

    attribute: $ => seq(
      '@',
      field('name', $.identifier),
      optional(seq('(', choice($.string_literal, commaSep($.identifier)), ')')),
    ),

    visibility_modifier: _ => 'pub',

    // --- Top-level Declarations ---

    const_declaration: $ => seq(
      optional($.visibility_modifier),
      'const',
      field('name', $._const_name),
      optional(seq(':', field('type', $._type))),
      '=',
      field('value', $._expression),
    ),

    // After `const`, `assert` starts an assertion only before a `(`. Otherwise it is the name of a constant.
    _const_name: $ => choice($.identifier, alias('assert', $.identifier)),

    const_assertion: $ => seq(
      'const',
      'assert',
      '(',
      field('condition', $._expression),
      optional(seq(',', field('message', $._expression))),
      optional(','),
      ')',
    ),

    extern_function_declaration: $ => seq(
      repeat($.attribute),
      optional($.visibility_modifier),
      'extern',
      field('abi', $.string_literal),
      'fn',
      field('name', $.identifier),
      field('parameters', $.parameter_list),
      optional(seq('->', field('return_type', $._type))),
    ),

    function_declaration: $ => seq(
      repeat($.attribute),
      optional($.visibility_modifier),
      optional('unsafe'),
      'fn',
      field('name', $.identifier),
      optional(field('type_parameters', $.type_parameter_list)),
      field('parameters', $.parameter_list),
      optional(seq('->', field('return_type', $._type))),
      field('body', $.block),
    ),

    borrow_method_declaration: $ => seq(
      optional($.visibility_modifier),
      optional('unsafe'),
      'borrow',
      choice(
        seq('[', field('index', $.parameter), ']'),
        field('name', $.identifier),
      ),
      field('parameters', $.parameter_list),
      optional(seq('->', field('return_type', $._type))),
      field('body', $.block),
    ),

    struct_declaration: $ => seq(
      repeat($.attribute),
      optional($.visibility_modifier),
      'struct',
      field('name', $.identifier),
      optional(field('type_parameters', $.type_parameter_list)),
      field('body', $.field_declaration_list),
    ),

    field_declaration_list: $ => seq(
      '{',
      members($.field_declaration),
      '}',
    ),

    field_declaration: $ => seq(
      optional($.visibility_modifier),
      field('name', $.identifier),
      ':',
      field('type', $._type),
      optional(seq('=', field('default', $._expression))),
    ),

    enum_declaration: $ => seq(
      repeat($.attribute),
      optional($.visibility_modifier),
      'enum',
      field('name', $.identifier),
      optional(field('type_parameters', $.type_parameter_list)),
      field('body', $.enum_variant_list),
    ),

    enum_variant_list: $ => seq(
      '{',
      members($.enum_variant),
      '}',
    ),

    enum_variant: $ => seq(
      field('name', $.identifier),
      optional(seq('(', field('payload', $._type), ')')),
    ),

    trait_declaration: $ => seq(
      repeat($.attribute),
      optional($.visibility_modifier),
      'trait',
      field('name', $.identifier),
      '{',
      repeat(choice($.trait_method_signature, ';')),
      '}',
    ),

    trait_method_signature: $ => seq(
      'fn',
      field('name', $.identifier),
      optional(field('type_parameters', $.type_parameter_list)),
      field('parameters', $.parameter_list),
      optional(seq('->', field('return_type', $._type))),
    ),

    impl_declaration: $ => seq(
      repeat($.attribute),
      optional('unsafe'),
      'impl',
      optional(field('type_parameters', $.type_parameter_list)),
      optional(seq(field('trait', $.named_type), 'for')),
      field('type', $.named_type),
      '{',
      repeat(choice(
        $.function_declaration,
        $.borrow_method_declaration,
        ';',
      )),
      '}',
    ),

    // --- Generics & Parameters ---

    type_parameter_list: $ => seq(
      '<',
      commaSep1($.type_parameter),
      '>',
    ),

    type_parameter: $ => seq(
      optional($.attribute), // @linear
      field('name', $.identifier),
      optional(seq(':', field('bounds', $.trait_bounds))),
    ),

    trait_bounds: $ => seq(
      $.named_type,
      repeat(seq('+', $.named_type)),
    ),

    parameter_list: $ => seq(
      '(',
      commaSep(choice($.self_parameter, $.parameter)),
      ')',
    ),

    // A parameter without a mode is a read-only borrow; `let` is not written as a mode.
    param_mode: _ => choice('inout', 'sink'),

    self_parameter: $ => seq(
      optional(field('mode', $.param_mode)),
      'self',
    ),

    parameter: $ => seq(
      optional(field('mode', $.param_mode)),
      field('name', $.identifier),
      ':',
      field('type', $._type),
    ),

    // --- Types ---

    _type: $ => choice(
      $.self_type,
      $.array_type,
      $.function_type,
      $.c_function_type,
      $.parenthesized_type,
      $.named_type,
    ),

    array_type: $ => seq(
      '[',
      field('element', $._type),
      ';',
      field('length', $._expression),
      ']',
    ),

    self_type: _ => 'Self',

    // A `<` after the name always starts type arguments, so comparing a cast takes parentheses: `(x as usize) < n`.
    named_type: $ => prec.right(seq(
      optional(seq(field('package', $.identifier), '.')),
      field('name', $.identifier),
      optional(field('type_arguments', $.type_arguments)),
    )),

    type_arguments: $ => seq(
      '<',
      commaSep1($._type),
      '>',
    ),

    // The mode says how a call uses the callable. In a parameter of a callable type, a mode without parentheses is the
    // parameter's: `fn(sink fn())` is `fn(sink (fn()))`.
    function_type: $ => {
      const signature = seq(
        'fn',
        '(',
        commaSep(seq(optional($.param_mode), $._type)),
        ')',
        optional(seq('->', field('return_type', $._type))),
      );
      return choice(
        prec(1, seq(repeat($.attribute), signature)), // @sendable, @linear
        seq(repeat($.attribute), field('mode', $.param_mode), signature),
      );
    },

    c_function_type: $ => seq(
      'extern',
      field('abi', $.string_literal),
      'fn',
      '(',
      commaSep($._type),
      ')',
      optional(seq('->', field('return_type', $._type))),
    ),

    parenthesized_type: $ => seq('(', $._type, ')'),

    // --- Statements ---

    block: $ => seq(
      '{',
      repeat(choice($._statement, terminator($))),
      '}',
    ),

    unsafe_block: $ => seq(
      'unsafe',
      $.block,
    ),

    _statement: $ => choice(
      $.let_statement,
      $.let_else_statement,
      $.let_unpack_statement,
      $.var_statement,
      $.const_statement,
      $.const_assertion,
      $.function_declaration,
      $.struct_declaration,
      $.enum_declaration,
      $.return_statement,
      $.if_statement,
      $.while_statement,
      $.for_statement,
      $.match_statement,
      $.break_statement,
      $.continue_statement,
      $.unsafe_block,
      $.block,
      $.assignment_statement,
      $.expression_statement,
    ),

    let_statement: $ => seq(
      'let',
      field('name', $.identifier),
      optional(seq(':', field('type', $._type))),
      '=',
      field('value', $._expression),
    ),

    let_else_statement: $ => seq(
      'let',
      field('pattern', $.variant_pattern),
      '=',
      optional('sink'),
      field('value', $._expression),
      'else',
      field('alternative', $.block),
    ),

    let_unpack_statement: $ => seq(
      'let',
      field('pattern', choice($.struct_pattern, $.array_pattern)),
      '=',
      optional('sink'),
      field('value', $._expression),
    ),

    struct_pattern: $ => seq(
      optional(seq(field('package', $.identifier), '.')),
      field('name', $.identifier),
      '{',
      members($.field_pattern),
      '}',
    ),

    // The variable gets the name of the field if no other is written. `_` drops the field.
    field_pattern: $ => seq(
      field('field', $.identifier),
      optional(seq(':', field('binding', $.identifier))),
    ),

    array_pattern: $ => seq(
      '[',
      commaSep(field('binding', $.identifier)),
      ']',
    ),

    var_statement: $ => seq(
      'var',
      field('name', $.identifier),
      optional(seq(':', field('type', $._type))),
      '=',
      field('value', $._expression),
    ),

    const_statement: $ => seq(
      'const',
      field('name', $._const_name),
      optional(seq(':', field('type', $._type))),
      '=',
      field('value', $._expression),
    ),

    assignment_statement: $ => seq(
      field('left', $._expression),
      field('operator', choice(
        '=', '+=', '-=', '*=', '/=', '%=',
        '&=', '|=', '^=', '<<=', '>>=',
      )),
      field('right', $._expression),
    ),

    return_statement: $ => prec.right(seq(
      'return',
      optional($._expression),
    )),

    if_statement: $ => prec.dynamic(2, seq(
      'if',
      field('condition', $._expression),
      field('consequence', $.block),
      optional(seq(
        'else',
        field('alternative', choice($.if_statement, $.block)),
      )),
    )),

    while_statement: $ => prec.dynamic(2, seq(
      'while',
      field('condition', $._expression),
      field('body', $.block),
    )),

    for_statement: $ => prec.dynamic(2, seq(
      'for',
      field('variable', $.identifier),
      'in',
      field('iterable', $._expression),
      field('body', $.block),
    )),

    match_statement: $ => prec.dynamic(2, seq(
      'match',
      optional('sink'),
      field('value', $._expression),
      '{',
      repeat(choice($.match_arm, terminator($))),
      '}',
    )),

    match_arm: $ => seq(
      field('pattern', $._pattern),
      repeat(seq('|', field('pattern', $._pattern))),
      '=>',
      field('body', $._statement),
      optional(','),
    ),

    _pattern: $ => choice(
      $.wildcard_pattern,
      $.boolean_literal,
      $.integer_literal,
      $.character_literal,
      $.string_literal,
      $.negative_integer_pattern,
      $.variant_pattern,
    ),

    wildcard_pattern: _ => '_',

    negative_integer_pattern: $ => seq('-', $.integer_literal),

    // A variant, or a constant: only its type tells which. After `let`, a lone name is no pattern but the variable.
    variant_pattern: $ => prec(-1, seq(
      optional(seq(
        optional(seq(field('package', $.identifier), '.')),
        field('enum', $.identifier),
        '.',
      )),
      field('variant', $.identifier),
      optional(seq('(', field('binding', $.identifier), ')')),
    )),

    break_statement: _ => 'break',

    continue_statement: _ => 'continue',

    expression_statement: $ => $._expression,

    // --- Expressions ---

    _expression: $ => choice(
      $.integer_literal,
      $.float_literal,
      $.character_literal,
      $.string_literal,
      $.boolean_literal,
      $.self,
      $.identifier,
      $.parenthesized_expression,
      $.unary_expression,
      $.binary_expression,
      $.range_expression,
      $.cast_expression,
      $.try_expression,
      $.call_expression,
      $.field_expression,
      $.index_expression,
      $.struct_literal,
      $.slice_literal,
      $.array_repeat_literal,
      $.closure_expression,
    ),

    parenthesized_expression: $ => seq('(', $._expression, ')'),

    unary_expression: $ => prec(PREC.UNARY, seq(
      field('operator', choice('-', '!', '^')),
      field('operand', $._expression),
    )),

    binary_expression: $ => {
      const table = [
        [PREC.OR, '||'],
        [PREC.AND, '&&'],
        [PREC.EQUALITY, choice('==', '!=')],
        [PREC.COMPARE, choice('<', '<=', '>', '>=')],
        [PREC.ADD, choice('+', '-', '|', '^')],
        [PREC.MUL, choice('*', '/', '%', '<<', alias($._shift_right, '>>'), '&')],
      ];
      return choice(...table.map(([precedence, operator]) =>
        prec.left(precedence, seq(
          field('left', $._expression),
          field('operator', operator),
          field('right', $._expression),
        )),
      ));
    },

    range_expression: $ => prec.left(PREC.RANGE, seq(
      field('start', $._expression),
      '..',
      field('end', $._expression),
    )),

    cast_expression: $ => prec.left(PREC.CAST, seq(
      field('value', $._expression),
      'as',
      field('type', $._type),
    )),

    try_expression: $ => prec(PREC.POSTFIX, seq(
      field('value', $._expression),
      '?',
    )),

    call_expression: $ => prec(PREC.POSTFIX, seq(
      field('function', $._expression),
      field('arguments', $.argument_list),
    )),

    argument_list: $ => seq(
      '(',
      commaSep($.argument),
      ')',
    ),

    argument: $ => seq(
      optional(seq(field('name', $.identifier), ':')),
      optional(field('mode', $.param_mode)),
      $._expression,
    ),

    field_expression: $ => choice(
      prec(PREC.POSTFIX, seq(field('value', $._expression), '.', field('field', $.identifier))),
      // A generic type: Vec<i32>.new() or vec.Vec<i32>.new(). Only a name can have type arguments, so any other `<` compares.
      seq(
        field('value', choice($.identifier, alias($._qualified_name, $.field_expression))),
        field('type_arguments', $.type_arguments),
        '.',
        field('field', $.identifier),
      ),
    ),

    _qualified_name: $ => seq(field('value', $.identifier), '.', field('field', $.identifier)),

    index_expression: $ => prec(PREC.POSTFIX, seq(
      field('value', $._expression),
      '[',
      field('index', $._expression),
      ']',
    )),

    struct_literal: $ => prec.dynamic(1, seq(
      optional(seq(field('package', $.identifier), '.')),
      field('name', $.identifier),
      optional(field('type_arguments', $.type_arguments)),
      '{',
      members($.field_initializer),
      '}',
    )),

    field_initializer: $ => seq(
      field('name', $.identifier),
      ':',
      field('value', $._expression),
    ),

    slice_literal: $ => seq(
      '[',
      commaSep($._expression),
      ']',
    ),

    array_repeat_literal: $ => seq(
      '[',
      field('value', $._expression),
      ';',
      field('length', $._expression),
      ']',
    ),

    closure_expression: $ => prec.right(PREC.CLOSURE, seq(
      optional(field('captures', $.capture_list)),
      field('parameters', $.closure_parameters),
      field('body', choice($.block, $._expression)),
    )),

    // Before `|` or `||`, brackets are always this and never a slice literal.
    capture_list: $ => prec.dynamic(10, seq(
      '[',
      commaSep($.capture_item),
      ']',
    )),

    capture_item: $ => seq(
      optional('sink'),
      choice($.identifier, $.self),
    ),

    closure_parameters: $ => choice(
      '||',
      seq('|', commaSep($.closure_parameter), '|'),
    ),

    closure_parameter: $ => seq(
      field('name', $.identifier),
      optional(seq(':', field('type', $._type))),
    ),

    // --- Literals & Tokens ---

    self: _ => 'self',

    boolean_literal: _ => choice('true', 'false'),

    integer_literal: _ => token(choice(
      /0[xX]_*[0-9a-fA-F][0-9a-fA-F_]*/,
      /0[bB]_*[01][01_]*/,
      /0[oO]_*[0-7][0-7_]*/,
      /[0-9][0-9_]*/,
    )),

    float_literal: _ => token(choice(
      /[0-9][0-9_]*\.[0-9][0-9_]*([eE][+-]?[0-9][0-9_]*)?/,
      /[0-9][0-9_]*[eE][+-]?[0-9][0-9_]*/,
    )),

    string_literal: $ => seq(
      '"',
      repeat(choice(
        $.escape_sequence,
        $._string_text,
      )),
      '"',
    ),

    character_literal: $ => seq(
      '\'',
      choice(
        alias(token.immediate(/\\[nrt0\\']/), $.escape_sequence),
        token.immediate(prec(1, /[\x20-\x26\x28-\x5b\x5d-\x7e\t]/)), // one byte, so no 'é'
      ),
      token.immediate('\''),
    ),

    escape_sequence: _ => token.immediate(/\\[nrt0\\"]/),

    identifier: _ => /[a-zA-Z_][a-zA-Z0-9_]*/,

    line_comment: _ => token(seq('//', /[^\n]*/)),
  },
});
