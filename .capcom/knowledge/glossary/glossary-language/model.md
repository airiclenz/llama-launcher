---
title: "Model: the weights an LLM Server loads to serve requests, never run on their own"
---

The weights an LLM Server loads to serve requests. A file path on disk for llamacpp; an opaque identifier (`llama3.1:8b`, `lmstudio-community/...`) for Ollama and LM Studio; a Hugging Face `owner/repo` id that Splash has installed into the Hugging Face cache, for Splash (the launcher refuses one that is not installed — see ADR-0014), unless the Profile's extra_args carry `--model-dir <path>`, naming a local GGUF file or GGUF/MLX directory (an absolute or `~` path that must exist): the Model's name is then the one the API reports, `owner/repo` optionally followed by `:VARIANT`, and the launcher runs no install check; a Hugging Face `owner/repo` id or an absolute local path for vLLM, which downloads a missing Model itself on first start. Models are *loaded into* an LLM Server, never run on their own.
_Avoid_: Weights file, GGUF (too narrow), checkpoint.
