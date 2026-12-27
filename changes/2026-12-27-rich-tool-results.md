# Change Request: Rich Tool Results

**Date:** 2026-12-27
**Status:** Accepted

## Ask

Let tools return images, documents and search results, not only text
([#27](https://github.com/rfbigelow/go-agents/issues/27)). Decided together with
struct-based input schemas
([#26](https://github.com/rfbigelow/go-agents/issues/26)), which follows separately.

## Analysis

The execution function returned a string, and hooks saw and replaced a string.

**How a tool returns rich content.** Options were:

1. **Change the execution function to return content blocks (chosen).** There is one
   way to run a tool, and code that wraps the function works for every tool. Every
   existing tool needs a small edit, and a helper covers plain text.
2. **Add a second function field.** Existing tools compile unchanged, but code that
   wraps the first field would miss rich tools.
3. **Offer rich results only through the typed constructor of #26.** Tools with
   hand-written schemas could not return them.

The typed constructor will accept handlers that return either a string or content
blocks, so simple tools stay simple and its signature need not change later.

**How hooks see rich content.** The result's content changes from a string to content
blocks. Keeping the string and adding a field for blocks was rejected: an existing
redaction hook would still compile, but would not see an image, or would drop it when
modifying the text. A compile error makes the author of a hook decide.

Consequences of the choice:

- **It is a breaking change** for tools and for hooks that use result content. Both
  breaks come in the same release.
- **Blocks use the SDK's native type**, as input schemas do. New block types in the
  SDK become available without a library change.
- **Content known to be invalid becomes an error result.** Tool turns are kept when
  the next LLM call fails, so a block that the API rejects would also make `continue`
  and every later `run` fail. Only rules that are cheap to check and unlikely to
  change are covered. The API documentation states that search results can't be mixed
  with other blocks, and a test request on 2026-12-27 was rejected with a 400 error.
- **Error results are text only.** The API documentation does not mention this, but
  test requests on 2026-12-27 with an image, a document or a search result in an error
  result were each rejected with a 400 error: "all content must be type `text` if
  `is_error` is true". Adding text beside the image did not help.
- **Results may be empty.** The API accepts both an empty text block and a result
  without content, so an empty text result is still sent as an empty text block.
- **Summaries don't see images or PDFs.** Sending them would cost tokens at the point
  where the context is nearly full. The transcript names them with a placeholder;
  before, blocks other than text would have been skipped silently.
- **Prompt caching does not change.** The breakpoint is on the `tool_result` block,
  whatever it contains.

Sub-agents still return text to their parent. Results that arrive after the tool call
has been answered (`status: running`) are not supported.

## PEGS Impact

- **S2.4 (Tool Registration):** the execution function returns content blocks.
- **S2.5 (Tool Dispatch and Execution):** adds the rules for result content.
- **S2.10 (Deterministic Logic):** hooks see and replace all blocks.
- **S2.21 (Library-Provided Compaction Strategies):** defines how rich results are
  summarized.
- **S3.2 (Tool Interface):** changes the return type and mentions the text helper.
- **S4.2, S4.6:** add the flow for invalid content and mention rich content in result
  redaction.
- **E1 (Tool Result):** mentions content blocks.
- **S6.47 (Rich Tool Results):** new.
