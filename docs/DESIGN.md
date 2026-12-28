# hermetic: design

How hermetic is built to meet [REQUIREMENTS.md](./REQUIREMENTS.md). This document
fixes what is expensive to change once code depends on it: the files and their
formats, the components and their contracts, the libraries, and the order of
construction. Each decision is numbered (**D1**…) so that it can be argued and
changed by name.

## Shape

hermetic is two executables built from one Go module, and a directory.

- **`hermetic`** is the command line: everything that reads a manifest, talks to a
  network, verifies evidence or writes a file.
- **`hermetic-launch`** is the launcher behind every link. It finds the project,
  reads what `hermetic` prepared, builds the environment and hands over to the tool.
  Beyond the Go standard library it links two file packages of ours (D3).
- **The root** (`HERMETIC_HOME`) holds everything either of them reads or writes.

There is no Go library surface: every package is internal. The contract with the
world is the CLI and its `--json` output, the manifest, lock and registry formats,
the exit codes, and the root's layout where REQUIREMENTS.md names it.

```
        people                    hermetic                       hermetic-launch
          │                          │                                 │
   hermetic.toml ──────────►  resolve ─► verify                        │
   (decisions)                   │         │                           │
                                 ▼         ▼                           │
                            hermetic.lock (facts)                      │
                                 │                                     │
                                 ▼                                     │
                    install ─► store ─► prepare ──► index ────────────►│
                                 ▲          │       (per project)      ▼
                                 │          └─► env directory ──► the tool, sealed
                               fetch
```

Three kinds of file, three writers, no overlap:

| File | Says | Written by |
|---|---|---|
| manifest | what the project decides | people, and `add`/`update`/`remove` for them |
| lock | what hermetic resolved and verified | `lock`, `add`, `update`, `remove` |
| index | what a name runs, in one checkout, now | `install`, `allow`, the cold path |

## Decisions that shape everything

- **D1. Decisions and facts live in different files.** The manifest holds what a
  person decided; the lock holds what hermetic derived. A manifest entry for a
  registry-described tool is a source, a version and whom to trust. Three things
  follow. A change of trust is always a diff in the file people write, never a line
  among digests. The lock is rewritten whole, in canonical form, so only the manifest
  needs byte-preserving edits. And a bot's bump, a merge conflict and a hand edit are
  all the same state, a stale lock, with the same fix, `hermetic lock`.
- **D2. The lock holds concrete answers, not patterns.** Per platform: the URL, the
  digest, the size, how it unpacks, the digest of the unpacked tree, the provided
  names with their paths. `install`, `exec` and the launcher never expand a template
  or read a description; only `lock` and `update` do. What runs every day is the
  simplest code, and it cannot disagree with what was verified.
- **D3. The launcher is its own executable.** It runs for every typed `cat`. A Go
  program runs the initialisers of every package linked into it before `main`, so a
  launcher sharing a binary with the verifier would pay for, and be exposed to, the
  verifier's whole dependency tree on every call. `hermetic-launch` links the
  standard library, and of what is not, only `go.farcloser.world/xos` and
  `go.farcloser.world/filesystem`: file primitives of ours that link the standard
  library alone themselves. A test asserts its dependency list, theirs included.
  It opens and reads its files through `xos`, as hermetic does everywhere, so
  that on Windows a file one process has open can still be replaced by another:
  the index a launcher is reading, by the hermetic that writes it anew.
  When it cannot answer from the index, it runs `hermetic` and lets it decide.
- **D3b. The launcher is told its root; it does not compute it.** It has to be
  told which hermetic to ask, so it is told the rest in the same file, and reads
  no variable to find it. (`root` reads the platform's directories through
  `filesystem`, which the launcher may link: it could compute the root, and
  does not need to.) `allow` writes `launch.json` in
  the data directory, beside `bin/` and `libexec/`: the state directory, the links
  directory, the root's one directory when it has one, and the hermetic that wrote
  it. The launcher finds the file from its own, reading no variable to do so. A
  caller whose `HERMETIC_HOME` names another root is not answered from this one's
  index: the launcher asks hermetic, which reads the root the caller names. It says
  which links directory the name was typed through, its own root's: where the root
  the caller names runs nothing of that name, the name is the next command after
  that directory, the named root's own links being possibly nowhere on `PATH`.
- **D4. hermetic owns its store, on the fleet's parts.** The store commits finished,
  checked, read-only entries, and trees as well as files. primordium's cache is a
  different component: it needs the digest before the first byte, where `lock`
  downloads content whose digest it does not know yet; its usual read hands out a
  download still in progress, before it is checked; it trusts an entry by its
  name, where a restored store is checked (D5); its entries are safe only while a
  live process holds a lock on them, where hermetic replaces itself with the
  tool; and it has no unpacked trees. What the two share is underneath: the digest
  type, which the store takes from `integrity`, and the file locks, which are
  `filesystem`'s. A lock is on a file the store makes, never on a directory. The store
  is an internal package; its blob half is the part a cache could later be built
  on.
- **D5. Everything a cached store could change is pinned in the lock.** The lock
  records the digest of the unpacked tree, not only of the archive, and the store
  keeps its "verified here" marks outside what a CI cache restores. A restored entry
  with no mark is hashed against the lock before use (S3). A poisoned cache then
  fails by digest, and the cost is one hashing pass per restored entry.
- **D6. People edit the manifest; commands exist for what needs resolving.** `add`,
  `update`, `remove` and `lock` exist because they resolve and verify. Locations,
  `env`, `path`, includes, registries and the cooldown are plain values with no
  command: every command validates the manifest against its schema first and names
  the line at fault.
- **D7. One root, one directory.** `HERMETIC_HOME` names it, and no part of it lives
  elsewhere, so a second principal is one variable and a sandbox is one rule. Unset,
  the root is laid over the platform's per-user directories (below). A directory
  in which the aqua-based hermetic kept its files is refused as a root, with the
  command that removes it: the two share no file, and nothing is migrated.

## The root

