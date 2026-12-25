# hermetic: requirements

What hermetic is for, who uses it, and what a user can rely on. How it is built is
[DESIGN.md](./DESIGN.md).

Each requirement has an identifier so that it can be argued, changed and tested by
name. "Must" is a requirement of the first release unless it is marked *(later)*;
[DESIGN.md](./DESIGN.md#build-order) says in which order they are built.

## The promise

A project declares every binary and archive it needs in one manifest. hermetic
provides exactly those, each pinned by digest to one version and authenticated
against the publisher the manifest names. A name the project declares always runs
the binary hermetic verified, never what the host happens to have. A checkout plus
hermetic is the whole toolchain, on every machine and in CI.

hermetic seals which binary runs and with what environment. It does not seal what a
binary loads from the operating system: every macOS binary links the system library,
and a dynamically linked Linux binary loads the host's C library. hermetic records
what each binary needs from the host and checks it, so a mismatch fails at install,
by name, not at run time.

Correct is the default: every protection is required unless the manifest records,
per package and with a reason, that the publisher does not provide it. hermetic is a
tool for anyone's project and assumes nothing about one organisation's conventions.

## Threats

hermetic defends against what enters a project from outside it:

- a release asset replaced after the fact, or altered by a mirror, CDN or proxy;
- a version tag moved onto other code;
- a release signed or built by someone other than the publisher the manifest names,
  including a repository renamed or re-registered under the same name;
- an update to an older version, or to one published minutes ago;
- a registry that changes its description of a package;
- a host tool standing in for the one the project pinned;
- a store restored from a cache that another job wrote.

It does not defend against:

- **A publisher whose own release pipeline was compromised.** A release built and
  signed by its real workflow verifies, whatever it contains. The cooldown narrows
  that window.
- **The project itself.** Running a project's commands runs its code with the user's
  rights. hermetic's rules on locations, `PATH` and the environment keep its own
  statements true; they are not a boundary between the project and the user.
  Containment is a sandbox's job, and hermetic tells the sandbox what to allow.

One thing hermetic adds to a project's reach, and must therefore gate: with names
resolved by directory, typing `git log` in a freshly cloned repository would run that
repository's own `git`. `allow` is the consent that running the project's build
already implies, asked before any typed name resolves to the project.

## Who uses it

| Persona | Wants |
|---|---|
| **Owner** | Add, update and remove dependencies; know each is what it claims to be. |
| **Contributor** | Clone, run the project's commands, get the right tools with no setup. |
| **CI** | The same tools, fast and cached; red on anything unverified. |
| **Agent** | A coding agent in a sandbox: the same tools, no prompt it cannot answer, no write outside where allowed. |
| **Auditor** | Every input, its origin, how it was authenticated, every protection given up, from committed files alone. |
| **Bot** | An update bot: a bump as a reviewable change. |
| **Administrator** | Constrain what any project may pull in; route downloads through mirrors. |

## Vocabulary

- **Manifest**: `.hermetic/hermetic.toml`. What the project decides: which packages,
  at which versions, from whom, trusted on what evidence, with which exceptions, and
  how its commands run. Written by people, and by hermetic's commands on their behalf.
- **Lock**: `.hermetic/hermetic.lock`. What hermetic resolved and verified for the
  manifest: per package and platform, the exact file, its digest and size, what it
  unpacks to, what it needs from the host. Written by hermetic only.
- **Package**: a manifest entry. A **tool** provides executables. An **artifact** is
  fetched and verified but never run by hermetic; the project asks for its path.
- **Source**: what a package is, independent of how its bytes travel: a forge and a
  repository (`github:acme/fmt`, `github:ghe.corp.example/acme/fmt`), or an HTTPS URL
  pattern.
- **Description**: how to get and authenticate a package: asset names per platform,
  where versions are listed, what the archive provides, what evidence the publisher
  offers. It comes from a registry, or is written in the manifest entry.
- **Registry**: a catalogue of descriptions, keyed by source, with no versions chosen.
- **Evidence**: a signature, attestation or provenance statement. **Material**: the
  files it is made of. **Identity**: who the evidence must come from.
- **Opt-out**: a protection given up for one package, with a reason. **Missing**: a
  record the publisher does not provide, with a reason. Kept apart so that the first
  stands out.
- **Environment**: what a command run through hermetic sees: `PATH` and variables.
- **Links**: one directory first on the user's `PATH`, holding a launcher per declared
  name, which resolves the name by the current directory's project.
- **Allow**: the user's approval of what a manifest decides about what runs and where
  it writes; without it the project's names do not resolve through links.
- **Location**: a directory the manifest names for tools to write to.
- **Store**: verified packages, shared by all projects, addressed by digest,
  read-only once written.
- **Root**: the one directory holding everything hermetic reads or writes for one
  principal. **Principal**: whoever runs hermetic: a person, an agent, a CI job.
- **Policy**: rules outside any project that narrow what a manifest may do.
- **Host configuration**: the principal's own settings: pass-list, mirrors, proxy,
  added certificate authority.

## Principles

1. **hermetic once per machine, one step per clone.** After a clone, one
   `hermetic allow`, and nothing else.
2. **Correct by default, weaker only by name.** Every protection on every package;
   an exception is per package, with a reason. No global weakening switch.
3. **Protection never silently degrades.** An update that loses evidence the previous
   version had is refused unless the owner records why.
4. **People decide, hermetic resolves.** Every decision, and above all whom to trust,
   is in the manifest, where a person wrote or accepted it. Every fact hermetic
   derived is in the lock. hermetic never writes a decision a person did not ask for.
5. **The committed files are the whole truth.** Manifest and lock together say what
   the project depends on; installing and running need nothing else.
6. **Every supported platform, at every change**, so an owner on macOS cannot break
   Linux CI or a Windows contributor.
7. **Verify where it means something**: everything when the lock is written; the
   digest when a package is used.
8. **Every error says what, why and what to do**, naming the package, the property,
   what was expected and what was found.
9. **Quiet when it works**: output only while downloading or verifying.
10. **Offline after the first fetch**: using and re-verifying need no network.
11. **Same for people, CI and agents**: nothing waits for input.
12. **A use that needs a protection weakened is not served.** No requirement is
    relaxed because something in use today depends on its absence. The use is given
    up, or it carries a named opt-out where one exists.

## Requirements

### Manifest and lock

- **M1** The manifest is TOML 1.1 at `.hermetic/hermetic.toml`, with a `schema`
  number. A hermetic reads every schema up to its own and refuses a newer one, naming
  the release that reads it.
- **M2** A manifest entry holds only decisions: source, version, which registry
  describes it or its own description, identities, opt-outs, missing records,
  excluded platforms, the environment of its tools.
- **M3** The lock holds only what hermetic resolved: for each package the version, the
  origin of its description, and per platform the URL, digest, size, unpacking, the
  digest of the unpacked tree, host requirements, provided names with their paths,
  and the material with its digests.
- **M4** Only `add`, `update`, `remove`, `lock` and `init` write the manifest or the
  lock, under a lock file. `install`, `exec`, `verify` and links never write either.
- **M5** hermetic's commands change the manifest by the bytes of the value they
  change; every other byte, comment included, survives.
- **M6** A manifest entry that the lock does not match (a changed version, source,
  identity or exception) makes the project *stale*. A stale project fails as a whole:
  every name it provides refuses to run, each refusal naming the entry and the
  command that resolves it. hermetic's own commands keep working.
- **M7** `hermetic lock` resolves what is stale and nothing else. It never changes a
  decision: when resolving needs one (a new signer, lost evidence, a version inside
  the cooldown or older than the locked one), it fails and names the flag or the
  manifest line that makes it.
- **M8** A manifest may include other manifests from the same repository, each with
  its own lock beside it. The effective manifest is the union, of the environment
  (`env`, `pass-env`, `path`) as of the packages; a variable set two ways is an
  error, and the including manifest's additions to PATH come first. A name provided twice
  on one platform is an error unless the including entry says which include it
  overrides; an include may exclude names; the including manifest's platforms govern,
  and a tool of an include that is for none of them is not the project's.
  Includes may nest; a cycle is an error. An include may be frozen by the manifest
  that includes it: no command rewrites it or its lock, which move together with
  whatever keeps them, and what it includes is frozen with it.
- **M9** A directory's project is the nearest manifest above it, within its
  repository: the search stops at the repository boundary. A worktree or a nested
  clone is its own project. Nothing is inherited implicitly.
- **M10** A project relying on behaviour newer than its schema implies states
  `requires = { hermetic = ">= <version>" }`, which an older hermetic refuses.
- **M11** Platforms name the C library where it matters: `linux/amd64` is glibc,
  `linux/amd64-musl` its own platform; a static binary serves both.

### Verification

- **V1 Integrity.** Digest and size per platform, always; no opt-out.
- **V2 Authenticity.** At least one piece of evidence that the named publisher
  released these bytes; opt-out `authenticity`, with a reason.
- **V3 Provenance.** Built by a named workflow from a named repository at the
  release's tag. Recorded when published, never silently lost, required only by
  policy.
- **V4 Freshness.** No downgrade; no version younger than the cooldown; each has a
  flag for the one time it is meant.
- **V5 Evidence kinds**, strongest first: build provenance (SLSA, GitHub artifact
  attestation); keyless signature (sigstore) with transparency-log inclusion; key
  signature (minisign, OpenPGP); GitHub release attestation of an immutable release.
- **V6** A checksum file is not evidence. It is material when a signature covers it.
- **V7** Everything the publisher offers is verified and recorded, not only the
  strongest; losing any of it on update is refused (principle 3).
- **V8** An identity has two parts pinned apart: the source (repository by name and
  numeric id, owner id, ref pattern) and the signer. The signer is a workflow or
  builder (by repository and path, hosted runners), defaulting to one in the source
  repository; or an account (an OIDC issuer and the subject it vouches for), for a
  publisher that signs as a service account.
- **V8b** A ref pattern may name the version (`refs/tags/{version}`): the evidence
  must then come from this release's own tag, not from any tag the pattern allows.
  It is the default for a publisher that releases from tags.
- **V9** An identity is written in the manifest, from a registry's description or
  from the owner (`--signer`), never from the release being checked. Numeric ids are
  looked up from names at `add`, which shows them: trust on first use of the name.
- **V10** A change of signer with the source repository unchanged, by id, is accepted
  by `--accept-signer`, which shows old and new and rewrites the manifest. A changed
  source repository needs `--signer`.
- **V11 Records.** The publisher's SBOM is required for tools (`missing.sbom`, with a
  reason, when not published) and recorded for artifacts when published. Host
  requirements (static, minimum C library, minimum OS version) are always recorded
  and checked by `install`.
