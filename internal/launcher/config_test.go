package launcher

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestExpandTilde(t *testing.T) {
	t.Parallel()

	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("os.UserHomeDir: %v", err)
	}

	tests := []struct {
		name string
		path string
		want string
	}{
		{name: "tilde prefix", path: "~/Models", want: filepath.Join(home, "Models")},
		{name: "absolute path", path: "/usr/local/bin", want: "/usr/local/bin"},
		{name: "relative path", path: "relative/path", want: "relative/path"},
		{name: "empty string", path: "", want: ""},
		{name: "tilde only", path: "~", want: home},
		{name: "tilde username unchanged", path: "~bob/data", want: "~bob/data"},
		{name: "tilde in middle unchanged", path: "/path/~/file", want: "/path/~/file"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := ExpandTilde(tt.path)
			if got != tt.want {
				t.Errorf("ExpandTilde(%q) = %q, want %q", tt.path, got, tt.want)
			}
		})
	}
}

func TestMergeParams(t *testing.T) {
	t.Parallel()

	intPtr := func(v int) *int { return &v }
	strPtr := func(v string) *string { return &v }
	boolPtr := func(v bool) *bool { return &v }
	floatPtr := func(v float64) *float64 { return &v }

	defaults := ProfileParams{
		GPULayers:   intPtr(99),
		Threads:     intPtr(8),
		ContextSize: intPtr(4096),
		Host:        strPtr("127.0.0.1"),
		Port:        intPtr(8080),
		FlashAttn:   boolPtr(true),
		Temperature: floatPtr(0.7),
	}

	t.Run("profile overrides specific fields", func(t *testing.T) {
		t.Parallel()
		profile := ProfileParams{
			ContextSize: intPtr(8192),
			Temperature: floatPtr(0.3),
		}

		merged := mergeParams(defaults, profile)

		if *merged.ContextSize != 8192 {
			t.Errorf("ContextSize = %d, want 8192", *merged.ContextSize)
		}
		if *merged.Temperature != 0.3 {
			t.Errorf("Temperature = %f, want 0.3", *merged.Temperature)
		}
		if *merged.GPULayers != 99 {
			t.Errorf("GPULayers = %d, want 99 (from defaults)", *merged.GPULayers)
		}
		if *merged.Threads != 8 {
			t.Errorf("Threads = %d, want 8 (from defaults)", *merged.Threads)
		}
	})

	t.Run("empty profile inherits all defaults", func(t *testing.T) {
		t.Parallel()
		merged := mergeParams(defaults, ProfileParams{})

		if *merged.GPULayers != 99 {
			t.Errorf("GPULayers = %d, want 99", *merged.GPULayers)
		}
		if *merged.Host != "127.0.0.1" {
			t.Errorf("Host = %q, want 127.0.0.1", *merged.Host)
		}
	})

	t.Run("nil defaults with profile values", func(t *testing.T) {
		t.Parallel()
		profile := ProfileParams{
			GPULayers: intPtr(50),
		}

		merged := mergeParams(ProfileParams{}, profile)

		if *merged.GPULayers != 50 {
			t.Errorf("GPULayers = %d, want 50", *merged.GPULayers)
		}
		if merged.Threads != nil {
			t.Errorf("Threads = %v, want nil", merged.Threads)
		}
	})
}

// TestMergeParams_OllamaContextSizeFromProfileOnly pins the
// defaultContextSizeIgnorer rule: an Ollama Profile's context size counts only
// when the Profile sets it, while every other LLM Server still inherits
// defaults.context_size.
func TestMergeParams_OllamaContextSizeFromProfileOnly(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		defaults ProfileParams
		profile  ProfileParams
		want     *int
	}{
		{
			name:     "ollama profile ignores defaults context size",
			defaults: ProfileParams{ContextSize: ptrInt(4096)},
			profile:  ProfileParams{Server: strPtrLocal("ollama")},
			want:     nil,
		},
		{
			name:     "ollama via defaults server ignores defaults context size",
			defaults: ProfileParams{Server: strPtrLocal("ollama"), ContextSize: ptrInt(4096)},
			profile:  ProfileParams{},
			want:     nil,
		},
		{
			name:     "ollama profile keeps its own context size",
			defaults: ProfileParams{ContextSize: ptrInt(4096)},
			profile:  ProfileParams{Server: strPtrLocal("ollama"), ContextSize: ptrInt(8192)},
			want:     ptrInt(8192),
		},
		{
			name:     "llamacpp profile still inherits defaults context size",
			defaults: ProfileParams{ContextSize: ptrInt(4096)},
			profile:  ProfileParams{Server: strPtrLocal("llamacpp")},
			want:     ptrInt(4096),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			merged := mergeParams(tt.defaults, tt.profile)

			switch {
			case tt.want == nil && merged.ContextSize != nil:
				t.Errorf("ContextSize = %d, want nil", *merged.ContextSize)
			case tt.want != nil && (merged.ContextSize == nil || *merged.ContextSize != *tt.want):
				t.Errorf("ContextSize = %v, want %d", merged.ContextSize, *tt.want)
			}
		})
	}
}

// TestResolveProfile_OllamaIgnoresDefaultContextSize asserts the public
// resolved form follows the merge rule: a defaults-only context size leaves
// an Ollama Profile's ContextSize nil.
func TestResolveProfile_OllamaIgnoresDefaultContextSize(t *testing.T) {
	t.Parallel()

	cfg := &Config{
		Servers:  map[string]ServerConfig{"ollama": {Enabled: true}},
		Defaults: ProfileParams{Server: strPtrLocal("ollama"), ContextSize: ptrInt(4096)},
		Profiles: map[string]Profile{"olla": {Model: "llama3"}},
	}

	rp, err := cfg.ResolveProfile("olla")

	if err != nil {
		t.Fatalf("ResolveProfile: %v", err)
	}
	if rp.ContextSize != nil {
		t.Errorf("ContextSize = %d, want nil", *rp.ContextSize)
	}
}

// extraArgsRecordingServer is a stub LLM Server that records the extraArgs
// ResolveModel receives.
type extraArgsRecordingServer struct {
	*specStubServer
	gotExtraArgs []string
}

func (s *extraArgsRecordingServer) ResolveModel(_ *Config, ref string, extraArgs []string) (string, error) {
	s.gotExtraArgs = extraArgs
	return ref, nil
}

// TestResolveProfile_PassesExtraArgsToResolveModel asserts ResolveProfile
// hands the LLM Server's ResolveModel exactly the Profile's extra_args. Not
// parallel: it mutates the global llmServers registry.
func TestResolveProfile_PassesExtraArgsToResolveModel(t *testing.T) {
	stub := &extraArgsRecordingServer{specStubServer: &specStubServer{name: "extraargsstub"}}
	RegisterLLMServer(stub)
	t.Cleanup(func() { delete(llmServers, stub.Name()) })
	extraArgs := []string{"--model-dir", "/models/a b", "--flag=value"}
	cfg := &Config{
		Servers:  map[string]ServerConfig{stub.Name(): {Enabled: true}},
		Defaults: ProfileParams{Server: strPtrLocal(stub.Name())},
		Profiles: map[string]Profile{"stubbed": {Model: "owner/repo", ExtraArgs: extraArgs}},
	}

	_, err := cfg.ResolveProfile("stubbed")

	if err != nil {
		t.Fatalf("ResolveProfile: %v", err)
	}
	if !slices.Equal(stub.gotExtraArgs, extraArgs) {
		t.Errorf("ResolveModel got extraArgs %q, want %q", stub.gotExtraArgs, extraArgs)
	}
}

// splashModelDirConfig returns a Config with one Splash Profile, "splashy",
// whose extra_args name modelDir with --model-dir.
func splashModelDirConfig(modelRef, modelDir string) *Config {
	return &Config{
		Servers:  map[string]ServerConfig{"splash": {Enabled: true}},
		Defaults: ProfileParams{Server: strPtrLocal("splash")},
		Profiles: map[string]Profile{
			"splashy": {Model: modelRef, ExtraArgs: []string{"--model-dir", modelDir}},
		},
	}
}

// TestResolveProfile_SplashModelDir asserts a Splash Profile with an existing
// --model-dir resolves to its model name, with the hub variables pinned to an
// empty temp hub so an install check would refuse. Not parallel: it sets env.
func TestResolveProfile_SplashModelDir(t *testing.T) {
	setSplashHubEnv(t, t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir())
	const ref = "local/Qwen4-35B-A3B:UD-IQ4_XS"
	cfg := splashModelDirConfig(ref, t.TempDir())

	rp, err := cfg.ResolveProfile("splashy")

	if err != nil {
		t.Fatalf("ResolveProfile: %v", err)
	}
	if rp.ModelPath != ref {
		t.Errorf("ModelPath = %q, want %q", rp.ModelPath, ref)
	}
}

