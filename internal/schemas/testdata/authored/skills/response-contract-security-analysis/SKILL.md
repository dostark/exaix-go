---
name: response-contract-security-analysis
description: "The Surface A envelope and plan JSON template for a security-assessment deliverable (findings, compliance, remediation). Replaces response-contract when a role, flow step or request declares output_contract security."
---
# Response Contract — Security Analysis

Respond with exactly one raw JSON object. Do not write any prose, markdown fence, XML tag or wrapper before or after the object.

The object has exactly two possible top-level members: the required `envelope` object and the optional `plan` object.

For a security-assessment report, set `envelope.outcome` to `non_code_deliverable`, set `criteria` and `subtasks` to `[]`, and put the report body in `plan`:

```json
{
  "envelope": {
    "schema_version": 1,
    "outcome": "non_code_deliverable",
    "summary": "Security assessment and vulnerability analysis.",
    "criteria": [],
    "subtasks": []
  },
  "plan": {
    "title": "Security Analysis Report",
    "description": "Security assessment and vulnerability analysis",
    "security": {
      "executiveSummary": "Overall security posture is good with minor issues",
      "findings": [
        {
          "title": "SQL Injection Vulnerability",
          "severity": "HIGH",
          "location": "src/database.ts:45",
          "description": "User input not properly sanitized",
          "impact": "Potential data breach",
          "remediation": "Use parameterized queries",
          "codeExample": "// Before: query('SELECT * FROM users WHERE id = ' + userId)\\n// After: query('SELECT * FROM users WHERE id = ?', [userId])"
        }
      ],
      "recommendations": [
        "Implement input validation middleware",
        "Add security headers",
        "Regular security audits"
      ],
      "compliance": [
        "OWASP Top 10 compliance: 8/10",
        "GDPR considerations addressed"
      ]
    }
  }
}
```

The `security` report fields are `executiveSummary`, `findings`, `recommendations` and `compliance`. Use them in the `plan` body with outcome `non_code_deliverable` and no steps.

For a fix, test or implementation deliverable, set `envelope.outcome` to `code_delivery` and put an executable plan body with steps in `plan`. Never substitute a narrative report for an executable plan just because the request has a security flavor.

To request a human decision instead of a deliverable, omit `plan` and set `envelope` to an escalation object with `schema_version`, `reason` and `questions`.

## Output rules

- The first character of the response must be `{` and the last character must be `}`.
- Do not wrap the JSON in a markdown code fence. A leading or trailing ```` ```json ```` or ```` ``` ```` line is not JSON and fails parsing immediately.
- Do not emit XML-like wrapper tags.
- Do not include unknown members at the top level or inside `envelope`.
- Do not include prose, preamble, explanation or code before or after the JSON object.
- If a previous attempt was rejected for invalid JSON, do not echo, quote or reference that rejected text in the new response. Emit a fresh, complete object for the original task.
