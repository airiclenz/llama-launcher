package launcher

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Splash implements LLMServer for Splash, an MLX-based OpenAI-compatible
// server. Like llama.cpp it is restarted per profile (ADR-0003): the launcher
// forks `splash serve` with the profile's model and stops it on switch.
type Splash struct {
	apiKeyHolder
}

func init() {
	RegisterLLMServer(&Splash{})
}

// splashServerHeader is the value prefix Splash sends in the Server response
// header on every reply. It is the discriminator that tells a Splash server
// apart from another OpenAI-compatible server on the same port.
const splashServerHeader = "Splash"

func (b *Splash) Name() string        { return "splash" }
func (b *Splash) DisplayName() string { return "Splash" }
func (b *Splash) DefaultAddr() string { return "127.0.0.1:8000" }

// HealthCheck reports a Splash server as healthy only once it serves
// requests. Splash's /health answers 200 even while the model is still
// loading, so the probe reads /ready instead (200 once serving, 503 before),
// and it requires the `Server: Splash` header so a foreign server answering
// 200 on the same path is not mistaken for Splash. Splash rejects a request
// whose Host names a wildcard bind address, so a wildcard-bound server is
// probed over loopback (probeAddr).
func (b *Splash) HealthCheck(addr string) error {
	resp, err := authedGet(healthCheckTimeout, "http://"+probeAddr(addr)+"/ready", b.apiKey())
	if err != nil {
		return err
	}
	resp.Body.Close()
	if err := authFailedErr(resp.StatusCode); err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unhealthy: /ready status %d", resp.StatusCode)
	}
	if !isSplashResponse(resp) {
		return fmt.Errorf("not splash: /ready response missing Server: Splash header")
	}
	return nil
}

// StartingUp reports whether a Splash server is reachable at addr but still
// loading its model: /ready answering 503 with the Splash Server header. The
// Splash build tested binds its port only once the model has loaded, so a
// loading Splash refuses the connection and this returns false — LoadingPID
// finds it instead. A connection error, any other status, or a 503 from a
// foreign server all return false. A wildcard addr is probed over loopback,
// as in HealthCheck.
func (b *Splash) StartingUp(addr string) bool {
	resp, err := authedGet(healthCheckTimeout, "http://"+probeAddr(addr)+"/ready", b.apiKey())
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusServiceUnavailable && isSplashResponse(resp)
}

// LoadingPID returns the PID of a Splash server that is loading its model
// for addr but has not bound it yet, or 0 when there is none. Splash loads
// before it binds, so the only trace of a loading Splash is its process: a
// session leader (the launcher forks every server into a session of its
// own, so PGID == PID) whose command line is a Splash serve with the
// address's host and port (ADR-0015). On a platform without a process table
// (windows) it returns 0.
func (b *Splash) LoadingPID(addr string) int {
	procs, err := processTable()
	if err != nil {
		return 0
	}
	return splashLoadingPID(procs, addr, b.DefaultAddr())
}

// splashLoadingPID picks the first session leader in procs whose command
// line is a Splash server bound for addr. A --host or --port absent from
// the command line falls back to Splash's own default, taken from
// defaultAddr.
func splashLoadingPID(procs []processEntry, addr, defaultAddr string) int {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	defaultHost, defaultPort, err := net.SplitHostPort(defaultAddr)
	if err != nil {
		return 0
	}
	for _, p := range procs {
		if p.PID <= 0 || p.PID != p.PGID || !isSplashServeCommand(p.Args) {
			continue
		}
		if lastFlagValue(p.Args, "--host", defaultHost) == host &&
			lastFlagValue(p.Args, "--port", defaultPort) == port {
			return p.PID
		}
	}
	return 0
}

// isSplashServeCommand reports whether args is the command line of a Splash
// server in any of the forms one launch passes through, each exec'ing the
// next in the same process: the `splash` command (a wrapper script shows up
// as `/bin/sh …/splash serve`), the checkout's `splash` script, Python
// running `install/launcher.py serve`, and finally Python running
// `server/server.py … --binary …/splash`. Every form carries --model. A
// command line that merely contains `serve` — another server's
// `<name> serve --model …` — does not match: the word before `serve` must
// be `splash` or `launcher.py`.
func isSplashServeCommand(args []string) bool {
	if lastFlagValue(args, "--model", "") == "" {
		return false
	}
	for i, arg := range args {
		if arg == "serve" && i > 0 {
			if prev := filepath.Base(args[i-1]); prev == "splash" || prev == "launcher.py" {
				return true
			}
		}
	}
	return filepath.Base(lastFlagValue(args, "--binary", "")) == "splash"
}

