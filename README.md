# hermetic

A project declares every binary and archive it needs in one manifest; hermetic
provides exactly those, pinned by digest and authenticated against the publisher the
manifest names, and runs the project's commands with them and nothing else.

This branch is the next generation, designed from scratch and not built on aqua.
Nothing here runs yet.

- [docs/REQUIREMENTS.md](docs/REQUIREMENTS.md): what hermetic is for and what a user
  can rely on.
- [docs/DESIGN.md](docs/DESIGN.md): how it is built, and in what order.

The released hermetic, built on aqua, lives on `main`.
