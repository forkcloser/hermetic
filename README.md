# hermetic

A project declares every binary and archive it needs in one manifest; hermetic
provides exactly those, pinned by digest and authenticated against the publisher the
manifest names, and runs the project's commands with them and nothing else.

It is not built on aqua, and reads nothing of the aqua-based hermetic that came
before it.

- [docs/REQUIREMENTS.md](docs/REQUIREMENTS.md): what hermetic is for and what a user
  can rely on.
- [docs/DESIGN.md](docs/DESIGN.md): how it is built, and where the code is not there yet.

## What runs today

A manifest is resolved into a lock, every piece of evidence it names is verified
against the identity it names, the lock is installed by digest, and a command runs
sealed, on macOS, Linux and Windows.

```
hermetic init --platforms <list> [--system default|none]
                                   make this directory a project, for those platforms
hermetic add <owner>/<repo>[@<v>]  describe a tool from its release on GitHub, and lock it
hermetic add <https address> --version <v>
                                   describe a tool from the file of one platform, and lock it
hermetic add <https address> --artifact --name <name>
                                   a file the project uses and never runs, and lock it
hermetic remove <tool>             take a tool out of the manifest and the lock
hermetic lock                      resolve the manifest into the lock, verifying
hermetic update [<tool>[@<v>]…]    take the latest version past the cooldown, or the one named
hermetic outdated                  what update would take, and changes nothing
hermetic install                   fetch what the lock names for this host
hermetic exec [--explain] -- …     run a command in the sealed environment
hermetic env                       what makes the shell that evaluates it sealed
hermetic list                      the project's tools: what each gives up, what vouches for it;
                                   and the host's programs it runs by name
hermetic show <tool>               everything the manifest and the lock say of one
hermetic which <name>              the file a name runs
hermetic path <tool>               the directory a tool is unpacked in
hermetic locations                 the directories the tools write to, each where it is
hermetic root                      where hermetic keeps its files
hermetic setup                     install the launcher and make every link again
hermetic doctor                    check what a typed name depends on in the root
hermetic version
```

`--global`, on `init`, `add`, `remove`, `update`, `lock`, `outdated`, `verify`,
`install`, `list`, `show`, `which`, `path` and `locations`, makes the manifest the
root's own.

```toml
# .hermetic/hermetic.toml
schema = 1
platforms = ["darwin/arm64", "linux/amd64", "windows/amd64"]
path = ["{project}/.build/bin"]
env = { GOFLAGS = "-mod=readonly", GOCACHE = "{location:build}", TMPDIR = "{location:tmp}" }
requires = { hermetic = ">= 0.3.0" }

# Where the tools write: under the project, under what the root keeps for the
# repository ({state}), or under what it keeps for every project ({shared}).
[locations]
tmp = "{project}/.build/tmp"
build = "{state}/go-build"

# A host that has less than the hybrid key exchange: said once, for every
# package, with why. No other host is held to less.
[opt-out.tls-classical]
"tmaproduction.blob.core.windows.net" = "it has no hybrid key exchange"

[opt-out.tls-legacy]
"github.com" = "it has neither a hybrid key exchange nor a long curve"
"api.github.com" = "it has neither a hybrid key exchange nor a long curve"

# Signed: the entry says what the publisher offers, and whom it must be from.
[tools.curl]
source = "https://github.com/packcloser/curl/releases/download/{tag}/curl_{version}_{os}_{arch}.{ext}"
version = "8.23.0.5"
tag = "v{version}"
ext = { default = "tar.gz" }
provides = { curl = "curl_{version}_{os}_{arch}/curl{exe}" }

[tools.curl.authenticity.attestation]
source = { repository = "packcloser/curl", id = 1368697612, owner-id = 361740014, ref = "refs/tags/{tag}" }
signer = { workflow = "farcloser/limen/.github/workflows/limen-release-matrix.yaml" }

[tools.curl.authenticity.sigstore]
bundle = "https://github.com/packcloser/curl/releases/download/{tag}/checksums.txt.sigstore.json"
checksums = "https://github.com/packcloser/curl/releases/download/{tag}/checksums.txt"
source = { repository = "packcloser/curl", id = 1368697612, owner-id = 361740014, ref = "refs/tags/{tag}" }
signer = { workflow = "farcloser/limen/.github/workflows/limen-release-matrix.yaml" }

# Unsigned: the entry says so, and why.
[tools.just]
source = "https://github.com/casey/just/releases/download/{version}/just-{version}-{arch}-{os}.tar.gz"
version = "1.59.0"
unpack = "tar.gz"
provides = { just = "just" }
names.os = { darwin = "apple-darwin", linux = "unknown-linux-musl" }
names.arch = { arm64 = "aarch64", amd64 = "x86_64" }
opt-out.authenticity = "just publishes checksums and no signature"

# What differs for one platform.
[tools.just.platform."windows/amd64"]
source = "https://github.com/casey/just/releases/download/{version}/just-{version}-x86_64-pc-windows-msvc.zip"
unpack = "zip"
provides = { just = "just.exe" }

# A tool that is not for a platform of the project says which, and why: there,
# it is not locked, and nothing answers to its names.
# exclude = { "darwin/arm64" = "macOS ships its own" }
```

