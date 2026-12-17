// Package launcher starts or reuses Clodex and runs the real Claude Code
// process against its loopback Anthropic-compatible endpoint.
package launcher

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Aotricx/Clodex/internal/catalog"
	"github.com/Aotricx/Clodex/internal/config"
	"github.com/Aotricx/Clodex/internal/model"
)

const (
	// DummyAuthToken is deliberately non-secret. Claude Code requires a token in
	// custom-base mode; Clodex authenticates separately with Codex credentials.
	DummyAuthToken = "clodex-loopback-dummy"

	// catalogReadySlack covers tokenizer/handler construction after a
	// worst-case live catalog Fetch (catalog.HTTPTimeout) so spawned serve
	// can fall back and bind instead of being SIGKILL'd at the Fetch deadline.
	catalogReadySlack    = 15 * time.Second
	defaultProbeInterval = 50 * time.Millisecond
)

var defaultReadyTimeout = catalog.HTTPTimeout + catalogReadySlack

var claudeEnvironmentKeys = []string{
	"ANTHROPIC_BASE_URL",
	"ANTHROPIC_AUTH_TOKEN",
	"ANTHROPIC_MODEL",
	"ANTHROPIC_SMALL_FAST_MODEL",
	"CLAUDE_CODE_AUTO_COMPACT_WINDOW",
}

// Dropped so Claude Code uses the loopback HTTP backend and its context size.
var removedClaudeEnvironmentKeys = []string{
	"CLAUDE_CODE_MAX_CONTEXT_TOKENS",
	"ANTHROPIC_API_KEY",
	"ANTHROPIC_UNIX_SOCKET",
	"CLAUDE_CODE_USE_ANTHROPIC_AWS",
	"CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD",
	"CLAUDE_CODE_USE_BEDROCK",
	"CLAUDE_CODE_USE_FOUNDRY",
	"CLAUDE_CODE_USE_MANTLE",
	"CLAUDE_CODE_USE_VERTEX",
}

// Arguments contains launcher overrides and untouched Claude Code arguments.
type Arguments struct {
	Model          string
	SmallFastModel string
	ClaudeArgs     []string

	modelOverride     bool
	smallFastOverride bool
}

// CatalogResolver is implemented by catalog.Manager.
type CatalogResolver interface {
	Resolve(context.Context) (catalog.Resolution, error)
}

// Command is one directly spawned executable. Args excludes argv[0].
type Command struct {
	Path               string
	Args               []string
	Env                []string
	Stdin              io.Reader
	Stdout             io.Writer
	Stderr             io.Writer
	DetachProcessGroup bool
}

// Process is the lifecycle surface required from a spawned child.
type Process interface {
	Wait() error
	Kill() error
}

// SpawnFunc starts one command. Proxy starts receive context.Background so a
// ready proxy may remain reusable; Claude starts receive the caller context.
type SpawnFunc func(context.Context, Command) (Process, error)

// Dependencies contains every external effect used by Run.
type Dependencies struct {
	Catalog    CatalogResolver
	LookPath   func(string) (string, error)
	Executable func() (string, error)
	Spawn      SpawnFunc
	Probe      ProbeFunc
	Environ    func() []string
	Stdin      io.Reader
	Stdout     io.Writer
	Stderr     io.Writer
}

// Options supplies configured defaults and bounded proxy-start timing.
type Options struct {
	AuthStoreID            string
	Port                   int
	Model                  string
	ModelExplicit          bool
	SmallFastModel         string
	SmallFastModelExplicit bool
	ReadyTimeout           time.Duration
	ProbeInterval          time.Duration
	Dependencies           Dependencies
}

