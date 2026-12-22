# Contributing

Bug reports, capture recipes and focused improvements are welcome. Open an
[issue](https://github.com/llm-measurement/fleetdiff/issues/new/choose) for a behavior
change, and include a synthetic example and the result you expected. Report
vulnerabilities through [Security](SECURITY.md), not a public issue.

Keep changes focused, preserve existing privacy and accounting rules, and add
tests for changed behavior. Before opening a pull request, run:

```sh
go test -race ./...
go vet ./...
```

Linux CI also compares the built CLI's exit status, stdout and stderr with Docker
bridge networking and `--network none`. This uses the existing synthetic fixtures
and a locally built `FROM scratch` image, run by its immutable image ID. With
Go 1.26.12, Docker and jq available, reproduce it from the repository root:

```sh
mkdir -p bin/offline
CGO_ENABLED=0 GOOS=linux go build -o bin/offline/fleetdiff ./cmd/fleetdiff
tar -czf bin/offline/fleetdiff.tar.gz -C bin/offline fleetdiff
sh scripts/restricted-smoke.sh bin/offline/fleetdiff.tar.gz "linux/$(go env GOARCH)"
```

## Signed and signed-off commits

Every pull-request commit needs both:

- A cryptographic signature that GitHub verifies, to establish commit provenance.
- A `Signed-off-by: Name <email>` trailer matching the commit author's name and
  email. This records your certification under the
  [Developer Certificate of Origin](https://developercertificate.org/) that you
  have the right to contribute the work under this project's Apache-2.0 license.

A signature and a sign-off serve different purposes; neither replaces the other.
The `commit-signatures-trusted` and `dco-trusted` checks name every failing commit.
A passing final commit does not cover earlier commits. The DCO check exempts only
GitHub's own verified branch-update merge commits; ordinary merges and bots still
need sign-offs.

The trusted checks use read-only GitHub API data and the base branch's workflow;
they never check out or execute pull-request code. Their regression suite runs
separately as `trusted-api-tests` on the pull request.

### Maintainer squash messages

The squash commit needs its own correctly formatted sign-off. When supplying a
custom merge message with the GitHub CLI, use `--body-file` with a real blank
line before the author-matched `Signed-off-by` trailer. A literal `\n` inside a
quoted shell argument is not a newline and is not a valid trailer separator.

After merging, verify GitHub's **Verified** signature and inspect the parsed
trailers before treating the merge record as complete:

```sh
git show -s --format=%B MERGED_SHA | git interpret-trailers --parse
```

### Set up SSH signing

Use Git 2.34 or later. Use an existing signing key or create one with a passphrase;
do not overwrite an existing key:

```sh
ssh-keygen -t ed25519 -C "your-verified-email@example.com" -f "$HOME/.ssh/id_ed25519_signing"
eval "$(ssh-agent -s)"
ssh-add "$HOME/.ssh/id_ed25519_signing"
```

Add the contents of `~/.ssh/id_ed25519_signing.pub` to GitHub under **Settings >
SSH and GPG keys > New SSH key**, choosing **Signing key**. Upload only the public
`.pub` file; a key registered only for authentication is not enough.

From this repository, configure your author identity and signing. Use an email
verified on GitHub; your GitHub-provided no-reply email also works.

```sh
git config --local user.name "Your Name"
git config --local user.email "your-verified-email@example.com"
git config --local gpg.format ssh
git config --local user.signingkey "$HOME/.ssh/id_ed25519_signing.pub"
git config --local commit.gpgsign true
git commit -s -S -m "Describe the change"
```

`-s` adds the DCO trailer; `-S` creates the cryptographic signature. GPG signatures
verified by GitHub are also accepted. Read the DCO before signing off.

### Fix your own commits

For the latest commit, use `git commit --amend -s -S --no-edit`. For a branch
containing only your own contributions, fetch the current base and re-sign it:

```sh
git fetch origin
git rebase --force-rebase --signoff --gpg-sign origin/main
git push --force-with-lease
```

The rebase command rewrites commits even when the branch is already up to date.
These commands change commit IDs. Coordinate before rewriting a shared branch.
Use the name and email matching your commit author identity, and ask other authors
to fix their own commits; do not add their certification for them. After pushing,
confirm **Verified** on each commit and passing `commit-signatures-trusted` and
`dco-trusted` checks. Both checks reject incomplete API results, including PRs
over 250 commits.

See GitHub's [SSH signing setup](https://docs.github.com/en/authentication/managing-commit-signature-verification/telling-git-about-your-signing-key#telling-git-about-your-ssh-key),
[adding an SSH signing key](https://docs.github.com/en/authentication/connecting-to-github-with-ssh/adding-a-new-ssh-key-to-your-github-account),
and [signing commits](https://docs.github.com/en/authentication/managing-commit-signature-verification/signing-commits).
