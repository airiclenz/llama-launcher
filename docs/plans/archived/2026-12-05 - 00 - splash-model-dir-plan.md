# Splash --model-dir profiles

**Goal:** A Splash Profile whose extra_args carry `--model-dir <path>` loads a Model from local disk: no Hugging Face cache check, the path must exist, and the model name may carry `:VARIANT` as Splash's `--model` allows. Profiles without `--model-dir` keep today's validation and install check.
**Date:** 2026-12-05
**Status:** unexecuted
**sized for:** ~200k-context host
**base:** f6c246a
**Closes:** splash-model-dir

**Regression check (2026-12-05, f6c246a):**
- 1: guard folded (a ResolveProfile test proves the Profile's extra_args reach the server)
- 3: guard folded (widened site rule, per-hit `--model-dir` acceptance, ADR amendment grep; writer's decision scopes "no Hugging Face cache" to the launcher's install check)
- 4: guard folded (hub env pinned only around resolution; TDD §12.5 rows)

**Sources:**
- `.capcom/issues/splash-model-dir.md`
- capcom Notes `adr-0014` (and its `-decision`, `-why`, `-consequences` children), `glossary`
- `llama-launcher.TDD.md` §4.4, §5 (the `LLMServer` interface block), the `backend_splash.go` file-table row
- Splash source at `~/Repos/splash`: `server/serve_options.py` — `REPO_ID`, `VARIANT`, `split_model_id`; `install/launcher.py` — `_local_path`, the `--model` / `--model-dir` arguments

**Ratified design calls** (user, 2026-12-05):
- **Seam:** widen `LLMServer.ResolveModel` to `(cfg *Config, modelRef string, extraArgs []string)`; only Splash reads `extraArgs`. No optional interface, no type switch in `ResolveProfile`.
- **Path rule:** an absolute path or one starting with `~` (expanded against the home directory for the check); a relative path is refused.
- **ADR:** a dated amendment to ADR-0014, no new ADR.

**Standing requirements:**
- skills: coding-standards
- Use glossary terms (LLM Server, Profile, Model) in code, docs and messages.
- Each item's user-visible change gets a CHANGELOG entry via its sidecar.
- An authorized deviation from item text lands as a dated NOTES line under the item.
- `make cross` must stay green.

**Out of scope:**
- Rewriting `--model-dir` in the args handed to Splash (Splash expands `~` itself; extra_args pass verbatim).
- Checking what the path holds (GGUF file vs GGUF/MLX directory) or `--mmproj` / `--draft-model` paths.
- A dedicated `model_dir` config key; any change to vLLM's or llama.cpp's resolution rules.

## 1. Pass a Profile's extra_args to ResolveModel — ✅ DONE (2026-12-05)

NOTES (2026-12-05): gofmt realigned the neighbouring one-line stub methods of specStubServer (menu_test.go), fakeManagedBackend (server_reap_test.go) and fakeExternalBackend / hookStopServer / startingStopServer (server_test.go) because the widened ResolveModel line is longer; whitespace only.

**What:**
**Goal:** `LLMServer.ResolveModel` has the signature `ResolveModel(cfg *Config, modelRef string, extraArgs []string) (string, error)`; `Config.ResolveProfile` passes the Profile's `ExtraArgs`; every backend and every test double implements the new signature, and no backend's resolution result changes.
**Approach (assumed at the header base):** Change the interface in `internal/launcher/backend.go` and its doc comment (state that `extraArgs` are the Profile's own extra_args, passed so a server can read a flag that changes where its Model lives). Producer: `Config.ResolveProfile` in `config.go` passes `profile.ExtraArgs`. Consumers: `LlamaCpp`, `Ollama`, `LMStudio`, `Splash`, `VLLM` — each takes the parameter as `_ []string`. Test doubles: `fakeManagedBackend` (server_reap_test.go), `specStubServer` (menu_test.go), `fakeExternalBackend`, `hookStopServer`, `startingStopServer` (server_test.go). Direct test callers pass `nil`. The list is not closed: every site `grep -rn 'ResolveModel(' --include='*.go' .` finds is updated. Update the interface block in `llama-launcher.TDD.md` §5. Pure refactor: no CHANGELOG entry.
**Regression guard.** No listed test fails if `ResolveProfile` passes `nil` instead of `profile.ExtraArgs` (no backend reads the argument until item 2). Add one test whose name matches `-run 'ResolveProfile'`: register a recording stub LLM Server (the `specStubServer` + `RegisterLLMServer` / `delete(llmServers, …)` cleanup pattern in menu_test.go) and assert `ResolveProfile` hands its `ResolveModel` exactly the Profile's `ExtraArgs`.
**Files:** internal/launcher/backend.go, internal/launcher/config.go, internal/launcher/config_test.go, internal/launcher/backend_llamacpp.go, internal/launcher/backend_ollama.go, internal/launcher/backend_lmstudio.go, internal/launcher/backend_splash.go, internal/launcher/backend_vllm.go, internal/launcher/server_reap_test.go, internal/launcher/menu_test.go, internal/launcher/server_test.go, internal/launcher/backend_splash_test.go, internal/launcher/backend_vllm_test.go, internal/launcher/backend_llamacpp_test.go, llama-launcher.TDD.md
**Read first:** internal/launcher/backend.go — LLMServer, RegisterLLMServer; internal/launcher/config.go — ResolveProfile; internal/launcher/menu_test.go — specStubServer;
internal/launcher/server_test.go — fakeExternalBackend, hookStopServer; internal/launcher/server_reap_test.go — fakeManagedBackend; llama-launcher.TDD.md — §5.3 LLMServer Interface block
**Tests:** One new test (in config_test.go, name matching `ResolveProfile`): a recording stub LLM Server receives the Profile's `ExtraArgs` from `ResolveProfile`. Otherwise the existing ResolveModel / ResolveProfile tests pass unchanged apart from the extra argument.
**Acceptance:**
- `go build ./... && go vet ./... && go vet -tags integration ./...`
- `GOOS=windows go vet ./...`
- `go test ./internal/launcher/ ./launcher/ -run 'ResolveModel|ResolveProfile|Menu|Reap|Stop'`
**Commit:** `refactor(launcher): pass a Profile's extra_args to ResolveModel`

## 2. Splash resolves a --model-dir Model without the install check — ✅ DONE (2026-12-05)

NOTES (2026-12-05): `lastFlagValue` keeps its own body rather than delegating to the new `flagValue` helper (the plan made delegation optional): `flagValue` counts a trailing bare `--model-dir` as present with an empty value, so it is refused as an empty path, whereas `lastFlagValue` ignores a trailing bare flag; delegating would have changed `lastFlagValue` for the process-table matching in `splashLoadingPID`.
NOTES (2026-12-05): An empty `--model-dir` value is refused with `splash --model-dir has no path: want an absolute path or one starting with ~`. The plan fixes the wording only for the relative-path refusal. A `~user/...` path passes the prefix rule but is not expanded by `ExpandTilde`, so it is checked as written.

Depends on item 1.

**What:**
**Goal:** `Splash.ResolveModel(cfg, ref, extraArgs)`, for a non-empty `ref` and `extraArgs` holding `--model-dir` (as `--model-dir <path>` or `--model-dir=<path>`; the last occurrence wins): (a) accepts `ref` matching Splash's `--model` grammar — an owner/repo id by today's `validateHFRepoID` rule, optionally followed by `:VARIANT` with VARIANT matching `[A-Za-z0-9][A-Za-z0-9._-]{0,63}` and holding no `..` — and refuses anything else as `invalid splash model "<ref>": want owner/repo or owner/repo:VARIANT`; (b) refuses an empty path value, and a path that is neither absolute nor starts with `~` (`splash --model-dir "<path>" must be an absolute path`); (c) expands a leading `~` against the home directory and refuses a path that does not exist with an error naming the path and wrapping `os.ErrNotExist`; (d) never reads the Hugging Face cache; (e) returns `ref` unchanged. Without `--model-dir` (and for an empty `ref`) resolution is exactly as before: `:VARIANT` refused, install check applied.
**Approach (assumed at the header base):** Extends `backend_splash.go`; no new file. `validateHFRepoID` stays as it is (vLLM shares it); a new `validateSplashModelID` splits on the first `:` and calls it on the repo part. Flag lookup reuses the parsing of `lastFlagValue`, but must tell an absent flag from an empty value (a small helper returning `(value, present)`; `lastFlagValue` may delegate to it). Existence is `os.Stat` on the expanded path; file or directory both pass. Update `ResolveModel`'s doc comment. A missing path is then listed by `config validate` through `validateAll`'s `ResolveProfile` pass — the same route a missing `.gguf` takes; no new config check.
**Files:** internal/launcher/backend_splash.go, internal/launcher/backend_splash_test.go, internal/launcher/config_test.go
**Read first:** internal/launcher/backend_splash.go — Splash.ResolveModel, validateHFRepoID, lastFlagValue, BuildServerArgs; internal/launcher/backend_splash_test.go — setSplashHubEnv, TestSplashResolveModel;
internal/launcher/config.go — validateAll; internal/launcher/backend_vllm.go — VLLM.ResolveModel (shares validateHFRepoID)
**Tests:** In backend_splash_test.go, with all four hub env vars pinned to an empty temp hub: an existing dir and an existing file resolve; `--model-dir=<dir>` resolves; `~/<sub>` resolves with `HOME` pinned to a temp dir holding `<sub>`; a relative path, an empty value and a missing path are refused (the missing one `errors.Is(err, os.ErrNotExist)`); `owner/repo:UD-IQ4_XS` resolves; `owner/repo:`, `owner/repo:a..b`, `../..` are refused. Without `--model-dir`, `owner/repo:UD-IQ4_XS` is still refused and an uninstalled id still fails with the install command. `BuildServerArgs` for a Profile with `extra_args: ["--model-dir", "/a b/c"]` emits `--model-dir` and `/a b/c` as two separate args after `--model <ref>`. In config_test.go: `validateAll` on a config with a Splash Profile whose `--model-dir` is missing includes `profile "<name>": ` followed by the missing-path error; `ResolveProfile` on one with an existing dir returns `ModelPath == ref`.
**Acceptance:**
- `go build ./... && go vet ./...`
- `go test ./internal/launcher/ -run 'Splash|ValidateAll|ResolveProfile'`
**Commit:** `feat(splash): serve a local Model named by --model-dir`

## 3. Document --model-dir Splash profiles — ✅ DONE (2026-12-05)

NOTES (2026-12-05): README's integration paragraph (INTEGRATION_MODEL_SPLASH) and TDD §12.5's `TestSplashLifecycle` and `INTEGRATION_MODEL_SPLASH` rows got a short clause saying they use a cache-installed Model, not a `--model-dir` one, so every Splash install hit names `--model-dir`; item 4 adds the `--model-dir` test and variable rows themselves.
NOTES (2026-12-05): Two Splash-mentioning hits of the acceptance grep are left unchanged because they are not about the Splash install check: TDD:416 ("installed" refers to the vLLM binary's virtualenv) and TDD:462 (the vLLM paragraph, "no install check" for vLLM, sharing Splash's repo-id rule).
NOTES (2026-12-05): `capcom check` reports only "AGENTS.md:12: the capcom block is out of date", which predates this item (AGENTS.md is untouched); no problem in the edited Notes.

Depends on item 2.

**What:**
**Goal:** Every doc that states a Splash Model must be installed in the Hugging Face cache, or names the Splash install check, also states the `--model-dir` exception: such a Profile names its local GGUF file or GGUF/MLX directory with `--model-dir` in extra_args (absolute or `~` path, which must exist), its `model` is the name the API reports and may carry `:VARIANT`, and no install check runs. ADR-0014 carries a dated (2026-12-05) amendment saying so.
**Approach (assumed at the header base):** The rule finds the sites: `grep -n -i 'splash' README.md llama-launcher.TDD.md internal/launcher/defaults/config.yaml | grep -i 'install\|hugging face\|owner/repo\|ResolveModel'` and `grep -rn -i 'installed' .capcom/knowledge/decisions/adr-0014* .capcom/knowledge/glossary`. Known at write time: README's server table row and "Install each model once" bullet; TDD §4.4's Splash paragraph, §6's start step 4 ("A Splash Model reached this step only if it is installed"), the `backend_splash.go` and `backend_splash_test.go` file-table rows and the `TestSplashResolveModel` test-table row; the splash entry in the server list at the top of defaults/config.yaml (add a commented `extra_args` example with `--model-dir`); glossary Note `model`; ADR-0014 Notes `adr-0014` (status line), `adr-0014-decision`, `adr-0014-consequences` — amendments in the existing "*(Amended …)*" style. Hand edits to Notes are followed by `capcom check`.
**Regression guard.** The same-line `grep -i splash` filter misses config.yaml's "Splash example" block (:352 "It must be installed once"), TDD:399 (splash-qwen "installed once") and TDD:923 (§8.1 "checked as installed at resolution"); config.yaml:14-18 says nothing about install. Drop that filter: run `grep -n -i 'installed\|install check\|hugging face\|owner/repo'` on the three files, read each hit's paragraph, amend every Splash one; the config.yaml `--model-dir` example goes in the "Splash example" profile block (:351), and TDD:399 and TDD:923 join the known sites.
Writer's decision: every doc sentence saying a --model-dir Profile skips the Hugging Face cache scopes it to the launcher's install check only ("the launcher runs no install check"); it never claims Splash itself stays off the cache, since Splash's --model-dir preparation still looks up the family's DFlash2 draft there (Splash install/local.py `_draft`)
**Files:** README.md, llama-launcher.TDD.md, internal/launcher/defaults/config.yaml, .capcom/knowledge/glossary/glossary-language/model.md, .capcom/knowledge/decisions/adr-0014.md, .capcom/knowledge/decisions/adr-0014/adr-0014-decision.md, .capcom/knowledge/decisions/adr-0014/adr-0014-consequences.md
**Read first:** llama-launcher.TDD.md — §4.4 Splash paragraph, §8.1 Splash config-field table, §6.2 start step 4, §4 config example splash-qwen; internal/launcher/defaults/config.yaml — "Splash example" profile block;
README.md — Backends table splash row, "#### Splash" install bullet; .capcom/knowledge/decisions/adr-0014/adr-0014-decision.md — "Installed means" bullet (Amended style)
**Tests:** `go test ./internal/launcher/ -run 'Default|Example|ConfigInit'` (the embedded default config still parses).
**Acceptance:**
- `capcom check` reports no new problem in the edited Notes
- `grep -n -- '--model-dir' README.md llama-launcher.TDD.md internal/launcher/defaults/config.yaml .capcom/knowledge/glossary/glossary-language/model.md .capcom/knowledge/decisions/adr-0014/adr-0014-decision.md` hits every file
- Every Splash hit of `grep -n -i 'installed\|install check\|hugging face\|owner/repo' README.md llama-launcher.TDD.md internal/launcher/defaults/config.yaml` sits in a paragraph, comment block or table row that names `--model-dir`
- `grep -n 'Amended 2026-12-05' .capcom/knowledge/decisions/adr-0014/adr-0014-decision.md` hits
- `go build ./... && go test ./internal/launcher/ -run 'Default|Example|ConfigInit'`
**Commit:** `docs(splash): describe --model-dir profiles`

## 4. Live test for a --model-dir Splash profile — ✅ DONE (2026-12-05)

NOTES (2026-12-05): resolveSplashProfile gained an extraArgs parameter (its 3 existing callers pass nil), and waitForSplashHealthy now delegates to a new waitForSplashHealthyWithin(t, b, addr, timeout) so TestSplashModelDir uses its own splashModelDirHealthyTimeout (10 min); the live run turned healthy in 58s, so the longer bound is headroom for a cold external disk.
NOTES (2026-12-05): host runs passed: `INTEGRATION_SPLASH_MODEL_DIR=".../Qwen4-35B-A3B/UD-IQ4_XS" go test -tags integration -run TestSplashModelDir -timeout 20m` PASS (59s, all 5 subtests); `ll load Qwen4-35B-A3B-Splash` loaded on 0.0.0.0:1111, /v1/models listed `local/Qwen4-35B-A3B-UD-IQ4_XS`, `ll stop splash` stopped it.
NOTES (2026-12-05): no CHANGELOG entry: the item adds only an integration test and its docs, with no user-visible behaviour change.

Depends on item 2.

**What:**
**Goal:** `integration_splash_test.go` has `TestSplashModelDir`, which skips unless `splash` is on PATH and `INTEGRATION_SPLASH_MODEL_DIR` names an existing local Model; it resolves a Splash Profile (model `local/integration-model-dir`, extra_args `--model-dir <that path>`) through `Config.ResolveProfile` with all hub env vars pinned to an empty temp hub, starts it through the managed start path, waits until healthy, asserts `/v1/models` lists the Profile's model name, and stops it through `Stop(addr)`. README's integration paragraph names the new variable. The real Profile `Qwen4-35B-A3B-Splash` loads and serves on :1111.
**Approach (assumed at the header base):** Follow `TestSplashLifecycle`'s structure and helpers; no new helper file. A model on an external SSD may load slower than `splashHealthyTimeout`: give this test its own named bound if needed.
**Regression guard.** The forked Splash inherits the test's environment (server.go `cmd.Env = append(os.Environ(), env...)`), and Splash's `--model-dir` preparation looks up the family's DFlash2 draft in the HF cache (`~/Repos/splash` install/local.py `_draft`), so pinning the hub vars for the whole test makes every correct host run fail. Pin them only around `ResolveProfile` (e.g. `t.Setenv` inside a `t.Run("resolve", …)` subtest, restored on return) so `StartServer` forks Splash with the real HF cache. TDD §12.5 lists every integration test and variable: add a `TestSplashModelDir` row to its test table and an `INTEGRATION_SPLASH_MODEL_DIR` row to its variable table.
**Files:** internal/launcher/integration_splash_test.go, README.md, llama-launcher.TDD.md
**Read first:** internal/launcher/integration_splash_test.go — TestSplashLifecycle, resolveSplashProfile (no extra_args parameter; widen it for its 3 callers or build the Config inline), waitForSplashHealthy, splashHealthyTimeout;
internal/launcher/server.go — startManagedServer (child env = os.Environ()); llama-launcher.TDD.md — §12.5 integration test table, env var table; ~/Repos/splash install/local.py — _draft
**Tests:** `TestSplashModelDir` as above, with the empty-temp-hub pinning confined to the resolve step; the start, health, `/v1/models` and stop steps run with the real HF cache.
**Acceptance:**
- `go vet -tags integration ./internal/launcher/`
- Host only, with the volume mounted (it starts real Splash): `INTEGRATION_SPLASH_MODEL_DIR="/Volumes/Bit Plantage/LL-Models/Qwen/Qwen4-35B-A3B/UD-IQ4_XS" go test -tags integration -run TestSplashModelDir -timeout 20m ./internal/launcher/`
- Host only: `go build -o "$TMPDIR/ll" . && "$TMPDIR/ll" load Qwen4-35B-A3B-Splash && curl -s http://127.0.0.1:1111/v1/models && "$TMPDIR/ll" stop splash`
**Commit:** `test(splash): live test for a --model-dir profile`
