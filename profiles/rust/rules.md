### Rust rules

- Use the toolchain mise provides (`cargo`, `rustfmt`, `clippy`); never install or switch toolchains yourself and never call tools by absolute path.
- L0 runs `cargo fmt --all --check`, `cargo clippy --workspace --all-targets --locked -- -D warnings` and `cargo test --workspace --locked`: format with `cargo fmt --all`, and fix every clippy warning rather than `#[allow(...)]` it; a suppression needs a narrow scope and a comment saying why.
- Builds use `--locked`: keep Cargo.lock in step with Cargo.toml (run `cargo update -p <crate>` or `cargo build` once, commit the lockfile) and never edit it by hand. Changes to Cargo.toml, Cargo.lock, rust-toolchain, build.rs or `.cargo/config.toml` make L0 run the full checks; keep them intentional.
- Do not add dependencies unless the task needs them; declare them in Cargo.toml, prefer the workspace's existing crates, and share versions through `[workspace.dependencies]`.
- Errors are values: return `Result`, use `?`, and give library crates a typed error (`thiserror`) and binaries `anyhow`-style context. No `unwrap()` / `expect()` / `panic!` outside tests and provably unreachable states; no `unsafe` without a `// SAFETY:` comment.
- Public items carry doc comments; prefer borrowing over cloning, iterators over index loops, and `&str` / `&[T]` parameters over owned ones.
- Tests: unit tests in `#[cfg(test)] mod tests` next to the code, integration tests under `tests/`. No `std::thread::sleep` or real clock, no network; use temp dirs (`tempfile`) and inject time. Test behaviour, not that a mock was called. Async tests use the runtime's test attribute (`#[tokio::test]`).
- Keep `build.rs` free of network access and of writes outside `OUT_DIR`.
- Do not edit generated code (prost/tonic output, bindgen files); change its source and regenerate. A crate in a subdirectory with another language (for example `python/`) is built by its own profile's commands.
