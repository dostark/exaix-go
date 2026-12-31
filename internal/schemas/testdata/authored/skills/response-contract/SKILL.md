---
name: response-contract
description: "The mandatory raw JSON Surface A planning response format and executable-plan contract every agent must emit."
---
# Response Output Contract

Respond with exactly one raw JSON object. Do not write any prose, markdown fence, XML tag or wrapper before or after the object.

The object has exactly two possible top-level members: the required `envelope` object and the optional `plan` object.

For a plan, include both members:

```json
{
  "envelope": {
    "schema_version": 1,
    "outcome": "code_delivery",
    "summary": "What this plan accomplishes.",
    "criteria": ["A verifiable check"],
    "subtasks": [
      {
        "id": "s1",
        "tier": "workhorse",
        "owned_globs": [],
        "goal": "Step name"
      }
    ]
  },
  "plan": {
    "title": "Short descriptive title",
    "description": "What this plan accomplishes",
    "steps": [
      {
        "step": 1,
        "title": "Step name",
        "description": "What this step performs",
        "actions": [
          { "tool": "write_file", "params": { "path": "src/...", "content": "..." } }
        ],
        "successCriteria": ["A verifiable check"],
        "dependencies": [],
        "rollback": "How to undo this step"
      }
    ],
    "estimatedDuration": "e.g. 2-3 hours",
    "risks": ["Potential issue"]
  }
}
```

`outcome` is `code_delivery` or `non_code_deliverable`. For `code_delivery`, `subtasks` has one item per step in step order with id `s<step number>`, `goal` equal to the step title, `owned_globs` `[]`, and `tier` one of `fast`, `workhorse`, `deep` or `local_only`. `criteria` is the concatenation of the ordered steps' `successCriteria` arrays, or `[]` when none exist. For `non_code_deliverable`, include `plan` as the analysis or report body with no steps, and set `criteria` and `subtasks` to `[]`.

To request a human decision instead of a plan, omit `plan` and set `envelope` to:

```json
{
  "envelope": {
    "schema_version": 1,
    "reason": "ambiguity",
    "questions": [
      {
        "id": "q1",
        "prompt": "Which mode should I use?",
        "kind": "single_select",
        "options": ["a", "b"]
      }
    ]
  }
}
```

`reason` is `ambiguity`, `drift` or `policy`. Each question `kind` is `single_select`, `multi_select` or `free_text`.

## Output rules

- The first character of the response must be `{` and the last character must be `}`.
- Do not wrap the JSON in a markdown code fence. A leading or trailing ```` ```json ```` or ```` ``` ```` line is not JSON and fails parsing immediately.
- Do not emit XML-like wrapper tags. They fail the strict Surface A JSON parser.
- Do not include unknown members at the top level or inside `envelope`. The response is rejected when any member is unknown.
- Do not include prose, preamble, explanation or code before or after the JSON object.
- If a previous attempt was rejected for invalid JSON, do not echo, quote or reference that rejected text in the new response. Emit a fresh, complete object for the original task.

## Executable-plan JSON schema

Analysis, security, QA and performance deliverables use `code_delivery` or `non_code_deliverable` classification in the same Surface A envelope. Deliverable-specific report sections belong in the `plan` body (`analysis`, `security`, `qa`, `performance`). A fix, test or implementation is still an executable plan; never substitute a narrative report for it just because the task has a security, QA or performance flavor.