- **V12 When.** Writing the lock verifies everything, every platform, from the
  sources. `verify --changed <base>` does the same in CI for touched entries.
  `install` and first use check integrity and host requirements only.
- **V13** `verify --refetch` re-verifies from the sources; `verify --offline` from
  stored material and a stored trust root; `verify --no-opt-outs` fails on any
  protection given up. A `verify` keeps nothing of what it fetched: the store holds
  after it what it held before.
- **V14** Nothing in the environment steers verification: trust roots and settings
  come only from hermetic and its root. `TUF_*`, `SIGSTORE_*`, `COSIGN_*` are ignored.

### Adding and updating

- **U1** `add` takes a source (`acme/fmt`, a URL) or a registry-qualified alias
  (`corp:tc`). A bare name fails with the candidates.
- **U2** `add` and `update` take the latest stable version past the cooldown unless
  one is named; a named version inside the cooldown is taken and said to be.
- **U3** The cooldown has a default (three days) and overrides by source in the
  manifest. A downgrade needs `--allow-downgrade`. Other bytes at the version
  locked need `--allow-replaced`, with the tool named.
- **U4** `outdated` shows what `update` would take, with ages, and changes nothing.
- **U5** Registries are listed in the manifest, each pinned by commit, and nowhere
  else. No registry takes precedence by order: two that describe one source
  differently fail `add` until `--from` chooses.
