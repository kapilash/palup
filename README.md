# palup

A small, standalone Go toolchain manager for PAL verification tools.
The developer preview downloads pinned C# source, builds and caches its packages,
provisions a pinned native F*/Pulse/Z3 bundle, checks the installation, and runs
`palcs`. It does not edit consumer projects.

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
The first install downloads a checksummed source snapshot at
[`FStarLang/pal-csharp` commit `108e16e`](https://github.com/FStarLang/pal-csharp/tree/108e16e03cb8cb3af7d5496aa30745f6758d0678),
builds the tool and annotations as `0.0.0-preview.108e16e`, then installs them
with F* `nightly-2026-12-10` and bundled Z3 `5.3.0`. Packages are cached for reuse.
Building restores dependencies using your normal user-level NuGet settings, so
the first install needs access to GitHub and your configured package sources.
On an unconfigured machine, NuGet normally uses nuget.org. Git is not required.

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

This verifies the explicit file, not its `.csproj`. An ordinary C# project build
still needs the annotations package reference. `install` and `doctor` print the
retained local package-feed path; they do not add references or a local .NET tool
manifest. Project initialization is outside this preview.

Versions coexist. If more than one is installed, select explicitly:

```sh
./palup run csharp --version 0.0.0-preview.108e16e -- verify Identity.cs
```

This also applies if you installed the earlier `0.0.0-local.1` preview alongside
the new source-built version.

There is no implicit upgrade, global "latest" selection, or project pin file yet.
Repeating a source installation reuses the validated installation without
rebuilding. Reusing an installed version number for different package contents
is rejected.

### Optional local feed

For development against another compatible C# checkout, a local feed can still
override source bootstrapping:

```sh
./palup install csharp --feed ./feed --version 0.0.0-local.1
```

`--feed` requires an explicit exact version and a trusted, flat directory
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
Linux x64. Native macOS and Windows validation is still pending.

## Development

```sh
go test -race ./...
go vet ./...
```

Tests use local HTTP servers and fake subprocesses; they do not download F* or
require .NET. CI runs them on Linux, macOS, and Windows.

The release catalog and installation metadata are separate from the C# adapter
and operating-system effects. PAL-Go verification is a future goal: **this
implementation is not formally verified**. Neither PAL-Go nor `vdag` is a build
or runtime dependency.
