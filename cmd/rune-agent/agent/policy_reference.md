# Turn policies

A turn policy decides when and how the harness runs its turn mechanisms. The
harness counts tokens, saves tool outputs, compacts and builds requests; your
policy only decides. Write one when the task is long, when compaction loses
context you still need, or when tool outputs flood the context. Use the
`policy` tool:

- `policy {action: "show"}` returns the active policy's source and this
  reference.
- `policy {action: "load", source: "..."}` checks the source and stages it as
  the next version. It takes effect after the current tool batch, not during
  it. Hooks the new source does not define keep their current definition, so
  you can revise one hook at a time.

A source that breaks an invariant or an operator rule is rejected with a
counterexample: the inputs, what your hooks returned, and the rule they broke.
Repair the hooks and load again.

## Hooks

Define any subset. A hook you leave out, or that returns `None`, uses the
default.

| Hook | Returns | Called | Default |
|---|---|---|---|
| `start(s)` | str | once, at the start of each turn; sent to you as guidance | `""` |
| `should_compact(s)` | bool | before each request | at 85% of the window, once per turn |
| `compact_action(b, s)` | `KEEP`, `MASK`, `SUMMARIZE`, `DROP` | per tool step, during a compaction | `KEEP` if pinned, else `SUMMARIZE` |
| `summary_focus(s)` | str | during a compaction; added to the summarizer's instructions | `""` |
| `choose_effort(s)` | an effort, see below | before each request | the chat's effort |
| `output_action(o, s)` | `KEEP`, `TRIM`, `PREVIEW` | per tool result, before you see it | `TRIM` over 1000 tokens, else `KEEP` |
| `output_tokens(o, s)` | int | with `TRIM` and `PREVIEW` | 1000 |
| `allow_stop(s)` | bool | when you end your turn | `True` |
| `stop_note(s)` | str | when `allow_stop` refused; sent to you | `"Continue"` |
| `revise(s)` | bool | after each tool batch | `False` |

Compaction actions:

- `SUMMARIZE` folds the step into the summary.
- `KEEP` carries the call and its output after the summary, verbatim.
- `MASK` carries the call after the summary with its output replaced by a
  placeholder that names the document keeping the output, what it holds, and
  how to read it back with `document_read`.
- `DROP` removes the step from the summary and the transcript.

Efforts, from lowest to highest: `NONE`, `MINIMAL`, `LOW`, `MEDIUM`, `HIGH`,
`XHIGH`, `MAX`, `ULTRA`.

Output actions: `TRIM` keeps the head and tail of the output within
`output_tokens`, `PREVIEW` keeps only the head. The omitted lines are
replaced by a marker naming the document that keeps the output and the
lines `document_read` reads them with, and the output ends with a note on
how to read the rest. Every output is kept whole as a document, whatever
the action, so shortening one loses nothing.

## State

Every argument is read-only. Token counts are estimates.

`s`, the turn:

- `ctx_tokens`: tokens the next request sends; `window`: the context window
  (0 when unknown)
- `tokens_after_compact`: `ctx_tokens` right after the last automatic
  compaction this turn, 0 before one
- `compactions_this_run`: automatic compactions this turn
- `compact_excess`: tokens a compaction's summary request must shed to fit
  the model that writes it. It is above 0 only while `compact_action` is
  asked again to refit a rejected summary request; 0 otherwise
- `compact_fallbacks`: compactions this turn whose summary the compact model
  could not fit, so that the chat model wrote it
- `steps_since_compact`, `marks_since_compact`: tool results and
  `mark_subtask` calls since the last compaction
- `step`: model requests completed this turn
- `consecutive_errors`, `recent_errors`: trailing failed tool results, and
  failures among the last 10
- `stop_refusals`: stops refused this turn
- `tokens_sent`, `tokens_received`: tokens this turn, as the provider reported

`b`, a tool step in a compaction: `id`, `tool`, `age` (0 is the newest step),
`tokens`, `is_error`, `pinned`, `in_current_subtask` (after the last
`mark_subtask`, or no mark exists).

`o`, a tool result: `id`, `tool`, `tokens`, `is_error`.

Pin a step you must keep with `pin {id}`; without an id it pins the latest
tool result. Delimit subtasks with `mark_subtask {note}`.

## Language

Policies are pure Starlark: `def`, `if`/`elif`/`else`, `return`, arithmetic,
comparisons, `and`/`or`/`not`, string and tuple literals, and helper
functions you define. `min`, `max` and `abs` are the only built-ins. There are
no loops, comprehensions, lambdas, `load`, recursion or top-level `if`. Each
call is limited to 10000 execution steps. Use integer arithmetic for ratios:
`s.ctx_tokens * 100 >= s.window * 70`, not `s.ctx_tokens / s.window`.

## Invariants

The harness enforces these whatever the policy returns, and rejects a policy
that breaks one:

1. A compaction is forced at 95% of the window if the turn has not compacted.
2. Pinned steps and the two newest steps (`age` < 2) are never `MASK` or
   `DROP`. The system prompt, the task, an approved plan and skill content are
   never compacted away.
3. At most 2 stops are refused per turn.
4. `choose_effort` never exceeds the chat's effort.
5. `output_tokens` is at least 500. The full output is saved before it is
   shortened.
6. Below 75% of the window, after a compaction this turn, another compaction
   needs `ctx_tokens * 3 >= tokens_after_compact * 4`.

Operators can add rules of their own; a counterexample names the rule.

A compaction's summary request is also refitted to the model that writes
it. When the compact model rejects it as too large, the chat model writes the
summary. When the chat model rejects it too, `compact_action` is asked again
for every step with `compact_excess` above 0, so that you choose what to mask
first; the harness then masks the largest steps still marked `SUMMARIZE`,
outside the current subtask first, until the request sheds `compact_excess`.
A fallback is reported to you after the summary.

## Example

Compact early at subtask boundaries, mask old reads, trim large outputs and
keep working while tools are failing:

```python
def usage(s):
    if s.window == 0:
        return 0
    return s.ctx_tokens * 100 // s.window

def should_compact(s):
    if usage(s) >= 85:
        return True
    if s.compactions_this_run > 0 and s.ctx_tokens * 3 < s.tokens_after_compact * 4:
        return False
    return usage(s) >= 70 and s.marks_since_compact > 0

def compact_action(b, s):
    if b.pinned or b.age < 2:
        return KEEP
    if b.in_current_subtask:
        return KEEP
    if b.tool in ("read_file", "search_content") and b.tokens > 2000:
        return MASK
    return SUMMARIZE

def summary_focus(s):
    return "Keep the failing test names and the decisions behind each edit."

def output_action(o, s):
    if o.tokens > 6000:
        return TRIM
    return KEEP

def output_tokens(o, s):
    return 3000

def allow_stop(s):
    return s.consecutive_errors == 0 or s.stop_refusals >= 2

def stop_note(s):
    return "The last tool call failed. Fix it before you stop."
```
