package config

import (
	"bytes"
	"crypto/sha256"
	"finicky/util"
	"fmt"
	"log/slog"
	"os"
	"sync"

	"github.com/dop251/goja"
)

var (
	apiProgMu    sync.RWMutex
	apiProgCache = make(map[[32]byte]*goja.Program)

	helperProgsOnce      sync.Once
	getConfigProg        *goja.Program
	validateConfigProg   *goja.Program
	getConfigStateProg   *goja.Program
	getConfigOptionsProg *goja.Program
	mergeConfigProg      *goja.Program
)

func initHelperPrograms() {
	helperProgsOnce.Do(func() {
		getConfigProg = goja.MustCompile("getConfig.js", "finickyConfigAPI.getConfiguration(namespace)", false)
		validateConfigProg = goja.MustCompile("validateConfig.js", "finickyConfigAPI.validateConfig(finalConfig)", false)
		getConfigStateProg = goja.MustCompile("getConfigState.js", "finickyConfigAPI.getConfigState(finalConfig)", false)
		getConfigOptionsProg = goja.MustCompile("getConfigOptions.js", `({
			keepRunning:     finickyConfigAPI.getOption('keepRunning',     finalConfig, true),
			hideIcon:        finickyConfigAPI.getOption('hideIcon',        finalConfig, false),
			logRequests:     finickyConfigAPI.getOption('logRequests',     finalConfig, false),
			checkForUpdates: finickyConfigAPI.getOption('checkForUpdates', finalConfig, true)
		})`, false)
		mergeConfigProg = goja.MustCompile("mergeConfig.js", `Object.assign({}, finalConfig, { handlers: (finalConfig.handlers || []).concat(_jsonHandlers) })`, false)
	})
}

func getCompiledAPIProgram(apiContent []byte) (*goja.Program, error) {
	sum := sha256.Sum256(apiContent)
	apiProgMu.RLock()
	prog := apiProgCache[sum]
	apiProgMu.RUnlock()
	if prog != nil {
		return prog, nil
	}

	compiled, err := goja.Compile("finickyConfigAPI.js", string(apiContent), false)
	if err != nil {
		return nil, err
	}

	apiProgMu.Lock()
	apiProgCache[sum] = compiled
	apiProgMu.Unlock()
	return compiled, nil
}

type VM struct {
	// mu serializes all use of runtime, which is not safe for concurrent use.
	// The VM is shared by the URL event loop, the REST API's handlers and the
	// update checker, so every access must go through Run or a method that
	// takes mu.
	mu                 sync.Mutex
	runtime            *goja.Runtime
	namespace          string
	isJSConfig         bool
	usesWindowTitle    bool
	openUrlFn          goja.Callable
	finalConfigVal     goja.Value
	mergedConfigVal    goja.Value
	mergedRulesVersion uint64
}

// ConfigOptions holds the values of all runtime config options.
type ConfigOptions struct {
	KeepRunning     bool `json:"keepRunning"`
	HideIcon        bool `json:"hideIcon"`
	LogRequests     bool `json:"logRequests"`
	CheckForUpdates bool `json:"checkForUpdates"`
}

// ConfigState represents the current state of the configuration
type ConfigState struct {
	Handlers       int16  `json:"handlers"`
	Rewrites       int16  `json:"rewrites"`
	DefaultBrowser string `json:"defaultBrowser"`
}

// New creates a VM from a JS config file on disk. The resulting VM is marked
// as a JS-config VM (IsJSConfig() == true).
// apiContent is the pre-read bytes of finickyConfigAPI.js.
func New(apiContent []byte, namespace string, bundlePath string) (*VM, error) {
	var content []byte
	if bundlePath != "" {
		var err error
		content, err = os.ReadFile(bundlePath)
		if err != nil {
			return nil, fmt.Errorf("failed to read file: %v", err)
		}
	}
	vm, err := newFromContent(apiContent, namespace, content)
	if vm != nil {
		vm.isJSConfig = true
	}
	return vm, err
}

// NewFromScript creates a VM from an inline JavaScript config string.
// apiContent is the pre-read bytes of finickyConfigAPI.js.
func NewFromScript(apiContent []byte, namespace string, script string) (*VM, error) {
	return newFromContent(apiContent, namespace, []byte(script))
}

func newFromContent(apiContent []byte, namespace string, content []byte) (*VM, error) {
	vm := &VM{
		runtime:         goja.New(),
		namespace:       namespace,
		usesWindowTitle: bytes.Contains(content, []byte("windowTitle")),
	}
	if err := vm.setup(apiContent, content); err != nil {
		return nil, err
	}
	return vm, nil
}

// UsesWindowTitle reports whether the loaded config references opener.windowTitle.
func (vm *VM) UsesWindowTitle() bool {
	if vm == nil {
		return false
	}
	return vm.usesWindowTitle
}

