# Contributing to AnyCable

Run the following commands to prepare the project:

```shell
# First, prepare mruby (we embed it by default)
# NOTE: Might require running with sudo, since we build artifacts within a Go module
make prepare-mruby

# then build the Go binary (will be available in dist/anycable-go)
make
```

You can run tests with the following commands:

```sh
# Run Golang unit tests
make test

# Run integrations tests (there are various conformance commands, some require Redis)
make test-conformance

# Run integration benchmarks
go install github.com/anycable/websocket-bench@latest
make benchmarks
```

We use [golangci-lint](https://golangci-lint.run) to lint Go source code:

```sh
make lint
```

### Developing with Docker and Dip

Run `dip provision` to prepare the Docker development environment. Use `dip make test` and `dip make test-conformance` to run tests in the container.

Install or update coding agents with `dip install:agents`, or use the individual commands:

| Agent | Install or update | Run |
| --- | --- | --- |
| Claude Code | `dip install:claude` | `dip claude` |
| OpenAI Codex | `dip install:codex` | `dip codex` |

Authenticate each agent on first use. For Codex, run `dip codex login --device-auth` to sign in from Docker. CLI installations, settings, and sessions persist in Docker volumes across container runs and image rebuilds.

`dip claude` skips permission prompts, and `dip claude:update` also updates Claude Code. `dip codex` uses `--sandbox danger-full-access` inside Docker because the container blocks the user namespaces required by Codex's Linux sandbox.

### Adding mocks with Mockery

We use Mockery v2, the following version should work:

```
go install github.com/vektra/mockery/v2@v2
```