// TestValidateAll_SplashModelDirMissing asserts `config validate` lists a
// Splash Profile whose --model-dir path is missing, through validateAll's
// ResolveProfile pass. Not parallel: it sets env.
func TestValidateAll_SplashModelDirMissing(t *testing.T) {
	setSplashHubEnv(t, t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir())
	missing := filepath.Join(t.TempDir(), "missing")
	cfg := splashModelDirConfig("local/model", missing)
	missingErr := checkSplashModelDir(missing)
	if !errors.Is(missingErr, os.ErrNotExist) {
		t.Fatalf("checkSplashModelDir(%q) = %v, want an os.ErrNotExist error", missing, missingErr)
	}
	want := `profile "splashy": ` + missingErr.Error()

	problems := cfg.validateAll()

	if !slices.Contains(problems, want) {
		t.Errorf("validateAll() = %q, want a line %q", problems, want)
	}
}

func TestApplyFallbacks(t *testing.T) {
	t.Parallel()

	t.Run("fills host and port when nil", func(t *testing.T) {
		t.Parallel()
		p := ProfileParams{}
		applyFallbacks(&p)

		if p.Host == nil || *p.Host != defaultHost {
			t.Errorf("Host = %v, want %q", p.Host, defaultHost)
		}
		if p.Port == nil || *p.Port != defaultPort {
			t.Errorf("Port = %v, want %d", p.Port, defaultPort)
		}
	})

	t.Run("preserves existing host and port", func(t *testing.T) {
		t.Parallel()
		host := "0.0.0.0"
		port := 9090
		p := ProfileParams{Host: &host, Port: &port}
		applyFallbacks(&p)

		if *p.Host != "0.0.0.0" {
			t.Errorf("Host = %q, want 0.0.0.0", *p.Host)
		}
		if *p.Port != 9090 {
			t.Errorf("Port = %d, want 9090", *p.Port)
		}
	})
}

func TestLoadConfig(t *testing.T) {
	t.Parallel()

	t.Run("missing file returns ErrConfigNotFound", func(t *testing.T) {
		t.Parallel()
		_, err := LoadConfig("/nonexistent/path/config.yaml")
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if !isConfigNotFoundError(err) {
			t.Errorf("expected ErrConfigNotFound, got: %v", err)
		}
	})

	t.Run("valid config loads successfully", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")

		yaml := `
servers:
  llamacpp: true
models_dir: /tmp/models
profiles:
  test-profile:
    description: "Test"
    model: test.gguf
`
		if err := os.WriteFile(cfgPath, []byte(yaml), 0o644); err != nil {
			t.Fatalf("writing config: %v", err)
		}

		cfg, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatalf("LoadConfig: %v", err)
		}

		if len(cfg.Profiles) != 1 {
			t.Errorf("Profiles count = %d, want 1", len(cfg.Profiles))
		}
		if cfg.Defaults.Server == nil || *cfg.Defaults.Server != "llamacpp" {
			t.Errorf("Defaults.Server = %v, want llamacpp", cfg.Defaults.Server)
		}
	})

	t.Run("config with no profiles fails validation", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")

		yaml := `
servers:
  llamacpp: true
profiles: {}
`
		if err := os.WriteFile(cfgPath, []byte(yaml), 0o644); err != nil {
			t.Fatalf("writing config: %v", err)
		}

		_, err := LoadConfig(cfgPath)
		if err == nil {
			t.Fatal("expected validation error, got nil")
		}
	})
}

func TestProfileNames(t *testing.T) {
	t.Parallel()

	server := "llamacpp"
	cfg := &Config{
		Servers:  map[string]ServerConfig{"llamacpp": {Enabled: true}},
		Defaults: ProfileParams{Server: &server},
		Profiles: map[string]Profile{
			"charlie": {Description: "C"},
			"alpha":   {Description: "A"},
			"bravo":   {Description: "B"},
		},
	}

	names := cfg.ProfileNames()
	want := []string{"alpha", "bravo", "charlie"}

	if len(names) != len(want) {
		t.Fatalf("len = %d, want %d", len(names), len(want))
	}
	for i, name := range names {
		if name != want[i] {
			t.Errorf("names[%d] = %q, want %q", i, name, want[i])
		}
	}
}

func TestProfileNames_FavouritesFirst(t *testing.T) {
	t.Parallel()

	defaultServer := "llamacpp"
	otherServer := "ollama"
	cfg := &Config{
		Servers:  map[string]ServerConfig{"llamacpp": {Enabled: true}, "ollama": {Enabled: true}},
		Defaults: ProfileParams{Server: &defaultServer},
		Profiles: map[string]Profile{
			"zeta-default":  {Description: "Z default"},
			"alpha-default": {Description: "A default"},
			"bravo-fav":     {Description: "B fav", IsFavourite: true},
			"alpha-other":   {Description: "A ollama", ProfileParams: ProfileParams{Server: &otherServer}},
			"zeta-other-fav": {
				Description:   "Z ollama fav",
				IsFavourite:   true,
				ProfileParams: ProfileParams{Server: &otherServer},
			},
		},
	}

	names := cfg.ProfileNames()
	want := []string{
		// favourites first, then alphabetical-by-server, then by name within group
		"bravo-fav",
		"zeta-other-fav",
		// non-favourites, alphabetical-by-server (llamacpp < ollama), then by name
		"alpha-default",
		"zeta-default",
		"alpha-other",
	}

	if len(names) != len(want) {
		t.Fatalf("len = %d, want %d: got %v", len(names), len(want), names)
	}
	for i, name := range names {
		if name != want[i] {
			t.Errorf("names[%d] = %q, want %q (got order: %v)", i, name, want[i], names)
		}
	}
}

func TestProfileNames_ConfigOrder(t *testing.T) {
	t.Parallel()

	server := "llamacpp"
	sortFalse := false
	cfg := &Config{
		Servers:            map[string]ServerConfig{"llamacpp": {Enabled: true}},
		Defaults:           ProfileParams{Server: &server},
		SortAlphabetically: &sortFalse,
		Profiles: map[string]Profile{
			"charlie": {Description: "C"},
			"alpha":   {Description: "A", IsFavourite: true},
			"bravo":   {Description: "B"},
		},
		profileOrder: []string{"charlie", "alpha", "bravo"},
	}

	names := cfg.ProfileNames()
	want := []string{"charlie", "alpha", "bravo"}

	if len(names) != len(want) {
		t.Fatalf("len = %d, want %d: got %v", len(names), len(want), names)
	}
	for i, name := range names {
		if name != want[i] {
			t.Errorf("names[%d] = %q, want %q (got %v)", i, name, want[i], names)
		}
	}
}

func TestProfileNames_ConfigOrder_FiltersDisabledServers(t *testing.T) {
	t.Parallel()

	defaultServer := "llamacpp"
	otherServer := "ollama"
	sortFalse := false
	cfg := &Config{
		Servers:            map[string]ServerConfig{"llamacpp": {Enabled: true}, "ollama": {Enabled: false}},
		Defaults:           ProfileParams{Server: &defaultServer},
		SortAlphabetically: &sortFalse,
		Profiles: map[string]Profile{
			"first":  {Description: "first"},
			"second": {Description: "second", ProfileParams: ProfileParams{Server: &otherServer}},
			"third":  {Description: "third"},
		},
		profileOrder: []string{"first", "second", "third"},
	}

	names := cfg.ProfileNames()
	want := []string{"first", "third"}

	if len(names) != len(want) {
		t.Fatalf("len = %d, want %d: got %v", len(names), len(want), names)
	}
	for i, name := range names {
		if name != want[i] {
			t.Errorf("names[%d] = %q, want %q", i, name, want[i])
		}
	}
}

func TestProfileNames_DefaultsToAlphabetic(t *testing.T) {
	t.Parallel()

	server := "llamacpp"
	cfg := &Config{
		Servers:  map[string]ServerConfig{"llamacpp": {Enabled: true}},
		Defaults: ProfileParams{Server: &server},
		Profiles: map[string]Profile{
			"charlie": {Description: "C"},
			"alpha":   {Description: "A"},
			"bravo":   {Description: "B"},
		},
		profileOrder: []string{"charlie", "alpha", "bravo"},
	}

	names := cfg.ProfileNames()
	want := []string{"alpha", "bravo", "charlie"}

	if len(names) != len(want) {
		t.Fatalf("len = %d, want %d: got %v", len(names), len(want), names)
	}
	for i, name := range names {
		if name != want[i] {
			t.Errorf("names[%d] = %q, want %q", i, name, want[i])
		}
	}
}

func TestParseConfig_CapturesProfileOrder(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")

	yaml := `
servers:
  llamacpp: true
profiles:
  zeta:
    description: "Z"
    model: z.gguf
  alpha:
    description: "A"
    model: a.gguf
  mike:
    description: "M"
    model: m.gguf
`
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o644); err != nil {
		t.Fatalf("writing config: %v", err)
	}

	cfg, err := parseConfig(cfgPath)
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}

	want := []string{"zeta", "alpha", "mike"}
	if len(cfg.profileOrder) != len(want) {
		t.Fatalf("profileOrder = %v, want %v", cfg.profileOrder, want)
	}
	for i, name := range cfg.profileOrder {
		if name != want[i] {
			t.Errorf("profileOrder[%d] = %q, want %q", i, name, want[i])
		}
	}
}