// lastFlagValue returns the value of the last occurrence of flag in args,
// in either the `--flag value` or the `--flag=value` form, or fallback when
// the flag is absent. The last occurrence wins because Splash's argument
// parser keeps it, which is how an extra_args override takes effect.
func lastFlagValue(args []string, flag, fallback string) string {
	value := fallback
	for i, arg := range args {
		switch {
		case arg == flag && i+1 < len(args):
			value = args[i+1]
		case strings.HasPrefix(arg, flag+"="):
			value = strings.TrimPrefix(arg, flag+"=")
		}
	}
	return value
}

// isSplashResponse reports whether resp carries Splash's Server header.
func isSplashResponse(resp *http.Response) bool {
	return strings.HasPrefix(resp.Header.Get("Server"), splashServerHeader)
}

// ParamSpecs lists the one profile parameter Splash receives as a launch
// flag: context_size, passed as --max-context. Sampling parameters are not
// passed to Splash and are therefore not displayed.
func (b *Splash) ParamSpecs() []ProfileParamSpec {
	return []ProfileParamSpec{specContextSize}
}

func (b *Splash) LoadModel(_ string, _ *ResolvedProfile) error { return nil }
func (b *Splash) UnloadModel(_ string, _ string) error         { return nil }
func (b *Splash) TryStart(_ *Config, _ string) error           { return nil }
func (b *Splash) TryStop(_ string) error                       { return nil }

// ListRunningModels reports the model Splash is serving from its
// OpenAI-style /v1/models endpoint, dialing a wildcard addr over loopback
// as HealthCheck does.
func (b *Splash) ListRunningModels(addr string) ([]RunningModelInfo, error) {
	return openAIModelList(probeAddr(addr), b.apiKey())
}

// BuildServerEnv hands the configured api_key to Splash through
// SPLASH_API_KEY, so the credential never shows up in ps output.
func (b *Splash) BuildServerEnv(cfg *Config, _ *ResolvedProfile) []string {
	key := cfg.APIKeyFor(b.Name())
	if key == "" {
		return nil
	}
	return []string{"SPLASH_API_KEY=" + key}
}

func (b *Splash) ServerBinary(_ *Config) string {
	return "splash"
}

// BinaryInstallHint explains how to make the `splash` command reachable when
// the lookup on PATH fails.
func (b *Splash) BinaryInstallHint() string {
	return "put Splash's `splash` command on PATH; for a source checkout use a wrapper script " +
		"that execs <checkout>/splash (a plain symlink breaks it), and make sure a launchd or " +
		"MCP-adapter PATH includes the wrapper's directory"
}

// splashModelDirFlag names the Splash flag that serves a Model from local
// disk: a GGUF file or a GGUF/MLX directory, prepared without Hub access.
const splashModelDirFlag = "--model-dir"

// ResolveModel validates a Splash model ref and returns it unchanged. An
// empty ref resolves to "" without touching the cache or extraArgs.
//
// Without --model-dir in extraArgs (the Profile's extra_args) the ref is a
// Hugging Face `owner/repo` id, and it resolves only once the model is
// installed in the Hugging Face cache. A model that is not installed is
// refused with the one-time install command: the launcher never triggers
// Splash's long download itself. The check reads only the cache and never
// looks up `splash` on PATH.
//
// With --model-dir (the last occurrence wins, as in Splash's argument parser)
// the Model lives on local disk and no install check runs: the ref is the
// name the API reports, `owner/repo` optionally followed by `:VARIANT` as
// Splash's --model allows, and the path must be absolute or start with `~`
// and must exist (as a file or a directory). The path is checked, not
// rewritten: extra_args reach Splash verbatim and Splash expands `~` itself.
func (b *Splash) ResolveModel(_ *Config, modelRef string, extraArgs []string) (string, error) {
	if modelRef == "" {
		return "", nil
	}
	if modelDir, ok := flagValue(extraArgs, splashModelDirFlag); ok {
		if err := validateSplashModelID(b.Name(), modelRef); err != nil {
			return "", err
		}
		if err := checkSplashModelDir(modelDir); err != nil {
			return "", err
		}
		return modelRef, nil
	}
	if err := validateHFRepoID(b.Name(), modelRef); err != nil {
		return "", err
	}
	hub, err := splashHubDir()
	if err != nil {
		return "", fmt.Errorf("locate the Hugging Face cache for splash model %s: %w", modelRef, err)
	}
	if !splashModelInstalled(hub, modelRef) {
		return "", fmt.Errorf("splash model %s is not installed in %s: install it once by running "+
			"`splash serve --model %s` in a terminal", modelRef, hub, modelRef)
	}
	return modelRef, nil
}

