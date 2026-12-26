# Changelog

All notable changes to **GoMajor** will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.0.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

---

## [1.11.0] - 2026-12-26

### Added

- **Safe Bounded File Reading (`internal/safefs`)**: Added `ReadLimitedFile` and `ReadLimited` helpers to verify regular files, enforce size limits, and guard against stat/open TOCTOU races and memory exhaustion.
- **Shared Retry & HTTP Client (`internal/retry`)**: Added an internal exponential backoff package (`retry.go`) and shared HTTP retry helper (`http.go`) with `ErrBodyTooLarge` and `HTTPStatusError`.
- **`file://` GOPROXY Support**: Added local file-based Go module proxy resolution in `pkg/checker/fileproxy.go` (including Windows drive-letter URL path handling) and improved `GOPROXY`/v0 handling.
- **`GH_TOKEN` Support**: Added `GH_TOKEN` alongside `GITHUB_TOKEN` and `GITHUB_PAT` for authenticating private GitHub `go.mod` requests.
- **Cross-Platform CI & Build Support**: Expanded `.github/workflows/test.yml` to a matrix of `ubuntu-latest` and `windows-latest`, and updated `Makefile` for Windows `BINARY_NAME`, `RACE_FLAG`, and `clean` handling.

### Changed

- **Package Modularization**: Split `pkg/checker` into `client.go`, `fileproxy.go`, `private.go`, and `transport.go`; split `pkg/format` into `report.go` and `table.go`; extracted `internal/sanitize` (`credentials.go`, `terminal.go`); removed `pkg/constants`; and added `internal/testutil`.
- **Dependency Cleanup & Upgrades**: Removed `github.com/spf13/viper` and `github.com/cenkalti/backoff/v7` (along with their indirect dependencies), updated Go from `1.26.0` to `1.27.0`, upgraded `go.yaml.in/yaml` to `v4.0.0`, and bumped `golang.org/x/mod` (`v0.44.0`), `golang.org/x/sync` (`v0.25.0`), and `golang.org/x/text` (`v0.45.0`).
- **Security Hardening**: Hardened URL and file parsing, strict YAML config decoding (`KnownFields(true)` with bounded reads), credential sanitization, and HTTPS enforcement for Go module proxies (allowing HTTP only for loopback hosts).
- **CI, Tooling & Test Coverage**: Upgraded `golangci-lint-action` to `v10.0.0`, grouped Dependabot updates in `.github/dependabot.yml`, and expanded unit test coverage across packages.
- **Documentation**: Updated install paths for `cmd/gomajor` and documented `GH_TOKEN` as well as the 5MB `go.mod` and 10MB proxy response size limits in `README.md`.

### Fixed

- **Bare `--output` / `-o` Flag Handling**: Added `normalizeOutputArgs` in `cmd/root.go` so bare `-o`/`--output` triggers the default report filename without breaking space-separated `-o report.json` arguments.
- **`--no-color` Palette Isolation**: Added `PrintTextResultsWithOptions` and `PrintAnalysisHeaderWithOptions` in `pkg/format` using a per-call `palette` instead of mutating the global `color.NoColor` setting.

---

## [1.10.0] - 2026-08-16

### Added

- **Source Provider Abstraction**: Introduced the `source.Provider` interface (`Name`, `Type`, `Parse`) with `LocalProvider` and `GitHubProvider` implementations, enabling pluggable and extensible `go.mod` source resolution for the engine.
- **Dedicated Domain Model Package**: Extracted core data structures into a dedicated `pkg/model` package, decoupling business models from engine execution logic.
- **Runtime Dependency Isolation**: Added a dedicated `Runtime` context to manage execution state (clients, HTTP handlers, output streams), cleanly separating runtime dependencies from static `config.Config` settings.

### Changed

- **Standard Go Project Layout**: Reorganized the application structure by moving the main executable entrypoint to `cmd/gomajor/main.go` and internal helpers to `internal/goenv`.
- **Hardened URL & Credential Sanitization**: Upgraded `SanitizeURL` to detect and redact credentials across arbitrary text and error strings, adding support for schemeless `user:pass@host` patterns and expanding sensitive parameter matching (`jwt`, `sig`, `bearer`, `session`, `credential`).
- **Formatter & Stream Modernization**: Refactored output formatters (`TableFormatter`, `JSONFormatter`, `YAMLFormatter`) to operate over generic `io.Writer` streams with unified model structures.

---

## [1.9.0] - 2026-08-03

