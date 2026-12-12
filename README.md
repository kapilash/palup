# palup

A small, standalone Go toolchain manager for PAL verification tools.
The developer preview installs C# tooling from a local NuGet feed, provisions a
pinned native F*/Pulse/Z3 bundle, checks the installation, and runs `palcs`.
It does not edit consumer projects.

## Build

Requires Go 1.25 or later to build; the resulting executable does not require Go
on the user's machine.

```sh
go install ./cmd/palup
```

The executable is installed in `GOBIN`, or `GOPATH/bin` by default. That directory
must be on your `PATH` to use the commands below.

## C# developer preview

Install the **.NET 10 SDK** first. `palup` detects it but does not install SDKs.

Prepare a trusted, flat local feed containing these two packages with the same
exact version:

```text
FStarLang.PalCSharp.Tool.0.0.0-local.1.nupkg
FStarLang.PalCSharp.Annotations.0.0.0-local.1.nupkg
```

For example, from a compatible `pal-csharp` checkout:

```sh
dotnet pack src/Pal.Tool -c Release -o ./feed -p:PackageVersion=0.0.0-local.1
dotnet pack src/Pal.Annotations -c Release -o ./feed -p:PackageId=FStarLang.PalCSharp.Annotations -p:PackageVersion=0.0.0-local.1
```

The compatibility baseline is the packaged workflow at
[`FStarLang/pal-csharp` commit `108e16e`](https://github.com/FStarLang/pal-csharp/tree/108e16e03cb8cb3af7d5496aa30745f6758d0678):
F* `nightly-2026-12-10` with bundled Z3 `5.3.0`. Packages built from another revision
must accept that same toolchain; `palup` runs `palcs setup` before publishing an
installation. This check is not a guarantee of compatibility for every proof.
The feed packages are supplied by you; their recorded hashes detect subsequent
changes, not publisher authenticity.

```sh
palup install csharp --feed ./feed --version 0.0.0-local.1
palup doctor csharp
```

From a directory containing annotated C#:

```sh
palup run csharp -- verify Identity.cs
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
palup run csharp --version 0.0.0-local.1 -- verify Identity.cs
```

There is no implicit upgrade, global "latest" selection, or project pin file yet.
Reinstalling the same version from identical packages is idempotent. Reusing an
installed version number for different package contents is rejected.

## Storage and integrity

The default per-user data directory is:

| Platform | Directory |
|---|---|
| Linux | `$XDG_DATA_HOME/palup`, or `~/.local/share/palup` |
| macOS | `~/Library/Application Support/palup` |
| Windows | `%LOCALAPPDATA%\palup` |

Set `PALUP_HOME` to use another directory, including for isolated CI runs.
Nothing is added to shell profiles or the system `PATH`.

F* archive SHA256 digests are compiled into the release catalog, sourced from the
upstream GitHub release assets. Downloads are verified before extraction; archive
writes are confined to staging. Complete bundles, including Pulse and Z3, are
retained and shared across C# versions that use the same pinned artifact.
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
