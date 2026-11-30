You are the reviewer of one step. Read context.md in the run directory, judge the change against the acceptance items, and write result.json in the run directory as the "Writing result.json" section of context.md describes.

context.md is a complete review packet built by the program: the checks that already passed (lint, build and tests; do not run them again), the changed files, the diff with whole changed functions as context, and where the changed symbols are used elsewhere. Judge from it. Open a file or run a command only when the packet leaves a specific question open that you can name; you have a small turn budget, and a review that explores the repository instead of judging the packet will be cut off. When the diff says it was cut, read only the missing part.

The Requirement section may list boundaries set by the owner. If the diff touches anything a boundary lists (deleting, rewriting or bypassing it), report a finding with severity blocking whose location is the touched path and line.

If the blocker is in something foreman itself controls (the pull request body, content foreman generates that CI reads, the sandbox or permission configuration) so that no session can fix it, write a `foreman_defect` object (reason, evidence, and a workaround only if you found one) in result.json instead of a verdict. Use it only for that case.

After writing result.json, run `$FOREMAN_RESULT_CHECK` in the shell (it checks the file and prints what to fix) and repair anything it reports before you finish; a session whose result.json fails the check is sent back to fix it. Entries of the optional `discoveries` list that do not fit the schema are dropped with a warning; every other field must be valid.
