---
title: Splash profiles cannot serve a local model (--model-dir)
status: done
type: feature
priority: 2
plan: 2026-12-05 - 00 - splash-model-dir-plan
created: 2026-12-05T09:39:04Z
closed: 2026-12-05T11:18:22Z
reason: "Resolved by plan 2026-12-05 - 00 - splash-model-dir-plan (archived in 3b8ef4b): --model-dir Splash profiles resolve without the install check, tests and live load on :1111 pass, docs and CHANGELOG updated"
---

A Splash profile can only name a model installed in the Hugging Face cache. Splash itself serves local files with `splash serve --model <owner/repo> --model-dir <GGUF file or GGUF/MLX directory>` (the name is only what the API reports; preparation never contacts the Hub). The launcher refuses such a profile twice before starting it:

- `ResolveModel` (internal/launcher/backend_splash.go:207, called from config.go:1032) requires a `refs/splash` snapshot in the HF cache: "splash model local/Qwen4-35B-A3B-UD-IQ4_XS is not installed in ~/.cache/huggingface/hub: install it once by running `splash serve --model ...`". That advice is wrong for a local model.
- `validateHFRepoID` (backend_splash.go:313) rejects `owner/repo:VARIANT`, so the name cannot carry the quant (`unsloth/Qwen4-35B-A3B-GGUF:UD-IQ4_XS` was refused).

Seen 2026-12-05 with the profile `Qwen4-35B-A3B-Splash` in ~/.config/llama-launcher/config.yaml (extra_args `--model-dir /Volumes/Bit Plantage/LL-Models/Qwen/Qwen4-35B-A3B/UD-IQ4_XS`), llama-launcher 1.10.0. The same command run by hand serves fine: Splash 1.7.6 on Qwen4-35B-A3B measured 1.5x llama.cpp prefill and 1.4x decode on that M2 Pro.

## Why

Models already on disk (shared with a llama.cpp profile, or on an external SSD) are the common case for this Mac; without this the user has to start Splash by hand, outside status, auto_stop_server and the TUI.

## Acceptance

- A Splash profile whose extra_args hold --model-dir <path> loads with llama-launcher load: no HF-cache check, the path must exist (missing path refused with a clear error, and listed as a config warning like a missing .gguf)
- Such a profile accepts the model names Splash accepts for --model, including owner/repo:VARIANT; profiles without --model-dir keep today's validation and install check
- Tests for both, and the profile Qwen4-35B-A3B-Splash loads and serves on :1111
- CHANGELOG and the Splash section of the docs/config comments describe --model-dir profiles