```
$HERMETIC_HOME/
  config.toml                 host configuration (H7)
  policy.toml                 the principal's policy (P1)
  hermetic.toml, .lock        the global manifest (R11)
  bin/                        links: one launcher per declared name (R4)
  libexec/hermetic-launch     the launcher the links point at
  launch.json                 the root, as the launcher is told it (D3b)
  store/
    blobs/sha256/<aa>/<digest>      files as downloaded
    trees/sha256/<aa>/<digest>/     archives unpacked; the digest is the tree's
    locks/                          one lock file per digest in flight
  verified/                   marks for entries this root verified; never cached (D5)
  trust/                      trust-root snapshots (V13, V14)
  env/<digest>/               one per set of tools, named after its record (D14)
    bin/                      the sealed PATH's tool directory (R1)
    tools.json                what each name runs, and each package's file
    launch                    the launcher the names are made of, when any is
  projects/<repository>/      keyed by the git directory, shared by worktrees
    approval.json             what was allowed, and each name's approved version (R7)
    told                      what was last said of a project not allowed (R8)
    state/                    {state} (R12)
    checkouts/<checkout>/     keyed by the project directory
      index/<name>            what the name runs here (R10)
      writing                 locked by whoever writes the project's lock (M4)
      uses                    last use, for prune (S4)
  shared/                     {shared} (R12)
```

`HERMETIC_HOME` names that one directory. Unset, the same tree is laid over the
platform's directories, named by `filesystem`'s `dirs`: `config.toml`,
`policy.toml` and the global manifest in the configuration directory; `store/trees`,
`bin/`, `libexec/`, `launch.json` and `shared/` in the data directory; `verified/`, `trust/`,
`env/` and `projects/` in the state directory; `store/blobs` in the cache directory. The trees
are data and the blobs are cache: a tree is checked against its own listing and
runs with its blob gone, so a cache emptied at any time takes nothing that is
installed, and offline use (principle 10) ends only for a tree never unpacked here.
Each of the two keeps a `tmp/` beside it, since they may be on two file systems and
an entry is committed by a rename, and a `writers.lock` that whoever writes there
holds. What a `verify` fetches is a store of its own in those two, never an entry of
this one, removed when the check ends, and by the next command when it was killed.
A sealed
environment carries `HERMETIC_HOME` when there is one, and otherwise the platform's
own variables (`HOME`, the `XDG_*_HOME` ones, `%AppData%`, `%LocalAppData%`), so a
command that calls hermetic finds the same root.

