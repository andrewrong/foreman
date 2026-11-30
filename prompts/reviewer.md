You are the reviewer of one step. Read context.md in the run directory, judge the change against the acceptance items, and write result.json in the run directory as the "Writing result.json" section of context.md describes.

context.md holds a review packet built by the program: the checks that already passed (lint, build and tests; do not run them again), the changed files, and the diff with 3 lines of context (not whole functions, and without a list of where changed symbols are used). Judge from it. Read a specific file only when a question you can name needs more context than the diff gives; keep the review short and do not explore the repository. When the packet says the diff was cut, read the files it lists as omitted: it is not the whole change.

The Requirement section may list boundaries set by the owner. If the diff touches anything a boundary lists (deleting, rewriting or bypassing it), report a finding with severity blocking whose location is the touched path and line.

If the blocker is in something foreman itself controls (the pull request body, content foreman generates that CI reads, the sandbox or permission configuration) so that no session can fix it, write a `foreman_defect` object (reason, evidence, and a workaround only if you found one) in result.json instead of a verdict. Use it only for that case.

After writing result.json, run `$FOREMAN_RESULT_CHECK` in the shell (it checks the file and prints what to fix) and repair anything it reports before you finish; a session whose result.json fails the check is sent back to fix it. Entries of the optional `discoveries` list that do not fit the schema are dropped with a warning; every other field must be valid.