func TestResolveProfile(t *testing.T) {
	t.Parallel()

	t.Run("sets ModelRef to original model string", func(t *testing.T) {
		t.Parallel()

		dir := t.TempDir()
		modelRef := "subdir/model.gguf"
		subdir := filepath.Join(dir, "subdir")
		if err := os.MkdirAll(subdir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, modelRef), []byte("fake"), 0o644); err != nil {
			t.Fatal(err)
		}

		strPtr := func(v string) *string { return &v }
		cfg := &Config{
			Servers:   map[string]ServerConfig{"llamacpp": {Enabled: true}},
			ModelsDir: dir,
			Defaults:  ProfileParams{Server: strPtr("llamacpp")},
			Profiles: map[string]Profile{
				"test": {Description: "test", Model: modelRef},
			},
		}

		rp, err := cfg.ResolveProfile("test")
		if err != nil {
			t.Fatalf("ResolveProfile: %v", err)
		}

		if rp.ModelRef != modelRef {
			t.Errorf("ModelRef = %q, want %q", rp.ModelRef, modelRef)
		}
		if rp.ModelPath != filepath.Join(dir, modelRef) {
			t.Errorf("ModelPath = %q, want %q", rp.ModelPath, filepath.Join(dir, modelRef))
		}
	})

	t.Run("unknown profile returns error", func(t *testing.T) {
		t.Parallel()

		cfg := &Config{
			Servers:  map[string]ServerConfig{"llamacpp": {Enabled: true}},
			Defaults: ProfileParams{Server: func() *string { s := "llamacpp"; return &s }()},
			Profiles: map[string]Profile{},
		}

		_, err := cfg.ResolveProfile("nonexistent")
		if err == nil {
			t.Fatal("expected error for unknown profile")
		}
	})
}

func TestGenerateExampleConfig(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "config.yaml")

	if err := GenerateExampleConfig(path); err != nil {
		t.Fatalf("GenerateExampleConfig: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading generated config: %v", err)
	}

	if len(data) == 0 {
		t.Error("generated config is empty")
	}
}

func TestGenerateExampleConfig_LoadsWithSplashDisabled(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := GenerateExampleConfig(path); err != nil {
		t.Fatalf("GenerateExampleConfig: %v", err)
	}

	cfg, err := LoadConfigNotify(path, nil)
	if err != nil {
		t.Fatalf("LoadConfigNotify on the generated example config: %v", err)
	}

	splash, ok := cfg.Servers["splash"]
	if !ok {
		t.Fatal("example config has no servers.splash entry")
	}
	if splash.Enabled {
		t.Error("servers.splash is enabled in the example config, want disabled by default")
	}
}

func TestValidate_DeprecatedDefaultBackend(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	yaml := `
default_backend: llamacpp
servers:
  llamacpp: true
profiles:
  test:
    model: test.gguf
`
	os.WriteFile(cfgPath, []byte(yaml), 0o644)

	_, err := LoadConfig(cfgPath)
	if err == nil {
		t.Fatal("expected validation error for deprecated default_backend")
	}
	if !strings.Contains(err.Error(), "default_backend") {
		t.Errorf("error = %q, want it to mention default_backend", err)
	}
}

func TestValidate_DeprecatedEndpoints(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	yaml := `
servers:
  llamacpp: true
endpoints:
  llamacpp: "localhost:8080"
profiles:
  test:
    model: test.gguf
`
	os.WriteFile(cfgPath, []byte(yaml), 0o644)

	_, err := LoadConfig(cfgPath)
	if err == nil {
		t.Fatal("expected validation error for deprecated endpoints")
	}
	if !strings.Contains(err.Error(), "endpoints") {
		t.Errorf("error = %q, want it to mention endpoints", err)
	}
	if !strings.Contains(err.Error(), "'host'/'port'") || !strings.Contains(err.Error(), "defaults") {
		t.Errorf("error = %q, want it to name the host/port-in-defaults migration path", err)
	}
	if strings.Contains(err.Error(), "merged into") {
		t.Errorf("error = %q, must not instruct moving entries into the servers section", err)
	}
}

func TestValidate_NoServersEnabled(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	yaml := `
servers:
  llamacpp: false
profiles:
  test:
    model: test.gguf
`
	os.WriteFile(cfgPath, []byte(yaml), 0o644)

	_, err := LoadConfig(cfgPath)
	if err == nil {
		t.Fatal("expected validation error for no servers enabled")
	}
	if !strings.Contains(err.Error(), "no servers enabled") {
		t.Errorf("error = %q, want it to mention 'no servers enabled'", err)
	}
}

func TestValidate_AutoAssignDefaultServer(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	yaml := `
servers:
  llamacpp: true
profiles:
  test:
    model: test.gguf
`
	os.WriteFile(cfgPath, []byte(yaml), 0o644)

	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Defaults.Server == nil || *cfg.Defaults.Server != "llamacpp" {
		t.Errorf("Defaults.Server = %v, want llamacpp", cfg.Defaults.Server)
	}
}

func TestValidate_DefaultsServerFallbackWarning(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	yaml := `
servers:
  llamacpp: true
  ollama: true
defaults:
  server: llamacpp
profiles:
  no-server:
    model: test.gguf
  has-server:
    server: ollama
    model: llama3.1:8b
`
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o644); err != nil {
		t.Fatalf("writing config: %v", err)
	}

	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if len(cfg.Warnings) != 1 {
		t.Fatalf("Warnings = %v, want exactly one", cfg.Warnings)
	}
	if !strings.Contains(cfg.Warnings[0], `"no-server"`) {
		t.Errorf("warning = %q, want it to name profile 'no-server'", cfg.Warnings[0])
	}
	if !strings.Contains(cfg.Warnings[0], "defaults.server") {
		t.Errorf("warning = %q, want it to mention defaults.server", cfg.Warnings[0])
	}
}

func TestValidate_NoFallbackWarning_SingleServer(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	yaml := `
servers:
  llamacpp: true
profiles:
  no-server:
    model: test.gguf
`
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o644); err != nil {
		t.Fatalf("writing config: %v", err)
	}

	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if len(cfg.Warnings) != 0 {
		t.Errorf("expected no warnings with single enabled server, got: %v", cfg.Warnings)
	}
}

// deprecationWarningConfig writes a config whose "no-server" profile relies on
// the soft-deprecated defaults.server fallback, producing exactly one warning.
func deprecationWarningConfig(t *testing.T) string {
	t.Helper()

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	yaml := `
servers:
  llamacpp: true
  ollama: true
defaults:
  server: llamacpp
profiles:
  no-server:
    model: test.gguf
  has-server:
    server: ollama
    model: llama3.1:8b
`
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o644); err != nil {
		t.Fatalf("writing config: %v", err)
	}
	return cfgPath
}

func TestLoadConfigNotify_DeliversRawWarnings(t *testing.T) {
	t.Parallel()

	var notices []string
	cfg, err := LoadConfigNotify(deprecationWarningConfig(t), func(n string) {
		notices = append(notices, n)
	})
	if err != nil {
		t.Fatalf("LoadConfigNotify: %v", err)
	}
	if len(notices) != 1 {
		t.Fatalf("notices = %v, want exactly one", notices)
	}
	if notices[0] != cfg.Warnings[0] {
		t.Errorf("notice = %q, want the raw warning %q", notices[0], cfg.Warnings[0])
	}
	if strings.HasPrefix(notices[0], "warning: ") {
		t.Errorf("notice = %q, want no \"warning: \" prefix — that belongs to the CLI printer", notices[0])
	}
}

func TestLoadConfigNotify_NilSink(t *testing.T) {
	t.Parallel()

	cfg, err := LoadConfigNotify(deprecationWarningConfig(t), nil)
	if err != nil {
		t.Fatalf("LoadConfigNotify: %v", err)
	}
	if len(cfg.Warnings) != 1 {
		t.Errorf("Warnings = %v, want exactly one (a nil sink discards, it must not suppress)", cfg.Warnings)
	}
}

func TestValidateAll_DefaultsServerFallbackWarning(t *testing.T) {
	t.Parallel()

	server := "llamacpp"
	cfg := &Config{
		Servers:  map[string]ServerConfig{"llamacpp": {Enabled: true}, "ollama": {Enabled: true}},
		Defaults: ProfileParams{Server: &server},
		Profiles: map[string]Profile{
			"no-server": {Model: "test.gguf"},
		},
	}

	problems := cfg.validateAll()
	found := false
	for _, p := range problems {
		if strings.Contains(p, "defaults.server") && strings.Contains(p, `"no-server"`) {
			found = true
		}
	}
	if !found {
		t.Errorf("expected defaults.server deprecation warning in validateAll problems, got: %v", problems)
	}
}

