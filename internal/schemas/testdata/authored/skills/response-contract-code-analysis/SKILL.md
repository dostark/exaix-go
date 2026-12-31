---
name: response-contract-code-analysis
description: "The Surface A envelope and plan JSON template for a codebase-analysis deliverable (structure, modules, patterns, metrics). Replaces response-contract when a role, flow step or request declares output_contract analysis."
---
# Response Contract — Code Analysis

Respond with exactly one raw JSON object. Do not write any prose, markdown fence, XML tag or wrapper before or after the object.

The object has exactly two possible top-level members: the required `envelope` object and the optional `plan` object.

For a codebase-analysis report, set `envelope.outcome` to `non_code_deliverable`, set `criteria` and `subtasks` to `[]`, and put the report body in `plan`:

```json
{
  "envelope": {
    "schema_version": 1,
    "outcome": "non_code_deliverable",
    "summary": "Comprehensive analysis of project structure and patterns.",
    "criteria": [],
    "subtasks": []
  },
  "plan": {
    "title": "Codebase Analysis Report",
    "description": "Comprehensive analysis of project structure and patterns",
    "analysis": {
      "totalFiles": 42,
      "linesOfCode": 1250,
      "mainLanguage": "TypeScript",
      "framework": "Deno",
      "directoryStructure": "src/\\n├── services/\\n├── routes/\\n└── utils/",
      "modules": [
        {
          "name": "auth.ts",
          "purpose": "Authentication service",
          "exports": ["login", "logout"],
          "dependencies": ["jwt", "users"]
        }
      ],
      "patterns": [
        { "pattern": "Repository", "location": "src/repos/", "usage": "Data access abstraction" }
      ],
      "metrics": [
        { "metric": "Cyclomatic Complexity (avg)", "value": 3.2, "assessment": "Good" }
      ],
      "recommendations": [
        "Consider adding more unit tests",
        "Refactor large functions into smaller ones"
      ]
    }
  }
}
```

The `analysis` report fields are `totalFiles`, `linesOfCode`, `mainLanguage`, `framework`, `directoryStructure`, `modules`, `components`, `patterns`, `types`, `entryPoints`, `metrics` and `recommendations`. Use them in the `plan` body with outcome `non_code_deliverable` and no steps.

For a fix, test or implementation deliverable, set `envelope.outcome` to `code_delivery` and put an executable plan body with steps in `plan`. Never substitute a narrative report for an executable plan just because the request has an analysis flavor.

To request a human decision instead of a deliverable, omit `plan` and set `envelope` to an escalation object with `schema_version`, `reason` and `questions`.

## Output rules

- The first character of the response must be `{` and the last character must be `}`.
- Do not wrap the JSON in a markdown code fence. A leading or trailing ```` ```json ```` or ```` ``` ```` line is not JSON and fails parsing immediately.
- Do not emit XML-like wrapper tags.
- Do not include unknown members at the top level or inside `envelope`.
- Do not include prose, preamble, explanation or code before or after the JSON object.
- If a previous attempt was rejected for invalid JSON, do not echo, quote or reference that rejected text in the new response. Emit a fresh, complete object for the original task.