- **D7b. A project has two keys, both hashes of a physical absolute path.**
  `<repository>` is the repository's git common directory: the `.git` of the clone,
  which every worktree of it reaches through its own `.git` file. A `.git` file is
  taken only when the git directory it names names it back (a worktree's `gitdir`,
  a submodule's `core.worktree`), and the directory that one says it shares only
  when it is among that directory's `worktrees`: a file that points at another
  repository's git directory binds nothing. A git directory that names no working
  tree (`--separate-git-dir`) binds the tree to its own directory, as a project
  outside any repository is. The approval and
  `{state}` hang on it, so allowing a clone covers its worktrees and a second clone
  asks once. `<checkout>` is the project directory. The index hangs on
  it, since it holds paths into one working tree; a tool directory hangs on
  neither (D14). Outside a repository both are
  the project directory. Each directory holds a `path` file naming what it stands
  for. A clone that moves gets new keys and asks again. The location of the git
  directory is the one thing a cloned repository cannot choose for itself; the
  manifest's content and the remote URL both can be copied or written by it.

Machine-written state (`approval.json`, `index/`, `uses`, marks) is versioned,
never edited by hand, and replaced atomically: a temporary file beside the target,
synced, renamed, the directory synced.

## Formats

- **D8. TOML 1.1 for everything people read: manifest, lock, registry, policy, host
  configuration.** Decoding is strict: an unknown key is an error. Parsing, strict
  decoding, canonical formatting and byte-range edits come from `go.farcloser.world/toml`.
- **D9. One JSON Schema per file format, three uses.** hermetic embeds the schema and
  validates each file against it before decoding; the schema's key order is the
  order hermetic writes in; `tomlfmt --schema` formats a hand edit to the same
  layout. Rules a schema cannot state (references, includes, platform overlaps,
  staleness) are checked in code after it.
- **D10. Staleness is a digest.** The lock records, per package, the SHA-256 of the
  canonical form of the manifest entry's fields that resolution depends on: source,
  version, description or registry reference, identities, opt-outs, missing records,
  excluded platforms. A mismatch is a stale entry (M6). Fields that only affect
  running (`env`, `unsealed`) are outside it: changing them needs no network, only a
  new `allow`.
- **D11. A registry is a repository at a commit, read by path.** One TOML file per
  source (`github.com/acme/fmt.toml`), in the shape of a manifest entry's description
  plus optional version ranges and numeric ids. hermetic fetches a file through the
  forge's git data API and checks each object's hash up to the pinned commit, so the
  commit is the integrity pin and no archive is downloaded. hermetic never clones.
- **D12. Descriptions use a closed placeholder set, never a template language.**
  `{version}`, `{major}`, `{tag}`, `{os}`, `{arch}`, `{ext}`, `{exe}`, plus `names` (the release's
  spelling of an OS or architecture) and `overrides` per OS or platform. Versions are
  limited to letters, digits and `.+-_`, since they are spliced into URLs. Around
  that set, each a plain value (U7b):
  - `versions` says where versions are listed, the prefix a tag carries
    (`go`, `jq-`, `lychee-v`) and a pattern for the tags that count; `{version}` is
    the tag, `{version:bare}` the tag without its prefix and leading `v`.
  - `unpack` names the format (`tar.gz`, `tar.xz`, `tar.bz2`, `tar.zst`, `zip`) or
    `none` for an asset that is the executable itself.
  - `provides` maps a name to a path, or a path to the list of names it answers to,
    for a multi-call executable with a hundred names.
  - A platform's table gives emulation up, with a reason (`opt-out.emulation`): the
    platform then takes programs built for another architecture of its system, in
    its own file or in the one its table names. Nothing else says that a platform
    runs another's build.
- **D12b. On a forge, an asset is found, not computed.** The pattern, which may hold
  `*`, is matched against the release's list of assets, and exactly one must match
  per platform (U7c). The lock records the name found. A release whose asset name
  is an irregular function of its version (Git for Windows drops and renumbers
  version segments) needs no rewriting rule: `Git-*-64-bit.tar.bz2` finds it.
- **D13. The aqua registry is imported, not interpreted.** An importer translates an
  aqua package into hermetic's description. It supports a stated subset: the
  `github_release` and `http` types, its template functions that map onto D12's
  placeholders, `replacements`, `overrides`, `supported_envs`, `files`, and version
  constraints that are plain semantic-version comparisons. Anything else fails
  `add` by naming the construct, and the owner writes the description. The importer
  is the only code that knows aqua's format.

## Components

Each is an internal package with a small contract, tested as a black box through
that contract. Dependencies point downward in this list; the CLI composes them.

| Package | Contract |
|---|---|
| **cli** | Subcommands, flags, human and `--json` output, exit codes. The only package that prints. |
| **manifest** | Read, validate, merge includes, and edit the manifest; compute each entry's decision digest (D10) and the effective manifest's decisions for `allow`. Knows nothing of networks. |
| **lockfile** | Read and write the lock in canonical form; say which entries are stale against a manifest. |
| **resolve** | From a manifest entry and a description to a lock entry: version listing, asset selection per platform, unpacking, provided names, host requirements. Forge clients and registry readers (hermetic's own, the aqua importer) live under it. |
| **verify** | Given an entry's bytes and material, establish each property and record; return what holds and why. Owns the trust roots. Never reads the environment. |
| **fetch** | Every network access: the TLS floor, the forge credential, mirror rewrites, the added CA, offline mode. Nothing else opens a connection. |
| **store** | Put a stream under a digest and size; open it read-only; unpack an archive into a tree and return the tree's digest; mark and check "verified here"; hold; prune. |
| **prepare** | For one checkout: check policy and approval, make sure the store has what the lock names, write the env directory and the index. The only writer of what the launcher reads. |
| **seal** | Build an environment from an index entry and the caller's environment. Standard library only; shared by `hermetic exec` and the launcher. |
| **index** | The on-disk form of what a name runs, and the freshness check. The standard library and `xos`. |
| **root** | Every path under `HERMETIC_HOME`; refuses unknown `HERMETIC_*` variables. |
| **policy** | Load every applicable policy, fail closed on an unreadable one, answer whether a manifest or an operation is allowed. |

`cmd/hermetic-launch` imports `index`, `seal`, `locate` and `run`, and nothing else
of hermetic: it is told its root (D3b).

## Flows

### Writing the lock (`lock`, `add`, `update`)

1. Read the effective manifest; find the stale entries, or the ones named.
2. For each, get its description: from the entry, or from its registry at the pinned
   commit (D11). `update` first lists versions and applies the cooldown and the
   downgrade rule (V4).
3. For every platform of the manifest, select the asset and download it into the
   store.
4. Verify everything the description says the publisher offers, against the
   identities in the manifest (V7, V8). Compare with the previous lock entry: lost
   evidence, a new signer, a changed description, a file replaced at the version
   locked stop here, naming the flag or the manifest line that accepts it (M7,
   V10). `add` does the same before it writes an entry: a file nobody vouches for,
   with no decision to take it so, is never unpacked.
5. Unpack what was verified. All platforms, from any host whose disk can hold the
   tree (D16): unpacking and inspection are functions of the bytes (D15).
6. Write the lock, whole, in canonical form. `add` and `update` also edit the
   manifest, by byte range.

A failure at any step writes nothing.

### Installing and preparing (`install`, the cold path)

1. Read manifest and lock; refuse a stale project (M6).
2. Evaluate policy (P1) and host requirements for this platform (V11).
3. For each package of this platform, make sure the store holds the tree the lock
   names: present and marked, or present and hashed now, or downloaded, checked
   against digest and size, unpacked and checked against the tree digest.
4. Write the tool directory (D14) and the checkout's `index/` (below), then the `uses`
   record.

### Running sealed (`exec`)

Prepare if the index is not fresh, then build the environment with `seal` and hand
over. No approval is involved (R9).

### A typed name (the launcher)

1. The name is `argv[0]`'s base name.
2. If `HERMETIC_PROJECT` names a project directory, that is the project (R4b): a
   process inside a sealed environment keeps resolving against it wherever it
   changes directory to, and so does a CI step that builds outside the checkout.
   Otherwise walk up from the current directory, one `stat` per directory for
   `.hermetic/hermetic.toml`, stopping at the repository boundary (M9).
3. Read `index/<name>` for that checkout. Its header lists the files it was computed
   from (manifests, locks, the approval) with size, modification time and mode;
   one `stat` each says whether it is fresh.
4. Fresh: build the environment and hand over (`execve`; on Windows a child process,
   R14). For a name of a tool that says `unsealed` (R5) the environment is the
   caller's own, whole, with the manifest's `env` on top, and the tool is
   started by its path in the tools directory, which that `PATH` does not hold.
5. Not fresh, or absent: run `hermetic launch --after <links> <name> -- <args>`, which prepares,
   writes the entry of every name the project provides, and runs the tool. For a
   project that is not allowed, or a name it does not provide, it writes an entry
   that says the name stands aside, says that the project is not allowed (R8),
   and goes on as where there is no project (6). The launcher replays that entry
   too: a name typed in a project not allowed starts hermetic once, not every
   time.
6. No project runs the name: the same against the global manifest's index, then
   the next `PATH` entry after the links directory the name was typed through (R4). The names the global
   manifest runs when typed are its tools' alone: a program of the host it names
   is there for what its tools call, and typed, stays the caller's. Nobody
   allows the global manifest, which is the root's own: who can write it can
   write an approval. Its sealed environment names no project. A process that
   names its project (`HERMETIC_PROJECT`, which every sealed environment sets)
   skips this step: nothing of the global manifest is under `exec` (R11).
   The next command may be a launcher again: another root's link for the name,
   a link someone made to one of hermetic's, and `PATH` may hold a links
   directory twice, around another's. Whoever stands aside says which file it
   hands the name over to, in the environment of that file alone
   (`_HERMETIC_HANDED`: the process, and each file in turn). A launcher takes
   that word when the process that wrote it is the one that started it (itself
   on Unix, where a command takes the place of the process; its parent on
   Windows) and the last file is this launcher's own, by whatever link: then
   that file is what runs, nothing ran between the two, and those files are
   passed over in the search for the next command, here and by the hermetic it
   asks. In any other case the last file is a command that is no launcher,
   which typed the name itself: the word is dropped, and the name begins from
   nothing, so that a command a name stood aside for finds itself when it runs
   the name again, as a child or in its own place, under whatever `argv[0]`. A name handed from launcher to launcher
   reaches the first command that is none, and is not found when there is
   none. The variable is no setting, and is named outside `HERMETIC_`, which
   a hermetic that does not know a name refuses: one of another version, met
   further on, reads past it.

Freshness by `stat` is a shortcut, not the authority: `hermetic` decides from
content, compares the decisions with the approval, and only then writes an index.
The launcher never grants anything; it replays what was granted.

### Allowing

`allow` computes the effective manifest's decisions (names with source and identity,
variables, `PATH` additions, locations), shows them, and records their digest and
each name's version under the repository's key. `prepare` writes link-reachable
index entries only when the current decisions match the record, a newer version of
an approved name excepted (R7).

What is shown is the manifest's own text, one line a decision. A manifest is
therefore refused at reading when a key or a string of it holds a character
that draws nothing: a line break in a reason would otherwise make up a line of
what is approved. A lock is refused the same way: it is a file of the project
as the manifest is, and `show` writes what it says. What hermetic says of a
file it refuses is held to the same:
the rows of an error are the ones hermetic wrote, and such a character in one
is written as an escape, since a reader names a key as the file writes it. So is
what a command writes among its own words that no manifest holds: the path
of the project, which a repository names as it likes, a variable of the
caller's, a version a forge publishes. A command that answers with one path
and nothing else (`which`, `path`, `init`, `setup`) writes it as it is: it is
for a program to use. A text long enough for the
terminal to wrap is not refused, and what follows the wrap reads as a line:
https://github.com/forkcloser/hermetic/issues/184.

## Running tools

- **D14. The sealed `PATH` is a directory of names, not a list of store paths.** A
  tool directory holds one entry per provided name, and beside it a
  record (`tools.json`) of the file each name runs and of what the lock says of
  each package. The directory is named after the digest of that record, so what
  it means never changes once it exists: a lock that changes gives another
  directory, a command already running keeps the one it started with, and two
  processes preparing at once make the same one. It is the root's and no
  working tree's: the record names no project, and holds all that decides what
  a name does there but the store, what the project gives up with a host
  included, so the working trees whose record is the same have one directory
  and no project is handed what another decided. Approvals, entries and the
  record of what is used stay each working tree's. The directory is
  `env/<digest>/bin` under the root and no deeper: on Windows a program that
  is not built for long paths cannot start a file whose path is 260
  characters, whatever the machine is set to (the GNU build of `cargo` is
  one), and the root and the file's own name are in that path too. A tool the
  store holds, with no
  environment of its own, is a symbolic link straight into the store, so a recipe
  calling `fmt` a thousand times never starts hermetic (R10). A tool with its own
  `env` is the launcher. `unsealed` changes nothing here: it is about a typed
  name, and under `exec` the caller's environment is the sealed one. On Windows
  every entry is the launcher,
  which starts the tool from where its file is: an executable linked away from
  its directory loses the libraries beside it, and a symbolic link takes a
  privilege there. An entry that is the launcher is a hard link to the one copy
  the directory keeps, so the launcher finds the record from its own file, with
  no variable and no argument; it runs the tool in the environment of whoever
  called the name, which is sealed already.
- **D14c. On Windows a name the store holds is two files: the launcher, and a
  link of the MSYS runtime.** The runtime of MSYS and of Cygwin (the `bash` of
  Git for Windows, and what it ships beside it) rewrites the arguments of any
  program it starts that is not one of its own: what looks like a POSIX path
  becomes a Windows one. The launcher is such a program, so `awk '/^total:/ …'`
  called from that `bash` through the launcher reaches `awk` as a path into
  its tree. Two programs of the runtime keep their arguments only with nothing
  between them. So beside `<name>.exe` the directory holds `<name>`, with no
  extension: a file in the runtime's own link format (the `!<symlink>` cookie,
  the target in UTF-16, the `system` attribute), whose target is the tool's
  file as Windows knows it. A program of the runtime looks for the bare name
  before the one that ends in `.exe`, follows the link itself, and starts the
  file as it would without hermetic: unchanged when the file is one of its
  own, rewritten as ever when it is not. A program of Windows never sees the
  bare file, and takes the launcher. Each preparing writes the link of a name
  whose file the store holds, with its attribute when what brought the
  directory back kept none, and removes the link of a name whose file it does
  not hold: one that led nowhere would hide the launcher. A prune leaves a
  link leading nowhere until the directory is prepared again, as it leaves an
  entry on Unix. A name that itself ends in `.exe` has none: it would be
  written where another name's launcher is.
