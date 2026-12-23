# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

## [Unreleased]

### Added
- Programmable Go object model (`Context`, `Target`, `Group`) with pointer-based inheritance and typed options (`ContextSource`, `Platform`, `Output`, `Cache`, `Secret`, `SSH`, `Attest`, `Policy`, `Resources`).
- BuildKit frontend & stage inheritance (`Frontend`, `StageRef`, `StageResolver`, `BuildKitStageResolver`) via gateway subrequests (`frontend.outline`, `frontend.targets`, target stage `llb.State`).
- Pointer DAG resolution, cycle detection, CLI overrides, `ToBuildOpts`, and JSON rendering.
- Multi-target example combining `Dockerfile.api`, `Dockerfile.web`, BuildKit LLB, `StageRef`, and `Matrix`.
- Stripped binary build configuration (`-trimpath -ldflags="-s -w"`) in `Makefile`.
- Open-source documentation (`README.md`, `CONTRIBUTING.md`, `SECURITY.md`, `CODE_OF_CONDUCT.md`, GitHub templates, and CI workflow).
