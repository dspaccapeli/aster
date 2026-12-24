/**
 * @file Tree-sitter grammar for the Aster programming language
 * @license MIT OR Apache-2.0
 */

/// <reference types="tree-sitter-cli/dsl" />
// @ts-check

const PREC = {
  CLOSURE: 1,
  RANGE: 2,
  OR: 3,
  AND: 4,
  BITOR: 5,
  BITXOR: 6,
  BITAND: 7,
  EQUALITY: 8,
  COMPARE: 9,
  SHIFT: 10,
  ADD: 11,
  MUL: 12,
  CAST: 13,
  UNARY: 14,
  POSTFIX: 15,
};

function commaSep(rule) {
  return optional(commaSep1(rule));
}

function commaSep1(rule) {
  return seq(rule, repeat(seq(',', rule)), optional(','));
}

module.exports = grammar({
  name: 'aster',

  extras: $ => [
    /\s/,
    $.line_comment,
    $.block_comment,
  ],

  word: $ => $.identifier,

  conflicts: $ => [
    [$.named_type],
    [$._expression, $.named_type],
    [$._expression, $.named_type, $.struct_literal],
    [$._expression, $.struct_literal],
    [$.capture_list, $.slice_literal],
    [$._expression, $.capture_item],
    [$.binary_expression, $.call_expression, $.field_expression],
    [$.unary_expression, $.binary_expression, $.call_expression, $.field_expression],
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
      ';',
    ),

    // --- Imports & Attributes ---

    import_declaration: $ => seq(
      'import',
      field('path', $.string_literal),
      optional(seq('as', field('alias', $.identifier))),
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
      field('name', $.identifier),
      optional(seq(':', field('type', $._type))),
      '=',
      field('value', $._expression),
    ),

    extern_function_declaration: $ => seq(
      repeat($.attribute),
      optional($.visibility_modifier),
      'extern',
      optional(field('abi', $.string_literal)),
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
      commaSep($.field_declaration),
      '}',
    ),

    field_declaration: $ => seq(
      optional($.visibility_modifier),
      field('name', $.identifier),
      ':',
      field('type', $._type),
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
      commaSep($.enum_variant),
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
      repeat($.trait_method_signature),
      '}',
    ),

    trait_method_signature: $ => seq(
      optional('unsafe'),
      'fn',
      field('name', $.identifier),
      optional(field('type_parameters', $.type_parameter_list)),
      field('parameters', $.parameter_list),
      optional(seq('->', field('return_type', $._type))),
      optional(';'),
    ),

    impl_declaration: $ => seq(
      repeat($.attribute),
      optional('unsafe'),
      'impl',
      optional(field('type_parameters', $.type_parameter_list)),
      optional(seq(field('trait', $.named_type), 'for')),
      field('type', $._type),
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
      $.function_type,
      $.c_function_type,
      $.parenthesized_type,
      $.named_type,
    ),

    self_type: _ => 'Self',

    named_type: $ => seq(
      optional(seq(field('package', $.identifier), '.')),
      field('name', $.identifier),
      optional(field('type_arguments', $.type_arguments)),
    ),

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
        prec(1, seq(optional($.attribute), signature)), // @sendable
        seq(optional($.attribute), field('mode', $.param_mode), signature),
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
      repeat($._statement),
      '}',
    ),

    unsafe_block: $ => seq(
      'unsafe',
      $.block,
    ),

    _statement: $ => choice(
      $.let_statement,
      $.var_statement,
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
      ';',
    ),

    let_statement: $ => seq(
      'let',
      field('name', $.identifier),
      optional(seq(':', field('type', $._type))),
      '=',
      field('value', $._expression),
    ),

    var_statement: $ => seq(
      'var',
      field('name', $.identifier),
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
      repeat($.match_arm),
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

    // A variant, or a constant: only its type tells which.
    variant_pattern: $ => seq(
      optional(seq(
        optional(seq(field('package', $.identifier), '.')),
        field('enum', $.identifier),
        '.',
      )),
      field('variant', $.identifier),
      optional(seq('(', field('binding', $.identifier), ')')),
    ),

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
        [PREC.BITOR, '|'],
        [PREC.BITXOR, '^'],
        [PREC.BITAND, '&'],
        [PREC.EQUALITY, choice('==', '!=')],
        [PREC.COMPARE, choice('<', '<=', '>', '>=')],
        [PREC.SHIFT, choice('<<', alias(seq('>', '>'), '>>'))],
        [PREC.ADD, choice('+', '-')],
        [PREC.MUL, choice('*', '/', '%')],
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
      optional(field('type_arguments', $.type_arguments)),
      field('arguments', $.argument_list),
    )),

    argument_list: $ => seq(
      '(',
      commaSep($.argument),
      ')',
    ),

    argument: $ => seq(
      optional(field('mode', $.param_mode)),
      $._expression,
    ),

    field_expression: $ => prec(PREC.POSTFIX, seq(
      field('value', $._expression),
      optional(field('type_arguments', $.type_arguments)),
      '.',
      field('field', $.identifier),
    )),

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
      commaSep($.field_initializer),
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

    closure_expression: $ => prec.right(PREC.CLOSURE, seq(
      optional(field('captures', $.capture_list)),
      field('parameters', $.closure_parameters),
      field('body', choice($.block, $._expression)),
    )),

    capture_list: $ => seq(
      '[',
      commaSep($.capture_item),
      ']',
    ),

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
      /0[xX][0-9a-fA-F][0-9a-fA-F_]*(i8|i16|i32|i64|isize|u8|u16|u32|u64|usize)?/,
      /0[bB][01][01_]*(i8|i16|i32|i64|isize|u8|u16|u32|u64|usize)?/,
      /0[oO][0-7][0-7_]*(i8|i16|i32|i64|isize|u8|u16|u32|u64|usize)?/,
      /[0-9][0-9_]*(i8|i16|i32|i64|isize|u8|u16|u32|u64|usize)?/,
    )),

    float_literal: _ => token(choice(
      /[0-9][0-9_]*\.[0-9][0-9_]*([eE][+-]?[0-9][0-9_]*)?(f32|f64)?/,
      /[0-9][0-9_]*[eE][+-]?[0-9][0-9_]*(f32|f64)?/,
      /[0-9][0-9_]*(f32|f64)/,
    )),

    string_literal: $ => seq(
      '"',
      repeat(choice(
        $.escape_sequence,
        token.immediate(prec(1, /[^"\\]+/)),
      )),
      '"',
    ),

    character_literal: $ => seq(
      '\'',
      choice($.escape_sequence, token.immediate(/[^'\\\n]/)),
      token.immediate('\''),
    ),

    escape_sequence: _ => token.immediate(seq(
      '\\',
      choice(
        /[nrt0\\"']/,
        /x[0-9a-fA-F]{2}/,
        /u\{[0-9a-fA-F]+\}/,
      ),
    )),

    identifier: _ => /[a-zA-Z_][a-zA-Z0-9_]*/,

    line_comment: _ => token(seq('//', /[^\n]*/)),

    block_comment: _ => token(seq(
      '/*',
      /[^*]*\*+([^/*][^*]*\*+)*/,
      '/',
    )),
  },
});