- A tool is started with `argv[0]` set to the name it was called by, whatever its
  file is called: a multi-call executable (`coreutils` as `cat`) depends on it.
  Through a symbolic link that is the caller's doing, and the name is as the
  caller wrote it. What a launcher starts, it starts by a path: the tool's file
  when the name is the file's own, and otherwise the name in the directory of
  the file. A program handed a bare name looks for itself on `PATH` (GCC's
  driver finds its installation that way), where the name is the launcher: it
  would take the launcher's directory for its own. The path keeps what programs
  read of `argv[0]`, its last element and its directory; a tool that prints
  `argv[0]` in its messages prints the path.
  A name is matched to the project's without regard to case, on every system,
  in the launcher and in what the launcher asks hermetic, and the tool is
  started under the name as the project writes it. Windows and the default
  volume of macOS find a file whatever the case of its name, so a caller that
  writes `GREET` reaches the launcher of `greet`; a name taken there for one
  the project does not provide would run what comes next on PATH, with no
  word. The rule does not follow the volume: a name crosses two directories,
  the links and the records, either may ignore case on any system, and a rule
  that asked one of them would be wrong for the other. Two names of one
  project that differ by case alone are refused, on every system: they are one
  file where the volume ignores case, and one name everywhere else. They are
  refused as the manifest is read, with a name that is hermetic's own in any
  case, so no lock is written for a project in which nothing could run. The price
  is paid where the volume tells cases apart: in the project of `greet`, a
  program `Greet` later on PATH is out of reach by that spelling once any
  project links `Greet`, and a name called in another case asks hermetic at
  each call, its record being under the project's spelling. A volume may also
  find a file by a rule that is not this one (NTFS upper-cases by a table of
  its own): a record says the name it is for, and the launcher replays it for
  that name alone, so a name the volume takes for another never leaves the
  other a record that runs something else.
