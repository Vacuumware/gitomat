# Gitomat (`gm`) — Vision

## North Star
Gitomat (`gm`) is a minimal, MIT-licensed, open-source software factory — the smallest reliable loop from intent to reviewed, tested code on `main`. Its goal is to let a single person or a small team direct coding agents to build, test, review, and ship software from a phone or terminal, without living in an IDE or locking into any vendor.

## Enduring Principles

- **Human in the loop.** Agents write and review code, deterministic checks gate the work, and nothing lands on `main` without explicit approval. What was approved is exactly what lands. `gm` itself never approves its own gates — a human or a personal AI assistant does.
- **Deterministic control flow.** Agents exercise judgment within tasks; deterministic code decides what runs next and controls workflow transitions, checks, and approval gates.
- **Harnesses provide the hands; `gm` provides the assembly line.** Coding agent CLIs are best at reading, editing, and running code. `gm` stays strictly outside them — owning workflows, isolated Git worktrees, guardrails, commits, and approvals — so one model can build and another can review in a fresh context.
- **Local-first, plain-text, zero lock-in.** Workflows, config, tickets, and append-only run logs live in human- and LLM-readable text files alongside plain Git. No opaque databases, no proprietary cloud. All state can be committed to Git, backed up, or moved to another machine with standard tools.
- **Minimal, readable, boring FOSS.** One small, self-contained Go binary with minimal dependencies, easy to install and adopt without Nix or a heavy toolchain. The architecture and code should stay simple enough that the person overseeing the factory can always understand how it works.
- **One truth for humans and agents.** The CLI and the web interface are two views of the same state and actions, subject to the same approval rules.
- **Visible agent-and-Git lineage.** Running agents shouldn't feel like a black box. Every run records who did what, on which commit, with which model, and how branches converged. Over time, Gitomat makes that collaboration visible as it happens — showing how your agents and Git history evolve together to realize your intent.

## What Gitomat Is Not
- Not an IDE or a replacement for coding agent harnesses.
- Not a hosted SaaS or vendor-locked platform.
- Not a project-management suite — just the smallest reliable loop from intent to reviewed, tested code on `main`.
