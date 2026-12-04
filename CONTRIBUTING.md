# Contributing

This is a solo project, but it follows the same workflow a team would. The
rules below keep the history easy to read and `main` always releasable.

## Workflow

1. **Open an issue** that describes the change.
2. **Create a branch from `main`** with a prefix that matches the change:

   | Prefix | Use for |
   |---|---|
   | `feat/` | New behaviour |
   | `fix/` | Bug fixes |
   | `refactor/` | Code changes that do not change behaviour |
   | `perf/` | Performance improvements |
   | `test/` | Test-only changes |
   | `docs/` | Documentation |
   | `build/` | Build system, dependencies and tooling |
   | `ci/` | CI workflows |
   | `chore/` | Repository housekeeping |

   Example: `feat/sync-push-endpoint`
3. **Commit in small, focused steps** (see [Commit messages](#commit-messages)).
4. **Rebase on the latest `main`** before opening a pull request:

   ```bash
   git fetch origin
   git rebase origin/main
   ```

5. **Open a pull request** and fill in the template. CI must pass.
6. **Merge with a merge commit** (`git merge --no-ff`, or "Create a merge
   commit" on GitHub). The branch was rebased first, so the history stays
   linear except for one merge commit per branch. Each change can be read,
   and reverted, as one unit.
7. **Delete the branch** after it is merged.

## Commit messages

Commits follow [Conventional Commits](https://www.conventionalcommits.org/):

```text
<type>(<optional scope>): <summary in the imperative mood, lower case, no period>
```

- **Types:** `feat`, `fix`, `refactor`, `perf`, `test`, `docs`, `build`,
  `ci`, `chore`
- **Scopes used in this repository:** `server`, `mobile`, `github`
- Keep the summary under 72 characters. Use the body to explain *why* when it
  is not obvious.
- **Code and its tests go in separate commits:** first the `feat` or `fix`
  commit, then a `test` commit with the same scope.

Examples:

```text
feat(server): add push endpoint for device mutations
test(server): cover duplicate mutation handling
fix(mobile): keep outbox order after an app restart
```

## Before you push

Server:

```bash
cd server
make lint test build
```

Mobile:

```bash
cd mobile
npm run lint && npm run format:check && npm run typecheck && npm test
```

## Definition of done

- [ ] Tests cover the change, in their own `test:` commit
- [ ] Lint, type checks and tests pass locally and in CI
- [ ] Docs are updated if behaviour or setup changed (README, `docs/`, ADRs)
- [ ] `CHANGELOG.md` is updated under **Unreleased**

## Versioning

The project uses [Semantic Versioning](https://semver.org/) and records
changes in [CHANGELOG.md](CHANGELOG.md), following
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/).