- **D14b. An entry whose package is not in the store is the launcher.** Its first
  call takes the cold path: the launcher asks hermetic, which fetches the package
  as the directory's record describes it, holds it to the record's digests, and
  on Unix replaces the entry with the direct link (R16). No lock is read then:
  the directory says all there is to know. A CI job that uses three tools of
  twenty downloads three. `exec` and a typed name fetch nothing but what the
  project's variables refer to, and the artifacts; `install` holds every tool and
  leaves no such entry. An entry is never a link that leads nowhere, which would
  leave the name to the next directory of `PATH`: each preparing makes the
  launcher of any whose file a prune took. A hermetic with no launcher beside it
  holds every tool first, and prepares nothing on Windows. On Windows there is
  no cold path for a command: `exec` and a typed name hold every tool of the
  project before anything runs, since a program of the MSYS runtime that
  called a name not yet held would reach the launcher, with its arguments
  rewritten (D14c). The cold path is left there for a name whose file a prune
  took, called by a program that no preparing came before: the launcher asks
  hermetic, which fetches the tool and prepares the directory, its links
  included.
- The tool directory also holds `hermetic` (R17).
- The environment a process gets is `seal`'s output from: the built-in OS list; the
  host's pass-list and detected profiles; the project's `pass-env`; the manifest's
  `env` with references expanded; the tool's own `env`; `PATH`; and `HERMETIC_HOME`,
  `HERMETIC_PROJECT` and `HERMETIC_OFFLINE`, so that a recipe can call `hermetic`
  (R17). The forge credential is not among them. The index stores the rules (names and patterns to pass, values
  to set), and `seal` applies them to the caller's environment at each start, so a
  value such as a token is never written to disk.
- The process umask is the caller's. hermetic changes it nowhere on the path to a
  tool.
- Links in `$HERMETIC_HOME/bin` are symbolic links to `libexec/hermetic-launch`, hard
  links on Windows. `prepare` adds a link when an allowed project or the global
  manifest first provides a name; `doctor` removes those nothing provides
  (not built: the root keeps no record of which project a link was made for).
- **Locations are made by whoever starts the tool.** A location (R12) is under
  `{project}`, `{state}` (`projects/<repository>/state`) or `{shared}`, and
  those two roots are read in `[locations]` alone: a variable reaches one
  through `{location:<name>}`, so the table is every directory the tools write
  and `hermetic locations` lists it whole. `exec`, `env` and `hermetic launch`
  make the directories; an index entry carries them, each with its root, and
  the launcher makes them again at each replay, since a clean of the working
  tree removes one and changes none of the files the entry was computed from.
  Each is made beneath its root (`os.Root`): a working tree can carry a
  symbolic link, so one that leads out of the root is not followed, by hermetic
  or by the launcher, and the command stops. A location elsewhere, with a
  reason, is not built: it is refused.

## Store

- **D15. Two kinds of entry.** A blob is a file as downloaded, addressed by its
  SHA-256. A tree is an archive unpacked, addressed by the digest of what it
  contains. The lock names both, so a tree can be checked without its archive and an
  archive re-unpacked must give the same tree.
- **D16. The tree digest is defined on the archive's content, not on a file
  system.** It covers, in path order, each entry's path, kind, executable bit, link
  target and content digest. It is computed while unpacking, on any host, and
  written beside the tree as a listing; checking a tree re-hashes the files against
  the listing and the listing against the digest. Paths are confined to the tree;
  an entry that escapes it, or a link that points outside it, alone or through the
  tree's other links, fails the unpack: by the names, on every host, and as the
  disk follows them, where it takes two names for one. An archive with two names
  such a disk takes for one (`Tool` and `tool`) is a tree only where they are apart:
  elsewhere the unpack is refused, naming the two, and the package is locked and
  installed from a host that tells them apart. A directory's own entry is not
  looked at: two spellings of one that hold no file apart are one directory.
  An entry may name the links it accepts as they are (`outside-links`, each a
  link's path in the archive): a package that is a snapshot of a system, as Git for
  Windows is of MSYS2, holds links into what that system serves at run time
  (`dev/fd` to `/proc/self/fd`). Such a link is kept as written and covered by the
  digest like any other; the store follows no link, and a provided path that goes
  through one is refused. A tar archive's hard link is a second name for a file it
  holds: the tree has a file there, with that content.
- **D16b. One algorithm, SHA-256, named wherever a digest is written.** Blobs, trees
  and the files of a tree use the same one, set in one place (`internal/digest`).
  The lock, a store path, a verified mark and a listing line each carry the
  algorithm's name, so another algorithm is a change of that one constant and
  makes new entries beside the old ones, never an old entry read as a new one.
- A `Put` writes to a private temporary file, checks digest and size, then renames
  into place. Readers only ever see committed entries. Entries and trees are made
  read-only.
- Safety needs no lock: an entry is named by its content, so two writers of one
  entry write the same thing, and the second rename finds the first's in place.
  One lock file per digest, carrying the holder's process id, is what makes the
  second writer wait instead of downloading again, and lets it say what it waits
  for (S2). Locks die with their process.
- A hold is a shared lock on an entry for as long as a hermetic process uses it;
  `prune` skips held entries and those a recent `uses` record pins.

## Verification

- **D17. sigstore bundles through `go.farcloser.world/trust/sigstore`.** Keyless
  signatures and GitHub artifact and release attestations are bundles. The
  package holds a bundle to a sigstore's trusted root and to the proof asked of a
  signature (logged and dated, or dated by a timestamp authority); who signed is
  hermetic's to judge, from the manifest's source and signer, each matched
  against its own certificate field. It is imported by `verify` alone.
- **D17b. GitHub's word for a release is verified under GitHub's own root.**
  For a release it holds immutable, GitHub signs a statement that lists every
  file with its digest, names the repository by its numbers and the tag, and
  keeps it with the attestations of each file. It is a bundle, of GitHub's own
  sigstore: a certificate of GitHub's authority for the one name
  `https://dotcom.releases.github.com`, dated by GitHub's timestamp authority,
  and in no public log. `authenticity.release` names the repository and its
  numbers; the tag is the entry's. The statement is found by the file's digest,
  so no tag is resolved first. It says where the file was published, as a key's
  signature does, and nothing of how it was built. GitHub's trust root is
  refreshed over TUF from the root of trust `gh` ships, the third version of
  it, identical to `https://tuf-repo.github.com/3.root.json`.
- **D18. SLSA provenance is verified when it is a bundle.** Older generator output,
  a DSSE envelope without a bundle, needs a transparency-log lookup; it is added
  when a package needs it, without `slsa-verifier`.
- **D19. minisign is verified by the fleet's library** (`go.farcloser.world/trust`,
  `minisign`, which grew here), in its two forms; the key says which.
  An Ed25519 key signs a BLAKE2b-512 prehash, and signs the signature and the
  trusted comment again (`.minisig`); a signature of the file itself, which
  minisign stopped writing in 2021, is refused. An SLH-DSA key, minisign 2's
  default, signs the file's SHA-256 and the trusted comment at once
  (`.minisig2`): SLH-DSA-SHA2-128s verification is written there from FIPS 205,
  since the standard library has none, and is held to the signature minisign
  publishes of its own release. A key of one kind never reads a signature of the
  other. The package is small and fuzzed; its one dependency is
  `golang.org/x/crypto/blake2b`, a hash the standard library does not have.