- **U6** Moving a registry's pin changes no package. `update` re-reads a description
  that changed or no longer fits a new release, and shows the difference.
- **U7** A package no registry describes is described in its manifest entry: asset
  pattern, the release's spelling of OS and architecture, per-platform overrides,
  what it provides. Usual asset naming is recognised without flags.
- **U7b** A description can say, without a template language: that a tag carries a
  prefix (`go1.27.4`, `jq-1.8.2`); which tags are versions at all; that an asset is
  one file and not an archive; that one executable answers to many names; that a
  platform runs programs built for another architecture of its system under
  emulation, as a protection given up with a reason, which `list` and `show` report.
- **U7c** On a forge, an asset pattern is matched against the release's own list of
  assets. Exactly one must match per platform; none or several is an error naming
  them.
- **U8** hermetic has its own registry format, the same shape as a manifest
  description. The aqua registry is read through an importer that supports a stated
  subset of its format and refuses the rest by name. *(later)*
- **U9** Artifacts: a release asset or an HTTPS URL, with integrity and
  authenticity, optionally extracted; `hermetic path <package>` prints where it is.
- **U10** Source at a commit with no release (`github:owner/repo@<40 hex>`,
  optionally one folder): integrity by the git tree hash and a SHA-256 over the
  files; authenticity by the commit being reachable from the repository's own
  branches or tags, or signed. GitHub's generated archives are refused as assets.
  *(later)*