`HERMETIC_HOME` names one directory for everything hermetic keeps. Unset, hermetic
uses the operating system's own places for an application's configuration, data
and state. `HERMETIC_GITHUB_TOKEN` is the token hermetic presents to GitHub's
API, and to nothing else; without one, GitHub answers a few dozen requests an
hour, and a host that answers no more is said to, with when it will again.

What is there, and holds:

- A lock records, per tool and platform, the URL, digest, size, how the file is
  unpacked and the path of each name; per tool, the kinds of evidence that
  were verified and whether they say how it was built. Installing and running
  compute nothing.
- **Evidence is verified when the lock is written**, for every platform, before a
  file is unpacked. Two kinds, both sigstore bundles: the attestation GitHub holds
  for the file, and a bundle the publisher serves over the file or over a file of
  checksums that lists it. A bundle holds when its signature does, its certificate
  comes from sigstore's authority and is logged, and its signature is in the
  transparency log.
- **A minisign signature is evidence of who released a file**, and of nothing
  about how it was built: `authenticity.minisign = { signature = "{url}.minisig",
  key = "RW…" }`, over the file or over a file of checksums that lists it
  (`checksums`). The key is the entry's, written by whoever writes the manifest,
  and says which signature it reads: an Ed25519 key (`RW…`) a `.minisig`, an
  SLH-DSA key (`U0…`, minisign 2) a `.minisig2`.
- **An OpenPGP signature is the same kind of evidence**, by a key the entry pins
  by its whole fingerprint: `authenticity.openpgp = { signature = "{url}.asc",
  key = "https://…", fingerprint = "<40 hexadecimal digits>" }`. The signature is
  detached, of the file or of a file of checksums that lists it (`checksums`);
  with `checksums` and no `signature`, the checksums are clearsigned, and only
  the text signed is read. `key` is where a key block is, and is transport: a
  block from anywhere serves when it holds the key pinned, and a signature by
  any other key in it is refused. Keys and signatures are version 4, RSA or
  Ed25519, with a SHA-2 digest; expiry and revocation are not read, the pin is
  the decision.
- **A CMS signature is evidence too**, the detached `.sig` a vendor signs with a
  code-signing certificate: `authenticity.cms = { signature = "{url}.sig",
  organization = "…", common-name = "…", fingerprint = "<SHA-256 of a
  certificate of the authority>" }`. The certificate pinned is the only one
  trusted, and nothing above it is read: the authority's root, or one of its
  intermediates, which is the narrower pin. The signer's certificate must be
  for code signing, valid on the day of the lock, chain to the certificate
  pinned, and name that organization and that name exactly: a public authority
  vouches for all its customers, so the subject is who signed. `root` is where
  the certificate pinned is, when the
  signature does not carry it, and is transport as a key block is: an
  authority that serves its root over http alone is pinned by the intermediate
  the signature carries, with no `root`. The system's certificate store is
  never read. A certificate lasts a year or three: with
  `timestamp = { fingerprint = "<SHA-256 of a certificate of the timestamp
  authority>" }`
  (and its `root`, when the timestamp does not carry it), the certificate is
  held to the time that authority says the signature was made (RFC 3161)
  instead of the day of the lock, and a signature it did not date is refused.
- **GitHub's own word for a release is evidence**, where the publisher signs
  nothing and holds its releases immutable: `authenticity.release = {
  repository = "uutils/coreutils", id = 11847500, owner-id = 5148717 }`. GitHub
  states, under its own authority and not the public sigstore's, which files a
  release holds; hermetic requires that statement to list the file, for that
  repository by GitHub's numbers, at the entry's tag. It says where the file
  was published, and nothing of how it was built. `add` finds it.