func (vm *VM) setup(apiContent []byte, content []byte) error {
	initHelperPrograms()

	vm.runtime.Set("self", vm.runtime.GlobalObject())
	vm.runtime.Set("console", GetConsoleMap())

	slog.Debug("Evaluating API script...")
	apiProg, err := getCompiledAPIProgram(apiContent)
	if err != nil {
		return fmt.Errorf("failed to compile api script: %v", err)
	}
	if _, err := vm.runtime.RunProgram(apiProg); err != nil {
		return fmt.Errorf("failed to run api script: %v", err)
	}
	slog.Debug("Done evaluating API script")

	apiObj := vm.runtime.Get("finickyConfigAPI").ToObject(vm.runtime)
	userAPI := apiObj.Get("utilities").ToObject(vm.runtime)
	finicky := make(map[string]interface{})
	for _, key := range userAPI.Keys() {
		finicky[key] = userAPI.Get(key)
	}

	// Set system-specific functions
	finicky["getModifierKeys"] = util.GetModifierKeys
	finicky["getSystemInfo"] = util.GetSystemInfo
	finicky["getPowerInfo"] = util.GetPowerInfo
	finicky["isAppRunning"] = util.IsAppRunning

	vm.runtime.Set("finicky", finicky)

	if len(content) > 0 {
		if _, err := vm.runtime.RunString(string(content)); err != nil {
			return fmt.Errorf("error while running config script: %v", err)
		}
	} else {
		vm.runtime.Set(vm.namespace, map[string]interface{}{})
	}

	vm.runtime.Set("namespace", vm.namespace)
	finalConfig, err := vm.runtime.RunProgram(getConfigProg)
	if err != nil {
		return fmt.Errorf("failed to get merged config: %v", err)
	}

	vm.runtime.Set("finalConfig", finalConfig)
	vm.finalConfigVal = finalConfig

	validConfig, err := vm.runtime.RunProgram(validateConfigProg)
	if err != nil {
		return fmt.Errorf("failed to validate config: %v", err)
	}
	if !validConfig.ToBoolean() {
		return fmt.Errorf("configuration is invalid")
	}

	openUrlVal := apiObj.Get("openUrlValidated")
	if openUrlVal == nil || goja.IsUndefined(openUrlVal) {
		openUrlVal = apiObj.Get("openUrl")
	}
	fn, ok := goja.AssertFunction(openUrlVal)
	if !ok {
		return fmt.Errorf("finickyConfigAPI.openUrl is not callable")
	}
	vm.openUrlFn = fn

	return nil
}

// CallOpenURLLocked invokes finickyConfigAPI.openUrlValidated directly with cached
// merged config. Caller must already hold vm.mu (via vm.Run).
func (vm *VM) CallOpenURLLocked(
	runtime *goja.Runtime,
	resolvedURL string,
	originalURL string,
	openerVal func(*goja.Runtime) goja.Value,
	rulesVersion uint64,
	jsonHandlers []map[string]interface{},
) (goja.Value, error) {
	cfgVal := vm.finalConfigVal
	if vm.isJSConfig && len(jsonHandlers) > 0 {
		if vm.mergedConfigVal == nil || vm.mergedRulesVersion != rulesVersion {
			runtime.Set("_jsonHandlers", jsonHandlers)
			merged, err := runtime.RunProgram(mergeConfigProg)
			if err != nil {
				return nil, fmt.Errorf("failed to merge json handlers: %v", err)
			}
			vm.mergedConfigVal = merged
			vm.mergedRulesVersion = rulesVersion
		}
		cfgVal = vm.mergedConfigVal
	}

	var opVal goja.Value = goja.Null()
	if openerVal != nil {
		opVal = openerVal(runtime)
	}

	return vm.openUrlFn(
		goja.Undefined(),
		runtime.ToValue(resolvedURL),
		opVal,
		runtime.ToValue(originalURL),
		cfgVal,
	)
}

func (vm *VM) GetConfigState() *ConfigState {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	state, err := vm.runtime.RunProgram(getConfigStateProg)
	if err != nil {
		slog.Error("Failed to get config state", "error", err)
		return nil
	}

	// Convert the JavaScript object to a Go struct
	stateObj := state.ToObject(vm.runtime)

	// Extract values from the JavaScript object
	handlers := stateObj.Get("handlers").ToInteger()
	rewrites := stateObj.Get("rewrites").ToInteger()
	defaultBrowser := stateObj.Get("defaultBrowser").String()

	return &ConfigState{
		Handlers:       int16(handlers),
		Rewrites:       int16(rewrites),
		DefaultBrowser: defaultBrowser,
	}
}

// IsJSConfig reports whether this VM was built from a JS config file.
func (vm *VM) IsJSConfig() bool {
	return vm.isJSConfig
}

// SetIsJSConfig overrides the JS-config flag. Intended for use in tests.
func (vm *VM) SetIsJSConfig(v bool) {
	vm.isJSConfig = v
}

// GetAllConfigOptions reads all runtime config options in a single JS call.
// Safe to call on a nil VM — returns defaults in that case.
func (vm *VM) GetAllConfigOptions() ConfigOptions {
	defaults := ConfigOptions{
		KeepRunning:     true,
		HideIcon:        false,
		LogRequests:     false,
		CheckForUpdates: true,
	}
	if vm == nil || vm.runtime == nil {
		return defaults
	}
	vm.mu.Lock()
	defer vm.mu.Unlock()
	val, err := vm.runtime.RunProgram(getConfigOptionsProg)
	if err != nil {
		slog.Error("Failed to get config options", "error", err)
		return defaults
	}
	obj := val.ToObject(vm.runtime)
	return ConfigOptions{
		KeepRunning:     obj.Get("keepRunning").ToBoolean(),
		HideIcon:        obj.Get("hideIcon").ToBoolean(),
		LogRequests:     obj.Get("logRequests").ToBoolean(),
		CheckForUpdates: obj.Get("checkForUpdates").ToBoolean(),
	}
}

// Run calls fn with exclusive access to the underlying goja.Runtime. fn must
// not keep the runtime or call other VM methods that take the lock.
func (vm *VM) Run(fn func(*goja.Runtime) error) error {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	return fn(vm.runtime)
}
