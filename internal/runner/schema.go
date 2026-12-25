package runner

// VerdictSchema is the JSON schema of a review verdict (spec §4.4) passed to
// codex --output-schema and claude --json-schema. Structured output requires
// additionalProperties: false and every property listed in required, so file
// and line are always present ("" and 0 when a finding has no location); the
// verdict package still validates the result strictly.
const VerdictSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["verdict", "summary", "findings"],
  "properties": {
    "verdict": {"type": "string", "enum": ["pass", "fail"]},
    "summary": {"type": "string"},
    "findings": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["severity", "file", "line", "message"],
        "properties": {
          "severity": {"type": "string", "enum": ["blocker", "major", "minor", "nit"]},
          "file": {"type": "string"},
          "line": {"type": "integer"},
          "message": {"type": "string"}
        }
      }
    }
  }
}
`