func TestConfiguredBackendAddr(t *testing.T) {
	t.Parallel()

	server := "llamacpp"
	cfg := &Config{
		Servers:  map[string]ServerConfig{"llamacpp": {Enabled: true}},
		Defaults: ProfileParams{Server: &server},
	}

	addr := cfg.ConfiguredBackendAddr("llamacpp")
	if addr == "" {
		t.Fatal("expected non-empty address")
	}
	if !strings.Contains(addr, ":") {
		t.Errorf("address %q should contain a colon", addr)
	}
}

func TestConfiguredBackendAddr_IPv6(t *testing.T) {
	t.Parallel()

	for host, want := range map[string]string{
		"127.0.0.1": "127.0.0.1:8000",
		"::1":       "[::1]:8000",
		"[::1]":     "[::1]:8000",
	} {
		h, port := host, 8000
		cfg := &Config{
			Servers:  map[string]ServerConfig{"llamacpp": {Enabled: true}},
			Defaults: ProfileParams{Host: &h, Port: &port},
		}
		if got := cfg.ConfiguredBackendAddr("llamacpp"); got != want {
			t.Errorf("ConfiguredBackendAddr with host %q = %q, want %q", host, got, want)
		}
	}
}

// ipv6DefaultServer is a stub backend whose default address is a bracketed
// IPv6 one.
type ipv6DefaultServer struct{ *startingStopServer }

func (ipv6DefaultServer) DefaultAddr() string { return "[::1]:8000" }

// TestApplyBackendFallbacks_BracketedIPv6Addr checks a backend default
// address of [::1]:8000 falls back to host ::1 and port 8000, and rebuilds
// to the same address. Not parallel: it mutates the global llmServers
// registry.
func TestApplyBackendFallbacks_BracketedIPv6Addr(t *testing.T) {
	stub := ipv6DefaultServer{&startingStopServer{name: "ipv6default"}}
	RegisterLLMServer(stub)
	t.Cleanup(func() { delete(llmServers, stub.Name()) })

	var p ProfileParams
	applyBackendFallbacks(&p, &Config{}, stub.Name(), stub)
	if p.Host == nil || *p.Host != "::1" || p.Port == nil || *p.Port != 8000 {
		t.Fatalf("applyBackendFallbacks gave host %v, port %v; want ::1, 8000", p.Host, p.Port)
	}

	cfg := &Config{Servers: map[string]ServerConfig{stub.Name(): {Enabled: true}}}
	if got := cfg.ConfiguredBackendAddr(stub.Name()); got != "[::1]:8000" {
		t.Errorf("ConfiguredBackendAddr = %q, want [::1]:8000", got)
	}
}

func TestShouldAutoClose(t *testing.T) {
	t.Parallel()

	t.Run("nil defaults to true", func(t *testing.T) {
		t.Parallel()
		cfg := &Config{}
		if !cfg.ShouldAutoClose() {
			t.Error("ShouldAutoClose() = false, want true when nil")
		}
	})

	t.Run("explicit false", func(t *testing.T) {
		t.Parallel()
		f := false
		cfg := &Config{AutoClose: &f}
		if cfg.ShouldAutoClose() {
			t.Error("ShouldAutoClose() = true, want false")
		}
	})
}

func TestShouldDisplayCentered(t *testing.T) {
	t.Parallel()

	t.Run("nil defaults to false", func(t *testing.T) {
		t.Parallel()
		cfg := &Config{}
		if cfg.ShouldDisplayCentered() {
			t.Error("ShouldDisplayCentered() = true, want false when nil")
		}
	})

	t.Run("explicit true", func(t *testing.T) {
		t.Parallel()
		tr := true
		cfg := &Config{DisplayCentered: &tr}
		if !cfg.ShouldDisplayCentered() {
			t.Error("ShouldDisplayCentered() = false, want true")
		}
	})
}

func TestParseConfig(t *testing.T) {
	t.Parallel()

	t.Run("returns config even with validation issues", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		yaml := `
servers:
  llamacpp: false
profiles:
  test:
    model: test.gguf
`
		if err := os.WriteFile(cfgPath, []byte(yaml), 0o644); err != nil {
			t.Fatalf("writing config: %v", err)
		}

		cfg, err := parseConfig(cfgPath)
		if err != nil {
			t.Fatalf("parseConfig should succeed: %v", err)
		}
		if len(cfg.Profiles) != 1 {
			t.Errorf("Profiles count = %d, want 1", len(cfg.Profiles))
		}
	})

	t.Run("returns error for invalid YAML", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		if err := os.WriteFile(cfgPath, []byte("not: valid: yaml: ["), 0o644); err != nil {
			t.Fatalf("writing config: %v", err)
		}

		_, err := parseConfig(cfgPath)
		if err == nil {
			t.Fatal("expected parse error, got nil")
		}
	})

	t.Run("returns ErrConfigNotFound for missing file", func(t *testing.T) {
		t.Parallel()
		_, err := parseConfig("/nonexistent/config.yaml")
		if !isConfigNotFoundError(err) {
			t.Errorf("expected ErrConfigNotFound, got: %v", err)
		}
	})
}

func TestRedactYAMLError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		body string
		want []string
		bite string
	}{
		{
			name: "type mismatch names the line and the mismatch",
			body: "defaults:\n  port: hunter2\n",
			want: []string{"line 2", "cannot unmarshal !!str `…` into int"},
			bite: "hunter2",
		},
		{
			name: "wrapped server entry error keeps its prefix",
			body: "servers:\n  llamacpp: hunter2\n",
			want: []string{"server entry must be a bool or a mapping", "line 2"},
			bite: "hunter2",
		},
		{
			name: "private key file",
			body: "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQ\n" +
				"-----END OPENSSH PRIVATE KEY-----\n",
			want: []string{"line 1", "into launcher.Config"},
			bite: "-----BE",
		},
		{
			name: "unknown anchor drops the anchor name",
			body: "defaults:\n  port: *hunter2\n",
			want: []string{"unknown anchor '…' referenced"},
			bite: "hunter2",
		},
		{
			name: "duplicate key drops the key",
			body: "hunter2: 1\nhunter2: 2\n",
			want: []string{"line 2: mapping key \"…\" already defined at line 1"},
			bite: "hunter2",
		},
		{
			name: "custom tag is file text",
			body: "defaults:\n  port: !hunter2 x\n",
			want: []string{"line 2", "cannot unmarshal !… `…` into int"},
			bite: "hunter2",
		},
		{
			name: "explicit core tag keeps the tag, drops the value",
			body: "defaults:\n  port: !!int hunter2\n",
			want: []string{"cannot decode !!str `…` as a !!int"},
			bite: "hunter2",
		},
		{
			name: "value holding a backtick and a newline is cut whole",
			body: "defaults:\n  port: \"a`hunt\\nb\"\n",
			want: []string{"line 2", "into int"},
			bite: "hunt",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfgPath := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(cfgPath, []byte(tt.body), 0o600); err != nil {
				t.Fatalf("writing config: %v", err)
			}

			_, parseErr := parseConfig(cfgPath)
			_, _, spliceErr := serverEntryConfig([]byte(tt.body), "llamacpp")

			if parseErr == nil || spliceErr == nil {
				t.Fatalf("expected both parses to fail, got %v / %v", parseErr, spliceErr)
			}
			if !strings.Contains(parseErr.Error(), cfgPath) {
				t.Errorf("parseConfig error %q does not name the path %s", parseErr, cfgPath)
			}
			for _, err := range []error{parseErr, spliceErr} {
				message := err.Error()
				for _, want := range tt.want {
					if !strings.Contains(message, want) {
						t.Errorf("error %q does not contain %q", message, want)
					}
				}
				if strings.Contains(message, tt.bite) {
					t.Errorf("error %q echoes file content %q", message, tt.bite)
				}
			}
		})
	}
}

