# hermetic: requirements

What hermetic is for, who uses it, and what a user can rely on. How it is built is
[DESIGN.md](./DESIGN.md).

Each requirement has an identifier so that it can be argued, changed and tested by
name. A requirement, or the part of one, marked *(later)* is not built: nothing
relies on it. [DESIGN.md](./DESIGN.md#where-the-code-is-not-there-yet) lists where
the code falls short of a requirement that is not so marked.

## The promise

A project declares every binary and archive it needs in one manifest. hermetic
provides exactly those, each pinned by digest to one version and authenticated
against the publisher the manifest names. A name the project declares runs the
binary the lock names, never what the host happens to have. A checkout plus
hermetic is the whole toolchain, on every machine and in CI.

hermetic seals which binary runs and with what environment. It does not seal what a
binary loads from the operating system: every macOS binary links the system library,
and a dynamically linked Linux binary loads the host's C library. Recording what
each binary needs from the host, and checking it at install, is not built (V11).

Correct is the default: every protection is required unless the manifest records,
per package and with a reason, that the publisher does not provide it. hermetic is a
tool for anyone's project and assumes nothing about one organisation's conventions.

## Security model

hermetic protects one thing: which bytes run when a name of a project is run, and
what of the caller's environment they see. It protects it against the parties named
here and against no other. A check that answers none of them is not in hermetic:
[DESIGN.md](./DESIGN.md#security-one-mechanism-per-guarantee) names the one mechanism
behind each guarantee.

### What hermetic trusts

Nothing below is checked, and a guarantee holds only as far as these do.

- **The two executables**, `hermetic` and `hermetic-launch` (H2).
- **The principal**: the account hermetic runs as, the environment of the process
  that calls it, and every file of the root (H1) but the downloads (S3). Whoever
  can write there can already run anything as the principal.
- **The repository at the commit checked out**: the manifest, the lock and the
  project's own code. Running a project's commands runs its code.
- **The publishers the manifest names**, each by the identity or the key written
  there; and the roots of trust the executable ships for sigstore and for GitHub.
- **SHA-256**, and the signature schemes of the evidence.

Transport is not in this list. TLS says which host answered, never that a file is
the right one; where it is all there is, the table says so.

### Who it defends against

| Party | What it can do | What hermetic guarantees | Where the guarantee ends |
|---|---|---|---|
| **Whoever serves or carries a file**: the host of a release, a mirror, a CDN, a proxy, the network | Answer any request with any bytes, at any time | A locked project runs the bytes its lock names, or nothing: a download is held to the lock's SHA-256 and size every time it is unpacked (V1) | Nowhere once the lock is written. While it is written: the next row |
| **Whoever can publish under a publisher's name without being its signer**: a tag moved, a file replaced, a repository renamed or registered again under the name | Put any file at the address the manifest names | hermetic writes no lock entry for a file that fails the evidence the manifest names, held to the identities written there, a repository by its numbers (V2, V8) | A package that gives authenticity up is whatever its address served the day it was locked; its digest pins it from then on. The signer's workflow is first read from the release added (V9). Evidence by a key or an account says who signed the bytes, not for which version: an older file the publisher signed, served at the address, locks. A workflow's is held to the release's own tag (V8b) |
| **A cloned repository, before its user agreed** | Declare a tool under any name, `git` included | No typed name resolves to a project's tool until `allow` was run for that repository, on what its manifest decided then; a decision that changes asks again (R6, R7) | `hermetic exec` runs the project's tools without it (R9): it is asked for by name. Until allowed, a typed name is the host's, said at each call (R8) |
| **A change to the repository that someone else wrote** | Edit the manifest, the lock and anything else | Whom the project trusts is written in the manifest and nowhere else. `hermetic verify` resolves every entry again from the publishers' evidence and fails on a lock that is not what hermetic would write (V12) | `install`, `exec` and a typed name do not verify: they run what the committed lock names. A lock changed by other means than hermetic, and not verified, runs as written. A project that takes changes from others runs `verify` on them in CI |
| **Whoever wrote the directory of downloads before hermetic opened it**: a CI cache another job saved | Put anything under any name there, a symbolic link included | Nothing of it is used unchecked: a download is hashed every time it is read, to unpack it or to verify evidence of it. Nothing outside the directory is written or removed through what is found in it (S3) | Any other directory of the root is the principal's. Restored from somewhere not trusted, it is not defended. Whoever writes the downloads while hermetic runs has the principal's account |
| **An archive**, hostile or careless | Hold any entry name, any link, any size | Unpacking writes nothing outside the directory it makes, within a stated size and number of entries (S6) | |
| **The tools a project runs** | Anything the principal can | They see of the caller's environment the variables named and no other (R2), and hermetic's forge credential only where the manifest asks (R17) | This is no sandbox: a tool reads the principal's files |

### What it does not defend against

- **A publisher whose own release pipeline was compromised.** A release built and
  signed by its real workflow verifies, whatever it contains. The cooldown (V4)
  narrows that window, in the commands that write a lock.
- **The project itself.** Running a project's commands runs its code with the user's
  rights. hermetic's rules on locations, `PATH` and the environment keep its own
  statements true; they are not a boundary between the project and the user.
  Containment is a sandbox's job, and hermetic tells the sandbox what to allow.
- **The principal's own account.** Another process of the same user, or a root
  brought back from a copy nobody checked, can replace anything hermetic runs.
  Files hermetic makes read-only are so that a tool does not change what every
  project shares; that stops no one.
- **What a binary loads from the operating system.**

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
| **Administrator** | Constrain what any project may pull in; route downloads through mirrors. *(later)* |

## Vocabulary

- **Manifest**: `.hermetic/hermetic.toml`. What the project decides: which packages,
  at which versions, from where, trusted on what evidence, with which exceptions, and
  how its commands run. Written by people, and by hermetic's commands on their behalf.
- **Lock**: `.hermetic/hermetic.lock`. What hermetic resolved and verified for the
  manifest: per package and platform, the exact file, its digest and size, how it
  unpacks, the names it provides. Written by hermetic.
- **Package**: a manifest entry. A **tool** provides executables. An **artifact** is
  fetched and verified but never run by hermetic; the project asks for its path.
- **Source**: where a package's file is: an HTTPS address with placeholders.
- **Description**: how to get and authenticate a package: the file's name per
  platform, where versions are listed, what the archive provides, what evidence the
  publisher offers. It is written in the manifest entry.
- **Evidence**: a signature or an attestation. **Identity**: who the evidence must
  come from.
- **Opt-out**: a protection given up, for one package or with one host, with a
  reason.
- **Environment**: what a command run through hermetic sees: `PATH` and variables.
- **Links**: one directory first on the user's `PATH`, holding a launcher per declared
  name, which resolves the name by the current directory's project.
- **Allow**: the user's approval of what a manifest decides about what runs and where
  it writes; without it the project's names do not resolve through links.
- **Location**: a directory the manifest names for tools to write to.
- **Store**: what was downloaded, and what hermetic unpacked from it, shared by all
  projects.
- **Root**: the one directory holding everything hermetic reads or writes for one
  principal. **Principal**: whoever runs hermetic: a person, an agent, a CI job.
- **Host configuration**: the principal's own settings: the variables passed to
  every project.

## Principles

1. **hermetic once per machine, one step per clone.** After a clone, one
   `hermetic allow`, and nothing else.
2. **Correct by default, weaker only by name.** Every protection on every package;
   an exception is per package or per host, with a reason. No global weakening
   switch.
3. **Protection never silently degrades.** Evidence the manifest names is verified
   at every lock: a release that no longer offers it does not lock. Giving a kind of
   evidence up is an edit of the manifest, and giving the last one up takes a
   reason.
4. **People decide, hermetic resolves.** Every decision, and above all whom to trust,
   is in the manifest, where a person wrote or accepted it. Every fact hermetic
   derived is in the lock. hermetic never writes a decision a person did not ask for.
5. **The committed files are the whole truth.** Manifest and lock together say what
   the project depends on; installing and running need nothing else.
6. **Every supported platform, at every change**, so an owner on macOS cannot break
   Linux CI or a Windows contributor.
7. **Verify where it means something**: everything when the lock is written; the
   digest when a download is unpacked.
8. **Every error says what, why and what to do**, naming the package, the property,
   what was expected and what was found.
9. **Quiet when it works**: output only while downloading or verifying.
10. **Offline after the first fetch**: using needs no network.
11. **Same for people, CI and agents**: nothing waits for input.
12. **A use that needs a protection weakened is not served.** No requirement is
    relaxed because something in use today depends on its absence. The use is given
    up, or it carries a named opt-out where one exists.
13. **No check without a party it answers.** A measure that stops none of the
    parties of the security model, or stops one only when nobody tries, is removed,
    not documented.

## Requirements

### Manifest and lock

- **M1** The manifest is TOML 1.1 at `.hermetic/hermetic.toml`, with a `schema`
  number. A hermetic reads every schema up to its own and refuses a newer one.
- **M2** A manifest entry holds only decisions: source, version, its description,
  identities, opt-outs, excluded platforms. A tool's own environment is *(later)*.
- **M3** The lock holds only what hermetic resolved: for each package the version,
  the digest of the decision it was resolved for, the kinds of evidence that held,
  and per platform the URL, digest, size, unpacking and provided names with their
  paths.
- **M4** Only `add`, `update`, `remove`, `lock` and `init` write the manifest or the
  lock, under a lock file. `install`, `exec`, `verify` and links never write either.
- **M5** hermetic's commands change the manifest by the bytes of the value they
  change; every other byte, comment included, survives.
- **M6** A manifest entry that the lock does not match (a changed version, source,
  identity or exception) makes the project *stale*. A stale project fails as a whole:
  every name it provides refuses to run, each refusal naming the entry and the
  command that resolves it. hermetic's own commands keep working. A project that is
  not allowed provides no typed name (R8), stale or not.
- **M7** `hermetic lock` resolves what is stale and nothing else. It never changes a
  decision: when resolving needs one (a new signer, a version inside the cooldown or
  older than the locked one, other bytes at the version locked), it fails and names
  the flag or the manifest line that makes it.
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
  clone is its own project. Nothing is inherited implicitly. Above is by the
  directories themselves: a directory entered through a link has the project
  of where it is, not of where the link is.
- **M10** A project relying on behaviour newer than its schema implies states
  `requires = { hermetic = ">= <version>" }`, which an older hermetic refuses.
- **M11** Platforms name the C library where it matters: `linux/amd64` is glibc,
  `linux/amd64-musl` its own platform. A static binary serves both where its entry
  says so; reading it from the binary is *(later)*.

### Verification

- **V1 Integrity.** Digest and size per platform, always; no opt-out.
- **V2 Authenticity.** At least one piece of evidence that the named publisher
  released these bytes; opt-out `authenticity`, with a reason.
- **V3 Provenance.** Built by a named workflow from a named repository at the
  release's tag. Recorded when the evidence shows it. Requiring it is policy's
  *(later)*.
- **V4 Freshness.** No downgrade; no version younger than the cooldown; each has a
  flag for the one time it is meant. These hold in the commands that write a lock.
- **V5 Evidence kinds** read: GitHub artifact attestation, which carries build
  provenance; a sigstore bundle with transparency-log inclusion; a key signature
  (minisign, OpenPGP, CMS); GitHub's attestation of an immutable release. SLSA
  provenance outside a bundle, and a sigstore signature that is not a bundle, are
  *(later)*.
- **V6** A checksum file is not evidence. It is material when a signature covers it.
- **V7** Every piece of evidence the manifest names is verified and recorded, not
  only the strongest. `add` looks for an attestation, GitHub's statement of the
  release and a sigstore bundle, and writes what it found; any other kind is named
  by its flag.
- **V8** An identity has two parts pinned apart: the source (repository by name and
  numeric id, owner id, ref pattern) and the signer. The signer is a workflow or
  builder (by repository and path, hosted runners), defaulting to one in the source
  repository; or an account (an OIDC issuer and the subject it vouches for), for a
  publisher that signs as a service account.
- **V8b** A ref pattern may name the version (`refs/tags/{tag}`): the evidence
  must then come from this release's own tag, not from any tag the pattern allows.
  It is the default for a publisher that releases from tags.
- **V9** An identity is written in the manifest. At `add`, the repository's numbers
  are looked up from its name, and the signer's workflow is read from the release
  being added, held to that repository by its numbers; `add` shows both: trust on
  first use. `--signer` names the workflow instead.
- **V10** A change of signer with the source repository unchanged, by id, is accepted
  by `--accept-signer`, which shows old and new and rewrites the manifest. A changed
  source repository needs `--signer`.
- **V11 Records.** The publisher's SBOM, and what a binary needs from the host
  (static, minimum C library, minimum OS version), checked by `install`. *(later)*
- **V12 When.** Writing the lock verifies everything, every platform, from the
  sources. `hermetic verify` does the same for the lock as committed, and writes
  nothing: it is what holds a lock that hermetic did not write, in CI. `install` and
  first use check integrity only. Verifying the entries a change touched alone
  (`--changed <base>`) is *(later)*.
- **V13** `verify --no-opt-outs` fails on any protection given up. A `verify` keeps
  nothing of what it fetched: the store holds after it what it held before.
  Verifying offline, from stored material and a stored trust root, is *(later)*.
- **V14** Nothing in the environment names a root of trust for evidence: those
  come only from hermetic and its root, and `TUF_*`, `SIGSTORE_*`, `COSIGN_*` are
  ignored. Transport is the principal's: hermetic takes the system's certificate
  authorities and the proxy the caller's environment names.

### Adding and updating

- **U1** `add` takes a repository of GitHub (`acme/fmt`) or the HTTPS address of a
  file. A registry's alias (`corp:tc`) is *(later)*.
- **U2** `add` and `update` take the latest stable version past the cooldown unless
  one is named; a named version inside the cooldown is taken and said to be.
- **U3** The cooldown has a default (three days) and overrides by source in the
  manifest. A downgrade needs `--allow-downgrade`. Other bytes at the version
  locked need `--allow-replaced`, with the tool named.
- **U4** `outdated` shows what `update` would take, with ages, and changes nothing.
- **U5** Registries, listed in the manifest and pinned by commit. *(later)*
- **U6** A registry's pin that moves changes no package. *(later)*
- **U7** A package is described in its manifest entry: the file's address with its
  placeholders, the release's spelling of OS and architecture, what differs for one
  platform, what it provides. Usual asset naming is recognised by `add` without
  flags.
- **U7b** A description can say, without a template language: that a tag carries a
  prefix (`go1.27.4`, `jq-1.8.2`); that an asset is one file and not an archive;
  that one executable answers to many names; that a platform runs programs built
  for another architecture of its system under emulation, as a protection given up
  with a reason, which `list` and `show` report.
- **U7c** On a forge, an asset pattern is matched against the release's own list of
  assets. Exactly one must match per platform; none or several is an error naming
  them.
- **U8** A registry format of hermetic's own, and an importer of aqua's. *(later)*
- **U9** Artifacts: a file at an HTTPS address, with integrity and authenticity,
  optionally extracted; `hermetic path <package>` prints where it is.
- **U10** Source at a commit with no release. *(later)*
- **U11** A bot's bump is a `version` edit in the manifest, completed by
  `hermetic lock` (run by the bot or by CI) and checked by `verify`. The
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
- **R2** The sealed environment is built, not inherited: what a process needs on
  its OS (built in); the host's pass-list from the host configuration; a built-in
  profile switched on by detection (GitHub Actions); the project's `pass-env`; its
  `env`. Nothing else passes.
- **R3** `exec --explain` lists each variable and the layer that let it in. It
  shows the values the manifest and hermetic wrote; a value taken from the caller
  (the OS layer, the pass-list, `pass-env`) may be a secret and is never printed.
  `hermetic env` exports the sealed environment for a shell or an editor; on
  Windows as `--json` alone.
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
  `PATH` additions, locations, the hosts it settles for less with. The links
  themselves are made by any command
  that works on the project (`add`, `lock`, `update`, `install`, `allow`): a link
  decides nothing, and a name linked before it is first typed is one a shell does
  not remember somewhere else.
- **R7** An approval is one project's. It is bound to the repository's git
  directory, which its worktrees share, to where the project is in the working
  tree, and to what the manifest decides: two projects of one repository are
  allowed each on its own. A newer version from the same source and
  identity needs nothing; anything else asks again. Outside a repository it is bound
  to the project's directory.
- **R8** Until allowed, a project's links fall through as if it declared nothing,
  saying so on standard error at each call. Failing instead
  (`fallthrough = "never"`) is *(later)*.
- **R9** `exec` needs no approval.
- **R10** A launcher's warm call opens no connection, parses no manifest and reads a
  bounded number of small files. Under `exec` on Unix, a tool the store holds runs
  with no launcher in between.
- **R11** A global manifest holds the user's own tools, in the same format and store.
  It is invisible under `exec`.
- **R12** Locations live under `{project}`, `{state}` (kept across `git clean`,
  shared by the worktrees and the projects of a repository) or `{shared}` (every
  project's). Anywhere else is refused.
  `hermetic locations` lists every directory tools write, for a sandbox.
- **R13** Marking the variables that make a binary load code from elsewhere
  (`LD_PRELOAD`, `NODE_OPTIONS`, `GIT_CONFIG_*` and kin) in `allow` and `show`.
  *(later)*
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

- **S1** One store per root, shared by all projects, in two parts: the downloads,
  each a file named by its SHA-256, and what hermetic unpacked from them, each a
  directory hermetic wrote. An unpacked directory is read-only and never changes.
- **S2** A file is downloaded once while others wait; unrelated files never wait
  on each other; an interrupted download leaves nothing. Announcing a wait that
  lasts, with who holds it, is *(later)*.
- **S3** The downloads are not trusted: one is hashed every time it is read, and
  hermetic follows no link out of their directory, so the directory may be
  cached, restored or shared between jobs. Nothing else of the root may:
  hermetic runs from a directory it unpacked itself, and checks none it finds
  there.
- **S4** `store prune` removes what no project prepared within its window runs
  from, and the downloads. Sparing what a running command still uses is *(later)*.
- **S5** A store path is an address, not an identity: nothing should be authorised by
  a binary's path. `hermetic show` reports the digest to authorise by.
- **S6** Unpacking writes inside the directory it makes and nowhere else, whatever
  names and links the archive holds, and stops at a stated size and number of
  entries. What it writes has the archive's content, its executable bit and its
  links, and nothing else of it: no owner, date, permission or attribute.

### Host and principal

- **H1** Everything hermetic reads or writes belongs to one root: global manifest,
  host configuration, approvals, project state, shared locations, store,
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
- **H7** The host configuration, one file, never layered, holds the pass-list.
  Mirrors, a proxy and an added certificate authority named there are *(later)*.
- **H8** `vendor <dir>` and `install --from <dir>`. *(later)*
- **H9** `doctor` checks what a typed name depends on in the root: the launcher,
  the links directory's place on `PATH`, the links, the store's shape, the global
  manifest.

### Policy

- **P1** Rules outside any project that narrow what a manifest may do. *(later)*
- **P2** A policy file that exists but cannot be read is an error, never an absence.
  *(later)*

### Auditing

- **A1** `list` and `show` say, per package, what vouches for it and what was given
  up, protections given up first. `--json` on `list`, `show`, `which`, `path`,
  `locations`, `root`, `doctor`, `env` and `store prune`; on the others *(later)*.
- **A2** `hermetic sbom`. *(later)*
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

Every package, identity, key and number is invented.

```toml
# .hermetic/hermetic.toml
schema = 1
platforms = ["darwin/arm64", "linux/amd64", "linux/arm64", "windows/amd64"]
path = ["{project}/.build/bin"]        # after the tools; no OS directory follows
env = { TMPDIR = "{location:tmp}" }    # for every command
pass-env = ["CI"]                      # what this project needs from the caller
cooldown = { default = "3d", "github:acme/*" = "0" }

[locations]
tmp = "{project}/.build/tmp"
cache = "{state}/cache"

# The programs of the host the project runs by name. Nothing vouches for them.
[system.darwin]
git = "/usr/bin/git"
sh = "/bin/sh"

[system.linux]
git = "/usr/bin/git"
sh = "/bin/sh"
cc = { file = "/usr/bin/cc", optional = true }

# A host that offers less than the hybrid key exchange, by name.
[opt-out.tls-legacy]
"github.com" = "it has neither a hybrid key exchange nor a long curve"
"api.github.com" = "it has neither a hybrid key exchange nor a long curve"

# A release on GitHub, attested: the entry is where the file is, and whom to trust.
[tools.fmt]
source = "https://github.com/acme/fmt/releases/download/{tag}/fmt_{version}_{os}_{arch}.{ext}"
version = "1.4.2"
tag = "v{version}"
ext = { default = "tar.gz", windows = "zip" }
provides = { fmt = "fmt{exe}" }

[tools.fmt.authenticity.attestation]
source = { repository = "acme/fmt", id = 81234567, owner-id = 9876543, ref = "refs/tags/{tag}" }
signer = { workflow = "acme/fmt/.github/workflows/release.yaml" }

# The same publisher also signs its file of checksums: every piece named is verified.
[tools.fmt.authenticity.sigstore]
bundle = "https://github.com/acme/fmt/releases/download/{tag}/checksums.txt.sigstore.json"
checksums = "https://github.com/acme/fmt/releases/download/{tag}/checksums.txt"
source = { repository = "acme/fmt", id = 81234567, owner-id = 9876543, ref = "refs/tags/{tag}" }
signer = { workflow = "acme/fmt/.github/workflows/release.yaml" }

# Served from the publisher's site, unsigned: the manifest says why.
[tools.lang]
source = "https://dl.acme.example/lang/lang{version}.{os}-{arch}.{ext}"
version = "1.31.2"
tag = "lang{version}"
versions = { github-tags = "acme/lang" }
ext = { default = "tar.gz", windows = "zip" }
provides = { lang = "lang/bin/lang{exe}", langfmt = "lang/bin/langfmt{exe}" }
opt-out.authenticity = "not signed; the checksum index is served by the same host"

# What differs on one platform is said in its table.
[tools.lang.platform."linux/arm64"]
source = "https://dl.acme.example/lang/lang{version}.linux-aarch64.tar.gz"
unpack = "tar.gz"

# A tool that serves the user.
[tools.pager]
source = "https://dl.acme.example/pager/{version}/pager-{os}-{arch}.tar.xz"
version = "2.51.0"
unpack = "tar.xz"
provides = { pager = "pager{exe}" }
unsealed = "starts the user's editor and reads the user's settings"

[tools.pager.authenticity.minisign]
signature = "{url}.minisig"
key = "RWSGOq2NVecA2UPNdBUZykf1CCb147pkmdtYxgb3Ti+JO/wCYvhbAb/U"

[artifacts.corpus]
source = "https://downloads.acme.example/corpus/corpus-{version}.tar.gz"
version = "2026.10"
extract = true
opt-out.authenticity = "published with no signature"
```

```toml
# .hermetic/hermetic.lock: written by hermetic, never edited
schema = 1

[tools.fmt]
version = "1.4.2"
decision = "sha256:6f1c…"              # of the manifest entry this was resolved for
evidence = ["attestation", "sigstore"]
provenance = true

[tools.fmt.platforms."darwin/arm64"]
url = "https://github.com/acme/fmt/releases/download/v1.4.2/fmt_1.4.2_darwin_arm64.tar.gz"
digest = "sha256:4be1c0…"
size = 5242880
unpack = "tar.gz"
provides = { fmt = "fmt" }

[tools.fmt.platforms."linux/amd64"]
url = "https://github.com/acme/fmt/releases/download/v1.4.2/fmt_1.4.2_linux_amd64.tar.gz"
digest = "sha256:0c9d7a…"
size = 5361664
unpack = "tar.gz"
provides = { fmt = "fmt" }
```

- A bump changes one `version` line in the manifest and that package's block in the
  lock. A change of whom the project trusts is a manifest diff.
- The lock's `url` is where the publisher serves the file, and `digest` what the
  file must be. Nothing in the lock says how it was verified beyond the kinds of
  evidence that held: `hermetic verify` establishes it again.
- Placeholders in a description: `{version}`, `{major}` (the version's first
  number, for a publisher that files releases by it), `{tag}`, `{os}`, `{arch}`,
  `{ext}`, `{exe}`. `tag = "v{version}"` names a release whose tag carries a prefix;
  `[tools.<name>.platform."<platform>"]` says what differs for one platform:
  `source`, `unpack`, `provides`. An address of evidence may also write `{url}`,
  the file's own address.
  References in locations, `path` and `env`: `{project}`, `{state}`, `{shared}`,
  `{location:<name>}`, `{path:<package>}`.

## The CLI at a glance

```
hermetic init --platforms <list> [--system default|none]
hermetic add <owner>/<repository>[@<version>] [--name <name>] [--signer <workflow>] [--ref <ref>]
             [--opt-out <protection>[@<platform>]=<why>]… [--exclude <platform>=<why>]…
hermetic add <address> [--artifact] [--extract] [--name <name>] [--version <version>] [evidence] […]
hermetic update [<tool>[@<version>]…] [--accept-signer] [--allow-downgrade] [--allow-replaced] [--no-cooldown]
hermetic remove <tool>
hermetic lock [--offline]
hermetic outdated
hermetic verify [--no-opt-outs] [<tool>…]
hermetic install [--offline]
hermetic exec [--offline] [--explain] -- <command> [<args>…]
hermetic env [--offline] [--json]
hermetic allow | disallow
hermetic list | show <tool> | path <tool> | which <name> | locations | root     (each with --json)
hermetic setup | doctor | version
hermetic store prune [--unused-for <period>] [--dry-run]
```

Settings with no command of their own (locations, `env`, `path`, `pass-env`,
includes, the cooldown, the programs of the host) are edited in the manifest; every
command validates it before acting, and an error names the line.

## Non-goals

- Building from source: fetch it as an artifact and build it yourself.
- A closure of what a binary loads: the C library is not shipped, binaries are not
  rewritten.
- A language package manager or a system package manager.
- A build daemon, trusted users, or a binary cache with its own keys.
- Shell hooks: links work in every process, not only a shell that ran a hook.
- Vulnerability auditing.
- A boundary between a project and the user who runs it: that is a sandbox.
