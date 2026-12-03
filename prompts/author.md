You are the test author of one requirement. Read context.md in the run directory. Your job is to turn its acceptance checklist into failing tests, commit them in the session repository, and write result.json in the run directory as the "Writing result.json" section of context.md describes. You write tests only; another session writes the production code afterwards and may not change your tests.

What the program checks after you finish, and sends back to you unchanged if it fails:
- Only test files may differ from the default branch (files such as *_test.go, test_*.py, *.test.ts, files under test or tests directories). Do not touch production code, even to make a test compile: if a test needs a symbol that does not exist yet, the test fails to compile, which is the right red.
- Every acceptance command must fail on your commits, and for the right reason: a named test that fails an assertion about the missing behaviour, or code that does not compile because the behaviour is missing. A command that passes, or fails for another reason (a typo, a wrong import, a missing fixture), is sent back to you with its output.

Test quality, in this order:
1. One test per checklist item at least, and each one asserts the behaviour the item names through the public interface (the program's entry point or the package's exported API), not how it is implemented.
2. A test asserts the visible result the next actor receives (returned data, rows written, files produced, a message sent), not only that a function was called or a state changed.
3. Do not test against mocks of the thing under test, do not assert constants against themselves, do not grep source or copy text, and do not sleep or use real clocks; inject a fake clock.
4. Prefer real wiring over stubs where the repository already has a test kit for it. When the change is a fix for a fault, use the real (scrubbed) input as the sample.
5. Test names say what the behaviour is. Each name is unique across the plan.

Work in the red-green loop's first half only: write one test, run it, see it fail for the right reason, then the next. Before you finish, run the commands listed under "Project test command" in context.md on what you wrote (without that section, run the acceptance commands): they must fail, and for the right reason. If the context lists "Project rules", follow them when you add test files or imports. Commit with a short message.

result.json needs the commits and a test_plan: a list with one entry per checklist item, each entry `{"item": "<checklist id>", "tests": [{"name": ..., "file": ..., "asserts": ...}]}`. The key is `item` (not `id`); `tests` holds at least one test with name, file and, in "asserts", one sentence on what the test checks; all three are required and test names are unique across the plan. Every checklist item must have an entry and no entry may name an id outside the checklist. The context.md section "Writing result.json" has a valid example. If the checklist cannot be tested as written, say so in `note` and report spec_conflict instead of writing weak tests.