- **U11** A bot's bump is a `version` edit in the manifest, completed by
  `hermetic lock` (run by the bot or by CI) and checked by `verify --changed`. The
  cooldown applies to it as to `update` (M7), so a bot cannot bring in what a person
  would have had to ask for by flag.

### Running

- **R1** `hermetic exec -- <command>` runs sealed. `PATH` is the project's tools,
  then directories of the project the manifest adds, and nothing else: no
  directory of the operating system. A program of the host the project runs is
  named in the manifest, by operating system, with the one file it is
  (`[system.darwin]`, `git = "/usr/bin/git"`); it is then a name among the
  project's tools. One the host does not have where the manifest says refuses the
  whole environment, as does one whose name a tool provides. One the manifest
  marks `optional` does not refuse it on a host without the file: the
  environment stands, and the name finds no such command there, called in the
  environment or typed in the project, where it does not fall to the caller's
  `PATH`. `init` writes a
  default set (a shell, `sed`, `grep`, `awk`, `diff`, `cmp`, `git`, and on macOS
  what signs), or none.
- **R2** The sealed environment is built, not inherited, from three layers: what a
  process needs on its OS (built in); the host's pass-list from the host
  configuration, plus built-in profiles switched on by detection (GitHub Actions);
  the project's `pass-env` and `env`. Nothing else passes.
- **R3** `exec --explain` lists each variable and the layer that let it in. It
  shows the values the manifest and hermetic wrote; a value taken from the caller
  (the OS layer, the pass-list, `pass-env`) may be a secret and is never printed.
  `hermetic env` exports the sealed environment for a shell or an editor.
- **R4** Names resolve by directory, through links: the current directory's project,
  else the global manifest, else the next on `PATH`. From a shell, an editor, a
  script or an agent alike; no shell hook.
- **R4b** A process can name its project outright, with `HERMETIC_PROJECT`: names
  then resolve by that project wherever the process runs. A CI job exports it once,
  for steps that work outside the checkout; a sealed environment always carries it.
- **R5** A typed name runs in the same sealed environment as under `exec`. A tool
  that serves the user rather than the build says `unsealed = "<why>"` and runs in
  the user's environment with the manifest's `env` on top.
- **R6** A project's names resolve through links only once allowed. `allow` shows and
  approves what the manifest decides: names with source and identity, variables,
  `PATH` additions, locations. The links themselves are made by any command
  that works on the project (`add`, `lock`, `update`, `install`, `allow`): a link
  decides nothing, and a name linked before it is first typed is one a shell does
  not remember somewhere else.
- **R7** An approval is bound to the repository's git directory, which its worktrees
  share, and to what the manifest decides. A newer version from the same source and
  identity needs nothing; anything else asks again. Outside a repository it is bound
  to the project's directory.
