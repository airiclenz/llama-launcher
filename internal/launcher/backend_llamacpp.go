package launcher

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
)

// LlamaCpp implements LLMServer for llama.cpp's llama-server.
type LlamaCpp struct {
	apiKeyHolder
}

func init() {
	RegisterLLMServer(&LlamaCpp{})
}

func (b *LlamaCpp) Name() string        { return "llamacpp" }
func (b *LlamaCpp) DisplayName() string { return "LLaMA.cpp" }
func (b *LlamaCpp) DefaultAddr() string { return "127.0.0.1:8080" }

func (b *LlamaCpp) HealthCheck(addr string) error {
	resp, err := authedGet(healthCheckTimeout, "http://"+addr+"/health", b.apiKey())
	if err != nil {
		return err
	}
	body, _ := io.ReadAll(boundedBody(resp.Body))
	resp.Body.Close()
	if err := authFailedErr(resp.StatusCode); err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unhealthy: status %d", resp.StatusCode)
	}
	// Splash answers /health with the same {"status":"ok"} body, even while
	// its model loads, so its Server header rejects it before the body does.
	if isSplashResponse(resp) {
		return fmt.Errorf("not llamacpp: /health response carries Server: Splash header")
	}
	// llama-server returns {"status":"ok"}. LM Studio returns 200 for all
	// paths but with {"error":"..."} — the missing "status" field rejects it.
	var health struct {
		Status string `json:"status"`
	}
	if json.Unmarshal(body, &health) != nil || health.Status == "" {
		return fmt.Errorf("not llamacpp: /health response missing status field")
	}
	return nil
}

// StartingUp reports whether the server at addr is reachable but still
// starting up: llama-server answers /health with 503 Service Unavailable
// while it loads its model, before turning healthy. A connection error
// means nothing is running there, and any other status belongs to a
// healthy or foreign server — both return false. A 503 carrying Splash's
// Server header is a loading Splash server, not llama-server, and is false
// too.
func (b *LlamaCpp) StartingUp(addr string) bool {
	resp, err := authedGet(healthCheckTimeout, "http://"+addr+"/health", b.apiKey())
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusServiceUnavailable && !isSplashResponse(resp)
}

// ParamSpecs lists, in display order, the parameters BuildServerArgs turns
// into llama-server launch flags — including the sampling parameters, which
// become the server-side defaults for API requests (per-request parameters
// still override them).
func (b *LlamaCpp) ParamSpecs() []ProfileParamSpec {
	return []ProfileParamSpec{
		specContextSize,
		specGPULayers,
		specThreads,
		specThreadsBatch,
		specBatchSize,
		specFlashAttn,
		specContBatching,
		specParallel,
		specMlock,
		specNoMmap,
		specEmbedding,
		specJinja,
		specTemperature,
		specRepeatPenalty,
		specTopK,
		specTopP,
		specMinP,
	}
}

func (b *LlamaCpp) LoadModel(_ string, _ *ResolvedProfile) error { return nil }
func (b *LlamaCpp) UnloadModel(_ string, _ string) error         { return nil }
func (b *LlamaCpp) TryStart(_ *Config, _ string) error           { return nil }
func (b *LlamaCpp) TryStop(_ string) error                       { return nil }

// ListRunningModels reports the model llama-server is currently serving by
// reading /v1/models. The OpenAI-style endpoint returns one entry whose `id`
// is the model path or alias the server was launched with; current llama.cpp
// builds report the absolute --model path verbatim, in the id and in every
// entry of `aliases`, so the value is a filesystem path whenever the launcher
// started the server. Display sites shorten it (see modelDisplayName); the id
// stored on RunningInstance stays raw.
func (b *LlamaCpp) ListRunningModels(addr string) ([]RunningModelInfo, error) {
	return openAIModelList(addr, b.apiKey())
}

// QueryLiveParams reads /props on a running llama-server and translates the
// fields the launcher can meaningfully diff into a ProfileParams:
// context_size (from default_generation_settings.n_ctx, which llama-server
// reports *per slot*, so it is scaled by total_slots back to the profile's
// total -c value) and parallel (from total_slots). All other fields remain
// nil so liveParamDrift skips them. Sampling parameters are deliberately not
// read, even though BuildServerArgs passes them as launch flags: they only
// set the server's request defaults (any API request overrides them per
// call), and /props reports floats that need not round-trip the configured
// values exactly, so diffing them would raise spurious drift notices.
// /props is available on recent llama.cpp builds; older builds return
// 404 and this function returns (nil, nil), which liveParamDrift treats as
// "no drift".
func (b *LlamaCpp) QueryLiveParams(addr string) (*ProfileParams, error) {
	resp, err := authedGet(healthCheckTimeout, "http://"+addr+"/props", b.apiKey())
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if err := authFailedErr(resp.StatusCode); err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("/props returned status %d", resp.StatusCode)
	}
	var raw struct {
		DefaultGenerationSettings struct {
			NCtx *int `json:"n_ctx"`
		} `json:"default_generation_settings"`
		TotalSlots *int `json:"total_slots"`
	}
	if err := json.NewDecoder(boundedBody(resp.Body)).Decode(&raw); err != nil {
		return nil, fmt.Errorf("parsing /props response: %w", err)
	}
	contextSize := raw.DefaultGenerationSettings.NCtx
	if contextSize != nil && raw.TotalSlots != nil && *raw.TotalSlots > 1 {
		total := *contextSize * *raw.TotalSlots
		contextSize = &total
	}
	return &ProfileParams{
		ContextSize: contextSize,
		Parallel:    raw.TotalSlots,
	}, nil
}

