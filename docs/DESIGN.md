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
  It imports the Go standard library and nothing else.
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
  standard library only; a test asserts its dependency list. When it cannot answer
  from the index, it runs `hermetic` and lets it decide.
- **D4. hermetic owns its store.** The store needs verified-only reads, one lock per
  digest with a readable holder, read-only entries, unpacked trees with a canonical
  digest, holds, and pruning by what manifests pin. primordium's cache differs on
  each point: it lets readers stream an entry still being written, writes entries
  private to the user, evicts the oldest to stay under a size quota, and its shared
  constructors place it under the user's cache directory. A component that would
  need all of its properties changed is a different component. The store is an internal package built on
  primordium's file locks and atomic writes and on `xos`; it can move to primordium
  once a second consumer wants it.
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
- **D7. One root, one directory.** `HERMETIC_HOME`, defaulting to `hermetic` under
  the platform's per-user data directory. No part of it lives elsewhere, so a second
  principal is one variable and a sandbox is one rule.

## The root

```
$HERMETIC_HOME/
  config.toml                 host configuration (H7)
  policy.toml                 the principal's policy (P1)
  hermetic.toml, .lock        the global manifest (R11)
  bin/                        links: one launcher per declared name (R4)
  libexec/hermetic-launch     the launcher the links point at
  store/
    blobs/sha256/<aa>/<digest>      files as downloaded
    trees/sha256/<aa>/<digest>/     archives unpacked; the digest is the tree's
    locks/                          one lock file per digest in flight
  verified/                   marks for entries this root verified; never cached (D5)
  trust/                      trust-root snapshots (V13, V14)
  projects/<repository>/      keyed by the git directory, shared by worktrees
    approval.json             what was allowed, and each name's approved version (R7)
    state/                    {state} (R12)
    checkouts/<checkout>/     keyed by the project directory
      index/<name>            what the name runs here (R10)
      bin/                    the sealed PATH's tool directory (R1)
      uses                    last use, for prune (S4)
  shared/                     {shared} (R12)
```

Machine-written state (`approval.json`, `index/`, `uses`, marks) is versioned,
never edited by hand, and replaced atomically: a temporary file beside the target,
synced, renamed, the directory synced.

## Formats

- **D8. TOML 1.1 for everything people read: manifest, lock, registry, policy, host
  configuration.** Decoding is strict: an unknown key is an error. Parsing, strict
  decoding, canonical formatting and byte-range edits come from `forkcloser/go-toml`.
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
  `{version}`, `{os}`, `{arch}`, `{ext}`, `{exe}`, plus `names` (the release's
  spelling of an OS or architecture) and `overrides` per OS or platform. Versions are
  limited to letters, digits and `.+-_`, since they are spliced into URLs.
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
| **index** | The on-disk form of what a name runs, and the freshness check. Standard library only. |
| **root** | Every path under `HERMETIC_HOME`; refuses unknown `HERMETIC_*` variables. |
| **policy** | Load every applicable policy, fail closed on an unreadable one, answer whether a manifest or an operation is allowed. |

`cmd/hermetic-launch` imports `index`, `seal` and `root`'s path half, and nothing
else of hermetic.

## Flows

### Writing the lock (`lock`, `add`, `update`)

1. Read the effective manifest; find the stale entries, or the ones named.
2. For each, get its description: from the entry, or from its registry at the pinned
   commit (D11). `update` first lists versions and applies the cooldown and the
   downgrade rule (V4).
3. For every platform of the manifest, select the asset, download it into the store,
   and unpack it. All platforms, on any host: unpacking and inspection are pure
   functions of the bytes (D15, D16).
4. Verify everything the description says the publisher offers, against the
   identities in the manifest (V7, V8). Compare with the previous lock entry: lost
   evidence, a new signer, a changed description stop here, naming the flag or the
   manifest line that accepts it (M7, V10).
5. Write the lock, whole, in canonical form. `add` and `update` also edit the
   manifest, by byte range.

A failure at any step writes nothing.

### Installing and preparing (`install`, the cold path)

