### Go rules

- Format with gofmt; `go vet` must stay silent. Do not silence vet findings, fix them.
- Wrap errors with context: `fmt.Errorf("open config: %w", err)`. Compare with `errors.Is` / `errors.As`, never by string. Do not log and return the same error.
- Accept interfaces, return concrete types. Define small interfaces where they are used, not where they are implemented.
- Pass `context.Context` as the first parameter; never store it in a struct. Every goroutine needs an owner and a way to stop; close what you open (`defer f.Close()` right after the error check).
- No package-level mutable state (errors, compiled regexps and read-only tables excepted). No `init()` side effects. No `panic` for expected failures.
- Prefer the standard library. Do not add a dependency for something a few lines of stdlib do.
- Keep functions short and flat: early return instead of nested `else`. Name by what it does; no stutter (`config.Config` is fine, `config.ConfigLoader` is not).
- Tests: table-driven with `t.Run`, use `t.TempDir()`, `t.Helper()`, `t.Cleanup`. No `time.Sleep` and no real clock; inject a clock. Test behaviour through the public API; do not assert that a mock was called, and do not test constants against themselves.
- Use `t.Parallel()` for independent tests; never share mutable state between them.
- Do not edit generated files (`*.pb.go`, `*_gen.go`); change the generator input and regenerate.
- Do not touch `go.mod` / `go.sum` unless the task needs a new dependency; a change there makes L0 run the whole module.