// BuildServerEnv hands the configured api_key to llama-server through the
// environment rather than argv, so the credential never shows up in ps output.
// llama-server applies LLAMA_API_KEY first and then appends every --api-key
// flag to the same key list (llama.cpp common/arg.cpp; observed on b10851 by
// TestLlamaServerAPIKey), so a user's extra_args --api-key override adds a
// second valid key rather than replacing the configured one.
func (b *LlamaCpp) BuildServerEnv(cfg *Config, _ *ResolvedProfile) []string {
	key := cfg.APIKeyFor(b.Name())
	if key == "" {
		return nil
	}
	return []string{"LLAMA_API_KEY=" + key}
}

func (b *LlamaCpp) ServerBinary(_ *Config) string {
	return "llama-server"
}

func (b *LlamaCpp) ResolveModel(cfg *Config, modelRef string, _ []string) (string, error) {
	if modelRef == "" {
		return "", nil
	}

	var path string
	if filepath.IsAbs(modelRef) {
		path = modelRef
	} else if cfg.ModelsDir != "" {
		path = filepath.Join(cfg.ModelsDir, modelRef)
	} else {
		path = modelRef
	}

	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("model not found: %s", path)
	}
	if info.IsDir() {
		return "", fmt.Errorf("model path is a directory: %s", path)
	}

	return path, nil
}

func (b *LlamaCpp) BuildServerArgs(_ *Config, profile *ResolvedProfile) []string {
	var args []string
	params := &profile.ProfileParams

	if profile.ModelPath != "" {
		args = append(args, "--model", profile.ModelPath)
	}

	if params.Host != nil {
		args = append(args, "--host", *params.Host)
	}
	if params.Port != nil {
		args = append(args, "--port", strconv.Itoa(*params.Port))
	}
	if params.GPULayers != nil {
		args = append(args, "-ngl", strconv.Itoa(*params.GPULayers))
	}
	if params.Threads != nil {
		args = append(args, "-t", strconv.Itoa(*params.Threads))
	}
	if params.ThreadsBatch != nil {
		args = append(args, "-tb", strconv.Itoa(*params.ThreadsBatch))
	}
	if params.BatchSize != nil {
		args = append(args, "-b", strconv.Itoa(*params.BatchSize))
	}
	if params.ContextSize != nil {
		args = append(args, "-c", strconv.Itoa(*params.ContextSize))
	}
	if params.FlashAttn != nil {
		if *params.FlashAttn {
			args = append(args, "-fa", "on")
		} else {
			args = append(args, "-fa", "off")
		}
	}
	if params.ContBatching != nil && *params.ContBatching {
		args = append(args, "-cb")
	}
	if params.Parallel != nil {
		args = append(args, "-np", strconv.Itoa(*params.Parallel))
	}
	if params.Mlock != nil && *params.Mlock {
		args = append(args, "--mlock")
	}
	if params.NoMmap != nil && *params.NoMmap {
		args = append(args, "--no-mmap")
	}
	if params.Embedding != nil && *params.Embedding {
		args = append(args, "--embedding")
	}
	if params.Jinja != nil && *params.Jinja {
		args = append(args, "--jinja")
	}

	// Sampling flags set llama-server's request defaults; API requests can
	// still override them per call. Placed before extra_args so a
	// user-supplied override wins (llama-server uses the last occurrence).
	if params.Temperature != nil {
		args = append(args, "--temp", formatFloatParam(*params.Temperature))
	}
	if params.RepeatPenalty != nil {
		args = append(args, "--repeat-penalty", formatFloatParam(*params.RepeatPenalty))
	}
	if params.TopK != nil {
		args = append(args, "--top-k", strconv.Itoa(*params.TopK))
	}
	if params.TopP != nil {
		args = append(args, "--top-p", formatFloatParam(*params.TopP))
	}
	if params.MinP != nil {
		args = append(args, "--min-p", formatFloatParam(*params.MinP))
	}

	args = append(args, profile.ExtraArgs...)

	return args
}
