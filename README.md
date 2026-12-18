# palup

A small, standalone Go toolchain manager for PAL verification tools.
The developer preview resolves the latest `olympus/nightly-YYYY-MM-DD` C# source tag,
builds and caches its packages, provisions the matching native F*/Pulse/Z3 nightly
bundle, initializes existing C# projects, and runs `palcs` with a portable project pin.

## Download

Prebuilt binaries are available from [GitHub Releases](https://github.com/kapilash/palup/releases)
as a convenience for developer-preview users. **Go is not required to run them.**
Choose the asset for your OS and architecture (`amd64` means x64; `darwin` means
macOS), rename it to `palup` or `palup.exe`, and place it in a directory on `PATH`.
On macOS and Linux, make it executable with `chmod +x palup`.
The C# toolchain still requires the **.NET 10 SDK**.

> [!IMPORTANT]
> These are developer-preview convenience builds. macOS binaries are not signed
> with an Apple Developer ID or notarized, and Windows binaries are not
> Authenticode-signed. Your OS may warn about or block them. 

Only run a binary if you trust its source:

- **macOS:** After attempting to run it, you may be able to approve that specific
  binary in **System Settings > Privacy & Security > Open Anyway**.
  See [Apple's guidance](https://support.apple.com/en-us/102445).
- **Windows:** For an unrecognized-app SmartScreen warning, **More info > Run
  anyway** may be available. Smart App Control or organization policy may prevent
  an override.

If you prefer not to approve an unsigned download, build from source as described below.

## Build

Requires Go 1.25 or later to build; the resulting executable does not require Go
on the user's machine.

```sh
go build ./cmd/palup
```

This silently writes `palup` (`palup.exe` on Windows) in the current directory;
`GOPATH` and `GOBIN` do not need setting. Examples below use `./palup`; in Windows
PowerShell use `.\palup.exe` instead.

Alternatively, `go install ./cmd/palup` installs to `GOBIN`, or `GOPATH/bin` by
default. Put that directory on `PATH` to invoke it as `palup`.

## C# developer preview

```sh
./palup install csharp
./palup doctor csharp
```

No manual repository clone, `dotnet pack`, `--feed`, or `--version` is needed.
The first install resolves the latest `olympus/nightly-YYYY-MM-DD` tag from
[`FStarLang/pal-csharp`](https://github.com/FStarLang/pal-csharp), builds the tool
and annotations as `0.0.0-nightly.YYYYMMDD`, reads `tools/fstar-version.txt` from
that checkout, and installs the matching F* nightly bundle (with bundled Z3) from
[`FStarLang/FStar-nightly`](https://github.com/FStarLang/FStar-nightly) using the
upstream SHA-256 release asset digest. Packages and F* bundles are cached for reuse.
Building restores dependencies using your normal user-level NuGet settings, so
the first install needs access to GitHub and your configured package sources.
On an unconfigured machine, NuGet normally uses nuget.org. Git is not required.
Set `GITHUB_TOKEN` (or `GH_TOKEN`) if you need authenticated GitHub API requests.

To install a specific nightly or override the F* nightly version:

```sh
./palup install csharp --version 0.0.0-nightly.20261218
./palup install csharp --fstar nightly
./palup install csharp --fstar nightly-2026-12-16
```

The **.NET 10 SDK** is required. If it is missing, `palup` stops before downloading
anything and prints the [official .NET 10 download page](https://dotnet.microsoft.com/download/dotnet/10.0).
Choose the **SDK**, not just the runtime, for your OS and architecture. After
installation, open a new terminal and rerun the command. `palup` does not install
or change system SDKs. Source builds select a stable .NET 10 SDK even when newer
SDK major versions are also installed.

### Corporate NuGet configuration

Source builds do not force nuget.org or replace your user-level package sources.
If your company uses an approved mirror, configure it through NuGet as usual.
To use a particular project or company configuration file, pass it explicitly:

```sh
./palup install csharp --nuget-config /path/to/NuGet.Config
```

In PowerShell:

```powershell
.\palup.exe install csharp --nuget-config 'C:\path\to\NuGet.Config'
```

Builds run in a temporary source directory, not your project's directory, so
project-local configuration must be supplied explicitly. NuGet handles
authentication through your existing configuration and credential providers.
`palup` does not embed credentials, add a public-feed fallback, or change the
company configuration. This option affects dependency restore when packages need
building; it does not force a rebuild of a valid cached installation.
`--feed` supplies already-built packages instead and cannot be combined with
`--nuget-config`.

### Initialize an existing project

With `palup` on `PATH`, run this from your project's directory (otherwise use
the absolute path to your built executable):

```sh
palup init csharp --project MyApp.csproj
dotnet build
palup run csharp -- verify Identity.cs
```

Install the toolchain first. Use an SDK-style project declaring
`TargetFramework` or `TargetFrameworks`. `init` selects the installed version, adds the
matching `FStarLang.PalCSharp.Annotations` reference using `dotnet add package`,
and restores it from the retained local packages alongside your existing NuGet
sources. Other dependencies still use your configured sources. An explicit
`--nuget-config PATH` is also supported; no NuGet configuration is rewritten.
Package-source mapping policies may require explicitly allowing the local PAL
package source.

`--project` can be omitted when the current directory contains exactly one
`.csproj`. `init` does not scaffold projects or search recursively. With several
installed versions and no project pin, select one with `--version VERSION`.
The explicit project's directory determines pin lookup, even when you invoke
`init` from elsewhere.

Commit the resulting `.palup.json` with the project:

```json
{
  "schema": 1,
  "tools": {
    "csharp": {
      "version": "0.0.0-nightly.20261218",
      "fstar": "nightly-2026-12-16",
      "z3": "5.3.0"
    }
  }
}
```

The pin contains versions, not machine paths, feeds, or credentials.
`install`, `doctor`, and `run` use the nearest `.palup.json` in the current
directory or its ancestors. A missing pinned installation must be installed;
an unsupported pin or conflicting `--version` is an error, never a fallback
or implicit upgrade. A teammate can run `palup install csharp` from the pinned
project; custom versions still require the appropriate `--feed`.

Repeating `init` leaves project and pin files unchanged when already configured.
An existing ancestor pin is reused, preserving entries for other languages.
Conflicting annotations versions, duplicates, or references inconsistent across
declared configurations/frameworks are rejected. For central package management,
add the matching reference and central package version yourself before `init`;
palup does not edit shared `Directory.Packages.props` files.

If package addition or restore fails, palup rolls back its `.csproj` edit and
does not publish the pin. Restore-generated `obj` files and downloaded packages
may remain. Concurrently changed files are not blindly overwritten; this is not
a crash-atomic multi-file transaction.

Initialization does **not** register `dotnet palcs` or create a .NET tool
manifest. Continue using `palup run csharp -- ...` to select the pinned F*
environment. `palup run csharp -- setup` checks that setup; `init` prepares the
consumer project.

### Verify C# files

From a directory containing annotated C#:

```sh
./palup run csharp -- verify Identity.cs
```

`run` launches the installed managed entry point directly, supplying its pinned
`PALCS_FSTAR` and `FSTAR_HOME`. It preserves the working directory, arguments,
standard streams, and normal child exit code. Inherited F*/Z3 environment
overrides are cleared for this process only.

For example, `Identity.cs` can contain:

```csharp
using PalLang;

public static class Example
{
    [Ensures("Result == x")]
    public static int Identity(int x) => x;
}
```

This verifies the explicit file, not its `.csproj`. Use `init` to add the
annotations reference needed for an ordinary C# build. `install` and `doctor`
alone do not edit project files.

Versions coexist. Without a project pin, select explicitly if more than one
is installed:

```sh
./palup run csharp --version 0.0.0-nightly.20261218 -- verify Identity.cs
```

### Managing installations and garbage collection

List installed C# versions and F* toolchains (including any unreferenced bundles):

```sh
./palup list
```

Uninstall older C# versions and reclaim unreferenced F* toolchains, cached feeds,
and download archives (preserving `cache/nuget`):

```sh
./palup uninstall csharp --version 0.0.0-nightly.20261210 --gc
./palup uninstall csharp --all --gc
./palup gc --dry-run
./palup gc
./palup install csharp --gc
```

### Updating `palup` itself

Release builds can check for and apply updates from GitHub Releases (verifying
the upstream SHA-256 asset digest and smoke-testing `--version` before replacing
the binary):

```sh
palup self update --check
palup self update
```

On Windows, the running executable is renamed to `palup.exe.old` during the swap
and cleaned up automatically on the next invocation. Local `dev` builds refuse
to self-update unless `--force` is passed.

There is no implicit upgrade or global "latest" selection.
Repeating a source installation reuses the validated installation without
rebuilding. Reusing an installed version number for different package contents
is rejected.

### Optional local feed

For development against another compatible C# checkout, a local feed can still
override source bootstrapping:

```sh
./palup install csharp --feed ./feed --version 0.0.0-local.1
```

`--feed` requires an exact version (from `--version` or a project pin) and a trusted, flat directory
containing both matching packages:

```text
FStarLang.PalCSharp.Tool.0.0.0-local.1.nupkg
FStarLang.PalCSharp.Annotations.0.0.0-local.1.nupkg
```

For example, from a compatible `pal-csharp` checkout:

```sh
dotnet pack src/Pal.Tool -c Release -o ./feed -p:PackageVersion=0.0.0-local.1
dotnet pack src/Pal.Annotations -c Release -o ./feed -p:PackageId=FStarLang.PalCSharp.Annotations -p:PackageVersion=0.0.0-local.1
```

These packages must accept the same pinned F*/Z3 toolchain. `palup` runs
`palcs setup` before publishing any installation, but that is not a compatibility
guarantee for every proof. For supplied local packages, recorded hashes detect
subsequent changes, not publisher authenticity.

## Storage and integrity

The default per-user data directory is:

| Platform | Directory |
|---|---|
| Linux | `$XDG_DATA_HOME/palup`, or `~/.local/share/palup` |
| macOS | `~/Library/Application Support/palup` |
| Windows | `%LOCALAPPDATA%\palup` |

Set `PALUP_HOME` to use another directory, including for isolated CI runs.
Nothing is added to shell profiles or the system `PATH`.

Source-snapshot and F* archive SHA256 digests are compiled into the release
catalog; F* digests come from upstream GitHub release assets. Downloads are
verified before extraction; archive writes are confined to staging. Source builds
run in temporary directories, using a private NuGet dependency cache under
`PALUP_HOME`. Completed package feeds are checksummed and cached per platform and
source snapshot. Complete F* bundles, including Pulse and Z3, are retained and
shared across C# versions that use the same pinned artifact.
Validated staging directories are published by directory rename; unfinished
staging directories are never selected.

`doctor` checks recorded package and executable hashes, exact F*/Z3 versions,
and `palcs setup`. It does not rehash every extracted support-library file.
Damaged installations are rejected rather than overwritten automatically.

Catalog targets: Windows x64, macOS ARM64/x64, and Linux ARM64/x64. Having a bundle
in the catalog does not establish that it runs on every OS release or Linux
distribution. Real verification must be exercised on each supported target;
cross-compilation alone is not that evidence.

End-to-end installation and successful/failing C# proofs have been exercised on
Linux x64 and reported working on native macOS and Windows. Project initialization
has been exercised end to end on Linux; its native macOS/Windows check remains.

## Development

```sh
go test -race ./...
go vet ./...
```

Tests use local HTTP servers and fake subprocesses; they do not download F* or
require .NET. CI runs them on Linux, macOS, and Windows.

### Local PAL-Go dogfooding

The installer uses `internal/archivebudget.Admit` for regular entries and tar
links. This pure Go core has PAL-Go contracts proving, for every `int64` input:
accepted reservations stay within 4 GiB and 200,000 entries, accounting is exact
and cannot overflow, invalid sizes/states are rejected, and rejection preserves
the previous accounting. Zero-byte entries still consume an entry slot.

With compatible local PAL-Go and F*/Pulse installations, run from this repository:

```sh
FSTAR_HOME=/path/to/FStar go run ./tools/verify -palgo-root ../pal-go
```

In PowerShell:

```powershell
go run ./tools/verify -palgo-root ..\pal-go -fstar-home C:\path\to\FStar
```

Without `-fstar-home` or `FSTAR_HOME`, the runner uses `pal-go/tools/fstar`.
This is an opt-in developer check, not a new `palup` subcommand. It builds the
local translator, verifies the required PAL-Go arithmetic/sequence support, and
verifies the actual installer core with `-no-trusted` and Z3 resource limit 10.
It then removes the cumulative-size protection in a generated copy: that copy
must still compile and translate, but Pulse must reject its postcondition.
Missing tools, translation failures, and unrelated F* failures do not count as a
successful negative test.

Generated Pulse, separate proof caches, the proof-only Go workspace, and
`negative.log` are retained in the printed `bin/proof/run-*` directory. The
workspace resolves PAL-Go's specification vocabulary without changing either
repository's `go.mod` or adding a runtime dependency. The runner does not download
F* or install Go dependencies into this module; building PAL-Go may restore its
own declared dependencies.

The gate has been exercised locally with PAL-Go `970d357` and F*
`0046fcd93e04e936c7a629459e36b427d7e4a04a`. Do not assume the separately pinned
C# nightly is compatible with every PAL-Go checkout. The Go runner avoids a Bash
dependency, but native macOS/Windows proof runs have not yet been exercised.

**Only the extraction-accounting core is formally verified.** Archive parsing,
filesystem confinement, link handling, hashing, downloads, and the integration
with I/O remain outside this proof. Ordinary Go tests cover the integration;
normal builds and CI do not require PAL-Go or F*. Neither PAL-Go nor `vdag` is a
build or runtime dependency of `palup`.