func TestValidateAll(t *testing.T) {
	t.Parallel()

	t.Run("valid config returns no problems", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		modelPath := filepath.Join(dir, "test.gguf")
		if err := os.WriteFile(modelPath, []byte("fake"), 0o644); err != nil {
			t.Fatalf("writing model: %v", err)
		}

		server := "llamacpp"
		cfg := &Config{
			Servers:   map[string]ServerConfig{"llamacpp": {Enabled: true}},
			ModelsDir: dir,
			Defaults:  ProfileParams{Server: &server},
			Profiles: map[string]Profile{
				"test": {Description: "Test", Model: "test.gguf"},
			},
		}
		problems := cfg.validateAll()
		if len(problems) != 0 {
			t.Errorf("expected no problems, got: %v", problems)
		}
	})

	t.Run("collects multiple errors", func(t *testing.T) {
		t.Parallel()
		cfg := &Config{
			DefaultBackend: "llamacpp",
			Endpoints:      map[string]string{"llamacpp": "localhost:8080"},
			Servers:        map[string]ServerConfig{},
			Profiles:       map[string]Profile{},
		}
		problems := cfg.validateAll()
		if len(problems) < 3 {
			t.Errorf("expected at least 3 problems, got %d: %v", len(problems), problems)
		}
	})

	t.Run("reports deprecated backend in profiles", func(t *testing.T) {
		t.Parallel()
		cfg := &Config{
			Servers: map[string]ServerConfig{"llamacpp": {Enabled: true}},
			Profiles: map[string]Profile{
				"test": {Backend: "llamacpp", Model: "test.gguf"},
			},
		}
		problems := cfg.validateAll()
		found := false
		for _, p := range problems {
			if strings.Contains(p, "backend") && strings.Contains(p, "renamed") {
				found = true
			}
		}
		if !found {
			t.Errorf("expected deprecated backend warning, got: %v", problems)
		}
	})

	t.Run("reports missing model file", func(t *testing.T) {
		t.Parallel()
		server := "llamacpp"
		cfg := &Config{
			Servers:   map[string]ServerConfig{"llamacpp": {Enabled: true}},
			ModelsDir: "/nonexistent/models",
			Defaults:  ProfileParams{Server: &server},
			Profiles: map[string]Profile{
				"test": {Model: "missing.gguf"},
			},
		}
		problems := cfg.validateAll()
		found := false
		for _, p := range problems {
			if strings.Contains(p, "model not found") {
				found = true
			}
		}
		if !found {
			t.Errorf("expected model-not-found problem, got: %v", problems)
		}
	})

	t.Run("reports unknown server", func(t *testing.T) {
		t.Parallel()
		cfg := &Config{
			Servers: map[string]ServerConfig{"nonexistent_backend": {Enabled: true}},
			Profiles: map[string]Profile{
				"test": {Model: "test.gguf"},
			},
		}
		problems := cfg.validateAll()
		found := false
		for _, p := range problems {
			if strings.Contains(p, "unknown server") {
				found = true
			}
		}
		if !found {
			t.Errorf("expected unknown server problem, got: %v", problems)
		}
	})

	t.Run("reports no servers enabled", func(t *testing.T) {
		t.Parallel()
		cfg := &Config{
			Servers: map[string]ServerConfig{"llamacpp": {Enabled: false}},
			Profiles: map[string]Profile{
				"test": {Model: "test.gguf"},
			},
		}
		problems := cfg.validateAll()
		found := false
		for _, p := range problems {
			if strings.Contains(p, "no servers enabled") {
				found = true
			}
		}
		if !found {
			t.Errorf("expected no-servers-enabled problem, got: %v", problems)
		}
	})
}

// Every check in configChecks fires on both surfaces, each in its own words:
// validate's error is "config: " + its load text with two-space hints,
// validateAll's line carries no prefix and indents its hints under the
// `config validate` number. Each case breaks exactly one check.
func TestValidate_ChecksFireOnBothSurfaces(t *testing.T) {
	t.Parallel()

	llamacpp := "llamacpp"
	negative := -1
	valid := func() *Config {
		return &Config{
			Servers:  map[string]ServerConfig{"llamacpp": {Enabled: true}},
			Profiles: map[string]Profile{"test": {Model: "test.gguf", ProfileParams: ProfileParams{Server: &llamacpp}}},
		}
	}

	tests := []struct {
		name   string
		spoil  func(c *Config)
		load   string
		report string
	}{
		{
			name:   "default_backend",
			spoil:  func(c *Config) { c.DefaultBackend = "llamacpp" },
			load:   "'default_backend' is no longer supported — use 'server' in the defaults section instead\n  Move to:\n    defaults:\n      server: llamacpp",
			report: "'default_backend' is no longer supported — use 'server' in the defaults section instead\n     Move to:\n       defaults:\n         server: llamacpp",
		},
		{
			name:   "endpoints",
			spoil:  func(c *Config) { c.Endpoints = map[string]string{"llamacpp": "localhost:8080"} },
			load:   "'endpoints' is no longer supported — the servers section only enables servers; set a non-default address via 'host'/'port' in the defaults section or on a profile\n  Move to:\n    defaults:\n      host: <host>\n      port: <port>",
			report: "'endpoints' is no longer supported — the servers section only enables servers; set a non-default address via 'host'/'port' in the defaults section or on a profile\n     Move to:\n       defaults:\n         host: <host>\n         port: <port>",
		},
		{
			name:   "no servers defined",
			spoil:  func(c *Config) { c.Servers = map[string]ServerConfig{} },
			load:   "no servers defined",
			report: "no servers defined",
		},
		{
			name:   "unknown server",
			spoil:  func(c *Config) { c.Servers["bogus"] = ServerConfig{} },
			load:   `unknown LLM server "bogus"`,
			report: `unknown server "bogus" in servers section`,
		},
		{
			name:   "no servers enabled",
			spoil:  func(c *Config) { c.Servers["llamacpp"] = ServerConfig{} },
			load:   "no servers enabled",
			report: "no servers enabled",
		},
		{
			name: "both key sources",
			spoil: func(c *Config) {
				c.Servers["llamacpp"] = ServerConfig{Enabled: true, APIKey: "secret", APIKeyCmd: "printf sk"}
			},
			load:   "servers.llamacpp: api_key and api_key_cmd are both set",
			report: "servers.llamacpp: api_key and api_key_cmd are both set",
		},
		{
			name:   "blank key command",
			spoil:  func(c *Config) { c.Servers["llamacpp"] = ServerConfig{Enabled: true, APIKeyCmd: "   "} },
			load:   "servers.llamacpp: api_key_cmd is blank",
			report: "servers.llamacpp: api_key_cmd is blank",
		},
		{
			name:   "negative log_retention",
			spoil:  func(c *Config) { c.LogRetention = &negative },
			load:   "log_retention must be 0 or positive",
			report: "log_retention must be 0 or positive",
		},
		{
			name: "negative Profile log_retention",
			spoil: func(c *Config) {
				c.Profiles["test"] = Profile{Model: "test.gguf", LogRetention: &negative, ProfileParams: ProfileParams{Server: &llamacpp}}
			},
			load:   `profile "test": log_retention must be 0 or positive`,
			report: `profile "test": log_retention must be 0 or positive`,
		},
		{
			name:   "no profiles defined",
			spoil:  func(c *Config) { c.Profiles = map[string]Profile{} },
			load:   "no profiles defined",
			report: "no profiles defined",
		},
		{
			name:   "profile backend",
			spoil:  func(c *Config) { c.Profiles["test"] = Profile{Backend: "llamacpp", Model: "test.gguf"} },
			load:   "profile \"test\" uses 'backend' which has been renamed to 'server'\n  Change to: server: llamacpp",
			report: "profile \"test\" uses 'backend' which has been renamed to 'server'\n     Change to: server: llamacpp",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			loaded := valid()
			tc.spoil(loaded)
			err := loaded.validate()
			if err == nil {
				t.Fatalf("validate() = nil, want an error containing %q", tc.load)
			}
			if !strings.HasPrefix(err.Error(), "config: "+tc.load) {
				t.Errorf("validate() = %q, want it to start with %q", err, "config: "+tc.load)
			}

			reported := valid()
			tc.spoil(reported)
			var line string
			for _, p := range reported.validateAll() {
				if strings.Contains(p, tc.report) {
					line = p
				}
			}
			if line == "" {
				t.Fatalf("validateAll() = %q, want a line containing %q", reported.validateAll(), tc.report)
			}
			if strings.HasPrefix(line, "config: ") {
				t.Errorf("validateAll line = %q, want no \"config: \" prefix", line)
			}
		})
	}
}

// A Profile's log_retention of 0 (keep its logs) or a positive day count
// loads without error.
func TestValidate_ProfileLogRetentionAccepted(t *testing.T) {
	t.Parallel()

	llamacpp := "llamacpp"
	for _, days := range []int{0, 30} {
		t.Run(fmt.Sprintf("log_retention %d", days), func(t *testing.T) {
			t.Parallel()
			retention := days
			cfg := &Config{
				Servers: map[string]ServerConfig{"llamacpp": {Enabled: true}},
				Profiles: map[string]Profile{"test": {
					Model:         "test.gguf",
					LogRetention:  &retention,
					ProfileParams: ProfileParams{Server: &llamacpp},
				}},
			}

			err := cfg.validate()

			if err != nil {
				t.Errorf("validate() = %v, want nil", err)
			}
		})
	}
}

// A warning never refuses a load: a config relying on the defaults.server
// fallback passes validate with the warning in c.Warnings, and validateAll
// reports the same text.
func TestValidate_WarningsDoNotRefuse(t *testing.T) {
	t.Parallel()

	build := func() *Config {
		server := "llamacpp"
		return &Config{
			Servers:  map[string]ServerConfig{"llamacpp": {Enabled: true}, "ollama": {Enabled: true}},
			Defaults: ProfileParams{Server: &server},
			Profiles: map[string]Profile{"no-server": {Model: "test.gguf"}},
		}
	}

	loaded := build()
	if err := loaded.validate(); err != nil {
		t.Fatalf("validate() = %v, want nil — a warning must not refuse the load", err)
	}
	if len(loaded.Warnings) != 1 || !strings.Contains(loaded.Warnings[0], "defaults.server") {
		t.Fatalf("Warnings = %q, want exactly the defaults.server fallback warning", loaded.Warnings)
	}

	found := false
	for _, p := range build().validateAll() {
		if p == loaded.Warnings[0] {
			found = true
		}
	}
	if !found {
		t.Errorf("validateAll() lacks the warning %q", loaded.Warnings[0])
	}
}

