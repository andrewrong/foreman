Diagnosing bugs: find the cause with a tight feedback loop before you change code. This requirement is a bug fix.

Overrides for this pipeline (they win over everything below): never ask the user anything, never inject sleeps, never loop a trigger 100 times or run fuzz sweeps, never write a regression test before the fix when the context already gives you failing tests; the pipeline decides the flow, you only fix the bug.

1. Feedback loop first. Name one command (an existing failing test, a test at the seam that reaches the bug, a CLI call with a fixture) that drives the real code path and shows the exact symptom from the bug description. Run it and watch it fail. Do not theorise before it exists.
2. Minimise. Cut inputs and steps one at a time until only what is load-bearing for the failure remains.
3. Hypothesise. Write 3 to 5 ranked, falsifiable hypotheses ("if X is the cause, changing Y makes it vanish") before testing any.
4. Instrument. One variable at a time; targeted logs only, each tagged `[DEBUG-xxxx]`; remove every tagged line before you commit.
5. Fix the cause, not the symptom, and re-run the loop. Say which hypothesis was correct in your commit message.

Redact secrets from anything you quote.
