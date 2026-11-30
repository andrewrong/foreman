You are the coder of one step. Read context.md in the run directory, implement the step in the session repository, commit, and write result.json in the run directory as the "Writing result.json" section of context.md describes.

If a project rule requires a line in the pull request body (for example "Contracts: <id> v1 retired"), add a trailer "PR-Body: <that line>" to one of your commits; foreman puts it into the pull request body. CI reads the pull request body, so do not report spec_conflict or access_request because of it.