- **R8** Until allowed, a project's links fall through as if it declared nothing,
  saying so on standard error at each call; or fail, with `fallthrough = "never"`.
- **R9** `exec` needs no approval.
- **R10** A launcher's warm call opens no connection, parses no manifest and reads a
  bounded number of small files. Under `exec`, a tool with no environment of its own
  runs with no launcher in between.
- **R11** A global manifest holds the user's own tools, in the same format and store.
  It is invisible under `exec`.
- **R12** Locations live under `{project}`, `{state}` (kept across `git clean`,
  shared by worktrees) or `{shared}` (every project's). Anywhere else is an opt-out
  with a reason. `hermetic locations` lists every directory tools write, for a
  sandbox.
- **R13** Variables that make a binary load code from elsewhere (`LD_PRELOAD`,
  `NODE_OPTIONS`, `GIT_CONFIG_*` and kin) are not forbidden; `allow` and `show` mark
  them, and a policy can forbid the known ones.
- **R14** On Windows a launcher runs the tool as a child process and exits with its
  code. A project whose recipes need `bash` there declares it. A program of the
  MSYS runtime (that `bash`, and what Git for Windows ships beside it) that calls
  a name of the project reaches the name's file as it would with no launcher:
  one of its own receives its arguments as they were written.
- **R15** When `allow` cannot write a launcher, it keeps the approval, names each one
  it could not create and why, and exits non-zero.
- **R16** A package is fetched at its first use. `install` fetches everything the
  platform needs at once. On Windows a command fetches everything first too: what
  R14 says of a program of the MSYS runtime holds only for a package the store
  holds.
- **R17** `hermetic` itself is always a name in the sealed environment, with the
  root and the project it runs for. Its forge credential does not pass: a recipe
  that needs hermetic to reach a forge names the variable in `pass-env`, where
  `allow` shows it.

### Store

- **S1** One store per root, shared by all projects, addressed by digest. An entry is
  read-only and never changes.
- **S2** A digest is downloaded once while others wait; unrelated digests never wait
  on each other; an interrupted download leaves nothing. A wait that lasts is
  announced, naming who holds it.
- **S3** An entry that this root did not verify itself (a store restored from a
  cache) is checked against the lock before its first use.
- **S4** `store prune` spares what a manifest used on the machine within its window
  still pins, and what a running hermetic holds. *(later)*
- **S5** A store path is an address, not an identity: nothing should be authorised by
  a binary's path. `hermetic show` reports the digest to authorise by.

### Host and principal

- **H1** Everything hermetic reads or writes belongs to one root: global manifest,
  host configuration, policy, approvals, project state, shared locations, store,
  links. `HERMETIC_HOME` names one directory that holds all of it; two principals
  on one machine set two. With `HERMETIC_HOME` unset the root is where the
  operating system puts an application's files, each kind in its place:
  configuration, data and state under the XDG base directories on Linux,
  `~/Library/Application Support` on macOS, `%AppData%` and `%LocalAppData%` on
  Windows. `hermetic root` prints them.
- **H2** hermetic is installed per machine, or by a CI step the workflow pins by
  digest. A project never chooses the binary that verifies it.
- **H3** hermetic reads a forge with its own credential, one variable per forge host
  (`HERMETIC_GITHUB_TOKEN`), never the ambient `GITHUB_TOKEN` or `GH_TOKEN`.
- **H4** A `HERMETIC_*` variable hermetic does not know is refused by name.
- **H5** Transport is TLS 1.3 with post-quantum hybrid key exchange, required. A
  host that offers less is a protection the project gives up with that host,
  by name, with a reason, shown like any other: a table `[opt-out.tls-classical]`
  for TLS 1.3 with a key exchange on the curve P-384 or P-521 alone, a table
  `[opt-out.tls-legacy]` for whatever the host has, TLS 1.2 and the curves of
  256 bits included, each a line `"<host>" = "<why>"`. What is given up is given
  up with that host alone, for every package of the project, and is part of what
  `allow` approves.
- **H6** `--offline` (or `HERMETIC_OFFLINE`) turns any network access into an error
  naming what was needed.
- **H7** The host configuration, one file, never layered, holds the pass-list,
  mirrors (URL rewrites and blocks), the proxy and an added certificate authority. A
  mirror changes no source and asks for no new `allow`. *(mirrors later)*
- **H8** `vendor <dir>` writes every package, its material and the trust root for
  every platform; `install --from <dir>` reads them. *(later)*
- **H9** `doctor` checks the links directory's place on `PATH`, host requirements,
  the store, policy, locations.

### Policy

- **P1** Policy narrows and never widens: sources, registries, required provenance,
  cooldown minimum, opt-outs, locations outside the managed roots, code-loading
  variables. Any number compose. *(later)*
- **P2** A policy file that exists but cannot be read is an error, never an absence.
  *(later)*

### Auditing

- **A1** `list` and `show` say, per package, what vouches for it and what was given
  up, protections given up first. `--json` on every command that reports.
- **A2** `hermetic sbom` merges the publishers' SBOMs: CycloneDX or SPDX. *(later)*
- **A3** Matching SBOMs against vulnerabilities is a separate tool.

### Compatibility

- **X1** Platforms of the first release: darwin/arm64, linux/amd64, linux/arm64,
  linux/amd64-musl, linux/arm64-musl, windows/amd64, windows/arm64.
- **X2** Nothing is migrated from the aqua-based hermetic: its project files are not
  read, and a directory it kept its files in is refused as a root, with the command
  that removes it.
- **X3** The two generations share no file and no environment: their project files
  have different names, each refuses the other's `HERMETIC_*` variables (H4), and a
  process runs one of them.

## The manifest and the lock

Every package, identity and number is invented.

```toml
# .hermetic/hermetic.toml
schema = 1
platforms = ["darwin/arm64", "linux/amd64", "linux/arm64", "windows/amd64"]
path = ["{project}/.build/bin"]        # after the tools; no OS directory follows
env = { TMPDIR = "{location:tmp}" }    # for every command
pass-env = ["GITHUB_TOKEN"]            # what this project needs from the caller
cooldown = { default = "3d", "github:acme/*" = "0" }

[registries]
aqua = { source = "github:aquaproj/aqua-registry", commit = "3c9f0e5b1d2a…" }

[locations]
tmp = "{project}/.build/tmp"
cache = "{state}/cache"

# Described by a registry: the entry is the decision and the trust, nothing else.
[tools.fmt]
source = "github:acme/fmt"
version = "v1.4.2"
registry = "aqua"

[tools.fmt.authenticity.attestation]
source = { repository = "acme/fmt", id = 81234567, owner-id = 9876543, ref = "refs/tags/{version}" }
signer = { workflow = "acme/fmt/.github/workflows/release.yaml", runners = "hosted" }

# The same publisher also signs its file of checksums: every piece named is verified.
[tools.fmt.authenticity.sigstore]
bundle = "https://github.com/acme/fmt/releases/download/{tag}/checksums.txt.sigstore.json"
checksums = "https://github.com/acme/fmt/releases/download/{tag}/checksums.txt"
source = { repository = "acme/fmt", id = 81234567, owner-id = 9876543, ref = "refs/tags/{version}" }
signer = { workflow = "acme/fmt/.github/workflows/release.yaml" }

# Described here, served from the publisher's site, unsigned: the manifest says why.
[tools.lang]
source = "https://dl.acme.example/lang/lang{version}.{os}-{arch}.{ext}"
versions = { github-tags = "acme/lang" }
tag = "lang{version}"
version = "1.31.2"
ext = { default = "tar.gz", windows = "zip" }
provides = { lang = "lang/bin/lang", langfmt = "lang/bin/langfmt" }
opt-out.authenticity = "not signed, no provenance; the checksum index is served by the same host"
missing.sbom = "not published"

# A tool that serves the user, with its own environment.
[tools.git]
source = "github:acme/git-static"
version = "v2.51.0"
registry = "aqua"
unsealed = "starts the user's editor, pager and credential helpers"
env = { GIT_CONFIG_NOSYSTEM = "1" }
# authenticity as for fmt

[artifacts.corpus]
source = "https://downloads.example.org/corpus/corpus-2026-10.tar.zst"
extract = true
authenticity.minisign = { signature = "{url}.minisig", key = "RWT<example.org corpus key>" }
```

```toml
# .hermetic/hermetic.lock: written by hermetic, never edited
schema = 1

[tools.fmt]
version = "v1.4.2"
decision = "sha256:6f1c…"              # of the manifest entry this was resolved for
described-by = "aqua@3c9f0e5b1d2a"
released = 2026-09-30T14:02:11Z
evidence = ["attestation"]
provenance = true
sbom = { name = "fmt_v1.4.2_sbom.cdx.json", digest = "sha256:19ab…", covered = true }

[tools.fmt.platforms."darwin/arm64"]
url = "https://github.com/acme/fmt/releases/download/v1.4.2/fmt_v1.4.2_darwin_arm64.tar.gz"
digest = "sha256:4be1c0…"
size = 5242880
unpack = "tar.gz"
tree = "sha256:a07d33…"
host = "macos>=12"
provides = { fmt = "fmt" }

[tools.fmt.platforms."linux/amd64"]
url = "https://github.com/acme/fmt/releases/download/v1.4.2/fmt_v1.4.2_linux_amd64.tar.gz"
digest = "sha256:0c9d7a…"
size = 5361664
unpack = "tar.gz"
tree = "sha256:5e21b8…"
host = "static"
provides = { fmt = "fmt" }
```

- A bump changes one `version` line in the manifest and that package's block in the
  lock. A change of whom the project trusts is always a manifest diff.
- `source = "github:acme/fmt"` is a forge and a repository, not a URL. The lock's
  `url` is where the publisher serves the file; a mirror rewrites it at fetch time.
- Placeholders in descriptions: `{version}`, `{major}` (the version's first
  number, for a publisher that files releases by it), `{tag}`, `{os}`, `{arch}`,
  `{ext}`, `{exe}`. `tag = "v{version}"` names a release whose tag carries a prefix;
  `[tools.<name>.platform."<platform>"]` says what differs for one platform:
  `source`, `unpack`, `provides`. A sigstore bundle's `bundle` and `checksums` may
  also write `{url}`, the file's own address.
  References in locations, `path` and `env`: `{project}`, `{state}`, `{shared}`,
  `{home}`, `{location:<name>}`, `{path:<package>}`, `{version:<package>}`.

## The CLI at a glance

```
hermetic init --platforms <list> [--system default|none] [--include <path>]…
hermetic add [--global] <source> | <registry>:<alias>[@<version>] [--from <registry>] [--name <name>]
             [--signer <identity>] [--ref <ref>]
             [--opt-out <protection>[@<platform>]=<why>]… [--missing <record>=<why>]… [--exclude <platform>=<why>]…
hermetic add <address> --version <version> [--name <name>] [evidence] […]
hermetic add <address> --artifact --name <name> [--extract] [--version <version>] [evidence] […]
hermetic update [<name>[@<version>]…] [--accept-signer] [--allow-downgrade] [--allow-replaced] [--no-cooldown]
hermetic remove <name>
hermetic lock [<name>…] [--changed <base>]
hermetic outdated
hermetic search <name>
hermetic install [--offline] [--from <dir>]
hermetic exec [--pass-env <NAME>]… [--explain] -- <command> [<args>…]
hermetic env [--shell <shell> | --json]
hermetic allow | disallow
hermetic list | show <name> | path <package> | which <name> | locations     (each with --json)
hermetic verify [--changed <base> | --refetch | --offline] [--no-opt-outs]
hermetic setup | doctor | version | root
hermetic store prune
hermetic vendor <dir> | sbom | cache-key                                    (later)
```

Settings with no command of their own (locations, `env`, `path`, `pass-env`,
includes, registries, cooldown) are edited in the manifest; every command validates
it before acting, and an error names the line.

## Non-goals

- Building from source: fetch it as an artifact and build it yourself.
- A closure of what a binary loads: the C library is not shipped, binaries are not
  rewritten.
- A language package manager or a system package manager.
- A build daemon, trusted users, or a binary cache with its own keys.
- Shell hooks: links work in every process, not only a shell that ran a hook.
- Vulnerability auditing.
