# WinGet manifests

TamuMux publishes WinGet 1.6+ **split manifests** on each GitHub Release for submission to [microsoft/winget-pkgs](https://github.com/microsoft/winget-pkgs).

## Generate locally

```bash
VERSION=1.2.3 INSTALLER_SHA256=<sha256-of-setup-exe> \
  packaging/winget/generate-manifests.sh
```

Or:

```bash
packaging/winget/generate-manifests.sh 1.2.3 <installer-sha256>
```

Optional environment variables:

- `REPO` — GitHub `owner/repo` (default: `Jeelo-byte/tamumux`)
- `OUT_DIR` — output directory for YAML files (default: `packaging/winget/rendered`)

Outputs:

| File | Role |
|------|------|
| `Jeelo-byte.TamuMux.yaml` | Version manifest |
| `Jeelo-byte.TamuMux.installer.yaml` | Inno Setup installer (`Scope: user`) |
| `Jeelo-byte.TamuMux.locale.en-US.yaml` | Metadata and `ReleaseNotesUrl` |
| `winget-manifests-${VERSION}.tar.gz` | Archive attached to GitHub Releases |

## Submit to winget-pkgs

1. Download `winget-manifests-<version>.tar.gz` from the release (or use files from `rendered/`).
2. Create a PR under `manifests/j/Jeelo-byte/TamuMux/<version>/` with the three YAML files.
3. Validate with `winget validate --manifest <folder>` before opening the PR.

The installer URL points at:

`TamuMux-Setup-${VERSION}-windows-amd64.exe`

with `InstallerType: inno` and the release asset SHA-256.