// flagValue returns the value of the last occurrence of flag in args, in
// either the `--flag value` or the `--flag=value` form, and whether flag
// occurs at all. Unlike lastFlagValue it tells an absent flag from an empty
// value: a bare flag with nothing after it counts as present with an empty
// value, as Splash's argument parser refuses it rather than ignoring it.
func flagValue(args []string, flag string) (string, bool) {
	value, present := "", false
	for i, arg := range args {
		switch {
		case arg == flag:
			value, present = "", true
			if i+1 < len(args) {
				value = args[i+1]
			}
		case strings.HasPrefix(arg, flag+"="):
			value, present = strings.TrimPrefix(arg, flag+"="), true
		}
	}
	return value, present
}

// checkSplashModelDir checks the path a Profile hands Splash's --model-dir:
// it must be absolute or start with `~` (expanded against the home directory
// for the check only), and it must exist. A missing path is refused with an
// error that names it and wraps os.ErrNotExist.
func checkSplashModelDir(path string) error {
	if path == "" {
		return fmt.Errorf("splash %s has no path: want an absolute path or one starting with ~", splashModelDirFlag)
	}
	if !filepath.IsAbs(path) && !strings.HasPrefix(path, "~") {
		return fmt.Errorf("splash %s %q must be an absolute path", splashModelDirFlag, path)
	}
	if _, err := os.Stat(ExpandTilde(path)); err != nil {
		return fmt.Errorf("splash %s %q: %w", splashModelDirFlag, path, err)
	}
	return nil
}

// splashMaxVariantLen caps the VARIANT of an owner/repo:VARIANT model ref,
// mirroring Splash's VARIANT rule (server/serve_options.py).
const splashMaxVariantLen = 64

// validateSplashModelID checks ref against the model-id grammar Splash's
// --model accepts (server/serve_options.py split_model_id): an owner/repo id
// by validateHFRepoID's rule, optionally followed by `:VARIANT`, where
// VARIANT is 1 to 64 characters from [A-Za-z0-9._-], starts with [A-Za-z0-9]
// and holds no `..`. The error names serverName.
func validateSplashModelID(serverName, ref string) error {
	invalid := fmt.Errorf("invalid %s model %q: want owner/repo or owner/repo:VARIANT", serverName, ref)
	repoID, variant, hasVariant := strings.Cut(ref, ":")
	if validateHFRepoID(serverName, repoID) != nil {
		return invalid
	}
	if hasVariant && !isSplashVariant(variant) {
		return invalid
	}
	return nil
}

// isSplashVariant reports whether variant matches Splash's VARIANT rule:
// [A-Za-z0-9][A-Za-z0-9._-]{0,63} with no `..`.
func isSplashVariant(variant string) bool {
	if variant == "" || len(variant) > splashMaxVariantLen || strings.Contains(variant, "..") {
		return false
	}
	for i := 0; i < len(variant); i++ {
		c := variant[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case (c == '.' || c == '_' || c == '-') && i > 0:
		default:
			return false
		}
	}
	return true
}

