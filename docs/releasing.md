# Releasing Drizzle ERD

Push a tag from a commit on `main`:

```sh
git tag erd-v0.1.0
git push origin erd-v0.1.0
```

`.github/workflows/erd-release.yml` runs the tests, builds Linux, Windows and macOS, and publishes a GitHub release. You
can also start it from the Actions tab. The tag is the version: nothing else has to be edited.

- **Test release:** a suffix, as in `erd-v0.2.0-rc.1`, makes a prerelease. Installers and installed copies skip it.
- **macOS comes later:** Linux and Windows are published first, and macOS joins the same release when it is built. If only
  macOS fails, use **Re-run failed jobs**.
- **The repository has to be public.** The installers and the updater read its releases without signing in.

## What a release holds

| File | For |
| --- | --- |
| `drizzle-erd-linux-amd64` | `install.sh` and the updater |
| `drizzle-erd_<version>_amd64.deb` | Debian and Ubuntu, by hand |
| `drizzle-erd-windows-amd64.exe` | `install.ps1` and the updater |
| `drizzle-erd-darwin-universal.zip` | `install.sh` and the updater |
| `SHA256SUMS` | Every download is checked against it |
| `<file>.sig` | Only once signing is on |

The macOS app has no Apple signature and the Windows program no certificate, so both systems warn about a copy downloaded
in a browser.

## How updates work

A released copy looks for a newer `erd-v` release when it starts and every six hours. If there is one, a button appears in
the status bar. Nothing is downloaded until it is clicked, and restarting is refused while there are unsaved changes. A
copy that may not replace itself, such as one from the `.deb`, opens the release page instead. Dev builds never look.

## Sign updates

Without a key, a download is checked against `SHA256SUMS` from the same release. That catches a broken download, but not
someone who can change the release. With a key, installed copies refuse anything not signed with it. To turn it on:

```sh
cd apps/erd
go run ./cmd/release-sign keygen internal/updater/updater-public-key.txt ~/drizzle-erd-updater.key
```

1. Save the contents of `~/drizzle-erd-updater.key` as the repository secret `UPDATER_SIGNING_KEY`, keep a copy in a
   password manager, and delete the file.
2. Commit `updater-public-key.txt`.

From then on a release stops if the secret is missing. If the key is lost, installed copies can no longer update and have
to be installed again.