- **D20. OpenPGP is verified by the fleet's library.** The verifier limen wrote
  for `limen pins` grew here and moved to `go.farcloser.world/trust`
  (`openpgp`: version 4 keys and signatures, RSA and Ed25519, SHA-2 only,
  clearsigned text and detached binary signatures; the key pinned is the one
  key a signature is checked with). The entry pins the key by its whole
  fingerprint; where the key block is fetched from is transport. A detached
  signature of a file is checked over the blob as it streams from the store,
  never over a copy in memory.
- **D20b. CMS is verified by the same library**, from the same origin
  (`cms`: RFC 5652 SignedData, detached, in DER, RSA and ECDSA with SHA-2).
  The trust anchor is a root pinned by its SHA-256,
  never the system's store, which differs by platform. The identity is the
  signer's subject, organization and common name, matched exactly and not by a
  pattern: under a public code-signing root, the chain says only that the
  authority checked the subject. The certificate is held to the time of the
  lock, unless the entry pins a timestamp authority by its root the same way:
  the signature must then carry an RFC 3161 token of that authority, over the
  signature's own bytes, and the signer's chain is verified at the time the
  token states. The token's signer is a certificate for timestamping and
  nothing else, named in the token's signed attributes by its digest (RFC
  5816, or RFC 2634's SHA-1 form, which authorities still write and which is
  compared, never trusted). A token dated after the clock is refused. Without
  the pin a file whose signer's certificate has expired no longer locks, and
  `verify` fails it.
- **D21. Trust roots are embedded, refreshed and snapshotted.** The sigstore
  public-good root and GitHub's ship in the binary and are refreshed over TUF
  (`go.farcloser.world/trust/tuf`) only by commands that write the lock or verify
  from sources. What each repository last published is kept in a directory of
  its own under `trust/`, for `--offline`. `install` and the launcher never touch
  TUF.
- **D22. Host requirements are read from the binaries.** ELF: the interpreter and
  the highest versioned glibc symbol, or static. Mach-O: the minimum OS load
  command. PE: the subsystem version. Recorded per platform in the lock at `lock`
  time, checked against the host by `install`.

## Network

- **D23. One door.** `fetch` is the only package that opens a connection: TLS 1.3
  with post-quantum hybrid key exchange required (H5), the forge credential per
  host, mirror rewrites and the added CA from the host configuration, and offline
  mode as an error naming the URL. The transports are `go.farcloser.world/xhttp`'s,
  and the levels are its own: any hybrid by default; for a host the project names
  under `[opt-out.tls-classical]`, TLS 1.3 with the curve P-384 or P-521 alone as well;
  for one it names under `[opt-out.tls-legacy]`, TLS as Go defaults it, 1.2 and the
  curves of 256 bits included. No level stands between the last two: a host
  with TLS 1.3 and nothing but X25519 or P-256 is a legacy host. A level is a
  transport's, for every connection it makes, so `fetch` keeps one transport for
  each and picks by the host of each request, the one a redirect leads to
  included; no request falls back. A host that refuses a handshake at its level
  is named with the line a manifest writes for it. So is one whose connection
  ended during the handshake, since a host with nothing the level accepts may
  hang up where another refuses; that failure stays the network's, which it may
  be, and is not counted a refusal. The level is the host's and not a package's:
  a package's files, its evidence and its versions come from several hosts, and
  a weakness one of them has is no reason to accept it of the others. The trust
  root is read at the hybrid level whatever a project says. The
  error for a host that refuses names the host and what the manifest says to
  settle for less with it.
  xhttp also ends an exchange the server leaves silent for a minute, the
  read of a body included, and sends a credential to its host alone, never
  after a redirect from another.
- A request that was not answered, or was answered 408, 500, 502, 503 or 504, is
  sent again by xhttp's `retry`, four times at most, about half a second after
  the first and twice as long after each: one such answer from a host that then
  answers is not a failure of the command. A wait the host asks for with
  `Retry-After` is made when it is eight seconds or less, and the answer is the
  failure otherwise. A 429, and a 403 that says a limit is reached, are never
  asked again: the host is left alone, and the error says when it answers. What
  no attempt changes is not tried twice: a handshake refused, a certificate not
  trusted, a redirect out of https, offline. No attempt begins once forty-five
  seconds have passed since the first: the retry is for a failure that passes
  in a moment. That is more than the thirty seconds a dial is given, so a
  connection that could not be made in time is tried once more, and less than
  the minute a silent host is given, so a host that takes a request and never
  answers is asked once. A host that fails at once still costs some seven
  seconds before the command fails, and one that asks for eight seconds each
  time thirty-two. The bound ends no attempt, and is none on the body. It is
  counted for each request: one that is redirected begins again at its target.
- Content that stops before its end is carried on from the byte it reached, by
  xhttp's `resume`: the rest is asked for by range, four times at most for one
  response, about half a second after the first failure and twice as long after
  each, and each of these is a request as any other, sent again as said above. It
  is asked for under the strong validator the first answer gave (`If-Range`), and
  taken only from an answer that names that validator again, so a file
  republished mid-way is an error and never a splice: the read fails as it had.
  An answer that names its content with no strong validator is not carried on,
  nor one from a host that serves no range, nor one net/http uncompressed. This
  spares a download and checks nothing. What is installed is checked against the
  lock's digest whatever happened on the way; at `lock` the digest is made from
  what was read, and only the tool's evidence, when it has any, says more of it.