// splashHubDir returns the Hugging Face hub cache directory the way Splash
// (via huggingface_hub) resolves it: $HF_HUB_CACHE, else $HF_HOME/hub, else
// $XDG_CACHE_HOME/huggingface/hub, else ~/.cache/huggingface/hub. An empty
// variable counts as unset.
func splashHubDir() (string, error) {
	if dir := os.Getenv("HF_HUB_CACHE"); dir != "" {
		return dir, nil
	}
	if dir := os.Getenv("HF_HOME"); dir != "" {
		return filepath.Join(dir, "hub"), nil
	}
	if dir := os.Getenv("XDG_CACHE_HOME"); dir != "" {
		return filepath.Join(dir, "huggingface", "hub"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if home == "" {
		return "", errors.New("home directory is unknown")
	}
	return filepath.Join(home, ".cache", "huggingface", "hub"), nil
}

// splashSnapshotMarkers are the files whose presence, as a regular file, marks
// a pinned snapshot as a Splash Model: config.json for an MLX snapshot (what
// Splash installs today) and manifest.json for the old Splash package format,
// which snapshots installed before that change still carry.
var splashSnapshotMarkers = []string{"config.json", "manifest.json"}

// splashModelInstalled reports whether Splash finished installing repoID in
// hub. Splash pins a snapshot with refs/splash/<installation>/<rev> only after
// the download is verified (install/models.py _retain_snapshot_ref), so
// installed means a pinned <rev> whose snapshots/<rev>/ holds one of
// splashSnapshotMarkers as a regular file. The pin is mandatory: a marker
// alone can be an interrupted download.
func splashModelInstalled(hub, repoID string) bool {
	repoDir := filepath.Join(hub, "models--"+strings.ReplaceAll(repoID, "/", "--"))
	installations, err := os.ReadDir(filepath.Join(repoDir, "refs", "splash"))
	if err != nil {
		return false
	}
	for _, installation := range installations {
		if !installation.IsDir() {
			continue
		}
		revs, err := os.ReadDir(filepath.Join(repoDir, "refs", "splash", installation.Name()))
		if err != nil {
			continue
		}
		for _, rev := range revs {
			if rev.IsDir() {
				continue
			}
			if splashSnapshotHasMarker(filepath.Join(repoDir, "snapshots", rev.Name())) {
				return true
			}
		}
	}
	return false
}

// splashSnapshotHasMarker reports whether the snapshot directory holds any of
// splashSnapshotMarkers as a regular file. A missing snapshot directory holds
// none.
func splashSnapshotHasMarker(snapshot string) bool {
	for _, marker := range splashSnapshotMarkers {
		info, err := os.Stat(filepath.Join(snapshot, marker))
		if err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// hfMaxRepoLen caps the repo part of an owner/repo model ref, mirroring the
// Hugging Face hub's repo-id rule (huggingface_hub validate_repo_id), which
// Splash's own REPO_ID rule (install/models.py validate_repo_id) copies.
const hfMaxRepoLen = 96

// validateHFRepoID checks ref against the Hugging Face repo-id grammar the
// managed servers that take one (Splash, vLLM) accept: exactly one `/`, both
// parts built from [A-Za-z0-9._-] with first and last characters from
// [A-Za-z0-9_], a repo of at most 96 characters, and no `--`, `..` or
// trailing `.git`. Refusing here keeps refs like `../..` from escaping the
// model path and gives a clear error instead of the server dying on argparse
// at start. The error names serverName: "invalid <server> model ...".
func validateHFRepoID(serverName, ref string) error {
	invalid := fmt.Errorf("invalid %s model %q: want a Hugging Face id owner/repo", serverName, ref)
	owner, repo, ok := strings.Cut(ref, "/")
	if !ok || strings.Contains(repo, "/") {
		return invalid
	}
	if !isHFRepoIDPart(owner) || !isHFRepoIDPart(repo) || len(repo) > hfMaxRepoLen {
		return invalid
	}
	if strings.Contains(ref, "--") || strings.Contains(ref, "..") || strings.HasSuffix(ref, ".git") {
		return invalid
	}
	return nil
}

// isHFRepoIDPart reports whether part is a non-empty run of [A-Za-z0-9._-]
// whose first and last characters are [A-Za-z0-9_].
func isHFRepoIDPart(part string) bool {
	if part == "" {
		return false
	}
	for i := 0; i < len(part); i++ {
		c := part[i]
		edge := i == 0 || i == len(part)-1
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '_':
		case (c == '.' || c == '-') && !edge:
		default:
			return false
		}
	}
	return true
}

// hostname reports the machine's hostname. It is a package variable so tests
// can pin it.
var hostname = os.Hostname

// splashAllowedHostFlag names the Splash flag that adds a Host header value
// the server accepts. Splash appends every occurrence to its allow-list.
const splashAllowedHostFlag = "--allowed-host"

// BuildServerArgs builds `serve --model <ref> [--host H] [--port P]
// [--max-context N] [--allowed-host NAME...] <extra_args...>`. The launcher
// adds --allowed-host for the machine's hostname, and for its first label
// when the name has a dot, whenever the host is not loopback (an unset host
// is Splash's loopback default): Splash answers 403 to a request naming a
// host outside its allow-list, and a LAN client names the machine.
// extra_args come last so a user-supplied flag (reasoning effort, kv format,
// max memory, another allowed host) can extend or override the launcher's
// own.
func (b *Splash) BuildServerArgs(_ *Config, profile *ResolvedProfile) []string {
	args := []string{"serve"}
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
	if params.ContextSize != nil {
		args = append(args, "--max-context", strconv.Itoa(*params.ContextSize))
	}
	if params.Host != nil && !isLoopbackHost(*params.Host) {
		for _, name := range machineHostNames() {
			args = append(args, splashAllowedHostFlag, name)
		}
	}

	return append(args, profile.ExtraArgs...)
}

// isLoopbackHost reports whether host names the loopback interface: the name
// localhost in any case, or a loopback IP. A wildcard or LAN address is not
// loopback.
func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// machineHostNames returns the names a LAN client may use for this machine:
// its hostname without a trailing dot, then the hostname's first label when
// the name has a dot (Apollo-II.local and Apollo-II). It returns nil when the
// lookup fails or yields no usable name — the launcher then adds no names
// and Splash keeps its own allow-list — and never returns localhost, which
// Splash already accepts.
func machineHostNames() []string {
	name, err := hostname()
	if err != nil {
		return nil
	}
	name = strings.TrimSuffix(name, ".")
	if name == "" || strings.EqualFold(name, "localhost") {
		return nil
	}
	names := []string{name}
	label, _, hasDot := strings.Cut(name, ".")
	if hasDot && label != "" && !strings.EqualFold(label, "localhost") {
		names = append(names, label)
	}
	return names
}