func isConfigNotFoundError(err error) bool {
	for err != nil {
		if err.Error() == "config file not found" {
			return true
		}
		unwrapped := errors.Unwrap(err)
		if unwrapped == err {
			break
		}
		err = unwrapped
	}
	return false
}

func TestMenuRefreshInterval(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		val  *int
		want time.Duration
	}{
		{name: "nil defaults to 10s", val: nil, want: 10 * time.Second},
		{name: "explicit 5", val: ptrInt(5), want: 5 * time.Second},
		{name: "explicit 1", val: ptrInt(1), want: 1 * time.Second},
		{name: "zero clamps to 1s", val: ptrInt(0), want: 1 * time.Second},
		{name: "negative clamps to 1s", val: ptrInt(-7), want: 1 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := &Config{RefreshDuration: tc.val}
			if got := cfg.MenuRefreshInterval(); got != tc.want {
				t.Errorf("MenuRefreshInterval() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestStartupWaitAccessors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		stall     *int
		max       *int
		wantStall time.Duration
		wantMax   time.Duration
	}{
		{name: "unset uses defaults", wantStall: 30 * time.Second, wantMax: 10 * time.Minute},
		{name: "explicit values", stall: ptrInt(60), max: ptrInt(1200), wantStall: 60 * time.Second, wantMax: 20 * time.Minute},
		{name: "stall below floor clamps to 5s", stall: ptrInt(1), wantStall: 5 * time.Second, wantMax: 10 * time.Minute},
		{name: "stall above max clamps to max", stall: ptrInt(900), max: ptrInt(600), wantStall: 600 * time.Second, wantMax: 600 * time.Second},
		{name: "max above ceiling clamps to 1h", max: ptrInt(99999), wantStall: 30 * time.Second, wantMax: time.Hour},
		{name: "max below floor drags default stall down", max: ptrInt(2), wantStall: 5 * time.Second, wantMax: 5 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := &Config{StartupStallSecs: tc.stall, StartupMaxWaitSecs: tc.max}
			if got := cfg.StartupStallTimeout(); got != tc.wantStall {
				t.Errorf("StartupStallTimeout() = %v, want %v", got, tc.wantStall)
			}
			if got := cfg.StartupMaxWait(); got != tc.wantMax {
				t.Errorf("StartupMaxWait() = %v, want %v", got, tc.wantMax)
			}
		})
	}

	t.Run("yaml keys load through LoadConfig", func(t *testing.T) {
		t.Parallel()

		cfgPath := filepath.Join(t.TempDir(), "config.yaml")
		yaml := `
servers:
  llamacpp: true
models_dir: /tmp/models
startup_stall_timeout: 45
startup_max_wait: 900
profiles:
  test-profile:
    model: test.gguf
`
		if err := os.WriteFile(cfgPath, []byte(yaml), 0o644); err != nil {
			t.Fatalf("writing config: %v", err)
		}

		cfg, err := LoadConfig(cfgPath)
		if err != nil {
			t.Fatalf("LoadConfig: %v", err)
		}
		if got := cfg.StartupStallTimeout(); got != 45*time.Second {
			t.Errorf("StartupStallTimeout() = %v, want 45s", got)
		}
		if got := cfg.StartupMaxWait(); got != 15*time.Minute {
			t.Errorf("StartupMaxWait() = %v, want 15m", got)
		}
	})
}

func ptrInt(v int) *int { return &v }

func ptrStr(v string) *string { return &v }

func TestMemoryBarDefaults(t *testing.T) {
	t.Parallel()

	t.Run("absent block uses built-in defaults", func(t *testing.T) {
		t.Parallel()
		cfg := &Config{}
		if got, want := cfg.memoryBarDefaults(), builtinBarDefaults(); got != want {
			t.Errorf("memoryBarDefaults = %+v, want %+v", got, want)
		}
	})

	t.Run("partial block overrides only the set keys", func(t *testing.T) {
		t.Parallel()
		cfg := &Config{MemoryStatusBar: &MemoryStatusBar{Width: ptrInt(6)}}
		got := cfg.memoryBarDefaults()
		if got.Width != 6 {
			t.Errorf("Width = %d, want 6", got.Width)
		}
		if want := builtinBarDefaults(); got.Fg != want.Fg || got.Bg != want.Bg {
			t.Errorf("colors = %q/%q, want built-in %q/%q", got.Fg, got.Bg, want.Fg, want.Bg)
		}
	})

	t.Run("full block resolves colors and clamps width", func(t *testing.T) {
		t.Parallel()
		cfg := &Config{MemoryStatusBar: &MemoryStatusBar{
			Width:      ptrInt(99),
			Color:      ptrStr("yellow"),
			Background: ptrStr("blue"),
		}}
		got := cfg.memoryBarDefaults()
		if got.Width != maxBarWidth {
			t.Errorf("Width = %d, want clamped %d", got.Width, maxBarWidth)
		}
		if got.Fg != "\033[33m" || got.Bg != "\033[44m" {
			t.Errorf("colors = %q/%q, want yellow foreground / blue background escapes", got.Fg, got.Bg)
		}
	})

	t.Run("256-color and hex values resolve", func(t *testing.T) {
		t.Parallel()
		cfg := &Config{MemoryStatusBar: &MemoryStatusBar{
			Color:      ptrStr("#7aa2f7"),
			Background: ptrStr("240"),
		}}
		got := cfg.memoryBarDefaults()
		if got.Fg != "\033[38;2;122;162;247m" || got.Bg != "\033[48;5;240m" {
			t.Errorf("colors = %q/%q, want hex foreground / 256-palette background escapes", got.Fg, got.Bg)
		}
	})

	t.Run("unknown colors fall back and warn", func(t *testing.T) {
		t.Parallel()
		cfg := &Config{MemoryStatusBar: &MemoryStatusBar{
			Color:      ptrStr("sparkle"),
			Background: ptrStr("glitter"),
		}}
		if got, want := cfg.memoryBarDefaults(), builtinBarDefaults(); got != want {
			t.Errorf("memoryBarDefaults = %+v, want built-in %+v", got, want)
		}
		warnings := cfg.memoryBarWarnings()
		if len(warnings) != 2 {
			t.Fatalf("warnings = %v, want 2 entries", warnings)
		}
		if !strings.Contains(warnings[0], "sparkle") || !strings.Contains(warnings[1], "glitter") {
			t.Errorf("warnings = %v, want them to name the bad colors", warnings)
		}
	})
}

func TestLoadConfig_MemoryBarWarning(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.yaml")
	yaml := `
servers:
  llamacpp: true
models_dir: /tmp/models
memory_status_bar:
  color: sparkle
profiles:
  test-profile:
    model: test.gguf
`
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o644); err != nil {
		t.Fatalf("writing config: %v", err)
	}

	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	found := false
	for _, w := range cfg.Warnings {
		if strings.Contains(w, "memory_status_bar") && strings.Contains(w, "sparkle") {
			found = true
		}
	}
	if !found {
		t.Errorf("Warnings = %v, want a memory_status_bar warning naming \"sparkle\"", cfg.Warnings)
	}
}

func TestCompiledMemoryTemplate_Memoization(t *testing.T) {
	t.Parallel()

	cfg := &Config{MemoryStatusFormat: ptrStr("{free_ram} free")}

	first := cfg.CompiledMemoryTemplate()
	if second := cfg.CompiledMemoryTemplate(); second != first {
		t.Error("unchanged config should return the cached template")
	}

	cfg.MemoryStatusFormat = ptrStr("{used_ram_pct:bar}")
	changed := cfg.CompiledMemoryTemplate()
	if changed == first {
		t.Error("changed format string should recompile")
	}
	if !changed.Styled() {
		t.Error("bar template should report Styled")
	}

	cfg.MemoryStatusBar = &MemoryStatusBar{Width: ptrInt(6)}
	if rebar := cfg.CompiledMemoryTemplate(); rebar == changed {
		t.Error("changed bar defaults should recompile")
	}

	// Reload replaces the struct wholesale, clearing the unexported cache.
	fresh := &Config{MemoryStatusFormat: ptrStr("{used_ram_pct:bar}")}
	*cfg = *fresh
	if cfg.memTpl != nil {
		t.Error("struct replacement should clear the compiled-template cache")
	}
	if cfg.CompiledMemoryTemplate() == nil {
		t.Error("recompile after replacement should succeed")
	}
}

