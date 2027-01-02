# hermetic: design

How hermetic is built to meet [REQUIREMENTS.md](./REQUIREMENTS.md): the files and
their formats, the components and their contracts, the libraries. Each decision
is numbered (**D1**…) so that it can be argued and changed by name.

This document says what hermetic is meant to be. Where the code is something
else today, [the last section](#where-the-code-is-not-there-yet) says so, item by
item; nothing else here is a plan.

## Shape

hermetic is two executables built from one Go module, and a directory.

- **`hermetic`** is the command line: everything that reads a manifest, talks to a
  network, verifies evidence or writes a file.
- **`hermetic-launch`** is the launcher behind every link. It finds the project,
  reads what `hermetic` prepared, builds the environment and hands over to the tool.
  Beyond the Go standard library it links two file packages of ours (D3).
- **The root** (`HERMETIC_HOME`) holds everything either of them reads or writes.

There is no Go library surface: every package is internal. The contract with the
world is the CLI and its `--json` output, the manifest and lock formats, the exit
codes, and the root's layout where REQUIREMENTS.md names it.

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
| manifest | what the project decides | people, and `init`/`add`/`update`/`remove` for them |
| lock | what hermetic resolved and verified | `lock`, `add`, `update`, `remove` |
| index | what a name runs, in one checkout, now | every command that prepares, and the cold path |

## Security: one mechanism per guarantee

The model is REQUIREMENTS.md's: what is trusted, who is defended against, what
is not. This is how each guarantee is held, by one mechanism, in one place.

| Guarantee | Mechanism | Where |
|---|---|---|
| A locked project runs the bytes its lock names, or nothing | The download is read whole and its SHA-256 compared with the lock's, then unpacked from the same open file, every time one is unpacked. The lock's size is where a fetch stops | `store`, called by `prepare` |
| No lock entry for a file that fails the manifest's evidence | Every piece of evidence the entry names is verified at every write of the lock, against the identities the entry writes, before the file is unpacked | `verify`, called by `resolve` |
| No typed name resolves to a project before its user agreed | An approval, in the root, of one project: keyed by the repository's git directory and by where the project is in its working tree, of the digest of what the manifest decides. A link-reachable index entry is written only for decisions that match it | `approval`, `prepare` |
| A lock hermetic did not write is found | `hermetic verify` resolves and verifies every entry again from the sources and compares | `cli`, `resolve` |
| Nothing of the downloads is used unchecked, and nothing outside them is written or removed through them | The first row, for evidence too: `lock` verifies evidence of a download read through the same hash. The directories, lock files and entries of the downloads are reached through a handle on their directory (`os.Root`), and a name that leads out of it stops the command | `store` |
| An archive writes nothing outside its directory | Every entry is written through a handle on the directory (`os.Root`); a name or a link that leaves it fails the unpack; sizes and entries are counted against limits | `store` |
| A tool sees the variables named and no other | The environment is built from rules, never inherited | `seal` |

What is deliberately absent, because it would answer none of the parties:

- **No digest of unpacked files, anywhere.** Unpacking is hermetic's own code: one
  unpacker gives the same files for the same download, and a check that it did
  would be a check of our own code against itself. As a defence of the unpacked directory
  it would be a pretence: a digest of names, content and one permission bit sees
  no extended attribute, no ACL, no owner, no file flag, no alternate data
  stream. So the lock names the download and nothing of what it unpacks to.
- **No check of an unpacked directory before it runs.** Whoever can write it is
  the principal (REQUIREMENTS.md, what hermetic trusts). The read-only modes
  hermetic sets are there so that a tool does not change by accident what every
  project shares.
- **No record of "checked on this machine".** A record that makes a check
  unnecessary is as trusted as what it vouches for, and would be restored with
  it. The downloads are hashed at each unpack instead, and nothing else is.
- **No verification of evidence at `install` or at first use.** The lock is a
  file of the repository, trusted at the commit checked out. A project that takes
  changes from others runs `hermetic verify` on them.

## Decisions that shape everything

- **D1. Decisions and facts live in different files.** The manifest holds what a
  person decided; the lock holds what hermetic derived. Whom the project trusts
  is written in the manifest alone. The lock is rewritten whole, in canonical
  form, so only the manifest needs byte-preserving edits. And a bot's bump, a
  merge conflict and a hand edit of the manifest are all the same state, a stale
  lock, with the same fix, `hermetic lock`. The lock is not thereby harmless to
  edit: it says which bytes run, and what holds a lock someone else wrote is
  `hermetic verify`.
- **D2. The lock holds concrete answers, not patterns.** Per platform: the URL, the
  digest, the size, how it unpacks, the provided names with their paths.
  `install`, `exec` and the launcher never expand a template or read a
  description; only the commands that write a lock do. What runs every day is
  the simplest code.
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
- **D4. The downloads are kept by primordium's cache.** A download is a file
  named by its SHA-256, written once, by one process while others wait, never
  seen unfinished: that is `github.com/mycophonic/primordium`'s `store/cache`,
  and hermetic does not write another. What hermetic adds is its own: the read
  of a download stops at the size the lock records, and a download is hashed
  each time it is unpacked (D5), since the cache trusts an entry by its name. An
  entry whose content is not its name is removed and fetched again. `lock` does
  not know a digest before it reads the file: it gives the cache a stream and is
  told the digest.
- **D5. Trust goes by who wrote the directory, and there are two.** The
  downloads may have been written by anyone (a cache another job saved): nothing
  of them is trusted, each is hashed whenever it is read, no link in their
  directory is followed out of it, and so they may be cached, restored and
  shared. The party is whoever wrote the directory before hermetic opened it:
  the check of a link is made when the directory is opened and when a name is
  used, and the files are then read and written by path, with `xos`, which
  keeps a file replaceable while it is open on Windows and `os.Root` does not.
  What hermetic unpacked was written by hermetic
  alone, in a directory of the root: it is trusted like the rest of the root,
  and it is never restored from anywhere. The two are apart, under names that
  say which is which, so that a CI cache takes one and cannot take the other by
  taking a parent.
- **D6. People edit the manifest; commands exist for what needs resolving.** `add`,
  `update`, `remove` and `lock` exist because they resolve and verify. Locations,
  `env`, `path`, `pass-env`, includes, the cooldown and the programs of the host
  are plain values with no command: every command reads the manifest strictly
  first, and names the line at fault.
- **D7. One root, one directory.** `HERMETIC_HOME` names it, and no part of it lives
  elsewhere, so a second principal is one variable and a sandbox is one rule. Unset,
  the root is laid over the platform's per-user directories (below). A directory
  in which the aqua-based hermetic kept its files is refused as a root, with the
  command that removes it: the two share no file, and nothing is migrated.

## The root

```
$HERMETIC_HOME/
  config.toml                 host configuration (H7)
  hermetic.toml, .lock        the global manifest (R11)
  bin/                        links: one launcher per declared name (R4)
  libexec/hermetic-launch     the launcher the links point at
  launch.json                 the root, as the launcher is told it (D3b)
  downloads/blobs/sha256/     files as downloaded, by SHA-256 (D4): not trusted;
                              downloads/ is the one directory that may be cached
                              or shared (S3)
  store/trees/sha256/<key>/   what hermetic unpacked (D15): never restored
    tree/                     the files
    executables               those the archive marks executable
  trust/                      what each trust root last published (D21)
  env/<digest>/               one per set of tools, named after its record (D14)
    bin/                      the sealed PATH's tool directory (R1)
    tools.json                what each name runs, and each package's file
    launch                    the launcher the names are made of, when any is
  projects/<repository>/      keyed by the git directory, shared by worktrees
    approvals/<project>.json  what was allowed of one project, and each name's
                              approved version (R7)
    state/                    {state} (R12)
    checkouts/<checkout>/     keyed by the project directory
      index/<name>            what the name runs here (R10)
      writing                 locked by whoever writes the project's lock (M4)
      uses                    last use, for prune (S4)
  shared/                     {shared} (R12)
```

`HERMETIC_HOME` names that one directory. Unset, the same tree is laid over the
platform's directories, named by `filesystem`'s `dirs`: `config.toml` and the
global manifest in the configuration directory; `store/`, `bin/`, `libexec/`,
`launch.json` and `shared/` in the data directory; `trust/`, `env/` and
`projects/` in the state directory; `downloads/` in the cache directory. What is
unpacked is data and what is downloaded is cache: a tool runs with its download
gone, so a cache emptied at any time takes nothing that is installed, and
offline use (principle 10) ends only for a tool never unpacked here. What a
`verify` fetches and unpacks is kept apart from both and removed when the check
ends, and by the next command when it was killed.
A sealed environment carries `HERMETIC_HOME` when there is one, and otherwise
the platform's own variables (`HOME`, the `XDG_*_HOME` ones, `%AppData%`,
`%LocalAppData%`), so a command that calls hermetic finds the same root.