- The forge client is small and hermetic's own: releases, assets, tags, repository
  and owner ids, attestations by digest, release immutability, git objects (D11).
  GitHub first; another forge is another implementation of the same interface.

## Errors and output

- **D24. One error class per thing a caller acts on**, each with an exit code that is
  part of the contract: stale, not allowed, verification failed, policy refused,
  offline, host requirement unmet, not found, network. Each is a sentinel error of
  the package that finds it, which the CLI maps to its code. Assigned so far: 10
  not locked or stale, 11 not verified, 12 offline, 13 network, 14 no such project,
  tool or name; 1 is any other failure, 2 usage, and 127 a command `exec` does not
  find.
- **D25. Results on standard output, progress and diagnostics on standard error.**
  `--json` gives a versioned shape for every command that reports.
- The launcher prints nothing on the warm path. When it must speak, the line starts
  with `hermetic:` so that it is never taken for the tool's.

## Windows

- No `execve`: the launcher starts the tool as a child with inherited standard
  streams, forwards console control events, and exits with the child's code.
- Links are hard links to the launcher, copies where a volume boundary forbids them.
  A hard link keeps the file it was made from, so installing a new launcher
  re-makes every link; `setup` does it, and `doctor` reports one left behind.
- File operations go through `xos`, which opens files shareable for deletion and
  renames with POSIX semantics.

## Testing

- **Black-box, at the two executables.** Tests run the built binaries as child
  processes against a temporary root, through the commands a user types.
- **A forge stand-in.** An `httptest` server plays GitHub's API and downloads:
  releases, assets, attestations, git objects, rate-limit answers. Tests make their
  own minisign and OpenPGP keys and use sigstore's test certificate authority.
- **Concurrency by processes.** Store guarantees are tested with several hermetic
  processes at once, and one killed inside a `Put`.
- **The launcher's dependency list** is asserted, and its warm path is benchmarked,
  on every platform.
- **Parsers of untrusted bytes are fuzzed**: archives, descriptions, signatures,
  executable headers, index files.

## Building blocks

| Need | From | To add, and where |
|---|---|---|
| TOML | `go.farcloser.world/toml` | nothing |
| Files | `go.farcloser.world/filesystem` (atomic write, `flock`, `dirs`) on `go.farcloser.world/xos`; the standard library's `os.Root` inside a tree | nothing |
| Archives | the standard library for tar, gzip, bzip2 and zip; `forkcloser/compress` for xz and zstd | nothing: the store writes every entry itself, through a handle on the tree |
| Digests | `go.farcloser.world/integrity` `digest`, held to SHA-256 by `internal/digest` | nothing; the tree digest is the store's |
| HTTP | `go.farcloser.world/xhttp`: its transports and TLS levels (D23), over the standard library's client | nothing |
| minisign, OpenPGP, CMS | `go.farcloser.world/trust` | nothing |
| sigstore, TUF | `go.farcloser.world/trust` (`sigstore`, `tuf`) | nothing |
| Errors, exit codes | the standard library's `errors`: a sentinel per class, mapped to its exit code in `internal/cli` | nothing |
| CLI parsing | the standard library's `flag` | nothing |

## Build order

Each slice ends in something the fleet can run. A slice is done when its
requirements pass their tests on every platform of X1.

1. **Run from a lock.** `root`, `manifest`, `lockfile`, `store`, `fetch`,
   `prepare`, `seal`, `index`, `install`, `exec`, `list`, `show`, `path`, `which`,
   `version`, `root`. A hand-written manifest and lock run a real project's recipes
   sealed. M1–M4, M6, M9–M11, V1, R1–R3, R9, S1–S3, H1, H4–H6, X1.
2. **Write the lock.** `resolve` with the GitHub client and manifest-held
   descriptions, `verify` with attestations, sigstore, minisign and OpenPGP, host
   requirements, `lock`, `add`, `update`, `remove`, `outdated`,
   `verify --changed`. M5, M7, V2–V14, U1–U4, U7, U9, U11, H3.
3. **Typed names.** `hermetic-launch`, links, `allow`, `disallow`, the global
   manifest, `setup`, `doctor`, `env`, `locations`. R4–R8, R10–R15, H9.
4. **The fleet moves.** hermetic's own registry with the fleet's tools, includes,
   limen's recipes and setup step on the new CLI. M8, U5, U6, X2, X3.
5. **Administration and reach.** Policy, mirrors, `vendor`, `sbom`, `store prune`,
   the aqua importer, artifacts at a commit, other forges. P1, P2, H7, H8, A2, S4,
   U8, U10.

Slice 1 needs nothing from another repository.

## Checked against the fleet

What the 53 repositories, limen's recipes and actions, and the two installers do
with the aqua-based hermetic today, and where each lands here. Read from limen at
`9f47587` and the repositories' `.hermetic/` files.

