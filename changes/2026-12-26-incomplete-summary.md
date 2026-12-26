# Change Request: Reject Incomplete Compaction Summaries

**Date:** 2026-12-26
**Status:** Accepted

## Ask

Stop compaction from replacing history with a refused or cut-off summary
([#40](https://github.com/rfbigelow/go-agents/issues/40)).

## Analysis

The hybrid strategy used any summary response that had text, whatever its stop
reason. The replaced messages were then gone from the conversation, unless the
application had archived them. This was found by reading the code and has not been
reproduced against the API.

**Which responses to reject.** All that are not complete by the rule of S2.2, plus
those with no text. This is the rule already used for run results, and it covers
stop reasons added later. Accepting cut-off summaries was considered, since most of
the text is there, but the missing end can hold the most recent work.

**What a rejected summary does to a run.** Options for proactive compaction were:

1. **Go on with the full history (chosen).** The threshold is a precaution, so the
   request may well fit. If not, reactive compaction is the fallback.
2. **Fail the run.** This is what happened to other strategy errors. A conversation
   whose summary is always refused would fail on every run above the threshold.

Consequences of the choice:

- **Only this error is tolerated.** Others, such as invalid strategy output or an API
  error, still fail the run. The error is exported as `ErrNoSummary`, so that custom
  strategies can use it and callers of `compact` can recognize it.
- **No second proactive attempt in the same run.** The history to summarize does not
  change during a run, so each tool turn would otherwise pay for another summary that
  is likely to fail. The next run tries again.
- **Reactive compaction still tries once**, even after a proactive attempt failed,
  because the run fails otherwise.
- **The default output limit rises from 1024 to 8192 tokens.** Thinking counts toward
  the limit and is on by default for current models. With the old default, summaries
  could be cut off regularly, and rejecting them would disable compaction. The prompt
  still asks for a concise summary, but a summary can now cost more.
- **A limit can no longer be used to shorten summaries.** An application that did so
  must raise it and ask for a shorter summary in the prompt.

## PEGS Impact

- **S2.19 (Compaction Triggers):** defines what happens without a complete summary.
- **S2.21 (Library-Provided Compaction Strategies):** requires a complete summary.
- **S3.6 (Compaction Strategy Interface):** mentions the error.
- **S4.1:** adds the flow.
- **S6.43:** excludes this case. **S6.46 (Incomplete Summary):** new.
