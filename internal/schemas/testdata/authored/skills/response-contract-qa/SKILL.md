---
name: response-contract-qa
description: "The Surface A envelope and plan JSON template for a QA/testing-strategy deliverable (test summary, coverage, issues). Replaces response-contract when a role, flow step or request declares output_contract qa."
---
# Response Contract — QA/Testing

Respond with exactly one raw JSON object. Do not write any prose, markdown fence, XML tag or wrapper before or after the object.

The object has exactly two possible top-level members: the required `envelope` object and the optional `plan` object.

For a QA/testing assessment, set `envelope.outcome` to `non_code_deliverable`, set `criteria` and `subtasks` to `[]`, and put the report body in `plan`:

```json
{
  "envelope": {
    "schema_version": 1,
    "outcome": "non_code_deliverable",
    "summary": "Quality assurance and testing strategy analysis.",
    "criteria": [],
    "subtasks": []
  },
  "plan": {
    "title": "QA Assessment Report",
    "description": "Quality assurance and testing strategy analysis",
    "qa": {
      "testSummary": [
        { "category": "Integration", "planned": 15, "executed": 15, "passed": 13, "failed": 2 }
      ],
      "coverage": {
        "integration": [
          {
            "scenario": "User registration flow",
            "setup": "Clean database",
            "steps": ["Navigate to register", "Fill form", "Submit"],
            "expectedResult": "User created successfully",
            "status": "PASS"
          }
        ]
      },
      "issues": [
        {
          "title": "Form validation bypass",
          "severity": "High",
          "component": "RegistrationForm",
          "stepsToReproduce": ["Submit empty form", "Check if error shown"],
          "description": "Client-side validation can be bypassed"
        }
      ]
    }
  }
}
```

The `qa` report fields are `testSummary`, `coverage` and `issues`. Use them in the `plan` body with outcome `non_code_deliverable` and no steps.

For a fix, test or implementation deliverable, set `envelope.outcome` to `code_delivery` and put an executable plan body with steps in `plan`. Never substitute a narrative report for an executable plan just because the request has a QA flavor.

To request a human decision instead of a deliverable, omit `plan` and set `envelope` to an escalation object with `schema_version`, `reason` and `questions`.

## Output rules

- The first character of the response must be `{` and the last character must be `}`.
- Do not wrap the JSON in a markdown code fence. A leading or trailing ```` ```json ```` or ```` ``` ```` line is not JSON and fails parsing immediately.
- Do not emit XML-like wrapper tags.
- Do not include unknown members at the top level or inside `envelope`.
- Do not include prose, preamble, explanation or code before or after the JSON object.
- If a previous attempt was rejected for invalid JSON, do not echo, quote or reference that rejected text in the new response. Emit a fresh, complete object for the original task.