- **An identity is a source and a signer**, each matched against its own field of
  the certificate: the repository by name and by GitHub's numbers for it and its
  owner, the ref it was built from, the signing workflow, hosted runners. The
  signer may be another repository's workflow, a release lane several share: the
  source's ref is what ties its signature to this release. A refusal names each
  field that differs, with both values.
- **A new signer of the same source is accepted by name.** When a publisher moves
  its release to another workflow, `update` refuses the release and names
  `--accept-signer`; with it, `update` finds the workflow whose signature holds
  for the same repository, by GitHub's numbers, at the ref the entry names, says
  the old and the new, and writes the new in the manifest. Another repository is
  never a change of signer.
- **`hermetic verify` resolves again from the sources**, every platform, every
  piece of evidence, and holds the result to the lock: a publisher that replaced
  a released file, or a signature that no longer holds, fails it. It writes
  nothing, and keeps nothing: what it fetched for the check, every platform's,
  is gone when it ends, and the store holds what it held. `--no-opt-outs` fails on any protection a package gives up, and any
  the project gives up with a host, naming each with its reason.
- **The global manifest holds the machine's own tools.** It is `hermetic.toml` in
  the root's own directory (`$HERMETIC_HOME`, or the system's configuration
  directory for hermetic), with `hermetic.lock` beside it: the same format, the
  same store, made by `hermetic init --global` and worked on by any command given
  `--global`, whatever the directory. `hermetic which <name>` answers from it
  outside any project, as it does from a project inside one, so an installer
  finds the file of a tool of the machine from anywhere. A name of one of its
  tools is linked like a project's, and typed where no project runs it (outside
  any project, in one that does not provide it, in one not allowed), it runs
  that tool, sealed as the global manifest says: nobody allows the root's own
  manifest. A program of the host it names is for its tools to call, and is
  not typed, whatever a tool is named on another platform. Nothing of it is in a project's environment: under `exec`, and
  for any process that names its project with `HERMETIC_PROJECT`, a name is
  the project's or is not found.
- **`hermetic store prune` removes what nothing runs from.** Each prepared
  working tree records when, and which trees; a pruning spares those recorded
  within the window (`--unused-for`, thirty days), and whatever was committed in
  the last hour. Downloads go: a tree needs none. An entry leaves by one rename,
  and what was removed is fetched again at its next use. `--dry-run` says what
  would go. A record it cannot read, or a directory of records it cannot list,
  fails the pruning before anything is removed: what it would have spared is not
  known. A directory of the store it cannot list stops it, after it has said
  what it removed.
- **A version is taken once it has been published for the cooldown**, three days
  unless the manifest says (`cooldown = { default = "7d", "github:acme/*" = "0" }`,
  by origin: `github:<owner>/<repository>` or `https://<host>`), and never one
  older than the version locked. `update` takes the latest version for general
  use that is past the cooldown, rewrites `version` in the manifest by its bytes,
  and locks; it says which later version waits, and from when. `lock` never makes
  the decision: of a `version` edited by hand or by a bot it refuses one inside
  the cooldown or older, naming the command that takes it
  (`hermetic update <tool>@<version>`, `--allow-downgrade`); versions that wait
  are refused together, with the one command that takes them. A release is as young
  as the last file replaced in it.
- **A file replaced at the version locked is a decision.** A lock written again
  for a version it already holds must find, for each platform, the bytes it
  recorded, whatever address serves them now; other bytes, evidence or not,
  are refused with the two digests, and taken by name alone
  (`hermetic update --allow-replaced <tool>@<version>`). An entry edited to
  take another file at the same version is that case too.
  A lock that is there and cannot be read stops `lock`, `add`, `update` and
  `remove`: taken for none, it would hold no file to its digest. Removed by
  hand, the lock is written from nothing.
- **`add` writes an entry from a release**: the latest version past the cooldown
  or the one named, the file of each platform recognised by its name, what each
  provides read from what it unpacks to, and the evidence found: an attestation
  GitHub holds, GitHub's word for an immutable release, or a sigstore bundle
  among the files. Whom the evidence is from is
  the repository named, with GitHub's numbers for it, which `add` shows: a
  signature that holds from another repository or ref is refused, and a signing
  workflow outside the repository is trusted only when named (`--signer`), as is
  a release built from a branch (`--ref`). A tool with no evidence is refused
  until `--opt-out authenticity="<why>"`, and a release with no file for one of
  the project's platforms until `--exclude <platform>="<why>"`. A file that is
  the program itself is run by the tool's name. The entry is written after what the
  manifest holds, every byte of which stays; `remove` takes an entry out with
  its sections and leaves the rest.
