package resolver

import (
	"fmt"
	"log/slog"
	"strconv"
	"sync"

	"finicky/browser"
	"finicky/config"
	"finicky/rules"
	"finicky/shorturl"

	"github.com/dop251/goja"
)

// OpenerInfo describes the process that triggered the URL open.
type OpenerInfo struct {
	Name        string `json:"name"`
	BundleID    string `json:"bundleId"`
	Path        string `json:"path"`
	WindowTitle string `json:"windowTitle,omitempty"`
}

var (
	cachedRulesMu      sync.Mutex
	cachedRulesFile    rules.RulesFile
	cachedJSHandlers   []map[string]interface{}
	cachedRulesVersion uint64
)

// SetCachedRules stores a snapshot of the JSON rules and pre-converts them to JS
// handlers so evaluateURL never converts or hits disk on URL opens.
func SetCachedRules(rf rules.RulesFile) {
	handlers := rules.ToJSHandlers(rf.Rules)
	cachedRulesMu.Lock()
	cachedRulesFile = rf
	cachedJSHandlers = handlers
	cachedRulesVersion++
	cachedRulesMu.Unlock()
}

func getCachedJSHandlers() ([]map[string]interface{}, uint64) {
	cachedRulesMu.Lock()
	defer cachedRulesMu.Unlock()
	return cachedJSHandlers, cachedRulesVersion
}

// ResolveURL determines which browser to use for the given URL.
//
// vm may be nil (no configuration at all). Whether to merge JSON rules is
// derived from vm.IsJSConfig().
//
// Always returns a non-nil config. Returns a non-nil error only when JS
// evaluation failed.
func ResolveURL(vm *config.VM, urlStr string, opener *OpenerInfo, openInBackground bool) (*browser.BrowserConfig, error) {
	if vm != nil {
		cfg, err := evaluateURL(vm, urlStr, opener)
		if err != nil {
			return defaultBrowserConfig(urlStr, openInBackground), err
		}
		cfg.OpenInBackground = mergeBackground(cfg.OpenInBackground, openInBackground)
		return cfg, nil
	}
	return defaultBrowserConfig(urlStr, openInBackground), nil
}

func mergeBackground(fromConfig *bool, requested bool) *bool {
	if fromConfig != nil {
		return fromConfig
	}
	return &requested
}

func isSet(v goja.Value) bool {
	return v != nil && !goja.IsUndefined(v) && !goja.IsNull(v)
}

func extractBrowserResult(runtime *goja.Runtime, resVal goja.Value) (browser.BrowserResult, error) {
	var out browser.BrowserResult
	if !isSet(resVal) {
		return out, fmt.Errorf("empty evaluation result")
	}
	resObj := resVal.ToObject(runtime)
	if errVal := resObj.Get("error"); isSet(errVal) {
		out.Error = errVal.String()
	}
	bVal := resObj.Get("browser")
	if !isSet(bVal) {
		return out, fmt.Errorf("missing browser in evaluation result")
	}
	bObj := bVal.ToObject(runtime)
	if v := bObj.Get("name"); isSet(v) {
		out.Browser.Name = v.String()
	}
	if v := bObj.Get("appType"); isSet(v) {
		out.Browser.AppType = v.String()
	}
	if v := bObj.Get("profile"); isSet(v) {
		out.Browser.Profile = v.String()
	}
	if v := bObj.Get("url"); isSet(v) {
		out.Browser.URL = v.String()
	}
	if v := bObj.Get("openInBackground"); isSet(v) {
		b := v.ToBoolean()
		out.Browser.OpenInBackground = &b
	}
	if argsVal := bObj.Get("args"); isSet(argsVal) {
		argsObj := argsVal.ToObject(runtime)
		if lenVal := argsObj.Get("length"); isSet(lenVal) {
			n := int(lenVal.ToInteger())
			if n > 0 {
				args := make([]string, n)
				for i := 0; i < n; i++ {
					elem := argsObj.Get(strconv.Itoa(i))
					if isSet(elem) {
						args[i] = elem.String()
					}
				}
				out.Browser.Args = args
			}
		}
	}
	if out.Browser.Args == nil {
		out.Browser.Args = []string{}
	}
	return out, nil
}

func evaluateURL(vm *config.VM, url string, opener *OpenerInfo) (*browser.BrowserConfig, error) {
	// Resolve short URLs before taking the VM lock, since it may hit the network.
	originalURL := url
	resolvedURL, err := shorturl.ResolveURL(url)
	if err != nil {
		slog.Info("Failed to resolve short URL", "error", err, "url", url, "using", resolvedURL)
	}

	var openerBuilder func(*goja.Runtime) goja.Value
	if opener != nil {
		openerBuilder = func(rt *goja.Runtime) goja.Value {
			obj := rt.NewObject()
			_ = obj.Set("name", opener.Name)
			_ = obj.Set("bundleId", opener.BundleID)
			_ = obj.Set("path", opener.Path)
			if opener.WindowTitle != "" {
				_ = obj.Set("windowTitle", opener.WindowTitle)
			}
			return obj
		}
		slog.Debug("Setting opener", "name", opener.Name, "bundleId", opener.BundleID, "path", opener.Path, "windowTitle", opener.WindowTitle)
	} else {
		slog.Debug("No opener detected")
	}

	var jsonHandlers []map[string]interface{}
	var rulesVer uint64
	if vm.IsJSConfig() {
		jsonHandlers, rulesVer = getCachedJSHandlers()
	}

	// Execute and extract browser result under a single VM lock acquisition.
	browserResult, evalErr := evaluateInVM(vm, resolvedURL, originalURL, openerBuilder, rulesVer, jsonHandlers)
	if evalErr != nil {
		return nil, evalErr
	}

	slog.Debug("Final browser options",
		"name", browserResult.Browser.Name,
		"openInBackground", browserResult.Browser.OpenInBackground,
		"profile", browserResult.Browser.Profile,
		"args", browserResult.Browser.Args,
		"appType", browserResult.Browser.AppType,
	)

	var resultErr error
	if browserResult.Error != "" {
		resultErr = fmt.Errorf("%s", browserResult.Error)
	}
	return &browserResult.Browser, resultErr
}

func evaluateInVM(
	vm *config.VM,
	resolvedURL string,
	originalURL string,
	openerBuilder func(*goja.Runtime) goja.Value,
	rulesVer uint64,
	jsonHandlers []map[string]interface{},
) (browser.BrowserResult, error) {
	var out browser.BrowserResult
	var resErr error
	err := vm.Run(func(runtime *goja.Runtime) error {
		resVal, err := vm.CallOpenURLLocked(runtime, resolvedURL, originalURL, openerBuilder, rulesVer, jsonHandlers)
		if err != nil {
			return fmt.Errorf("failed to evaluate URL in config: %v", err)
		}
		out, resErr = extractBrowserResult(runtime, resVal)
		return resErr
	})
	if err != nil {
		return out, err
	}
	return out, nil
}

func defaultBrowserConfig(urlStr string, openInBackground bool) *browser.BrowserConfig {
	bg := openInBackground
	return &browser.BrowserConfig{
		Name:             "com.apple.Safari",
		AppType:          "bundleId",
		OpenInBackground: &bg,
		Args:             []string{},
		URL:              urlStr,
	}
}
