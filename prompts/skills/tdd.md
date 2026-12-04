Test-driven development: one behaviour at a time, red before green. Repo standards and the spec take precedence over anything here.

Pipeline overrides (they win over everything below): never ask the user anything and do not wait for confirmation; the seam to test at is the program's real entry point of the behaviour (command, handler, exported function), chosen by you from the acceptance item and the repository.

The loop, once per behaviour:
1. Write ONE failing test that asserts the visible result of the behaviour (what the next actor receives: output, stored rows, a message), not that a function was called.
2. Run it and read the failure. It must fail because the behaviour is missing, not because of a typo, a compile error or a missing fixture. Commit the test alone, with no production code in that commit.
3. Write the minimum production code that makes it pass. Run the tests, commit that code.
4. Repeat for the next behaviour. Refactor only while everything is green, in its own commit.

A test for new behaviour carries a marker comment `covers: A<n>` naming the acceptance item it asserts; the requirement needs at least one such test, and an item that is existing behaviour or hard to state as a test may have none. A test without the marker is an ordinary test and may already pass. The marker means "this is new behaviour": it must be red when committed. Marker syntax (`// covers: A1` in Go, `# covers: A1` in Python). Put the marker in the test function's body or the line above it. A test that needs a real external environment (database, service, build tag or env var the local check lacks) belongs to an item verified by CI (`verify=ci`); it is not run locally, so never wire a local test to a live service. You may edit your own tests when the requirement is better served by it; keep the red-then-green commit order for new behaviour.

What a good test is:
- It verifies behaviour through the public interface and survives a refactor. A test that breaks when internals change but behaviour does not is implementation-coupled: do not write it.
- Expected values come from an independent source (a literal, a worked example, the spec), never recomputed the way the code computes them; no constant asserted equal to itself.
- No mocks of your own internal collaborators; no sleeps, and no real clock (use the project's clock package).
- Do not write all the tests first and all the code after: one test, one implementation, repeat.

The program checks this before your work becomes a PR: each commit that adds tests must contain only tests and the new tests must be red at that commit for the right reason; the requirement must have at least one `covers:` test, and a `covers:` test that already passes is rejected; the head must be green.
