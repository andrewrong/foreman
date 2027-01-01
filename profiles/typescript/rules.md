### TypeScript rules

- Keep `tsc --noEmit` clean under the project's strict settings. Do not use `any`, `@ts-ignore` or `@ts-expect-error` to get past an error; use `unknown` and narrow, or fix the type. Do not weaken tsconfig.
- Prefer `type`/`interface` for shapes and discriminated unions for variants; check exhaustiveness with a `never` default. Avoid `as` casts; validate data at the boundary (network, storage, JSON) and trust the types inside.
- Use `const` by default, no `var`. Prefer `async`/`await`; always handle rejections, never leave a floating promise. Do not swallow errors in empty `catch` blocks.
- Use the package manager the project declares (`packageManager` in package.json) and its lockfile. Never mix npm, pnpm and yarn, and never edit a lockfile by hand. Add a dependency only when the task needs it; commit the lockfile with the change.
- `node_modules` directories of this checkout may be symlinks into a shared read-only install (every entry inside them is a link; a `.foreman-linked` file marks them). To change dependencies, first remove them: `find . -name node_modules -type d -prune -exec rm -rf {} +` (this deletes only the links), then run `pnpm install`.
- Run commands through the package manager (`pnpm exec eslint ...`), not global binaries. Follow the existing eslint config; do not add `eslint-disable` without a reason in a comment.
- Components and modules: one responsibility per file, named exports, no circular imports. Keep side effects out of module top level.
- Tests (vitest): colocate as `*.test.ts(x)`, test observable behaviour, not implementation details or snapshots of large trees. Use fake timers instead of real waits. Do not assert that a mock was called as the only check.
- A test script that runs `node --test` or `tsx --test` must pass `--test-concurrency=${FOREMAN_CPU_SHARE:-0}` (foreman's CPU share; 0 outside foreman is Node's default), else Node starts one process per core.
- Do not edit generated code (`generated/` directories, `*.d.ts`); change its source and regenerate.
- Changes to package.json, lockfiles, tsconfig*.json or tool configs make L0 run the full suite; keep them intentional.
