### Python rules

- Use the project's interpreter and environment through `uv` (`uv run ...`); never call a bare `pip` or `python` that is not the project's. Keep `uv.lock` in step with pyproject.toml (`uv lock`) and never edit it by hand.
- `ruff check` must pass with the project's configuration. Do not blanket `# noqa`; fix the finding or add a narrow, explained suppression.
- Use type hints on public functions and dataclasses or typed models for structured data. Prefer `pathlib` over string paths, f-strings over `%`, context managers for files and locks.
- Raise specific exceptions; never use a bare `except:` or swallow errors with `except Exception: pass`. Do not use mutable default arguments. Do not use `assert` for runtime validation.
- Keep module import time free of side effects (no network, no file writes, no heavy work); put entry points under `if __name__ == "__main__":` or a declared script.
- Do not add dependencies unless the task needs them; declare them in pyproject.toml, not in ad hoc requirements files.
- Tests (pytest): plain functions and fixtures, `tmp_path` for files, `monkeypatch` for environment; parametrize instead of loops. No `time.sleep` or real clock, no network. Test behaviour, not that a mock was called.
- Tests live where the project's `testpaths` say; L0 runs the whole root's tests whenever a .py file changes, so keep them fast and independent of order.
- Do not edit generated code (`*_pb2.py`, `genpb/`); change its source and regenerate.
- Changes to pyproject.toml or uv.lock make L0 run the full checks; keep them intentional.