### Added

- **Scan Progress Tracking**: Introduced `OnProgress` execution callbacks in `config.Config` with thread-safe atomic tracking (`atomic.Int32`) during dependency checking.
- **Memory Safety & Response Size Limits**: Added response body read bounds (`ProxyResponseMaxBytes` = 10 MB, `GitHubModMaxBytes` = 5 MB) via `io.LimitReader` to guard against memory exhaustion from oversized proxy payloads or remote GitHub fetches.
- **ModChecker Interface Abstraction**: Abstracted core dependency checking behind the `checker.ModChecker` interface (`Check`, `Close`) to simplify mock testing and dependency injection.

### Changed

- **ANSI & Unicode-Aware Terminal Alignment**: Implemented display width calculations (`visualLen`) in `pkg/format` supporting ANSI color codes and East-Asian Wide/Fullwidth Unicode characters for aligned terminal tables.
- **Host-Scoped Token Authentication**: Enhanced GitHub authentication to restrict embedded URL tokens (`tokenSourceHost`) strictly to matching target hosts, preventing credential leakage during redirects or cross-host lookups.
- **Unified Source Normalization**: Centralized deduplication and split-handling for local and remote GitHub sources in `normalizeSources`.

---

## [1.8.0] - 2026-07-14

### Added

- **Verbose Logging Output**: Added a native `--verbose` CLI flag to output detailed logging on stdout and stderr.
- **Dependency Check Deduplication**: Implemented automated request deduplication to prevent redundant remote queries for duplicate package paths in multi-source scans.
- **Concurrent Version Checks**: Optimized checking engine to perform checks for multiple dependency versions concurrently with customized concurrency thresholds.

### Changed

- **CLI-to-Config Override Precedence**: Refactored config resolution logic so that command-line options explicitly override settings loaded from active configuration profiles.
- **Checker Client Functional Options**: Modernized the `checker.Client` configuration surface using Go functional configuration options.
- **Enhanced URL Sanitization**: Upgraded sanitization behaviors to selectively parse and redact passwords, credentials, and sensitive parameters from query strings.

---

## [1.7.0] - 2026-07-05

### Added

- **Cobra-based CLI Flags**: Added native `--version` / `-v` and `--help` / `-h` command-line flags.
- **Viper Configuration Management**: Integrated the `spf13/viper` library to load configuration files robustly.

### Changed

- **Architectural Refactoring**: Migrated core file-parsing, source-fetching, and formatting logic from root command files to designated library packages under the `pkg/` directory (`pkg/config`, `pkg/constants`, `pkg/engine`, `pkg/format`, `pkg/source`).

---

## [1.6.0] - 2026-07-01

### Added

- **GitHub Token Authentication**: Added support for authenticating raw `go.mod` requests for private GitHub repositories using the `GITHUB_TOKEN` and `GITHUB_PAT` environment variables, or credentials embedded directly in the repository URL.
- **HTTP Request Retry Logic**: Implemented request retry logic with exponential backoff (up to 3 attempts) for Go module proxy lookups and remote GitHub fetches to robustly handle rate limiting (429) and transient server errors (5xx).
- **Configurable Output/Error Streams**: Added `Out` and `Err` configurable output/error stream writers (`io.Writer`) within the `Config` struct (defaulting to `os.Stdout` and `os.Stderr` respectively) to improve programmatic integration and testability.
- **CI/CD, Linting, & Dependabot Automation**

### Changed

- **Refactoring & Code Quality**: Resolved linter warnings across the codebase and optimized linter configuration paths.

---

## [1.5.0] - 2026-06-18

### Added

- **Private Modules Support**: Introduced automatic identification for private modules matching `GOPRIVATE` and `GONOPROXY` environment variables, skipping external proxy queries to avoid timeouts.
- **GitHub Actions Integration**: Added a reusable dependency audit workflow (`.github/workflows/gomajor-dependency-audit.yml`) and documentation for automated periodic module checking in CI/CD.
- **Sensitive URL Sanitization**: Added URL credentials sanitization to redact passwords/tokens from git and remote repository URLs in reports and terminal output.

### Changed

- **Improved Module Path Parsing**: Enhanced parsing logic to extract and match path separators (`/` vs `.`) to format subsequent major version candidate lookup paths.
- **HTTP Client Optimization**: Configured custom HTTP transport settings to increase maximum idle connections and idle connections per host, improving connection reuse during high-concurrency proxy checks.
- **Concurrency & Resource Management**: Implemented connection request throttling using semaphore-based concurrency limits and singleflight coalescing to coalesce identical concurrent module requests and prevent proxy rate limiting.
- **Context Propagation**: Added full context propagation throughout the check and run operations to support clean cancellation and timeout handling.