1. Read manifest and lock; refuse a stale project (M6).
2. Evaluate policy (P1) and host requirements for this platform (V11).
3. For each package of this platform, make sure the store holds the tree the lock
   names: present and marked, or present and hashed now, or downloaded, checked
   against digest and size, unpacked and checked against the tree digest.
4. Write the checkout's `bin/` and `index/` (below), then the `uses` record.

### Running sealed (`exec`)

Prepare if the index is not fresh, then build the environment with `seal` and hand
over. No approval is involved (R9).

### A typed name (the launcher)

1. The name is `argv[0]`'s base name.
2. If `HERMETIC_SEALED` names a checkout, that is the project: a process inside a
   sealed environment keeps resolving against it wherever it changes directory to.
   Otherwise walk up from the current directory, one `stat` per directory for
   `.hermetic/hermetic.toml`, stopping at the repository boundary (M9).
3. Read `index/<name>` for that checkout. Its header lists the files it was computed
   from (manifests, locks, the approval) with size, modification time and file
   identity; one `stat` each says whether it is fresh.
4. Fresh: build the environment and hand over (`execve`; on Windows a child process,
   R14).
5. Not fresh, or absent: run `hermetic launch <name> -- <args>`, which prepares and
   then runs the tool, or says once that the project is not allowed and falls
   through (R8).
6. No project, or the project does not provide the name: the same against the global
   manifest's index, then the next `PATH` entry after the links directory.

Freshness by `stat` is a shortcut, not the authority: `hermetic` decides from
content, compares the decisions with the approval, and only then writes an index.
The launcher never grants anything; it replays what was granted.

### Allowing

`allow` computes the effective manifest's decisions (names with source and identity,
variables, `PATH` additions, locations), shows them, and records their digest and
each name's version under the repository's key. `prepare` writes link-reachable
index entries only when the current decisions match the record, a newer version of
an approved name excepted (R7).

## Running tools

- **D14. The sealed `PATH` is a directory of links, not a list of store paths.** The
  checkout's `bin/` holds one entry per provided name. A tool with no environment of
  its own is a symbolic link straight into the store, so a recipe calling `fmt` a
  thousand times never starts hermetic (R10). A tool with its own `env`, or
  `unsealed`, is a link to the launcher. On Windows every entry is a hard link to
  the launcher, since an executable linked away from its directory loses the
  libraries beside it.
- The environment a process gets is `seal`'s output from: the built-in OS list; the
  host's pass-list and detected profiles; the project's `pass-env`; the manifest's
  `env` with references expanded; the tool's own `env`; `PATH`; and
  `HERMETIC_SEALED`. The index stores the rules (names and patterns to pass, values
  to set), and `seal` applies them to the caller's environment at each start, so a
  value such as a token is never written to disk.
- The process umask is the caller's. hermetic changes it nowhere on the path to a
  tool.
- Links in `$HERMETIC_HOME/bin` are symbolic links to `libexec/hermetic-launch`, hard
  links on Windows. `prepare` adds a link when an allowed project or the global
  manifest first provides a name; `doctor` removes those nothing provides.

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
  an entry that escapes it, or a link that points outside it, fails the unpack.
- A `Put` writes to a private temporary file, checks digest and size, then renames
  into place. Readers only ever see committed entries. Entries and trees are made
  read-only.
- One lock file per digest, held for the download and unpack, carrying the holder's
  process id so a waiter can say what it waits for. Locks die with their process.
- A hold is a shared lock on an entry for as long as a hermetic process uses it;
  `prune` skips held entries and those a recent `uses` record pins.

## Verification

- **D17. sigstore bundles through `sigstore-go`.** Keyless signatures and GitHub
  artifact and release attestations are bundles; `sigstore-go` is the reference
  verifier and what `gh attestation verify` uses. Identity policies are built from
  the manifest's source and signer, each matched against its own certificate field.
  It is imported by `verify` alone.
- **D18. SLSA provenance is verified when it is a bundle.** Older generator output,
  a DSSE envelope without a bundle, needs a transparency-log lookup; it is added
  when a package needs it, without `slsa-verifier`.