func TestServerConfigUnmarshal(t *testing.T) {
	t.Parallel()

	writeAndParse := func(t *testing.T, serversYAML string) *Config {
		t.Helper()
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		yaml := "servers:\n" + serversYAML + "profiles:\n  test:\n    model: test.gguf\n"
		if err := os.WriteFile(cfgPath, []byte(yaml), 0o644); err != nil {
			t.Fatalf("writing config: %v", err)
		}
		cfg, err := parseConfig(cfgPath)
		if err != nil {
			t.Fatalf("parseConfig: %v", err)
		}
		return cfg
	}

	t.Run("scalar bool form", func(t *testing.T) {
		t.Parallel()
		cfg := writeAndParse(t, "  llamacpp: true\n  ollama: false\n")
		if !cfg.Servers["llamacpp"].Enabled {
			t.Error("llamacpp should be enabled")
		}
		if cfg.Servers["ollama"].Enabled {
			t.Error("ollama should be disabled")
		}
		if cfg.APIKeyFor("llamacpp") != "" {
			t.Error("scalar form must not carry an api key")
		}
	})

	t.Run("mapping form with api_key", func(t *testing.T) {
		t.Parallel()
		cfg := writeAndParse(t, "  llamacpp:\n    enabled: true\n    api_key: secret\n")
		if !cfg.Servers["llamacpp"].Enabled {
			t.Error("llamacpp should be enabled")
		}
		if got := cfg.APIKeyFor("llamacpp"); got != "secret" {
			t.Errorf("APIKeyFor = %q, want %q", got, "secret")
		}
	})

	t.Run("mapping form defaults enabled to true", func(t *testing.T) {
		t.Parallel()
		cfg := writeAndParse(t, "  llamacpp:\n    api_key: secret\n")
		if !cfg.Servers["llamacpp"].Enabled {
			t.Error("mapping form without enabled should default to enabled")
		}
	})

	t.Run("mapping form with enabled false keeps the key", func(t *testing.T) {
		t.Parallel()
		cfg := writeAndParse(t, "  llamacpp:\n    enabled: false\n    api_key: secret\n")
		if cfg.Servers["llamacpp"].Enabled {
			t.Error("llamacpp should be disabled")
		}
		if got := cfg.APIKeyFor("llamacpp"); got != "secret" {
			t.Errorf("APIKeyFor = %q, want %q", got, "secret")
		}
	})

	t.Run("scalar bool form names no command and no plaintext answer", func(t *testing.T) {
		t.Parallel()
		cfg := writeAndParse(t, "  llamacpp: true\n")
		sc := cfg.Servers["llamacpp"]
		if sc.APIKeyCmd != "" || sc.PlaintextKeyOK {
			t.Errorf("scalar form = %+v, want no api_key_cmd and no plaintext_key_ok", sc)
		}
	})

	t.Run("mapping form with api_key_cmd and plaintext_key_ok", func(t *testing.T) {
		t.Parallel()
		cfg := writeAndParse(t, "  llamacpp:\n    api_key_cmd: \"printf sk-test\"\n    plaintext_key_ok: true\n")
		sc := cfg.Servers["llamacpp"]
		if sc.APIKeyCmd != "printf sk-test" {
			t.Errorf("APIKeyCmd = %q, want %q", sc.APIKeyCmd, "printf sk-test")
		}
		if !sc.PlaintextKeyOK {
			t.Error("plaintext_key_ok: true should round-trip")
		}
		if !sc.Enabled {
			t.Error("mapping form without enabled should default to enabled")
		}
	})

	t.Run("mapping form defaults plaintext_key_ok to false", func(t *testing.T) {
		t.Parallel()
		cfg := writeAndParse(t, "  llamacpp:\n    api_key: secret\n")
		if cfg.Servers["llamacpp"].PlaintextKeyOK {
			t.Error("plaintext_key_ok should default to false")
		}
	})

	t.Run("invalid scalar returns error", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		cfgPath := filepath.Join(dir, "config.yaml")
		yaml := "servers:\n  llamacpp: maybe\nprofiles:\n  test:\n    model: m\n"
		if err := os.WriteFile(cfgPath, []byte(yaml), 0o644); err != nil {
			t.Fatalf("writing config: %v", err)
		}
		if _, err := parseConfig(cfgPath); err == nil {
			t.Fatal("expected error for non-bool scalar server entry")
		}
	})
}

func TestAPIKeyWhitespaceWarning(t *testing.T) {
	t.Parallel()

	cfg := &Config{Servers: map[string]ServerConfig{
		"llamacpp": {Enabled: true, APIKey: " secret \n"},
		"ollama":   {Enabled: true, APIKey: "clean"},
	}}

	if got := cfg.APIKeyFor("llamacpp"); got != "secret" {
		t.Errorf("APIKeyFor = %q, want trimmed %q", got, "secret")
	}

	warnings := cfg.apiKeyWarnings()
	if len(warnings) != 1 {
		t.Fatalf("warnings = %v, want exactly one", warnings)
	}
	if !strings.Contains(warnings[0], "servers.llamacpp") {
		t.Errorf("warning = %q, want it to name servers.llamacpp", warnings[0])
	}
}

// keySourceConfig writes a loadable config whose servers section is the given
// text, and returns its path. The profile is there only so validation passes —
// every test below is about the servers section.
func keySourceConfig(t *testing.T, serversYAML string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "config.yaml")
	yaml := "servers:\n" + serversYAML + "profiles:\n  test:\n    model: test.gguf\n"
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatalf("writing config: %v", err)
	}
	return path
}

// requirePOSIXShell skips a test whose api_key_cmd is written for `sh -c`.
// Windows runs the same commands through `cmd /C`, which speaks another
// language; the resolver is exercised there by whatever a Windows user writes.
func requirePOSIXShell(t *testing.T) {
	t.Helper()

	if runtime.GOOS == "windows" {
		t.Skip("the key command is written for a POSIX shell, which windows has not")
	}
}

// An entry naming two key sources says two different things about where its key
// lives, and a blank command names no program at all. Both must stop the load
// rather than be resolved by a silent precedence rule.
func TestValidate_APIKeySourceRefusals(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		servers string
		want    string
	}{
		{
			name:    "api_key and api_key_cmd together",
			servers: "  llamacpp:\n    api_key: secret\n    api_key_cmd: \"printf sk-test\"\n",
			want:    "servers.llamacpp: api_key and api_key_cmd are both set",
		},
		{
			name:    "whitespace-only api_key_cmd",
			servers: "  llamacpp:\n    api_key_cmd: \"   \"\n",
			want:    "servers.llamacpp: api_key_cmd is blank",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			path := keySourceConfig(t, tc.servers)

			_, err := LoadConfig(path)
			if err == nil {
				t.Fatal("expected the load to be refused")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want it to contain %q", err, tc.want)
			}

			cfg, parseErr := parseConfig(path)
			if parseErr != nil {
				t.Fatalf("parseConfig: %v", parseErr)
			}
			problems := strings.Join(cfg.validateAll(), "\n")
			if !strings.Contains(problems, tc.want) {
				t.Errorf("validateAll = %q, want it to report %q", problems, tc.want)
			}
		})
	}
}

// The key a command prints is the key the launcher sends, trimmed the way a
// literal one is — a command that ends its output with a newline is every
// command.
func TestLoadConfig_ResolvesAPIKeyCmd(t *testing.T) {
	requirePOSIXShell(t)

	path := keySourceConfig(t, "  llamacpp:\n    api_key_cmd: \"echo  sk-test \"\n")

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if got := cfg.APIKeyFor("llamacpp"); got != "sk-test" {
		t.Errorf("APIKeyFor = %q, want %q", got, "sk-test")
	}
}

// A key source that cannot answer is a broken source, not a keyless server: the
// load fails, naming the entry, so the user hears it from the thing that read
// the file rather than from a 401 later.
func TestLoadConfig_KeyCommandFailure(t *testing.T) {
	requirePOSIXShell(t)

	tests := []struct {
		name    string
		command string
		want    string
	}{
		{
			name:    "the command exits non-zero",
			command: "echo no such secret >&2; exit 3",
			want:    "failed",
		},
		{
			name:    "the command prints nothing",
			command: "true",
			want:    "printed nothing",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := keySourceConfig(t, "  llamacpp:\n    api_key_cmd: \""+tc.command+"\"\n")

			_, err := LoadConfig(path)
			if err == nil {
				t.Fatal("expected the load to be refused")
			}
			if !strings.Contains(err.Error(), "servers.llamacpp") || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %q, want it to name servers.llamacpp and contain %q", err, tc.want)
			}
		})
	}
}

