# Contributing to Strongroom

Thank you for your interest in contributing! This guide covers everything you need to get started.

## Before You Start

- **Bug fixes**: Open an issue first (or find an existing one), then submit a PR referencing it.
- **New features**: Open a feature request issue and **discuss with maintainers before writing code**. This avoids wasted effort on features that may not align with the project direction.
- **Small improvements** (typos, docs, minor refactors): Go ahead and open a PR directly.

## Development Setup

[Building Strongroom](docs/BUILDING.md) has the steps. You need Go, Node and a C compiler, but no Azure account: the demo and all tests use a made-up Azure.

### Running Tests

| What | Command | Notes |
|------|---------|-------|
| Go | `go test ./...` | Fast. Always run |
| The page | `npm test` in `frontend/` | Fast. Always run |
| The app in its window | `go test -tags "demo production" .` | Opens windows on your screen for a minute |

CI runs all of them on macOS, Windows and Linux, also as finished packages. A pull request only builds what its files concern: one that only changes documents builds nothing. The check named CI says whether all that the build ran has passed. CodeQL reads every pull request with all its readings, whatever it changes, and `master` only takes one that each of them has reported on and where none has found something in the lines that it changes.

## Development Workflow (TDD Required)

All features and fixes **must** follow Test-Driven Development:

1. **Write a failing test** that demonstrates the expected behavior
2. **Implement** the minimum code to make the test pass
3. **Refactor** if needed, keeping tests green
4. Submit your PR

PRs without tests will not be merged unless the change is purely cosmetic (docs, comments, formatting).

## Commit Conventions

We follow [Conventional Commits](https://www.conventionalcommits.org/):

```
<type>: <short description>

[optional body]

[optional footer]
```

**Types:**
- `feat:` -- new feature
- `fix:` -- bug fix
- `docs:` -- documentation only
- `refactor:` -- code change that neither fixes a bug nor adds a feature
- `test:` -- adding or updating tests
- `ci:` -- CI/CD changes
- `chore:` -- maintenance (dependencies, tooling)

**Examples:**
```
feat: add regex toggle to vault search
fix: az login hangs after browser close on macOS
docs: update README install instructions
test: add fuzzy search unit tests for Levenshtein matching
```

Keep commits atomic -- one logical change per commit.

## Pull Request Process

1. **Fork** the repo and create a branch from `master`
   - Branch naming: `feat/description`, `fix/description`, `docs/description`
2. **Write tests first**, then implement your change
3. **Run the tests** locally: `go test ./...`, and `npm test` in `frontend/`
4. **Push** your branch and open a PR against `master`
5. Fill out the PR template (summary, testing, breaking changes)
6. Wait for CI to pass and a maintainer review

### PR Guidelines

- Keep PRs focused -- one feature or fix per PR
- Don't include unrelated changes (formatting, refactoring) in the same PR
- Update documentation if your change affects user-facing behavior
- Add screenshots/recordings for UI changes
- Reference the issue your PR addresses (`Fixes #123`)

## Code Style

- Go: `gofmt` and `go vet ./...` have nothing to say
- TypeScript: `npx tsc --noEmit` in `frontend/` has nothing to say
- The simplest code that solves the problem. No settings, layers or dependencies for later
- Comments say why, in plain words
- Errors are shown to people, so write them for people

## Architecture Notes

Strongroom is a Go program with a [Wails](https://wails.io) window that shows a React page.

| Folder | What it does |
|--------|--------------|
| `internal/auth` | Sign-in with the browser and through `az`, tenants |
| `internal/azure` | Vaults, their contents, changes, exports, and what Azure's errors mean |
| `internal/egress` | The only way to the network |
| `internal/clipboard`, `internal/store`, `internal/search` | Copying and clearing, settings, finding |
| `internal/policy` | The rules that an organization sets on a computer, and where each system keeps them |
| `internal/update` | Finding and installing newer versions, and who may sign them |
| `internal/app` | What the window can ask for |
| `internal/fakeazure`, `internal/demo` | The made-up Azure for the tests and the demo |
| `frontend` | The page |

Things to keep in mind:

- **The window is not trusted.** It shows text that other people wrote. `internal/app` checks everything that it sends, and secrets only go there when somebody wants to see them.
- **Nothing changes in Azure without a question** in a dialog of the system.
- `internal/` knows nothing about Wails. Only `internal/pressing` does, which presses keys and buttons for the tests.
- The [threat model](docs/threat-model.md) lists every protection with the test that proves it. If your change touches one, update both.
- Why something is the way it is: the code says it in comments and the commits in their messages. If neither does, ask in an issue.
- Coding agents also read [AGENTS.md](AGENTS.md).

## Reporting Issues

- Use the **Bug Report** or **Feature Request** issue templates
- For security vulnerabilities, see [SECURITY.md](SECURITY.md) -- do **not** open a public issue

## Getting Help

- Open a [Discussion](https://github.com/IstvanCsVarga/strongroom/discussions) for questions
- Tag issues with `help-wanted` or `good first issue` for contribution opportunities
