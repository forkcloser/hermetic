# hermetic

A project declares every binary and archive it needs in one manifest; hermetic
provides exactly those, pinned by digest and authenticated against the publisher the
manifest names, and runs the project's commands with them and nothing else.

This branch is the next generation, designed from scratch and not built on aqua. The
released hermetic, built on aqua, lives on `main`.

- [docs/REQUIREMENTS.md](docs/REQUIREMENTS.md): what hermetic is for and what a user
  can rely on.
- [docs/DESIGN.md](docs/DESIGN.md): how it is built, and in what order.

## What runs today

The design's first slice, and the part of its second that writes a lock from a URL
pattern: a manifest is resolved into a lock, the lock is installed by digest, and a
command runs sealed. It runs a project's recipes on macOS; Linux is built and
linted for, and was not run.

```
hermetic lock                      resolve the manifest into the lock
hermetic install                   fetch what the lock names for this host
hermetic exec [--explain] -- …     run a command in the sealed environment
hermetic list                      the project's tools, and what each gives up
hermetic show <tool>               everything the manifest and the lock say of one
hermetic which <name>              the file a name runs
hermetic path <tool>               the directory a tool is unpacked in
hermetic root                      where hermetic keeps its files
hermetic version
```

```toml
# .hermetic/hermetic.toml
schema = 1
platforms = ["darwin/arm64", "linux/amd64"]
path = ["{project}/.build/bin"]
env = { TMPDIR = "{project}/.build/tmp" }
pass-env = ["GITHUB_TOKEN"]
requires = { hermetic = ">= 0.3.0" }

[tools.just]
source = "https://github.com/casey/just/releases/download/{version}/just-{version}-{arch}-{os}.tar.gz"
version = "1.59.0"
unpack = "tar.gz"
provides = { just = "just" }
names.os = { darwin = "apple-darwin", linux = "unknown-linux-musl" }
names.arch = { arm64 = "aarch64", amd64 = "x86_64" }
opt-out.authenticity = "this build verifies no evidence"
opt-out.tls-pq = "github.com refuses the hybrid key exchange"
```

`HERMETIC_HOME` names one directory for everything hermetic keeps. Unset, hermetic
uses the operating system's own places for an application's configuration and
data.

What is there, and holds:

- A lock records, per tool and platform, the URL, digest, size, the digest of the
  unpacked tree and the path of each name. Installing and running compute nothing.
- A file is held to its digest and size; a tree to its digest. A store restored
  from elsewhere is checked against its names before use.
- An entry of the store is on disk before the store records it, and an archive
  unpacks within a size and a count of entries.
- Of several processes that want one missing tool, one fetches it. What a killed
  one leaves is removed the next time nobody is writing.
- `hermetic` is a name in the environment it builds, for the same root and
  project: a recipe run under `exec` calls `hermetic which`, `path` or `lock`.
- A stale or missing lock stops `install` and `exec`, naming the tool and the
  command that resolves it.
- The environment of a command is built, not inherited: `exec --explain` lists each
  variable and the layer that let it in, without the values taken from the caller.
- `PATH` is the project's tools, then the directories of the project its manifest
  adds, then the operating system's own. A directory outside the project cannot be
  added.
- A manifest that says `requires.hermetic` is refused by an earlier hermetic, which
  names the release to install.
- Every connection is TLS 1.3 with the post-quantum hybrid key exchange; a tool
  gives the hybrid up by name, and TLS 1.3 never.
- An unknown `HERMETIC_` variable, an unknown manifest key, an archive entry that
  leaves its tree: refused.

What is not there:

- **No evidence is verified.** A tool is locked only when its entry says
  `opt-out.authenticity`, and refused otherwise. Signatures, attestations and
  provenance are the next thing to build.
- No links, no `allow`, no launcher: a tool runs through `hermetic exec`.
- No registries, no forge client, no version listing: `source` is an https URL
  pattern, and `update`, `add` and the cooldown do not exist.
- `tar.gz`, `tar.xz`, `tar.bz2`, `tar.zst`, `zip` and single-file assets unpack;
  nothing else does. A hard link in an archive is refused. Unpacking is bounded in
  bytes written and in entries, not in memory: an xz or zstd archive makes its
  reader allocate the window it declares.
- No host requirements are recorded.
- A description is one URL pattern for every platform: no `{ext}` or `{exe}`, no
  per-platform override, no file that answers to several names. A tool whose
  Windows asset is packed or named differently cannot list a Windows platform.
- No includes, locations, policy, host configuration, mirrors or global manifest.
  The caller's variables pass by the names in `pass-env` only: there is no host
  pass-list and no profile for a CI system.
- The operating system's directories are always on the sealed `PATH`.
- One `hermetic lock` writes at a time; one that waits does not say for whom.
- hermetic's own failures all exit 1: there is no status per kind of error yet.
- No index is written: it is what the launcher reads, and there is none.
- Nothing is ever removed from the store but what a dead writer left: no pruning.
- On Windows, an entry restored from elsewhere is checked, then recorded as
  checked, without being flushed to disk first: a read-only file cannot be.
- Windows: everything builds for it; nothing here was run on it, and a name in the
  tools directory has no `.exe`.

## Layout

```
cmd/hermetic         the executable
internal/cli         the command line; the only package that prints
internal/prepare     a lock and a host to a directory of tools
internal/resolve     a manifest to a lock
internal/project     a directory's project, within its repository
internal/run         hand the process over to a command
internal/fetch       the one door to the network
internal/lockfile    the lock: read, write, stale or not
internal/manifest    the manifest: read, strictly
internal/store       blobs and trees by digest
internal/seal        the sealed environment, a pure function
internal/root        hermetic's variables, and every path under the root
internal/platform    what a package is built for
internal/digest      how content is named
```

Each package imports only those below it in this list.
