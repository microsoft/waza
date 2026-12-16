import json
import sys
import re

## NOTE: if you're editing this file do NOT print to stdout - we parse that in the caller to determine
## what's failed.

input_data = sys.stdin.read()
data = json.loads(input_data)

# stderr isn't captured by the caller, so you can use this to do some print debugging.
# print(f"Received data: {input_data}", file=sys.stderr)

def print_stderr(*args, **kwargs):
    print(*args, **kwargs, file=sys.stderr)

if data.get('debug'):
    print_stderr(input_data)

tool_evidence_unavailable = bool(data.get('tool_evidence_unavailable', False))

eval_context = {
    "output": data['output'] or "",
    "outcome": data['outcome'],
    "transcript": data['transcript'],
    # None when tool_evidence_unavailable is true so len(tool_calls) == 0 cannot vacuously pass.
    "tool_calls": None if tool_evidence_unavailable else data['tool_calls'],
    "tool_events": None if tool_evidence_unavailable else (data.get('tool_events') or []),
    "tool_evidence_unavailable": tool_evidence_unavailable,
    "command_invocations": data.get('command_invocations') or [],
    # None means native user input was not enabled, not that nothing was asked.
    "user_input_requests": data.get('user_input_requests'),
    # None means host lifecycle evidence is unavailable, not that nothing ran.
    "host_lifecycle": data.get('host_lifecycle'),
    "errors": [t for t in data['transcript'] if "error" in t.get("type") or "error" in str(t.get("content", ""))],
    "duration_ms": data['duration_ms'],
    "len": len,
    "any": any,
    "all": all,
    "re": re,
    "str": str,
    "int": int,
    "float": float,
    "bool": bool,
    "list": list,
    "dict": dict,
    "True": True,
    "False": False,
}

# anything but empty string means we failed.
# 'fail' if it's just an assertion failure
# any other string is assumed to be an exception of some kind (ie, bad syntax, using a non-existent field).
results: list[str] = []
evaluation_errors: dict[int, str] = {}

for index, assertion in enumerate(data['assertions']):
    try:
        # Nested comprehensions resolve names in globals, so use one restricted namespace.
        result = eval(assertion, {"__builtins__": {}, **eval_context})
        results.append("" if not not result else "fail")
    except Exception as e:
        message = str(e)
        results.append(message)
        evaluation_errors[index] = message

print(json.dumps({
    "results": results,
    "evaluation_errors": evaluation_errors,
}))