// Parse consumes launcher flags only before --. Everything following -- is
// passed byte-for-byte as separate arguments to Claude Code.
func Parse(args []string, defaultModel, defaultSmallFastModel string) (Arguments, error) {
	parsed := Arguments{Model: defaultModel, SmallFastModel: defaultSmallFastModel}
	if strings.TrimSpace(parsed.Model) == "" {
		return Arguments{}, errors.New("parse claude launcher: default model must not be empty")
	}
	if strings.TrimSpace(parsed.SmallFastModel) == "" {
		return Arguments{}, errors.New("parse claude launcher: default small-fast model must not be empty")
	}

	for index := 0; index < len(args); index++ {
		argument := args[index]
		if argument == "--" {
			parsed.ClaudeArgs = append([]string(nil), args[index+1:]...)
			return parsed, nil
		}
		if value, ok := strings.CutPrefix(argument, "--model="); ok {
			if value == "" {
				return Arguments{}, errors.New("parse claude launcher: --model must not be empty")
			}
			parsed.Model = value
			parsed.modelOverride = true
			continue
		}
		if value, ok := strings.CutPrefix(argument, "--small-fast-model="); ok {
			if value == "" {
				return Arguments{}, errors.New("parse claude launcher: --small-fast-model must not be empty")
			}
			parsed.SmallFastModel = value
			parsed.smallFastOverride = true
			continue
		}
		switch argument {
		case "--model":
			index++
			if index >= len(args) {
				return Arguments{}, errors.New("parse claude launcher: --model requires a value")
			}
			if args[index] == "" {
				return Arguments{}, errors.New("parse claude launcher: --model must not be empty")
			}
			parsed.Model = args[index]
			parsed.modelOverride = true
		case "--small-fast-model":
			index++
			if index >= len(args) {
				return Arguments{}, errors.New("parse claude launcher: --small-fast-model requires a value")
			}
			if args[index] == "" {
				return Arguments{}, errors.New("parse claude launcher: --small-fast-model must not be empty")
			}
			parsed.SmallFastModel = args[index]
			parsed.smallFastOverride = true
		default:
			return Arguments{}, fmt.Errorf("parse claude launcher: Claude arguments must follow --; unexpected %q", argument)
		}
	}
	return parsed, nil
}