- **D7b. A project has two keys, both hashes of a physical absolute path.**
  `<repository>` is the repository's git common directory: the `.git` of the clone,
  which every worktree of it reaches through its own `.git` file. A `.git` file is
  taken only when the git directory it names names it back (a worktree's `gitdir`,
  a submodule's `core.worktree`), and the directory that one says it shares only
  when it is among that directory's `worktrees`: a file that points at another
  repository's git directory binds nothing. A git directory that names no working
  tree (`--separate-git-dir`) binds the tree to its own directory, as a project
  outside any repository is. `{state}` hangs on it, and so does the approval,
  which is one project's: `<project>` is a hash of where the project is in its
  working tree (`docs/site`, `.` for the top), the same in every working tree.
  So allowing a project of a clone covers it in the clone's worktrees, a second
  clone asks once, and two projects of one repository are allowed, and
  forgotten, each on its own. They share `{state}`, as they share the
  repository. `<checkout>` is the project directory. The index hangs on
  it, since it holds paths into one working tree; a tool directory hangs on
  neither (D14). Outside a repository both are
  the project directory. Each directory holds a `path` file naming what it stands
  for. A clone that moves gets new keys and asks again. The location of the git
  directory is the one thing a cloned repository cannot choose for itself; the
  manifest's content and the remote URL both can be copied or written by it.

Machine-written state (`approvals/`, `index/`, `uses`, `tools.json`) is
versioned, never edited by hand, and replaced atomically, by `filesystem`: a
temporary file beside the target, synced, renamed, the directory synced.

## Formats

- **D8. TOML 1.1 for everything people read: manifest, lock, host
  configuration.** Decoding is strict: an unknown key is an error. Parsing, strict
  decoding and the edits of a manifest come from `go.farcloser.world/toml`: an
  edit changes the bytes of one value and no other.
- **D10. Staleness is a digest.** The lock records, per package, the SHA-256 of
  the manifest entry's fields that resolution depends on: source, version,
  unpacking, provided names, accepted links, the release's spellings, what
  differs by platform, identities, what is given up (not its reason), excluded
  platforms. A mismatch is a stale entry (M6). `unsealed` is outside it:
  changing it needs no network, only a new `allow`.
- **D12. Descriptions use a closed placeholder set, never a template language.**
  `{version}`, `{major}`, `{tag}`, `{os}`, `{arch}`, `{ext}`, `{exe}`, plus
  `names` (the release's spelling of an OS or architecture), `ext` by operating
  system, and a table per platform for what differs there. Versions are limited
  to letters, digits and `.+-_`, since they are spliced into URLs. Around that
  set, each a plain value (U7b):
  - `tag` says how the release's tag is made of the version (`v{version}`,
    `go{version}`, `jq-{version}`), and `versions` where versions are listed
    when that is not the source's own repository (`github-tags`).
  - `unpack` names the format (`tar.gz`, `tar.xz`, `tar.bz2`, `tar.zst`, `zip`) or
    `none` for a file that is the executable itself.
  - `provides` maps a name to a path, or a path to the list of names it answers to,
    for a multi-call executable with a hundred names.
  - A platform's table gives emulation up, with a reason (`opt-out.emulation`): the
    platform then takes programs built for another architecture of its system, in
    its own file or in the one its table names. Nothing else says that a platform
    runs another's build.
- **D12b. On a forge, a file is found, not computed.** A source's file name may
  hold `*`: it is matched against the release's list of files, and exactly one
  must match per platform (U7c). The lock records the name found. A release whose
  file name is an irregular function of its version (Git for Windows drops and
  renumbers version segments) needs no rewriting rule: `Git-*-64-bit.tar.bz2`
  finds it.

## Components

Each is an internal package with a small contract, tested as a black box through
that contract. The CLI composes them.

| Package | Contract |
|---|---|
| **cli** | Subcommands, flags, human and `--json` output, exit codes. The only package that prints. |
| **manifest** | Read, validate, merge includes, and edit the manifest; compute each entry's decision digest (D10) and the effective manifest's decisions for `allow`. Knows nothing of networks. |
| **lockfile** | Read and write the lock in canonical form; say which entries are stale against a manifest. |
| **describe** | From a repository or an address to a manifest entry: what `add` writes (U7). |
| **resolve** | From a manifest entry to a lock entry: version listing, the cooldown, the file of each platform, its evidence, unpacking, provided names. |
| **github** | The forge client: releases and their files, tags, repository and owner numbers, attestations by digest. |
| **verify** | Given a file and the material of an entry's evidence, establish each piece; return what holds and why. Owns the trust roots. Reads no variable. |
| **fetch** | Every network access: the TLS levels, the forge credential, offline mode. Nothing else opens a connection. |
| **store** | Keep a download under its digest; unpack one, hashed first, into a directory of its own; say where a file of it is; prune. |
| **prepare** | For one checkout: check the approval, make sure the store holds what the lock names, write the env directory and the index. The only writer of what the launcher reads. |
| **approval** | What was allowed of a project, and whether the manifest's decisions still match it. |
| **project** | Find the project of a directory, and the repository it belongs to (M9, D7b). |
| **seal** | Build an environment from rules and the caller's environment. Shared by `hermetic exec` and the launcher. |
| **index** | The on-disk form of what a name runs, and the freshness check. |
| **locate**, **run** | Find the next command on `PATH`; hand over to a program. The launcher's. |
| **root**, **host** | Every path under the root, and the host configuration; refuses unknown `HERMETIC_*` variables. |
| **machine**, **platform**, **version** | What a binary was built for; the names of platforms; the order of versions. |
| **digest**, **textfile**, **drawn**, **location** | SHA-256 and no other; a bounded read of a text file; what is safe to draw on a terminal; a directory made beneath its root. |

`cmd/hermetic-launch` imports `index`, `seal`, `locate` and `run`, and nothing
else of hermetic: it is told its root (D3b).

## Flows

### Writing the lock (`lock`, `add`, `update`)

1. Read the effective manifest; find the stale entries, or the ones named.
2. `update` first lists versions and applies the cooldown and the downgrade
   rule (V4).
3. For every platform of the manifest, find the file and download it. Its digest
   is what was read.
4. Verify every piece of evidence the entry names, against the identities in
   the manifest (V7, V8). Compare with the previous lock entry: a new signer, a
   file replaced at the version locked stop here, naming the flag or the
   manifest line that accepts it (M7, V10). `add` does the same before it writes
   an entry: a file nobody vouches for, with no decision to take it so, is never
   unpacked.
5. Unpack what was verified, to read what it provides and what each binary was
   built for. All platforms, from any host whose disk can hold the files (D16).
6. Write the lock, whole, in canonical form. `add` and `update` also edit the
   manifest, by the bytes of the values they change.

A failure at any step writes nothing.

### Installing and preparing (`install`, the cold path)

1. Read manifest and lock; refuse a stale project (M6).
2. Write the `uses` record, first: what is unpacked next is then never
   something no project names, which a prune running at the same time would take.
3. For each package of this platform, make sure the store holds it unpacked
   (D15): the directory is there, or its download is hashed and unpacked, fetched
   first when the downloads do not hold it.
4. Write the tool directory (D14) and the checkout's `index/`.

Nothing here reads evidence or a publisher: what is installed is what the lock
names.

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
   time. A project nobody allowed whose files cannot be read (a manifest that
   is not TOML, an include that is not there) stands aside the same way, with
   the reason, and no entry is written: an entry is fresh by the files it was
   computed from, and such a project names none that can be read. There, each
   call starts hermetic. One that was allowed is refused, with what is wrong
   with its files. A tree whose repository cannot be read stands aside too,
   allowed before or not: an approval is of a project of a repository, none
   can be looked for, and what was allowed is found again when the repository
   is.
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
each name's version under the repository's key and the project's. `prepare` writes link-reachable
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

A host is the one thing of that text its reader knows a publisher by, so it
is held to the form a URL carries: a name of lower-case letters, digits,
hyphens and dots, or an address, its port or none, nothing before it. A name
in another script's letters is written in its `xn--` form, and a source holds
no user, no password and no placeholder in its host. The host of a source, of
an address of evidence and of a table of `[opt-out]` are read by the same
rule. An address has a path, which is where its host ends: evidence written
from a tool's address (`{url}.sig`) adds to that path and is at the tool's
host.

## Running tools

- **D14. The sealed `PATH` is a directory of names, not a list of store paths.** A
  tool directory holds one entry per provided name, and beside it a
  record (`tools.json`) of the file each name runs and of what the lock says of
  each package's download. The directory is named after the digest of that record, so what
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
  store holds is a symbolic link straight into the store, so a recipe
  calling `fmt` a thousand times never starts hermetic (R10). `unsealed` changes nothing here: it is about a typed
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
  its directory. Two programs of the runtime keep their arguments only with nothing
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
  as the directory's record describes it, holds its download to the record's digest, and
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
  `env` with references expanded; `PATH`; and `HERMETIC_HOME`,
  `HERMETIC_PROJECT` and `HERMETIC_OFFLINE`, so that a recipe can call `hermetic`
  (R17). The forge credential is not among them. The index stores the rules (names and patterns to pass, values
  to set), and `seal` applies them to the caller's environment at each start, so a
  value such as a token is never written to disk.
- The process umask is the caller's. hermetic changes it nowhere on the path to a
  tool.
- Links in `$HERMETIC_HOME/bin` are symbolic links to `libexec/hermetic-launch`, hard
  links on Windows. Preparing adds a link when a project or the global manifest
  first provides a name. No link is ever removed: the root keeps no record of
  which project a link was made for, and a link nothing provides stands aside.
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

- **D15. An unpacked directory is named by what it was made from.** Its key is
  the SHA-256 of the download's digest, the format, the file's name where the
  download is itself the file, and the links accepted as they are (D16): all
  that decides what unpacking writes. The key is local: no file of a project holds it,
  and nothing is compared with it. A directory is made beside the store,
  flushed, and renamed into place, so one that is there is whole, and an
  interrupted unpack leaves none. Its files are made read-only, and its
  directories where the system honours that: on Windows a directory takes new
  files whatever its attribute. Two processes
  that unpack the same download make the same directory; a lock file per key
  makes the second wait instead. Beside the files is the list of those the
  archive marks executable: a Windows volume keeps no such mark, and `lock` and
  `add` there propose a package's programs from that list. Nothing is checked
  against it.
- **D16. Unpacking is a function of the download, and writes inside one
  directory.** The unpacker is hermetic's own, on the standard library's tar and
  zip and on `go-compress`'s decoders; the format is the lock's, never guessed
  from the bytes. It writes regular files, with the executable bit, and symbolic
  links, and nothing else an archive carries: no owner, date, permission or
  attribute. Every entry is written through a handle on the directory
  (`os.Root`). An entry that escapes it, or a link that points outside it, alone
  or through the directory's other links, fails the unpack: by the names, on
  every host, and as the disk follows them, where it takes two names for one.
  An archive with two names such a disk takes for one (`Tool` and `tool`) is
  unpacked only where they are apart: elsewhere the unpack is refused, naming
  the two, and the package is locked and installed from a host that tells them
  apart. An entry may name the links it accepts as they are (`outside-links`,
  each a link's path in the archive): a package that is a snapshot of a system,
  as Git for Windows is of MSYS2, holds links into what that system serves at
  run time (`dev/fd` to `/proc/self/fd`). Such a link is kept as written; the
  store follows no link, and a provided path that goes through one is refused.
  A tar archive's hard link is a second name for a file it holds: the directory
  has a file there, with that content. What is written is counted, bytes and
  entries, against limits, and an archive past them fails.
- **D16b. One algorithm, SHA-256, named wherever a digest is written**, set in
  one place (`internal/digest`).
- `store prune` removes the unpacked directories no `uses` record of its window
  names, and every download: a download can be fetched again. Neither goes
  within an hour of being written, or within the window when it is shorter: a
  project still being prepared may hold it.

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
- **D18. Provenance is read from a bundle.** SLSA provenance that is a DSSE
  envelope with no bundle, as older generators wrote it, is not read (V5).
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
  signature of a file is checked over the download as it streams from the store,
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
  its own under `trust/`. `install` and the launcher never touch
  TUF.

## Network

- **D23. One door.** `fetch` is the only package that opens a connection: TLS 1.3
  with post-quantum hybrid key exchange required (H5), the forge credential per
  host, and offline mode as an error naming the URL. The certificate authorities
  are the system's and the proxy is the one the caller's environment names
  (V14): hermetic sets neither. The transports are `go.farcloser.world/xhttp`'s,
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
  sent again by xhttp's `retry`, seven times at most, about half a second after
  the first and twice as long after each, eight seconds at most, some half a
  minute in all: a host that fails for that long or less, then answers, is not
  a failure of the command. A wait the host asks for with
  `Retry-After` is made when it is eight seconds or less, and the answer is the
  failure otherwise. A 429, and a 403 that says a limit is reached, are never
  asked again: the host is left alone, and the error says when it answers. What
  no attempt changes is not tried twice: a handshake refused, a certificate not
  trusted, a redirect out of https, offline. No attempt begins once forty-five
  seconds have passed since the first: the retry is for a failure that passes
  within the minute. That is more than the thirty seconds a dial is given, so a
  connection that could not be made in time is tried once more, and less than
  the minute a silent host is given, so a host that takes a request and never
  answers is asked once. A host that fails at once still costs half a
  minute before the command fails, and one that asks for eight seconds each
  time forty seconds. The bound ends no attempt, and is none on the body. It is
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
- The forge client is small and hermetic's own: releases and their files, tags,
  repository and owner numbers, attestations by digest, GitHub's statement of a
  release. GitHub is the one forge.

## Errors and output

- **D24. One error class per thing a caller acts on**, each a sentinel error of
  the package that finds it, which the CLI maps to an exit status that is part
  of the contract: 10 not locked or stale, 11 not verified, 12 offline, 13
  network, 14 no such project, tool or name; 1 is any other failure, 2 usage,
  and 127 a command `exec` does not find.
- **D25. Results on standard output, progress and diagnostics on standard error.**
  `--json` gives a versioned shape on the commands A1 lists.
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

- **Black-box, at the two executables.** Tests run the commands a user types
  against a temporary root, and the built launcher as a child process.
- **A publisher stand-in.** An `httptest` server plays GitHub's API and
  downloads: releases, files, attestations, rate-limit answers. Tests make
  their own minisign, OpenPGP and CMS keys; sigstore is held to a real signed
  release, kept with the tests beside the trust roots as they were then.
- **The launcher's dependency list** is asserted.

## Building blocks

What hermetic does not write itself. A need one of these meets is met there,
and what it lacks is added there, never beside it.

| Need | From |
|---|---|
| TOML: strict decoding, edits by byte range, writing a table | `go.farcloser.world/toml` |
| Files: atomic write, locks, the platform's directories | `go.farcloser.world/filesystem` (`WriteFile`, `flock`, `dirs`) on `go.farcloser.world/xos`; the standard library's `os.Root` inside a directory |
| The downloads | `github.com/mycophonic/primordium` `store/cache` (D4) |
| Archives | the standard library for tar and zip; `github.com/forkcloser/go-compress` for gzip, bzip2, xz and zstd |
| A GitHub attestation's bundle, which GitHub serves compressed with snappy | `github.com/klauspost/compress/snappy` |
| Digests | `go.farcloser.world/integrity` `digest`, held to SHA-256 by `internal/digest` |
| HTTP | `go.farcloser.world/xhttp`: its transports and TLS levels (D23), `retry`, `resume` |
| minisign, OpenPGP, CMS, sigstore, TUF | `go.farcloser.world/trust` |
| Errors, exit codes, CLI parsing | the standard library's `errors` and `flag` |

What stays hermetic's own, because no library of ours does that job: the
unpacker (`go-compress`'s `Untar` keeps no link, applies no limit and writes a
name twice), bounded reads of a file and of an answer, and the confinement of
names and paths.

## What is not served

Uses this design gives up, or serves only under a named opt-out. None of them
changes a requirement (principle 12).

- **Tools found on the ambient `PATH`.** A sealed command has no ambient `PATH`
  and no directory of the operating system. A recipe that locates `brew` or
  `gpg` with `command -v` is run outside the seal, or the tool is pinned, or the
  manifest names the host's file (R1).
- **The runner's own Git and bash on Windows.** Not in the sealed `PATH`; the
  project declares them (R14).
- **A cache of installed tools.** A CI job caches the downloads and unpacks them
  at each run; a cache of anything else in the root is not defended (S3).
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

## Where the code is not there yet

What this document says and the code, at the commit this file is in, does not
do. Each item is removed from this list by the change that closes it. A defect
against a requirement is an issue in the tracker, not a line here.

- **The downloads are hermetic's own code** (`internal/store`, `blob.go` and what
  it stands on), not primordium's cache. The cache lacks three things, to be
  added there: a write that is told no digest and answers with the SHA-256; the
  removal of one entry; a listing of its entries, with the time each was
  written, for `store prune`. It follows a symbolic link found in its
  directory, so a restored directory can make it write a download's files where
  such a link leads: a cache that may be restored is opened beneath its root.
  And it has no release since v0.15.1.
- **A file being locked is read to its end, whatever its size.** The read of a
  download stops at a size only once a lock records one.
- **hermetic writes its lock by hand**, with its own quoting of TOML. `toml`
  edits a document and has no writer of a whole one, and a lock built by edits
  costs the square of its sections.
- **Nothing is benchmarked.** A launcher runs for every typed name, and nothing
  measures what one costs.
- **No test kills a writer of the store**, and none sets a hostile `SIGSTORE_*`,
  `TUF_*` or `SSL_CERT_FILE` to hold V14.
