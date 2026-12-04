Test-driven development: one behaviour at a time, red before green. Repo standards and the spec take precedence over anything here.

Pipeline overrides (they win over everything below): never ask the user anything and do not wait for confirmation; the seam to test at is the program's real entry point of the behaviour (command, handler, exported function), chosen by you from the acceptance item and the repository.

The loop, once per behaviour:
1. Write ONE failing test that asserts the visible result of the behaviour (what the next actor receives: output, stored rows, a message), not that a function was called.
2. Run it and read the failure. It must fail because the behaviour is missing, not because of a typo, a compile error or a missing fixture. Commit the test alone, with no production code in that commit.
3. Write the minimum production code that makes it pass. Run the tests, commit that code.
4. Repeat for the next behaviour. Refactor only while everything is green, in its own commit.

Every acceptance item needs at least one test that carries a marker comment `covers: A<n>` naming it (`// covers: A1` in Go, `# covers: A1` in Python). Put the marker in the test function's body or the line above it. You may edit your own tests when the requirement is better served by it; keep the red-then-green commit order for new behaviour.

What a good test is:
- It verifies behaviour through the public interface and survives a refactor. A test that breaks when internals change but behaviour does not is implementation-coupled: do not write it.
- Expected values come from an independent source (a literal, a worked example, the spec), never recomputed the way the code computes them; no constant asserted equal to itself.
- No mocks of your own internal collaborators; no sleeps, and no real clock (use the project's clock package).
- Do not write all the tests first and all the code after: one test, one implementation, repeat.

The program checks this before your work becomes a PR: each commit that adds tests must contain only tests and the new tests must be red at that commit for the right reason; every acceptance item must have a `covers:` test; the head must be green.
