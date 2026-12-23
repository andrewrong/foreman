# foreman

[中文版 / Chinese version](README.zh-CN.md)

foreman is a program-driven AI development pipeline written in Go. You hand it a requirement; it plans the work, runs coder and reviewer model sessions inside a sandbox, runs checks and CI, merges the result, deploys it, and verifies it is live. The pipeline is a state machine driven by code, not by a model: models write and review code, but the program decides what happens next, what is allowed, and when to stop.

The owner talks to it through Telegram, a small web console and terminal windows.

foreman is unrelated to the Ruby Procfile tool also called "foreman" and to theforeman.org.

## Status: read this first

- This is a personal tool: single owner, single machine. It is shared as a **reference implementation** of how to build a gated AI development pipeline. It is not a product and there is **no support promise**.
- macOS is the only platform used end to end. CI runs unit tests on Linux; nothing else is exercised there.
- Messages the daemon sends to the owner (Telegram, `foreman status`) are in Chinese.
- Version 0.x: configuration and the spec may change incompatibly at any time.
- No telemetry. foreman contacts only the services listed under "Network destinations" below.
- The pipeline runs unattended and can merge and deploy without a human in the loop. Read [SECURITY.md](SECURITY.md) before running it anywhere that matters.

## How it fits together

```mermaid
flowchart LR
  owner[Owner] --> tg[Telegram]
  owner --> web[Web console]
  owner --> win[Terminal windows]
  tg --> fd[foremand daemon]
  web --> fd
  win --> fd
  fd --> sess[Sandboxed coder and reviewer sessions]
  fd --> gh[GitHub]
  fd --> keeper[Keeper deploy and watch]
  keeper --> svc[Managed project services]
  sess --> model[Model API]
```

One resident process, `foremand` (`foreman daemon`), owns all state and all credentials for GitHub and Telegram. Model sessions run in a separate sandbox and never see those credentials. See [docs/architecture.md](docs/architecture.md) for details.

## What you need

| Item | Needed for | Required? | Notes |
|---|---|---|---|
| Go 1.27 | building foreman | yes | `go.mod` says `go 1.27.5`; `mise.toml` pins the same |
| `claude` CLI | the coder and reviewer sessions | yes, to run real sessions | foremand refuses to start unless it finds `claude` on its PATH |
| `srt` (sandbox-runtime, seatbelt on macOS) | the session sandbox | yes, to run real sessions | `sandbox.srt_path` must be set and the binary must exist |
| Two local patches to srt (`tools/srt-sysv-patch.sh`, `tools/srt-depdirs-patch.sh`) | embedded Postgres in a project; dependency installs under `node_modules` | optional | each patch only works against the srt version it was written for; see SECURITY.md |
| GitHub fine-grained token | all GitHub access | yes | held only by foremand, read from `secrets_dir` |
| Model token | the sessions | yes | read from `secrets_dir`, deliberately passed into sessions |
| Telegram bot and chat id | owner notifications and intake | optional | without a token or `chat_id`, notifications and intake are off |
| `mise` | per-project toolchains | recommended | project toolchain versions come from the project's `mise.toml` |
| `docker` | projects deployed with docker compose | optional | only for services declared with the docker way |
| `safehouse` and `herdr` | owner windows for requirements | optional | the window code wraps sessions with them; unverified outside the owner's machine |
| RAM disk | faster `ship` and builds | optional, unverified | `tmp_root` and cache caps exist for it; nothing requires one |
| Node and pnpm | building the web console | optional | the binary builds without them; the console then serves a placeholder page |
| ruby, gitleaks, pre-commit | developing foreman itself | development only | `tools/testtrace.rb`, secret scan hooks |

## Quickstart (honest version)

foreman needs a lot of host setup. The steps below get you to a state where you can inspect it; running real sessions needs the sandbox, tokens and a project config as well.

```sh
git clone <this repository> && cd foreman
go build -o bin/foreman ./cmd/foreman     # or: go install ./cmd/foreman
bin/foreman version
```

- The web console is optional. `web/dist/.keep` lets the build succeed without node; the binary then serves `web/unbuilt.html`.
- Example configuration lives in `config/examples/` (`runtime.toml`, `notify.toml`, `roles.toml`, `projects/example.toml`). The daemon reads its configuration from `FOREMAN_HOME`; required owner keys include `secrets_dir`, `parallel.workers` and the `sandbox.*` paths. Config load refuses to start without them.
- `foreman onboard <project>` runs the project admission checks; `foreman onboard rehearse <project>` rehearses onboarding. Run `foreman` without arguments for the command list.

## Where to read next

- [docs/architecture.md](docs/architecture.md): process model, layering, requirement lifecycle, sandbox, spec guide.
- [SECURITY.md](SECURITY.md): trust model, what is exposed to models, autonomy, hardening.
- `spec/`: the authoritative specification; start with `spec/constitution.yaml`.
- [docs/README.md](docs/README.md): index of the other documents.

## Network destinations

foremand talks to the model API (`api.anthropic.com` for the claude harness), GitHub (API and git over HTTPS) and the Telegram Bot API. Sandboxed sessions may reach only the hosts the policy allows: the model host, package registries for the project's language and any hosts the project declares. There is no telemetry or update check.

## Terms of use

foreman drives a model CLI in an automated way. Check your own Claude subscription or API terms to see whether that kind of automated use is allowed for you. That is your responsibility, not foreman's.

## Contributing

Issues are welcome. This repository is developed by its own pipeline, so pull requests may not be merged.

## License

Apache-2.0. See [LICENSE](LICENSE).