// api_key_cmd runs any line in the file as the user, so on unix it runs only
// from a config the user owns and only they can write. A file that fails the
// gate is refused naming the path and the fix, with no command run; a file with
// no command is never judged; a symlinked config is judged by its target.
// Modes are set with os.Chmod because os.WriteFile filters them through umask.
func TestLoadConfig_KeyCommandTrustGate(t *testing.T) {
	requirePOSIXShell(t)

	tests := []struct {
		name         string
		mode         os.FileMode
		hasCommand   bool
		viaSymlink   bool
		shouldRefuse bool
	}{
		{name: "owned 0600 runs the command", mode: 0o600, hasCommand: true},
		{name: "group-writable 0620 is refused", mode: 0o620, hasCommand: true, shouldRefuse: true},
		{name: "world-writable 0602 is refused", mode: 0o602, hasCommand: true, shouldRefuse: true},
		{name: "no api_key_cmd loads at 0666", mode: 0o666},
		{name: "symlink to an owned 0600 config runs the command", mode: 0o600, hasCommand: true, viaSymlink: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			marker := filepath.Join(t.TempDir(), "ran")
			servers := "  llamacpp: true\n"
			if tc.hasCommand {
				servers = "  llamacpp:\n    api_key_cmd: \"touch '" + marker + "'; printf sk-test\"\n"
			}
			path := keySourceConfig(t, servers)
			if err := os.Chmod(path, tc.mode); err != nil {
				t.Fatalf("chmod: %v", err)
			}
			loadPath := path
			if tc.viaSymlink {
				loadPath = filepath.Join(t.TempDir(), "link.yaml")
				if err := os.Symlink(path, loadPath); err != nil {
					t.Fatalf("symlink: %v", err)
				}
			}

			cfg, err := LoadConfig(loadPath)

			_, statErr := os.Stat(marker)
			commandRan := statErr == nil
			if tc.shouldRefuse {
				if err == nil {
					t.Fatal("expected the load to be refused")
				}
				if !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "chmod 600 "+path) {
					t.Errorf("error = %q, want it to name %s and the fix `chmod 600 %s`", err, path, path)
				}
				if commandRan {
					t.Error("the command ran from a config that failed the trust gate")
				}
				return
			}
			if err != nil {
				t.Fatalf("LoadConfig: %v", err)
			}
			if commandRan != tc.hasCommand {
				t.Errorf("command ran = %v, want %v", commandRan, tc.hasCommand)
			}
			if tc.hasCommand && cfg.APIKeyFor("llamacpp") != "sk-test" {
				t.Errorf("APIKeyFor = %q, want %q", cfg.APIKeyFor("llamacpp"), "sk-test")
			}
		})
	}
}

// countingKeyCommand returns an api_key_cmd that appends one line to counter
// each time it runs and then prints key, or fails when key is empty.
func countingKeyCommand(counter, key string) string {
	if key == "" {
		return "echo run >> '" + counter + "'; exit 1"
	}
	return "echo run >> '" + counter + "'; printf " + key
}

// keyCommandRuns reports how many times a countingKeyCommand writing to counter
// has run.
func keyCommandRuns(t *testing.T, counter string) int {
	t.Helper()

	data, err := os.ReadFile(counter)
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatalf("reading counter: %v", err)
	}
	return strings.Count(string(data), "\n")
}

// writeKeyCommandConfig rewrites the config at path so the llamacpp entry runs
// command, keeping the file's 0600 mode.
func writeKeyCommandConfig(t *testing.T, path, command string) {
	t.Helper()

	yaml := "servers:\n  llamacpp:\n    api_key_cmd: \"" + command + "\"\nprofiles:\n  test:\n    model: test.gguf\n"
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatalf("writing config: %v", err)
	}
}

// The menu reloads the config before every menu and on every header probe, so
// an unchanged api_key_cmd must not run again on each one: the key resolved
// once is carried across Reload, and only a new or changed command runs.
func TestReload_ReusesKeyCommandWhileUnchanged(t *testing.T) {
	requirePOSIXShell(t)

	dir := t.TempDir()
	counter := filepath.Join(dir, "runs")
	path := filepath.Join(dir, "config.yaml")
	writeKeyCommandConfig(t, path, countingKeyCommand(counter, "sk-one"))

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	cfg.Reload()
	cfg.Reload()
	if got := keyCommandRuns(t, counter); got != 1 {
		t.Errorf("runs after two reloads = %d, want 1", got)
	}
	if got := cfg.APIKeyFor("llamacpp"); got != "sk-one" {
		t.Errorf("APIKeyFor = %q, want %q", got, "sk-one")
	}

	writeKeyCommandConfig(t, path, countingKeyCommand(counter, "sk-two"))
	cfg.Reload()
	cfg.Reload()
	if got := keyCommandRuns(t, counter); got != 2 {
		t.Errorf("runs after changing the command = %d, want 2", got)
	}
	if got := cfg.APIKeyFor("llamacpp"); got != "sk-two" {
		t.Errorf("APIKeyFor = %q, want %q", got, "sk-two")
	}
}

// A failed resolve fails the reload and leaves the receiver as it was, so it
// caches nothing: the next Reload runs the command again.
func TestReload_RetriesFailedKeyCommand(t *testing.T) {
	requirePOSIXShell(t)

	dir := t.TempDir()
	good := filepath.Join(dir, "good")
	bad := filepath.Join(dir, "bad")
	path := filepath.Join(dir, "config.yaml")
	writeKeyCommandConfig(t, path, countingKeyCommand(good, "sk-one"))

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	writeKeyCommandConfig(t, path, countingKeyCommand(bad, ""))
	cfg.Reload()
	cfg.Reload()

	if got := keyCommandRuns(t, bad); got != 2 {
		t.Errorf("failing command runs after two reloads = %d, want 2", got)
	}
	if got := cfg.APIKeyFor("llamacpp"); got != "sk-one" {
		t.Errorf("APIKeyFor = %q, want the last good key %q", got, "sk-one")
	}
}

// Reuse is decided after the trust gate, never instead of it: a config that
// turned group-writable is refused even when its command is the cached one.
func TestReload_KeyCommandReuseKeepsTrustGate(t *testing.T) {
	requirePOSIXShell(t)

	dir := t.TempDir()
	counter := filepath.Join(dir, "runs")
	path := filepath.Join(dir, "config.yaml")
	writeKeyCommandConfig(t, path, countingKeyCommand(counter, "sk-one"))

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if err := os.WriteFile(path, []byte("servers:\n  llamacpp:\n    api_key_cmd: \""+
		countingKeyCommand(counter, "sk-one")+"\"\nprofiles:\n  other:\n    model: other.gguf\n"), 0o600); err != nil {
		t.Fatalf("writing config: %v", err)
	}
	if err := os.Chmod(path, 0o620); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	cfg.Reload()

	if _, ok := cfg.Profiles["other"]; ok {
		t.Error("Reload applied a config that failed the trust gate")
	}
	if _, ok := cfg.Profiles["test"]; !ok {
		t.Error("Reload changed the receiver after the trust gate refused the file")
	}
	if got := keyCommandRuns(t, counter); got != 1 {
		t.Errorf("runs = %d, want 1", got)
	}
}

// The reuse belongs to Reload alone: the exported loads have no previous config
// to reuse from, so each one runs the command.
func TestLoadConfig_KeyCommandRunsOnEveryExportedLoad(t *testing.T) {
	requirePOSIXShell(t)

	dir := t.TempDir()
	counter := filepath.Join(dir, "runs")
	path := filepath.Join(dir, "config.yaml")
	writeKeyCommandConfig(t, path, countingKeyCommand(counter, "sk-one"))

	if _, err := LoadConfig(path); err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if _, err := LoadConfig(path); err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if _, err := LoadConfigNotify(path, nil); err != nil {
		t.Fatalf("LoadConfigNotify: %v", err)
	}
	if got := keyCommandRuns(t, counter); got != 3 {
		t.Errorf("runs = %d, want 3", got)
	}
}

// A disabled server is one the launcher never talks to, so asking its store for
// a secret would be a dialog the user cannot connect to anything they did — and
// a broken command on an entry nobody uses must not stop the launcher.
func TestLoadConfig_SkipsKeyCommandOfDisabledServer(t *testing.T) {
	requirePOSIXShell(t)

	path := keySourceConfig(t, "  llamacpp: true\n  ollama:\n    enabled: false\n    api_key_cmd: \"exit 1\"\n")

	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if got := cfg.APIKeyFor("ollama"); got != "" {
		t.Errorf("APIKeyFor(ollama) = %q, want the command never to have run", got)
	}
}

// The output cap is what stops a misconfigured command — the wrong program on
// the path, a binary that streams — from turning a typo into an out-of-memory
// kill, so it is refused rather than truncated into a "key".
func TestRunKeyCommand_RefusesOversizedOutput(t *testing.T) {
	requirePOSIXShell(t)

	_, err := runKeyCommand("llamacpp", "yes sk-test | head -c 100000", keyCommandTimeout)
	if err == nil {
		t.Fatal("expected the oversized output to be refused")
	}
	if !strings.Contains(err.Error(), "printed more than") {
		t.Errorf("error = %q, want it to name the size cap", err)
	}
}

// A command that never answers must be refused, not waited on: the load runs
// before the launcher has drawn anything, so an unbounded wait is
// indistinguishable from a hung binary.
func TestRunKeyCommand_TimesOut(t *testing.T) {
	requirePOSIXShell(t)

	_, err := runKeyCommand("llamacpp", "sleep 5", 50*time.Millisecond)
	if err == nil {
		t.Fatal("expected the hanging command to be refused")
	}
	if !strings.Contains(err.Error(), "did not answer") {
		t.Errorf("error = %q, want it to say the command did not answer", err)
	}
}