---

## [1.4.0] - 2026-06-01

### Added

- **Minor Version Update Detection**: Added the `--minor` and `--major` command-line flags (both defaulting to `true`) to allow toggling checks for minor version updates within the current major version, and major version upgrades respectively. Added corresponding `minor` and `major` configuration fields within YAML config profiles.
- **JSON Report and Output Support**: Added support for saving scan reports in JSON format via the `--output` / `-o` option (automatically detected from a `.json` file extension, otherwise defaulting to YAML). Added the `--json` flag to print structured scan results to stdout, and added an `examples/gomajor-json.yaml` configuration profile template.
- **Comprehensive Integration Tests**: Replaced old test suites with extensive, mock-friendly unit and integration tests under `cmd/runner_test.go` that validate multiple sources, custom GOPROXY clients, and JSON/YAML reporting.

---

## [1.3.0] - 2026-05-28

### Added

- **Direct GitHub repository checking**: Introduced `--github` / `-g` command-line flags to check remote GitHub repositories directly from the CLI as a comma-separated list, bypassing the need for a YAML configuration file.
- **In-memory proxy lookup caching**: Implemented thread-safe caching within `checker.Client` for Go Module Proxy queries. This bypasses redundant lookup requests for identical module paths in multi-source scans, accelerating execution times and minimizing remote network calls.
- **Extensive test coverage**: Added rigorous unit tests in `cmd/runner_test.go` and `checker/checker_test.go` verifying proxy cache hits, remote GitHub direct inputs, and concurrent lookups.

---

## [1.2.0] - 2026-05-25

### Added

- **Multi-Source Configuration scanning**: Enabled scanning multiple local `go.mod` files and remote GitHub repositories concurrently via a central YAML configuration file (`gomajor.yaml`).
- **Remote GitHub checking**: Added support to fetch `go.mod` files directly using the GitHub API. It supports standard repository shorthands (`owner/repo`), full GitHub URLs, or deep links targeting specific files or branches.
- **YAML reports**: Introduced `--output` / `-o` command-line flags and a matching YAML schema to serialize structured scanning results to a file (defaults to `gomajor-report.yaml`).
- **Configuration Auto-Detection**: Automatically searches for and runs under multi-source mode if a `gomajor.yaml` file exists in the current working directory.
- **Subcommand support**: Added the `github` subcommand as an alternative way to check a remote repository directly from the command line.
- **Example YAML profiles**: Added configurations illustrating different scenarios:
  - `examples/gomajor.local.yaml` for scanning local workspaces.
  - `examples/gomajor.github.yaml` for scanning remote GitHub repositories.
  - `examples/gomajor.full.yaml` showcasing all YAML schema properties (source paths, custom proxy settings, and output files).

---

## [1.1.0] - 2026-05-12

### Added

- **JSON output support**: Added the `--json` command-line flag to output findings in machine-readable JSON format, enabling seamless integration into automated scripting and CI/CD pipelines.
- **No-color mode**: Added the `--no-color` command-line flag to suppress terminal ANSI escape color sequences, useful for plain-text logs or non-interactive environments.
- **GOPROXY environment support**: Integrated respect for the standard `GOPROXY` environment variable. Gomajor now routes all dependency lookup probes through custom, internal, or commercial Go proxies rather than defaulting exclusively to the public Go Proxy.
- **Robust test additions**:
  - `cmd/root_test.go`: Added test cases for standard argument bindings and `--json` format serialization.
  - `checker/checker_test.go`: Added assertions to verify GOPROXY endpoint URL parsing and fallback behaviors.

---

## [1.0.0] - 2026-04-30

### Added

- **Initial Stable Release**:
  - Proactive **major version upgrade detection** (e.g. from `/v2` to `/v3`) which traditional tools overlook due to distinct module path schemas.
  - Multi-prober lookup algorithm queried directly against Go module proxy endpoints.
  - Customized interactive depth checks limited via the `--max-probe` / `-m` parameter.
  - Auto-scans of local directories with `--file` / `-f` specification overrides.
  - Indirect dependency inspections enabled with the `--all` / `-a` flag.
  - Colorful and informative CLI report interface displaying module names, current tag versions, and newly discovered pathways.

---
