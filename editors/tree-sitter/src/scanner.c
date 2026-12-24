/* The tokens that grammar.js cannot describe:

   - A new line that ends a statement. It is one only where a statement can end, and white space anywhere else.
   - Block comments, because they nest.
   - `>>`, as opposed to two `>` that close nested type arguments. Both can follow in the same place, `a < b >> c` and
     `Vec<Vec<i32>>.new()`, and what comes after tells them apart: only a shift has an operand there. The compiler looks
     ahead too (genericTypeExprAhead in internal/parser/parser_expr.go).
   - What a text holds, up to an escape sequence. This scanner is asked before grammar.js, and would find comments in it. */

#include "tree_sitter/parser.h"

enum { NEWLINE, BLOCK_COMMENT, SHIFT_RIGHT, STRING_TEXT }; /* the order of `externals` in grammar.js */

/* The scanner keeps nothing from one token to the next. */
void* tree_sitter_aster_external_scanner_create(void) {
    return NULL;
}

void tree_sitter_aster_external_scanner_destroy(void* payload) {
    (void)payload;
}

unsigned tree_sitter_aster_external_scanner_serialize(void* payload, char* buffer) {
    (void)payload;
    (void)buffer;
    return 0;
}

void tree_sitter_aster_external_scanner_deserialize(void* payload, const char* buffer, unsigned length) {
    (void)payload;
    (void)buffer;
    (void)length;
}

static bool is_space(int32_t c) {
    return c == ' ' || c == '\t' || c == '\r';
}

/* The rest of a block comment, from its `*` on. */
static bool scan_comment(TSLexer* lexer) {
    lexer->advance(lexer, false);
    int depth = 1;
    while (depth > 0) {
        if (lexer->eof(lexer)) {
            return false;
        }
        int32_t c = lexer->lookahead;
        lexer->advance(lexer, false);
        if (c == '/' && lexer->lookahead == '*') {
            lexer->advance(lexer, false);
            depth++;
        } else if (c == '*' && lexer->lookahead == '/') {
            lexer->advance(lexer, false);
            depth--;
        }
    }
    lexer->mark_end(lexer);
    lexer->result_symbol = BLOCK_COMMENT;
    return true;
}

/* Whether an expression, or a comment before one, can start with c. */
static bool starts_operand(int32_t c) {
    if ((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
        return true;
    }
    switch (c) {
    case '_': case '(': case '[': case '|': case '-': case '!': case '^': case '"': case '\'': case '/':
        return true;
    }
    return false;
}

/* The rest of `>>`, after its first `>`. */
static bool scan_shift(TSLexer* lexer) {
    if (lexer->lookahead != '>') {
        return false;
    }
    lexer->advance(lexer, false);
    lexer->mark_end(lexer);
    while (is_space(lexer->lookahead) || lexer->lookahead == '\n') {
        lexer->advance(lexer, false);
    }
    lexer->result_symbol = SHIFT_RIGHT;
    return starts_operand(lexer->lookahead);
}

static bool scan_text(TSLexer* lexer) {
    bool found = false;
    while (!lexer->eof(lexer) && lexer->lookahead != '"' && lexer->lookahead != '\\' && lexer->lookahead != '\n') {
        lexer->advance(lexer, false);
        found = true;
    }
    lexer->mark_end(lexer);
    lexer->result_symbol = STRING_TEXT;
    return found;
}

bool tree_sitter_aster_external_scanner_scan(void* payload, TSLexer* lexer, const bool* valid_symbols) {
    (void)payload;
    /* Everything is valid while tree-sitter recovers from an error, which says nothing about being in a text. */
    if (valid_symbols[STRING_TEXT] && !valid_symbols[SHIFT_RIGHT]) {
        return scan_text(lexer);
    }
    while (is_space(lexer->lookahead) || (lexer->lookahead == '\n' && !valid_symbols[NEWLINE])) {
        lexer->advance(lexer, true);
    }
    int32_t c = lexer->lookahead;
    if (c != '\n' && c != '/' && c != '>') {
        return false;
    }
    lexer->advance(lexer, false);
    if (c == '\n') {
        lexer->mark_end(lexer);
        lexer->result_symbol = NEWLINE;
        return true;
    }
    if (c == '/') {
        return valid_symbols[BLOCK_COMMENT] && lexer->lookahead == '*' && scan_comment(lexer);
    }
    return valid_symbols[SHIFT_RIGHT] && scan_shift(lexer);
}
