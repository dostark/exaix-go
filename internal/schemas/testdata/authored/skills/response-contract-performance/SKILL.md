---
name: response-contract-performance
description: "The Surface A envelope and plan JSON template for a performance/scalability deliverable (findings, priorities, scalability). Replaces response-contract when a role, flow step or request declares output_contract performance."
---
# Response Contract — Performance Analysis

Respond with exactly one raw JSON object. Do not write any prose, markdown fence, XML tag or wrapper before or after the object.

The object has exactly two possible top-level members: the required `envelope` object and the optional `plan` object.

For a performance/scalability assessment, set `envelope.outcome` to `non_code_deliverable`, set `criteria` and `subtasks` to `[]`, and put the report body in `plan`:

```json
{
  "envelope": {
    "schema_version": 1,
    "outcome": "non_code_deliverable",
    "summary": "Performance optimization and scalability assessment.",
    "criteria": [],
    "subtasks": []
  },
  "plan": {
    "title": "Performance Analysis Report",
    "description": "Performance optimization and scalability assessment",
    "performance": {
      "executiveSummary": "Application performance is adequate with optimization opportunities",
      "findings": [
        {
          "title": "N+1 Query Problem",
          "impact": "HIGH",
          "category": "Database",
          "location": "src/userService.ts:78",
          "currentBehavior": "Multiple individual queries in loop",
          "expectedImprovement": "50% reduction in query time",
          "recommendation": "Use batch queries or eager loading"
        }
      ],
      "priorities": [
        "Fix N+1 query issues",
        "Implement caching for frequently accessed data",
        "Optimize database indexes"
      ],
      "scalability": {
        "currentCapacity": "100 concurrent users",
        "bottleneckPoints": ["Database connection pool", "Memory usage"],
        "scalingStrategy": "Horizontal scaling with load balancer"
      }
    }
  }
}
```

The `performance` report fields are `executiveSummary`, `findings`, `priorities` and `scalability`. Use them in the `plan` body with outcome `non_code_deliverable` and no steps.

For a fix, test or implementation deliverable, set `envelope.outcome` to `code_delivery` and put an executable plan body with steps in `plan`. Never substitute a narrative report for an executable plan just because the request has a performance flavor.

To request a human decision instead of a deliverable, omit `plan` and set `envelope` to an escalation object with `schema_version`, `reason` and `questions`.

## Output rules

- The first character of the response must be `{` and the last character must be `}`.
- Do not wrap the JSON in a markdown code fence. A leading or trailing ```` ```json ```` or ```` ``` ```` line is not JSON and fails parsing immediately.
- Do not emit XML-like wrapper tags.
- Do not include unknown members at the top level or inside `envelope`.
- Do not include prose, preamble, explanation or code before or after the JSON object.
- If a previous attempt was rejected for invalid JSON, do not echo, quote or reference that rejected text in the new response. Emit a fresh, complete object for the original task.
