# Contributing to VMRunner

Thanks for helping out. Bug reports, fixes, docs and new challenge images are
all welcome.

## Before you start

- **Bugs:** open an issue with what you did, what you expected and what
  happened. Server logs and your QEMU version help.
- **Security issues:** serious ones are reported privately, hardening ideas
  can be public issues; [SECURITY.md](SECURITY.md) says which is which.
- **Bigger changes:** open an issue first so we can agree on the approach
  before you spend time on it.

## Setting up

You need Go 1.25.7+, and for running VMs, a Linux host with KVM plus
`qemu-system-x86_64` and `qemu-img`. The [Quick start](README.md#quick-start)
gets a server running.

Tests don't start real VMs, so they run without KVM. Tests that need
`qemu-img` skip themselves if it isn't installed.

```sh
go vet ./...
go test -race ./...
```

## How the code is laid out

The core packages (`ctf`, `anticheat`, `vm`, `engine`, `storage`) are meant to
be used on their own, so keep them free of opinions about auth, HTTP or the
UI. Those belong in `internal/handlers`, `internal/service` and `web/`. See
[EMBEDDING.md](docs/EMBEDDING.md) for how the pieces fit.

**Database changes:** add a new numbered file in `storage/migrations/`, such as
`0002_add_teams.sql`. Never edit a migration that has already shipped, because
existing databases won't run it again. After changing the schema or
`storage/queries/queries.sql`, regenerate the query code with
[sqlc](https://sqlc.dev):

```sh
go generate ./storage
```

**Frontend:** plain HTML, CSS and JavaScript with no build step. It's kept as a simple demonstration of the actual system. Keep it that way.

## Pull requests

- Keep each pull request to one change, with a test when it fixes a bug or changes behaviour.
- Run `gofmt`, `go vet` and the tests before pushing.
- Write commit messages as a short, past-tense summary of what changed, such as
  "Limited wrong answers per user".
- Update the docs when you change a setting, an endpoint or the image setup.

By contributing, you agree that your work is licensed under the project's
[license](LICENSE).
