package launcher

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"time"
)

type Ollama struct {
	apiKeyHolder
	// lastPID and lastLogFile record the server TryStart last spawned. The
	// embedded apiKeyHolder's mutex guards them too: TryStart writes them
	// while other goroutines may read them through the PIDTracker accessors.
	lastPID     int
	lastLogFile string
}

func init() {
	RegisterLLMServer(&Ollama{})
}

func (b *Ollama) Name() string        { return "ollama" }
func (b *Ollama) DisplayName() string { return "Ollama" }
func (b *Ollama) DefaultAddr() string { return "localhost:11434" }

func (b *Ollama) HealthCheck(addr string) error {
	resp, err := authedGet(healthCheckTimeout, "http://"+addr+"/", b.apiKey())
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(boundedBody(resp.Body))
	if err := authFailedErr(resp.StatusCode); err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unhealthy: status %d", resp.StatusCode)
	}
	if !bytes.Contains(body, []byte("Ollama")) {
		return fmt.Errorf("unexpected response from %s", addr)
	}
	return nil
}

func (b *Ollama) ResolveModel(_ *Config, modelRef string, _ []string) (string, error) {
	if modelRef == "" {
		return "", nil
	}
	return modelRef, nil
}

// ParamSpecs lists only the context size: LoadModel sends it as
// options.num_ctx, and no other profile parameter reaches the Ollama server.
func (b *Ollama) ParamSpecs() []ProfileParamSpec {
	return []ProfileParamSpec{specContextSize}
}

// ignoresDefaultContextSize marks Ollama as a defaultContextSizeIgnorer: only a
// context_size the Ollama Profile sets itself is sent, never
// defaults.context_size, which is tuned for the managed servers.
func (b *Ollama) ignoresDefaultContextSize() {}

// LoadModel loads the Profile's Model through /api/generate, keeping it
// resident for 24h. A set context size travels as options.num_ctx; without
// one the payload carries no options key and Ollama applies its own default.
// Ollama reloads a model whose request options differ, so the size holds only
// while clients send the same num_ctx (or the server runs with
// OLLAMA_CONTEXT_LENGTH).
func (b *Ollama) LoadModel(addr string, profile *ResolvedProfile) error {
	payload := map[string]interface{}{
		"model":      profile.ModelPath,
		"keep_alive": "24h",
	}
	if profile.ContextSize != nil {
		payload["options"] = map[string]interface{}{"num_ctx": *profile.ContextSize}
	}
	body, _ := json.Marshal(payload)
	resp, err := authedPostJSON(modelLoadTimeout, "http://"+addr+"/api/generate", b.apiKey(), body)
	if err != nil {
		return fmt.Errorf("loading model via Ollama API: %w", err)
	}
	return expectOK(resp, ollamaStatusErr("load"))
}

// ollamaStatusErr returns the non-200 status mapper for Ollama's /api/generate
// load/unload calls; only the status is surfaced, not the response body.
func ollamaStatusErr(verb string) func(statusCode int, body []byte) error {
	return func(statusCode int, _ []byte) error {
		return fmt.Errorf("Ollama %s returned status %d", verb, statusCode)
	}
}

func (b *Ollama) UnloadModel(addr string, modelID string) error {
	payload := map[string]interface{}{
		"model":      modelID,
		"keep_alive": 0,
	}
	body, _ := json.Marshal(payload)
	resp, err := authedPostJSON(30*time.Second, "http://"+addr+"/api/generate", b.apiKey(), body)
	if err != nil {
		return fmt.Errorf("unloading model via Ollama API: %w", err)
	}
	return expectOK(resp, ollamaStatusErr("unload"))
}

func (b *Ollama) TryStart(cfg *Config, addr string) error {
	// Same refusal as the managed fork path: without a process group to stop
	// it by, a spawned `ollama serve` could never be stopped again (ADR-0012).
	if err := requireProcessControl(); err != nil {
		return err
	}

	binary, err := exec.LookPath("ollama")
	if err != nil {
		return fmt.Errorf("ollama binary not found in PATH")
	}

	// `ollama serve` runs for no Profile. An unparsable addr leaves port 0,
	// which writes the legacy, port-less name rather than refusing the start.
	_, port, _ := splitHostPort(addr)
	logFile, err := createLogPath(cfg, b.Name(), port, "")
	if err != nil {
		return fmt.Errorf("creating log path: %w", err)
	}
	logPath := logFile.Name()

	cmd := exec.Command(binary, "serve")
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = detachedSysProcAttr()
	cmd.Env = append(os.Environ(), "OLLAMA_HOST="+addr, "OLLAMA_KEEP_ALIVE=24h")

	if err := cmd.Start(); err != nil {
		logFile.Close()
		return fmt.Errorf("starting ollama serve: %w", err)
	}
	logFile.Close()

	// Reap the detached child when it exits so it cannot linger as a zombie
	// in a long-lived launcher process (the interactive menu): a zombie still
	// satisfies kill(pid, 0), which would stall a later stop's SIGTERM →
	// SIGKILL escalation against an already-dead process.
	go func() { _ = cmd.Wait() }()

	b.mu.Lock()
	b.lastPID = cmd.Process.Pid
	b.lastLogFile = logPath
	b.mu.Unlock()
	return nil
}

// TryStop is intentionally a no-op for Ollama. The launcher stops the specific
// instance by signalling whatever process is listening at addr — the
// address-scoped lsof/PID path in stopServerAt, which already handles the
// listener. It deliberately does not shell out to `ollama stop <model>` (that
// only unloads a model from a still-running `ollama serve`, so it would not
// make the listener go away, and the subcommand is absent on older ollama
// versions — verified against Ollama 0.32.1), and it never sweeps every
// `ollama serve` on the host by PID — that would kill unrelated instances
// regardless of addr.
func (b *Ollama) TryStop(_ string) error { return nil }

// LastStartedPID returns the PID of the server TryStart last spawned.
func (b *Ollama) LastStartedPID() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.lastPID
}

// LastStartedLogFile returns the log path of the server TryStart last spawned.
func (b *Ollama) LastStartedLogFile() string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.lastLogFile
}

func (b *Ollama) ListRunningModels(addr string) ([]RunningModelInfo, error) {
	resp, err := authedGet(5*time.Second, "http://"+addr+"/api/ps", b.apiKey())
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if err := authFailedErr(resp.StatusCode); err != nil {
		return nil, err
	}

	var result struct {
		Models []struct {
			Name string `json:"name"`
			Size int64  `json:"size"`
		} `json:"models"`
	}
	if err := json.NewDecoder(boundedBody(resp.Body)).Decode(&result); err != nil {
		return nil, fmt.Errorf("parsing /api/ps response: %w", err)
	}

	models := make([]RunningModelInfo, len(result.Models))
	for i, m := range result.Models {
		models[i] = RunningModelInfo{Name: m.Name, Size: m.Size}
	}
	return models, nil
}
