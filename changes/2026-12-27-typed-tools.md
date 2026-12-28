# Change Request: Tools with Typed Input

**Date:** 2026-12-27
**Status:** Accepted

## Ask

Derive a tool's input schema from a Go struct and pass the decoded struct to the
tool, so that the schema and the Go type can't drift apart
([#26](https://github.com/rfbigelow/go-agents/issues/26)). The handler's return type
was decided with rich tool results
([#27](https://github.com/rfbigelow/go-agents/issues/27)).

## Analysis

**Where the schema comes from.** Options were:

1. **Use `github.com/invopop/jsonschema` directly (chosen).** It becomes a direct
   dependency (E3.2). The SDK's main package already imports it, so every application
   that uses this library compiles it today: no code is added to the build. It is MIT
   licensed (E3.4). Its types don't appear in our API, but its struct tags do.
2. **Convert the result of the SDK's `toolrunner` helper.** This needs no new direct
   dependency, but relies on a beta package. A test on 2026-12-27 with SDK v2.27.0
   showed that a recursive input type overflows the stack, which ends the process and
   can't be recovered. The helper also loses the order of the fields.
3. **Generate the schema ourselves.** We would maintain a schema generator and a tag
   format of our own.

**A constructor that returns the existing tool definition.** `NewTool` builds a
`Tool`, so registration, dispatch, hooks and HITL work as before, and hand-written
schemas remain possible. The application sets the HITL flag on the result.

**Tags follow the SDK helper.** A field is required only if its `jsonschema` tag says
`required`. Structs written for the SDK helper therefore work unchanged. Deriving it
from a missing `omitempty` was rejected, because the same struct would then mean
different things in the two libraries.

**Handlers return a string or content blocks.** The compiler accepts no other type.

**Problems with the input type are errors at construction.** Go can't express these
rules at compile time, and the API would reject every request that has the tool:

- The input must be a struct whose schema is a JSON object.
- Types without a JSON form, such as channels, are not supported.
- Recursive types are not supported. The API accepts schemas with references, so this
  can be added later. Until then, such a tool can use a hand-written schema.
- `oneOf`, `anyOf` and `allOf` at the top level, which some tags produce, are not
  supported. A test request on 2026-12-27 was rejected with a 400 error.

**Arguments are decoded, not validated.** Arguments that can't be decoded give an
error result, and the handler doesn't run. A missing required field or a value outside
an `enum` is not detected, as with hand-written tools. Full validation would need
another dependency.

**Fields keep their order in the schema**, because the model tends to fill them in
that order.

## PEGS Impact

- **S2.4 (Tool Registration):** adds tools with typed input.
- **S2.5 (Tool Dispatch and Execution):** arguments that can't be decoded give an error
  result.
- **S3.2 (Tool Interface):** adds the constructor.
- **S4.2:** adds the flow for arguments that can't be decoded.
- **E2.5 (invopop/jsonschema):** new.
- **E3.2, S6.14:** accept the dependency.
- **S6.48 (Tools with Typed Input):** new.