- **`add` takes the address of a file, for a publisher that lists nothing**:
  `hermetic add https://… --version <v>` describes a tool from the file of one
  platform. The files of the project's other platforms are looked for beside
  it, under the names publishers give a system and an architecture, and one
  that is not found is refused until `--exclude`. With `--artifact --name
  <name>` the file is an artifact, kept as it is or, with `--extract`, unpacked,
  and never run. Nothing says who published such a file but its owner: the
  evidence is named (`--minisign-signature` or `--minisign-checksums` with
  `--minisign-key`; `--openpgp-signature` or `--openpgp-checksums` with
  `--openpgp-key` and `--fingerprint`) or given up (`--opt-out
  authenticity="<why>"`), and the file is held to it before anything is
  written. Naming the version takes it: nothing says when it was published, so
  the cooldown is not asked. Sigstore and CMS evidence for such a file is
  written in the manifest by hand.
- **A manifest includes others of the same project**, each with its own lock
  beside it: `[[include]]` with `path = ".limen/hermetic.toml"`, whose lock is
  `.limen/hermetic.lock`. The project has every package of what it includes,
  but those the include leaves out (`exclude = ["<name>"]`). A name two
  packages have is an error, never settled by order: an entry of the project
  that takes the place of an include's says `overrides = "<path>"`, and a
  program name both provide is then its own. The environment an include sets
  is the project's too: its `env` and `pass-env` are added to the project's,
  a variable two manifests set to different values being an error, and what
  it adds to `path` comes after what the project adds, in the order of the
  includes, `{project}` being the project that includes. An include the
  project does not own, a baseline kept the same in many projects, is included
  `frozen = true`: `update` with no name leaves its packages, `update` and
  `remove` of one refuse and say whose it is, `outdated` still says what is
  behind, and `lock` never writes its lock, which comes with the file. An
  entry of the project's own that `overrides` it is how one of its packages is
  replaced. An include that is
  outside the project, or that includes what includes it, is refused. Each lock is
  resolved for its own manifest and platforms, so the lock of a baseline is the
  same in every project that carries it, and a project that needs a platform
  the include is not for is refused. A tool of an include that is for none of
  the project's platforms is not the project's. `lock` writes each lock;
  `update` and `remove` change the manifest that has the package, which `list`
  and `show` name (`from`); a lock of an include that is stale makes the
  project stale.
- **An artifact is a file the project uses and hermetic never runs**: a test
  corpus, a source archive, a model. `[artifacts.<name>]` names its `source`, an
  https URL that may write `{version}`, `{major}` and `{tag}`, and whether to
  `extract` it;
  it is the same file on every platform, held to the same evidence as a tool,
  locked by digest and installed with the tools. Nothing it holds is a name of
  the environment. `update`, `outdated`, `show` and `remove` take it by its
  name as they take a tool, its versions listed the same way (`versions = {
  github-tags = "…" }` when its file is not a release of GitHub's); one with no
  version is one file, which nothing updates. `hermetic path <name>` prints where it is, the directory of
  an extracted one and the file itself otherwise, and a variable of the project
  refers to it, or to a tool's directory, as `{path:<name>}`.
- A tool with no evidence says so: `opt-out.authenticity`, with a reason. `list`
  shows what each tool gives up before what vouches for it, and evidence named and
  not yet verified vouches for nothing.
- A download is held to its digest and size when it is fetched, and read and held
  to its digest again every time it is used, and no link in the downloads is
  followed out of them: the downloads (`downloads/` under the root) are the one
  directory that may be cached or shared. What hermetic unpacked (`store/`) is
  trusted as the root is, checked against nothing, and never restored from
  elsewhere.
- An entry of the store is on disk before the store records it, and an archive
  unpacks within a size and a count of entries.
- Of several processes that want one missing tool, one fetches it. What a killed
  one leaves is removed the next time nobody is writing.
- `hermetic` is a name in the environment it builds, for the same root and
  project: a recipe run under `exec` calls `hermetic which`, `path` or `lock`.
- A stale or missing lock stops `install` and `exec`, naming the tool and the
  command that resolves it.
- **A name is typed once its project is allowed.** `hermetic allow` shows what the
  manifest decides (each tool with its source and its names, and those a table
  for one platform gives it instead, what it gives up and whom its evidence must
  be from, the programs of the host named, the variables set and asked for, the
  additions to `PATH`),
  records it for the repository, and links each name the tools provide, on any
  platform, in the root's `bin`, the one directory to put on `PATH`. A name the
  tool has no program for on this host is a command not found. A link is the launcher,
  `hermetic-launch`: it runs the name as the project of the current directory
  provides it, sealed as under `exec`, from what hermetic last prepared, and asks
  hermetic when the manifest, the lock, the approval or the host configuration
  changed since. It links the standard library, with `xos` and `filesystem`
  at most, and reads no manifest.
- **A tool that serves whoever types it says `unsealed = "<why>"`** in its
  entry: an editor, a pager, a client of the user's own agent. Typed, its names
  run in the caller's environment, whole, with the manifest's `env` on top;
  `allow` and `show` give the reason. Under `exec` it is sealed like any other:
  there the caller's environment is the sealed one. The word is a decision to
  allow, and nothing a lock was resolved for.
- **`hermetic setup` makes a root ready for typed names**, and is what an
  installation runs after it replaced hermetic: it installs the launcher that
  ships beside hermetic, makes every link of the root's `bin` one to it again (on
  Windows a link keeps the launcher it was made from), links the names of the
  global manifest's tools, removes a link that a command stopped while it
  linked left unfinished, and says when `bin` is not on `PATH`.
  **`hermetic doctor`** repairs nothing, makes nothing, and checks what a typed
  name depends on: the launcher against the one that ships and, on Unix, its
  mode, what the launcher
  knows of the root, `bin` on `PATH` however an entry writes it, each link, a link
  left unfinished, what is there of the store, the global manifest and its names. It names what is
  wrong and the command that repairs it, and exits 1 when anything is.
