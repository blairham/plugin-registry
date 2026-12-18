# AGENTS.md — plugin-registry

Working agreements for AI coding agents in this repo. The workspace-wide `AGENTS.md` one level up
applies too; this file wins on conflict.

## Project overview

A shared Go module for distributing **providers** (plugin binaries) and **fragments** (parameterized
configuration) as OCI artifacts, for chaos-lab, kind-compose and kind-aws. The design is in
`docs/design.md`; there is no code yet.

## Conventions

- The design doc is the source of truth until code lands. A change to behaviour changes the doc in
  the same PR.
- Neutral names only in code, docs, examples, issues and PRs: example.dev, `acme/*`, the blairham
  tools. Never name an employer's repos, services or infrastructure.
- Plugins follow the hashicorp/go-plugin over gRPC pattern chaos-lab already uses.
