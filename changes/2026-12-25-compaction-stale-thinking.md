# Change Request: Remove Stale Thinking When Compacting

**Date:** 2026-12-25
**Status:** Accepted

## Ask

Fix compaction on models with preserved thinking
([#19](https://github.com/rfbigelow/go-agents/issues/19)).

## Analysis

On these models a thinking block is valid only after the exact content that
produced it. Claude Opus 5.6, Sonnet 5.6, Fable 5.2 and Mythos 5.1 and 5.2 reject
a request that breaks this; Claude Opus 5.5, Sonnet 5.5, Haiku 5.5 and Fable 5.1
may. S2.18 required retained tool-use turns to keep their thinking verbatim, so
any compaction that kept such a turn produced a history the API can reject.

Options were:

1. **Remove the thinking of retained messages (chosen).** Anthropic's guidance for
   applications that write their own summary or cut. It needs no beta, and a
   message without thinking is valid under adaptive thinking.
2. **Send `prefix_mismatch_behavior: "drop_block"`.** The same reasoning is lost,
   but it needs a beta header on every later request, including after a resume.
3. **Use the API's own compaction.** Thinking in kept turns stays valid, but it is
   a beta and would replace the strategy interface (S3.6). Left for later.

Consequences of the choice:

- **The library does it, not the strategies**, so custom strategies are covered.
- **The run in progress is included.** Its thinking was also produced after the
  original prefix. The model loses that reasoning once, at the compaction.
- **Transient strategies now touch committed history.** Requests alternate between
  the full and compacted views, and thinking produced under one is invalid under
  the other. Leaving it in committed history would also break a resumed
  conversation. Messages and their other content are still never removed.
- **`enabled` thinking is exempt.** Models with preserved thinking reject that
  mode, and models that accept it require the thinking of a tool-use turn in
  progress.
- **Older adaptive models also lose this thinking**, though they don't make the
  check. The library doesn't track which model does (S2.9), and removal is valid
  on all of them.

The behavior was confirmed against the live API with Claude Opus 5.6. Without the
change, both provided strategies (the sliding window in both modes) got the 400.
With it, they passed, including after a resume; the sliding window was also
checked with compaction in the middle of a tool loop.

## PEGS Impact

- **S2.18 (Conversation Compaction):** replaces the verbatim-thinking rule with
  the removal rule and its exception.
- **S2.9 (Extended Thinking):** notes compaction as the exception to verbatim
  resending.
- **S2.21 (Library-Provided Strategies):** advises committing the sliding window
  for Agents that use thinking.
- **S3.6 (Compaction Strategy Interface):** strategies need not handle thinking.
- **S6.36:** verifies the new rule.
- **E1 (Glossary):** adds Preserved Thinking.