// Run resolves launcher models, ensures a healthy loopback proxy, and waits for
// Claude Code. Child exit errors remain wrapped so callers can preserve exit
// codes and platform-specific signal information.
func Run(ctx context.Context, args []string, options Options) error {
	if ctx == nil {
		return errors.New("run Claude Code: nil context")
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	options, err := normalizeOptions(options)
	if err != nil {
		return err
	}
	dependencies, err := normalizeDependencies(options.Dependencies)
	if err != nil {
		return err
	}
	parsed, err := Parse(args, options.Model, options.SmallFastModel)
	if err != nil {
		return err
	}

	resolution, err := dependencies.Catalog.Resolve(ctx)
	if err != nil {
		return fmt.Errorf("run Claude Code: resolve model catalog: %w", err)
	}
	mainSelection, err := resolveLauncherModel(resolution.Catalog, parsed.Model, options.Model, options.ModelExplicit, parsed.modelOverride)
	if err != nil {
		return fmt.Errorf("run Claude Code: resolve main model: %w", err)
	}
	smallSelection, err := resolveLauncherModel(resolution.Catalog, parsed.SmallFastModel, options.SmallFastModel, options.SmallFastModelExplicit, parsed.smallFastOverride)
	if err != nil {
		return fmt.Errorf("run Claude Code: resolve small-fast model: %w", err)
	}
	if mainSelection.Model.ContextWindow <= 0 {
		return fmt.Errorf("run Claude Code: model %q has invalid context window %d", mainSelection.Model.Slug, mainSelection.Model.ContextWindow)
	}

	claudePath, err := dependencies.LookPath("claude")
	if err != nil {
		return fmt.Errorf("run Claude Code: find claude executable: %w", err)
	}
	if strings.TrimSpace(claudePath) == "" {
		return errors.New("run Claude Code: claude executable lookup returned an empty path")
	}

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", options.Port)
	healthURL := baseURL + "/healthz"
	baseEnvironment := append([]string(nil), dependencies.Environ()...)
	// Current Claude Code strips native [1m] markers itself. Clodex therefore
	// launches with canonical GPT ids plus [1m] and still accepts anthropic-
	// prefixed carriers from older pickers and /v1/models twins.
	contextWindow := strconv.Itoa(mainSelection.Model.ContextWindow)
	claudeEnvironment := replaceEnvironment(baseEnvironment, map[string]string{
		"ANTHROPIC_BASE_URL":              baseURL,
		"ANTHROPIC_AUTH_TOKEN":            DummyAuthToken,
		"ANTHROPIC_MODEL":                 mainSelection.LauncherID(),
		"ANTHROPIC_SMALL_FAST_MODEL":      smallSelection.LauncherID(),
		"CLAUDE_CODE_AUTO_COMPACT_WINDOW": contextWindow,
	})

	if err := ensureProxy(ctx, healthURL, baseEnvironment, options, dependencies); err != nil {
		return err
	}
	claudeArgs, autoModeNotice := withAutoModeOff(parsed.ClaudeArgs)
	if autoModeNotice != "" {
		fmt.Fprintln(dependencies.Stderr, autoModeNotice)
	}
	process, err := dependencies.Spawn(ctx, Command{
		Path: claudePath, Args: claudeArgs, Env: claudeEnvironment,
		Stdin: dependencies.Stdin, Stdout: dependencies.Stdout, Stderr: dependencies.Stderr,
	})
	if err != nil {
		return fmt.Errorf("run Claude Code: start claude: %w", err)
	}
	if process == nil {
		return errors.New("run Claude Code: start claude returned a nil process")
	}
	if err := process.Wait(); err != nil {
		return fmt.Errorf("run Claude Code: claude exited: %w", err)
	}
	return nil
}

func normalizeOptions(options Options) (Options, error) {
	defaults := config.Defaults()
	if options.Port == 0 {
		options.Port = defaults.Port
	}
	if options.Model == "" {
		options.Model = defaults.Model
	}
	options.ModelExplicit = options.ModelExplicit || options.Model != defaults.Model
	if options.SmallFastModel == "" {
		options.SmallFastModel = defaults.SmallFastModel
	}
	options.SmallFastModelExplicit = options.SmallFastModelExplicit || options.SmallFastModel != defaults.SmallFastModel
	if options.ReadyTimeout == 0 {
		options.ReadyTimeout = defaultReadyTimeout
	}
	if options.ProbeInterval == 0 {
		options.ProbeInterval = defaultProbeInterval
	}
	if options.Port < 1 || options.Port > 65535 {
		return Options{}, fmt.Errorf("run Claude Code: port must be between 1 and 65535, got %d", options.Port)
	}
	if options.ReadyTimeout < 0 {
		return Options{}, errors.New("run Claude Code: readiness timeout must be positive")
	}
	if options.ProbeInterval < 0 {
		return Options{}, errors.New("run Claude Code: probe interval must be positive")
	}
	return options, nil
}

func resolveLauncherModel(cat catalog.Catalog, id, defaultID string, explicit, override bool) (model.Selection, error) {
	resolved, err := model.ResolveConfiguredDefault(cat, defaultID, explicit)
	if err != nil {
		return model.Selection{}, err
	}
	if !override {
		id = resolved
	}
	return model.Resolve(cat, id, resolved, 0)
}

func normalizeDependencies(dependencies Dependencies) (Dependencies, error) {
	if dependencies.Catalog == nil {
		return Dependencies{}, errors.New("run Claude Code: catalog resolver is required")
	}
	if dependencies.LookPath == nil {
		dependencies.LookPath = exec.LookPath
	}
	if dependencies.Executable == nil {
		dependencies.Executable = os.Executable
	}
	if dependencies.Spawn == nil {
		dependencies.Spawn = spawnCommand
	}
	if dependencies.Probe == nil {
		dependencies.Probe = ProbeHealth
	}
	if dependencies.Environ == nil {
		dependencies.Environ = os.Environ
	}
	if dependencies.Stdin == nil {
		dependencies.Stdin = os.Stdin
	}
	if dependencies.Stdout == nil {
		dependencies.Stdout = os.Stdout
	}
	if dependencies.Stderr == nil {
		dependencies.Stderr = os.Stderr
	}
	return dependencies, nil
}

// autoModeOffSettings removes auto mode from the session, from the start mode
// and from the shift+tab cycle, and leaves any other configured default mode.
const autoModeOffSettings = `{"permissions":{"disableAutoMode":"disable"}}`

// withAutoModeOff turns Claude Code's auto permission mode off unless the
// user chose a permission mode. Auto mode's safety checks run on Anthropic's
// servers (the safeguards request field and safeguard_results response field)
// or fall back to Claude-model classifier requests; a GPT backend can honestly
// provide neither, and Claude Code blocks the first checked action with a
// gateway-billing dialog. Starting without auto mode keeps every action on
// Claude Code's own permission rules instead of an unchecked mode.
//
// A second --settings replaces the first, so when the user passes their own
// settings the launcher asks for the default mode instead of overriding them.
func withAutoModeOff(claudeArgs []string) ([]string, string) {
	userSettings := false
	for _, argument := range claudeArgs {
		if argument == "--" {
			break
		}
		name, _, _ := strings.Cut(argument, "=")
		switch name {
		case "--permission-mode", "--dangerously-skip-permissions":
			return append([]string(nil), claudeArgs...), ""
		case "--settings":
			userSettings = true
		}
	}
	injected := []string{"--settings", autoModeOffSettings}
	notice := "clodex: auto mode is off: its safety checks need a Claude model. Pass -- --permission-mode auto to use it anyway."
	if userSettings {
		injected = []string{"--permission-mode", "default"}
		notice = "clodex: starting in the default permission mode: auto mode's safety checks need a Claude model. Pass -- --permission-mode <mode> to choose."
	}
	return append(injected, claudeArgs...), notice
}

func replaceEnvironment(environment []string, overrides map[string]string) []string {
	result := make([]string, 0, len(environment)+len(claudeEnvironmentKeys)+1)
	hasProxy := false
	for _, entry := range environment {
		key, value, found := strings.Cut(entry, "=")
		if found && isClaudeEnvironmentKey(key) {
			continue
		}
		if found && isHTTPProxyKey(key) && value != "" {
			hasProxy = true
		}
		result = append(result, entry)
	}
	for _, key := range claudeEnvironmentKeys {
		result = append(result, key+"="+overrides[key])
	}
	if hasProxy {
		return ensureLoopbackNoProxy(result)
	}
	return result
}

func isHTTPProxyKey(key string) bool {
	return strings.EqualFold(key, "HTTP_PROXY") || strings.EqualFold(key, "HTTPS_PROXY")
}

func ensureLoopbackNoProxy(environment []string) []string {
	found := false
	for index, entry := range environment {
		key, value, ok := strings.Cut(entry, "=")
		if !ok || !strings.EqualFold(key, "NO_PROXY") {
			continue
		}
		// Clients may prefer different casing when both variants are present.
		environment[index] = key + "=" + mergeLoopbackNoProxy(value)
		found = true
	}
	if found {
		return environment
	}
	return append(environment, "NO_PROXY="+mergeLoopbackNoProxy(""))
}

func mergeLoopbackNoProxy(existing string) string {
	parts := strings.FieldsFunc(existing, func(r rune) bool {
		return r == ',' || unicode.IsSpace(r)
	})
	seen := make(map[string]struct{}, len(parts)+2)
	kept := make([]string, 0, len(parts)+2)
	for _, part := range parts {
		lower := strings.ToLower(part)
		if _, ok := seen[lower]; ok {
			continue
		}
		seen[lower] = struct{}{}
		kept = append(kept, part)
	}
	for _, host := range []string{"127.0.0.1", "localhost"} {
		if _, ok := seen[host]; !ok {
			kept = append(kept, host)
		}
	}
	return strings.Join(kept, ",")
}

func isClaudeEnvironmentKey(key string) bool {
	for _, target := range claudeEnvironmentKeys {
		if strings.EqualFold(key, target) {
			return true
		}
	}
	for _, target := range removedClaudeEnvironmentKeys {
		if strings.EqualFold(key, target) {
			return true
		}
	}
	return false
}

type commandProcess struct {
	command *exec.Cmd
}

func spawnCommand(ctx context.Context, command Command) (Process, error) {
	if ctx == nil {
		return nil, errors.New("spawn command: nil context")
	}
	if strings.TrimSpace(command.Path) == "" {
		return nil, errors.New("spawn command: executable path is required")
	}
	child := exec.CommandContext(ctx, command.Path, command.Args...)
	child.Env = append([]string(nil), command.Env...)
	child.Stdin, child.Stdout, child.Stderr = command.Stdin, command.Stdout, command.Stderr
	child.SysProcAttr = processGroupSysProcAttr(command.DetachProcessGroup)
	if err := child.Start(); err != nil {
		return nil, err
	}
	return commandProcess{command: child}, nil
}

func (process commandProcess) Wait() error {
	return process.command.Wait()
}

func (process commandProcess) Kill() error {
	return process.command.Process.Kill()
}