| Today | Here |
|---|---|
| Every repository pins `farcloser/limen` and `golang/go` itself and imports limen's baseline (`.limen/hermetic.yaml`); an entry declared first wins over the import's. | An include of `.limen/hermetic.toml` (M8). An entry that replaces the baseline's says `overrides`; order means nothing. |
| One `aqua-checksums.json` per repository, refreshed in every repository after each limen bump. | The baseline ships with its own lock beside it, resolved once in limen. A repository locks only its own entries. |
| A local registry file, plus the aqua standard registry at a moving ref. | The baseline's entries carry their descriptions, or name hermetic's own registry (slice 4). The aqua importer is not needed by the fleet. |
| A committed `policy.yaml` allowing two registries, and `hermetic policy allow`. | No project policy. `hermetic allow` approves what the manifest decides (R6). |
| Recipes build `PATH` as the root's `bin` plus the base directories, and neutralise `GOFLAGS`, `GOROOT`, `GOPROXY` and kin by hand. | `just` typed by name runs sealed (R5); those variables never pass (R2). |
| On Windows, the pins are prepended to the runner's whole `PATH`, for want of a base list; `bash` is the runner's Git for Windows. | No directory of the runner is on the sealed `PATH` (R1). The baseline's Git for Windows entry provides `bash` and `git` with the coreutils (R14). |
| Xcode's own `git` and `clang` are put ahead of `/usr/bin` by the recipes, from `xcode-select -p`. | `/usr/bin` is not on the sealed `PATH`: the baseline names the host's `git` (R1), and a recipe may still extend the `PATH` it was given. The seal constrains what the manifest adds, not what the project's code does. |
| `hermetic install -l` at every recipe run plants links; a tool is fetched at first use. | The cold path (R16, D14b). |
| CI exports `HERMETIC_CONFIG` so that steps outside the checkout resolve the job's pins. | `HERMETIC_PROJECT` (R4b), and a step runs a tool with `hermetic exec`. The directory of names is not on a job's `PATH`: the baseline names the host's shell, so a step's `shell: bash` would be the project's, sealed, and lose the variables the step was given. |
| The release lane hands `HERMETIC_ROOT_DIR` and `HERMETIC_CONFIG` to goreleaser's SBOM hook so that `syft` resolves. | A tool with no environment of its own is a direct link into the store and needs no variable (D14). |
| Recipes call `hermetic update-checksum`, `hermetic which`, `hermetic root-dir`. | `hermetic lock`, `which`, `root`, reachable inside the seal (R17). A recipe that locks names the forge credential in `pass-env`. |
| `just do tools set` tries a pin in a scratch copy first, because a failed install leaves the file changed. | `add` and `update` write nothing on failure. |
| Renovate bumps `name@version`; a write job runs `update-checksum` and `limen fix` on the bot's branch. Cooldown is Renovate's alone. | Renovate bumps `version`; the job runs `hermetic lock`, which enforces the cooldown itself (U11). |
| The CI cache holds the root's `store/pkgs`, keyed by the pins and checksums. | The cache holds `store/`, keyed by the lock files; restored entries are checked against the lock (S3, D5). |
| Each agent session has its own root; its `hermetic` is a hard link to the machine's. | One root per principal (H1); the two executables are linked the same way. |
| The machine toolset (the ssh fork, taciturn) is the root's own manifest; installers find its binaries with `hermetic which` from `/`. | The global manifest (R11) and `which`. |
| taciturn grants its key to the fork's `ssh` by a store path that names the source. | A grant by digest, renewed at each bump (S5). The path here names no source. |
| limen's `pins.yaml` and `limen pins` fetch and verify archives by hand. | Artifacts (U9). |
| Identities are tied to the exact tag (`release.yaml@refs/tags/{{.Version}}`). | `refs/tags/{version}` (V8b). |
| cosign's releases are signed by a Google service account. | An account signer (V8). |
| `coreutils` answers to 106 names; `rustup`, `docker` and `gtar` are second names for one file; `quint` and `rustup-init` are single files; Git for Windows is `tar.bz2`, with hard links and five links into `/proc`; quint has no Windows arm64 build. | D12: path to names, `unpack = "none"`, `tar.bz2`, a platform's `opt-out.emulation`; D16: `outside-links`. |

### What is not served

Uses the fleet has today that this design gives up, or serves only under a named
opt-out. None of them changes a requirement (principle 12).

- **Tools found on the ambient `PATH`.** Recipes locate `brew` and `gpg` with
  `command -v`. A sealed `just` has no ambient `PATH` and no directory of the
  operating system. Such a recipe is run outside the seal, or the tool is pinned,
  or the manifest names the host's file (R1).
- **The runner's own Git and bash on Windows.** Not in the sealed `PATH`; the
  project declares them (R14).
- **GitHub without the hybrid key exchange.** A handshake offering only
  X25519MLKEM768 was tried on 2026-11-23: `github.com` and `api.github.com` refuse
  it; `release-assets.githubusercontent.com`, `objects.githubusercontent.com`,
  `raw.githubusercontent.com`, `dl.google.com`, `static.rust-lang.org`,
  `ziglang.org` and sigstore's hosts accept it. Tried again on 2026-12-13, one
  exchange at a time under TLS 1.3: the two take X25519 and P-256 and nothing
  else, no hybrid and no long curve, which is below xhttp's classical level.
  Until GitHub offers better, a project that takes anything from GitHub names
  the two under `[opt-out.tls-legacy]`, once, and `list` says so; the hosts
  that serve the files themselves stay at the hybrid level. A third host has
  no hybrid either: `tmaproduction.blob.core.windows.net`, which the API names
  as where an attestation's bundle is when it does not answer with the bundle
  itself. Tried on 2026-12-23 with hermetic's own client, a request at each
  level: at the hybrid level the host ends the connection during the
  handshake, with no alert; at the classical level, whose hello offers the
  three hybrids, P-384 and P-521, the handshake ends on P-384 under TLS 1.3
  and the host answers. Offered one exchange at a time, it takes P-384 and
  P-256 and ends the connection on each hybrid, on P-521 and on X25519: that
  says what the host has, and the request at the level says the level reaches
  it. So the project names it under `[opt-out.tls-classical]`. `init` writes
  the three.
- **A forge credential in every recipe's environment.** Passed only where the
  project asks (R17).

### The fleet's manifest

What this means for the fleet's own manifest. An audit of the pins on 2026-11-02
found twelve of the tools pinned today with nothing behind their checksum: Go,
CMake, just, lychee, shellcheck, protoc, protoc-gen-go, quint, coreutils, Git for
Windows, cargo-zigbuild and rustup. Here, Go and CMake gain OpenPGP (D20), and
coreutils and Git for Windows a release attestation (V5), all four published
upstream and unused today. The other eight carry `opt-out.authenticity` with its
reason, in the manifest, where today nothing says so. buildkit was not in that
audit.

## Open points

- **The Windows legs.** Every name the recipes use there, beyond what Git for
  Windows provides, has to be a declared tool. The list is to be
  taken from a run of the recipes under the seal, in slice 4.
- **taciturn's grants.** A grant by digest changes at every bump of the ssh fork;
  how the installers renew it is the Taciturn session's to design.

- **Unpacking formats beyond tar and zip** (`dmg`, `pkg`, self-extracting
  installers): which a first registry needs, and whether each can be unpacked on
  every host (D15 depends on it).
- **A resource a tool finds through `argv[0]`** without resolving links would miss
  when started through the env directory's symbolic link (D14); the entry would then
  need a launcher. Whether any fleet tool does is to be measured in slice 1.
- **The index's exact form** (one file per name, or one per checkout): settled by
  the launcher benchmark in slice 3.