- **A manifest's text is what is shown.** A key or a string of a manifest that
  holds a character that draws nothing (a control character, a line break
  among them, a line or paragraph separator, a character that changes how
  its neighbours are laid out) is refused when the manifest is read, by every
  command: what `allow` shows is one line a decision, and such a character
  would make up a line, or hide one. A lock is refused the same way. In an
  error such a character is written as an escape, whatever file the words are
  from, so its rows are hermetic's own. A text long enough for the terminal to
  wrap is not refused (https://github.com/forkcloser/hermetic/issues/184).
- **A host is written as a URL carries it.** The host of a `source`, of an
  address of evidence and of an `[opt-out.tls-…]` table is a name of lower-case
  letters, digits, hyphens and dots, or an address, with its port or none, and
  nothing before it: no user, no password, no placeholder, no `*`. A name in
  another script's letters is written in its `xn--` form. Two hosts that draw
  alike would otherwise be approved one for the other, and so would what is
  written before an `@`. An address has a path after its host
  (`https://tool.example/…`), so that evidence written from it (`{url}.sig`)
  is at the same host.
- An approval is one project's: it covers that project in every working tree of
  the repository, another project of the repository is allowed on its own, and
  it covers a later version of
  what was allowed. A changed source, signer, opt-out, variable or `PATH`
  addition, or an earlier version, is not covered: the names then run as they do
  outside any project, and hermetic says so at each call. So do they after
  `hermetic disallow`. Outside any project a name runs the global manifest's
  tool when that manifest provides it, and otherwise what comes next on `PATH`.
  What comes next is the first command that is no link of hermetic's: another
  root's link for the name, or a link made to one, hands it on in turn, and the
  name is not found when nothing else is there. That command is started with
  one variable more than its caller's environment, `_HERMETIC_HANDED`, by which
  the links tell one another what the name was handed over to already; it is
  no setting, and what the command starts inherits it as any variable.
  `exec` needs no approval.
- A name is linked as soon as a command works on its project (`add`, `lock`,
  `update`, `install`), before anyone allows it: a link decides nothing, and a
  shell remembers where it first found a name. One typed before its link existed
  stays the host's in that shell until `hash -r`
  (https://github.com/forkcloser/hermetic/issues/128).
- The environment of a command is built, not inherited, from five layers: what a
  process needs on its system; what the host configuration passes
  (`config.toml` in the root: `pass-env`); what a job of GitHub Actions is, when
  the caller is one (the variables GitHub sets by default, none a credential); the
  project's `pass-env`; the project's `env`. `exec --explain` lists each variable
  and its layer, without the values taken from the caller.
- **A location is a directory the manifest names for its tools to write to**
  (`[locations]`, `tmp = "{project}/.build/tmp"`), which a variable refers to
  as `{location:<name>}`. It is under `{project}`, under `{state}` (what the
  root keeps for the repository: every working tree's, and kept across a clean
  of one) or under `{shared}` (what the root keeps for every project), and
  nowhere else: a directory of the host or of the user's home is refused, and
  so are a root itself and the project's `.hermetic`.
  hermetic makes each before a tool runs, under `exec` and by a typed name
  alike, and `allow` shows them. Each is made beneath its root: a symbolic link
  on the way is followed while it stays there, and one that leads out of the
  root, or is absolute, stops the command with nothing made. `hermetic
  locations` says where each is, for what confines a project's commands to
  them (a sandbox), and makes none.
- `hermetic env` writes what turns the environment of the POSIX shell that
  evaluates it into the sealed one (`eval "$(hermetic env)"`, in a shell started
  for it): each variable to unset, each to set, and nothing of what the seal
  passes, which stays as it is and whose value is never written. `--json` gives
  an editor, or any other shell, the same as `set`, `pass` and `unset`. A
  variable a shell has no way to name stays, and `env` says which. On Windows
  `env` writes with `--json` alone: a POSIX shell there keeps a `PATH` of its
  own form, and nothing is written yet for PowerShell.
- `PATH` is the project's tools, then the directories of the project its manifest
  adds, and nothing of the operating system. A program of the host a project runs
  is named in its manifest with the one file it is, by operating system
  (`[system.darwin]`, `git = "/usr/bin/git"`), and is then a name among its tools;
  nothing vouches for it, and `allow` says so. It is sealed as a tool is: typed
  in an allowed project, `git` or `bash` is the host's file run with the
  project's environment, not the caller's, and a variable it needs
  (`SSH_AUTH_SOCK`, a token) is one the project passes (`pass-env`). A job of
  CI therefore leaves the directory of names off its `PATH`, where a step's own
  shell would be the project's, without the step's variables, and runs a tool
  with `hermetic exec -- <tool>`. One the host does not have there
  refuses the environment, unless the manifest says a host may lack it
  (`gcc = { file = "/usr/bin/gcc", optional = true }`): the environment stands
  without the program on such a host, and what calls it there finds no such
  command. Typed in the project it is not found either, and does not fall to
  what the caller's `PATH` has next under the name: the name stays the
  project's. It runs from the day the host has the file. `allow` and `list` say
  which those are. `init` writes a default set (a shell, `sed`, `grep`,
  `awk`, `diff`, `cmp`, `git`, and on macOS what signs), or none with
  `--system none`. With the default set it also writes GitHub's hosts that
  have no hybrid key exchange, each held to the most it has, so that a first
  `add` from GitHub works: `github.com` and `api.github.com` under
  `[opt-out.tls-legacy]`, and under `[opt-out.tls-classical]` the host GitHub
  serves attestations from when it does not answer with them itself
  (`tmaproduction.blob.core.windows.net`). With `--system none` it writes no
  host, and the project settles for less with none until its manifest says so.
  A directory outside the project cannot be added.
- On Windows, a shell of the MSYS runtime (the `bash` of Git for Windows)
  rewrites the arguments of any program it starts that is not of that runtime:
  what looks like a POSIX path becomes a Windows one, an `awk` or `sed`
  pattern that starts with `/` included. In a project's environment a program
  of the runtime that calls a name of the project reaches the name's file
  directly, so one of its own (`awk`, `sed`, `grep` from the same Git for
  Windows) receives its arguments as written, and a command there fetches
  every tool of the project before it runs. What is typed in a shell of the
  runtime outside the environment is that shell's to rewrite: `hermetic` and
  the names in the directory of links are programs of Windows, so
  `hermetic exec -- awk '/x/'` typed in Git Bash reaches `awk` rewritten
  unless the shell is told not to (`MSYS_NO_PATHCONV=1`).
- A description says what a release's files are called without a template
  language: `{version}`, `{major}` (the version's first number), `{tag}`, `{os}`,
  `{arch}`, `{ext}`, `{exe}`, the publisher's names for systems and
  architectures, an extension by system, and a table for the platform that
  differs.
- **A program is checked against the platform it is locked for.** Writing the
  lock reads, in each program a tool provides, what it was built for: an ELF,
  Mach-O or PE file for another system or architecture than the platform's is
  refused, by `add` and `update` as by `lock`, which then write nothing. A
  universal program of macOS is each of its architectures'. A file that is no
  such program, a script, says nothing and is taken; so is what a script runs,
  and the C library a program of Linux was linked against is not read.
- **A platform that runs another architecture's programs under emulation says
  so**, in its table of the tool's entry and with a reason:
  `[tools.git.platform."windows/arm64"]`, then
  `opt-out.emulation = "upstream builds its MSYS programs for amd64"`
  (`add --opt-out emulation@windows/arm64="<why>"`). Programs built for another
  architecture of that platform's system are then taken there, in its own file
  or in another platform's that its table names as `source`; one built for
  another system is refused still. hermetic does not know whether a machine
  emulates anything: the line is the owner's word that it does. It is an
  opt-out like the others: `list`, `show`, `allow` and `verify --no-opt-outs`
  say it, and adding or removing it is a decision to allow again.
- A manifest that says `requires.hermetic` is refused by an earlier hermetic, which
  names the release to install.
- Every connection is TLS 1.3 with the post-quantum hybrid key exchange. A
  project settles for less with one host at a time, by name and with a reason:
  `[opt-out.tls-classical]` (TLS 1.3, the curve P-384 or P-521 alone) or
  `[opt-out.tls-legacy]` (whatever the host has), each a table of
  `"<host>" = "<why>"`. The level is the host's, for every package and for no
  other host: a redirect to another host is held to that host's own. An include
  may say it; `list`, `allow` and `verify --no-opt-outs` show it, and a change
  of it asks for `allow` again.
- An unknown `HERMETIC_` variable, an unknown manifest key (one written in
  another case than its own is unknown), an archive entry that leaves its tree:
  refused.
- Everything under the root is its principal's alone: directories `0700`, files
  `0600`, a store entry read-only for its owner and unreadable by anyone else.
- hermetic's own failures exit with a status per kind: 10 not locked or stale, 11
  not verified, 12 offline, 13 network, 14 no such project, tool or name.

What is not there:

- Evidence: no sigstore signature that is not a bundle. A minisign signature of the file itself (minisign before 0.10) is
  refused: only one over the file's digest is read. `add` finds no minisign
  signature: the key is not the release's to give. GitHub's own trust root is read for what GitHub
  states of a release, and not for the attestations of a private repository's
  workflows, which it also signs. Bundles are not kept, so nothing is verified
  again offline: `verify` always reads the sources (`--refetch`, in the
  requirements' words), has no `--offline`, and no `--changed <base>`.
- The refresh of the trust root over TUF is tested for what fails it (a repository that cannot be
  read, metadata that does not hold); one that succeeds has no test of its own, and was run
  against sigstore's repository.
- `add` takes a repository of GitHub and nothing else: no URL, no registry, no
  artifact. It recognises files named by an operating system, an architecture
  and an extension. A file that names a system and no architecture
  (`cmake-4.5.2-macos-universal.tar.gz`, `ninja-linux.zip`) is taken for the
  architectures of that system no other file names, when the release shows that
  it leaves the architecture out: another of its files, which names one, is
  named the same way but for that. `add` says which platforms it guessed so,
  and refuses a program built for another. A word it does not know (`i386`,
  `armv8`, `riscv64gc`) may be an architecture, so such a file is nobody's, as
  is one with no file to compare it with. A release named otherwise, a
  tool with two programs of one name, a signer that is an account or a runner
  GitHub does not host are entries written by hand. It fetches every platform's
  file, and locking fetches them again.
- Versions are listed from the releases of GitHub the source is in, or from the
  tags of a repository the entry names (`versions = { github-tags = "golang/go" }`,
  read through `tag`: `tag = "go{version}"`); a source elsewhere with neither is
  updated only by name. A release of GitHub is asked for by the name the entry
  gives it, so a source there names the release the entry does: one that writes
  the tag itself (`…/releases/download/v{version}/…`) with no `tag` line, or
  beside another, is refused when it is locked, with the line to write. A tag
  no `tag` line can say stays in the source, and that entry is not updated
  (https://github.com/forkcloser/hermetic/issues/215). Only a release of
  GitHub is dated. A tag is not, so a
  version from tags is taken by `update` when its origin's cooldown is `"0"`, and
  otherwise named and left; `lock` takes a new undated version on the same
  condition. Tags are read through GitHub's API, which has neither a
  hybrid key exchange nor a long curve: the project settles for `tls-legacy`
  with `api.github.com`, and with no other host for it. Versions are
  ordered when they are numbers and dots, with a pre-release after a dash. One
  with a word among its numbers, between dots (`2.56.1.windows.1`) or against a
  number (`10.6p2`, `1.27rc1`), is ordered against those with the same word at
  the same place, and moves among them alone: `10.6p1` to `10.7p1`, and never
  `1.27rc1` to `1.27`, since nothing says what a word means. Any other is taken
  only by name. No `prefix`, and nothing says which tags are
  versions beyond `tag`.
- `update` does not re-read a description: a release that renames its files is an
  edit of the entry. `--accept-signer` reads the signer from the first platform's
  file; locking then holds every platform to it.
- `{path:<name>}` is read in `env`, and nowhere else.
- The launcher: no tool has an environment of its own (`env` in its entry),
  nothing makes a project's names fail instead of standing aside
  (`fallthrough = "never"`). A link nothing provides any more stays, and `doctor` does not name it. `allow` asks
  nothing: running it is the approval.
- No registries: `source` is an https URL pattern. Its file's name may hold
  `*`, any run of characters, for a release of GitHub whose file is not named
  from its version alone (`Git-*-64-bit.tar.bz2`): the name is found among the
  release's files, exactly one answering, and the lock records it.
- `tar.gz`, `tar.xz`, `tar.bz2`, `tar.zst`, `zip` and single-file assets unpack;
  nothing else does. A hard link in a tar archive is a file with the content of
  the one it names. A symbolic link that points out of what it unpacks to, alone or
  through the other links of the archive, is refused, unless the entry names it (`outside-links = ["dev/fd", "etc/mtab"]`,
  each the link's path in the archive): it is then kept as written, and nothing is ever run through it. Unpacking is bounded in
  bytes written and in entries, not in memory: an xz or zstd archive makes its
  reader allocate the window it declares.
- No host requirements are recorded, and no SBOM.
- One file answers to the names `provides` lists, each at its path, or the path
  once with its names (`provides = { "bin/coreutils" = ["cat", "ls"] }`). A platform
  that runs another's build says so as its own `source`, under `platform`:
  nothing records that it is emulated.
- No policy or mirrors. A location is under the project or the root: nothing
  lets one be elsewhere with a reason. `{state}` and `{shared}` are read in
  `[locations]` alone, so that `hermetic locations` lists all of them.
- In a project, `which` answers for the project alone: the file of a name the
  global manifest runs there is asked for with `--global`.
- An include is of the project's own files: nothing fetches a manifest from
  another repository. `lock` refuses the versions that wait one manifest at a
  time, and `add` writes the project's own manifest alone.
- A `lock` that fails writes nothing, and fetches every file of the stale tools
  again the next time.
- One `hermetic lock` writes at a time; one that waits does not say for whom.
- `store prune` counts a use when a project is prepared (`install`, `exec`, a
  typed name's first call after a change), not each time a launcher replays: a
  project typed daily and never changed is pruned after the window, and fetched
  again at its next call. It spares no download on purpose, holds nothing a
  running command uses, and leaves the directories of working trees it emptied.
  Windows holds what hermetic does not: there the tree a running program was
  started from cannot be moved, so a pruning leaves it as it was, removes the
  rest, names what it left and fails.
- On Windows, an entry restored from elsewhere is checked, then recorded as
  checked, without being flushed to disk first: a read-only file cannot be.
- Windows: the tests run on it, with programs built for them as tools; no
  published tool was run there. Every name is the launcher, which starts the
  tool from where its file is: one more process at each call.

## Layout

```
cmd/hermetic         the executable
cmd/hermetic-launch  the launcher every link points at; little beyond the standard library
internal/cli         the command line; the only package that prints
internal/prepare     a lock and a host to a directory of tools
internal/resolve     a manifest to a lock, authenticated
internal/verify      evidence against an identity; the trust root
internal/github      the attestations GitHub holds for a file
internal/project     a directory's project, with its manifest and lock
internal/approval    what was allowed of a project, and whether it still covers
internal/run         hand the process over to a command
internal/fetch       the one door to the network
internal/lockfile    the lock: read, write, stale or not
internal/manifest    the manifest: read, strictly
internal/store       the downloads, by digest, and what is unpacked from them
internal/host        the host configuration
internal/root        hermetic's variables, and every path under the root
internal/index       what a name runs in a working tree, for the launcher to replay
internal/seal        the sealed environment, a pure function
internal/locate      the project and the repository a directory is in
internal/platform    what a package is built for
internal/digest      how content is named
```

Each package imports only those below it in this list.
