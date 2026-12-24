def usage(s):
    if s.window == 0:
        return 0
    return s.ctx_tokens * 100 // s.window

def should_compact(s):
    u = usage(s)
    if u >= 85:
        return True
    if s.compactions_this_run > 0 and s.ctx_tokens * 3 < s.tokens_after_compact * 4:
        return False
    return u >= 70 and s.marks_since_compact > 0

def compact_action(b, s):
    if b.pinned or b.age < 2:
        return KEEP
    if b.in_current_subtask and b.tokens <= 4000:
        return KEEP
    if b.tokens > 3000 and not b.is_error:
        return MASK
    return SUMMARIZE

def summary_focus(s):
    return "Keep the user's goal, files and functions touched, decisions and their reasons, root causes found, failing tests or errors still open, and remaining next steps."

def output_action(o, s):
    if o.tokens > 8000:
        return TRIM
    return KEEP

def output_tokens(o, s):
    return 4000

def allow_stop(s):
    return s.consecutive_errors == 0 or s.stop_refusals >= 1

def stop_note(s):
    return "The last tool call failed. Fix it or explain why it can't be fixed before you stop."