- **D19. minisign is implemented here.** The format is Ed25519 over a BLAKE2b-512
  prehash with a signed trusted comment: a small, fuzzed package, no dependency.
- **D20. OpenPGP is the fleet's verifier.** limen has one (standard library only,
  keys pinned by full fingerprint, RSA and Ed25519, SHA-2 only). It moves to a
  shared module and gains detached binary signatures.
- **D21. Trust roots are embedded, refreshed and snapshotted.** The sigstore
  public-good root and GitHub's ship in the binary and are refreshed over TUF only
  by commands that write the lock or verify from sources, under one lock in the
  root. The last verified snapshot is kept in `trust/` for `--offline`. `install`
  and the launcher never touch TUF.
- **D22. Host requirements are read from the binaries.** ELF: the interpreter and
  the highest versioned glibc symbol, or static. Mach-O: the minimum OS load
  command. PE: the subsystem version. Recorded per platform in the lock at `lock`
  time, checked against the host by `install`.

## Network

- **D23. One door.** `fetch` is the only package that opens a connection: TLS 1.3
  with post-quantum hybrid key exchange required (primordium's transporter, with the
  hybrid made mandatory), the forge credential per host, mirror rewrites and the
  added CA from the host configuration, and offline mode as an error naming the URL.
- Downloads resume by range with a strong validator, so a file republished mid-way
  is an error and never a splice.
- The forge client is small and hermetic's own: releases, assets, tags, repository
  and owner ids, attestations by digest, release immutability, git objects (D11).
  GitHub first; another forge is another implementation of the same interface.

## Errors and output

- **D24. One error class per thing a caller acts on**, each with an exit code that is
  part of the contract: stale, not allowed, verification failed, policy refused,
  offline, host requirement unmet, not found, network. primordium's `fault` classes
  where they fit.
- **D25. Results on standard output, progress and diagnostics on standard error.**
  `--json` gives a versioned shape for every command that reports.
- The launcher prints nothing on the warm path. When it must speak, the line starts
  with `hermetic:` so that it is never taken for the tool's.

## Windows

- No `execve`: the launcher starts the tool as a child with inherited standard
  streams, forwards console control events, and exits with the child's code.
- Links are hard links to the launcher, copies where a volume boundary forbids them.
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
| TOML | `forkcloser/go-toml` | nothing |
| Files | `forkcloser/xos`; primordium `filesystem` (atomic write, `flock`, `dirs`) | parent-directory sync in the atomic write (primordium) |
| Archives | `forkcloser/compress` | file modes, symbolic and hard links, zip as a library (compress) |
| Digests | primordium `digest` | nothing; the tree digest is the store's |
| HTTP | primordium `network/transporter` | post-quantum hybrid as a requirement, not a preference (primordium) |
| OpenPGP | limen's verifier | move to a shared module; detached binary signatures |
| sigstore | `sigstore-go` | nothing |
| Errors, exit codes, logging | primordium `fault`, `app/shutdown`, `app/logger` | nothing |
| CLI parsing | `alecthomas/kong` | nothing |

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
   `migrate`, limen's recipes and setup step on the new CLI. M8, U5, U6, X2, X3.
5. **Administration and reach.** Policy, mirrors, `vendor`, `sbom`, `store prune`,
   the aqua importer, artifacts at a commit, other forges. P1, P2, H7, H8, A2, S4,
   U8, U10.

Slice 1 needs from other repositories: compress's file modes and links, and the
transporter's required hybrid. Nothing else waits on anyone.

## Open points

- **Unpacking formats beyond tar and zip** (`dmg`, `pkg`, self-extracting
  installers): which a first registry needs, and whether each can be unpacked on
  every host (D15 depends on it).
- **A resource a tool finds through `argv[0]`** without resolving links would miss
  when started through the env directory's symbolic link (D14); the entry would then
  need a launcher. Whether any fleet tool does is to be measured in slice 1.
- **The index's exact form** (one file per name, or one per checkout): settled by
  the launcher benchmark in slice 3.
- The three open questions of REQUIREMENTS.md.
