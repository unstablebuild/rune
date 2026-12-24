; Injections for Lua, written by hand from nvim-treesitter's
; runtime/queries/lua/injections.scm (Apache-2.0), which expresses some of
; its predicates for Neovim's Lua engine: `#lua-match?` and
; `injection.include-children`. Rune evaluates `#match?` with RE2 and
; disables any pattern using a predicate it does not know, so the upstream
; file cannot be shipped as is. The patterns for vim script, Neovim's
; treesitter queries, its functional tests and vim.filetype.add are Neovim's
; own and are left out, as are the printf patterns, whose grammar Rune does
; not ship.
;
; Rune gives a content node captured by several patterns the language of
; the last one, so the generic comment pattern comes before the luadoc one
; instead of after it as upstream: a doc comment is luadoc, not comment.

(comment
  content: (_) @injection.content
  (#set! injection.language "comment"))

; ffi.cdef [[ ... ]]
((function_call
  name: [
    (identifier) @_cdef_identifier
    (_
      _
      (identifier) @_cdef_identifier)
  ]
  arguments: (arguments
    (string
      content: _ @injection.content)))
  (#set! injection.language "c")
  (#eq? @_cdef_identifier "cdef"))

; ---@param x number
; The content of a `---` comment starts at its third dash, which the
; offset leaves out of the region.
(comment
  content: (_) @injection.content
  (#match? @injection.content "^-[ \t]*[@|]")
  (#set! injection.language "luadoc")
  (#offset! @injection.content 0 1 0 0))

; string.match("123", "%d+")
(function_call
  (dot_index_expression
    field: (identifier) @_method
    (#any-of? @_method "find" "match" "gmatch" "gsub"))
  arguments: (arguments
    .
    (_)
    .
    (string
      content: (string_content) @injection.content))
  (#set! injection.language "luap"))

; ("123"):match("%d+")
(function_call
  (method_index_expression
    method: (identifier) @_method
    (#any-of? @_method "find" "match" "gmatch" "gsub"))
  arguments: (arguments
    .
    (string
      content: (string_content) @injection.content))
  (#set! injection.language "luap"))