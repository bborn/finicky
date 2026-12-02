package browser

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"al.essio.dev/pkg/shellescape"
	"finicky/util"
)

//go:embed browsers.json
var browsersJsonData []byte

var (
	browsersOnce     sync.Once
	browsersCache    []browserInfo
	browsersByIdent  map[string]*browserInfo
	localStateMu     sync.RWMutex
	localStateCache  = make(map[string]cachedLocalState)
)

type cachedLocalState struct {
	modTimeNano int64
	size        int64
	nameToPath  map[string]string
	pathToName  map[string]string
	sortedNames []string
}

type BrowserResult struct {
	Browser BrowserConfig `json:"browser"`
	Error   string        `json:"error"`
}

type BrowserConfig struct {
	Name             string   `json:"name"`
	AppType          string   `json:"appType"`
	OpenInBackground *bool    `json:"openInBackground"`
	Profile          string   `json:"profile"`
	Args             []string `json:"args"`
	URL              string   `json:"url"`
}

type browserInfo struct {
	ConfigDirRelative string `json:"config_dir_relative"`
	ID                string `json:"id"`
	AppName           string `json:"app_name"`
	Type              string `json:"type"`
}

func loadBrowsers() {
	browsersOnce.Do(func() {
		var list []browserInfo
		if err := json.Unmarshal(browsersJsonData, &list); err != nil {
			slog.Info("Error parsing browsers.json", "error", err)
			browsersByIdent = map[string]*browserInfo{}
			return
		}
		browsersCache = list
		m := make(map[string]*browserInfo, len(list)*2)
		for i := range browsersCache {
			b := &browsersCache[i]
			if b.ID != "" {
				m[b.ID] = b
			}
			if b.AppName != "" {
				m[b.AppName] = b
			}
		}
		browsersByIdent = m
	})
}

func lookupBrowser(identifier string) *browserInfo {
	loadBrowsers()
	return browsersByIdent[identifier]
}

func getCachedHomeDir() (string, error) {
	return util.UserHomeDir()
}

func LaunchBrowser(config BrowserConfig, dryRun bool, openInBackgroundByDefault bool) error {
	if config.AppType == "none" {
		slog.Info("AppType is 'none', not launching any browser")
		return nil
	}

	slog.Info("Starting browser", "name", config.Name, "url", config.URL)

	var openInBackground bool = openInBackgroundByDefault
	if config.OpenInBackground != nil {
		openInBackground = *config.OpenInBackground
	}

	// Handle browser lookup and profile args
	matchedBrowser, profileArgs, ok := resolveBrowserProfileDetails(config.Name, config.Profile)
	hasCustomArgs := len(config.Args) > 0

	if dryRun {
		openArgs := buildOpenArgs(config, openInBackground, profileArgs, ok, hasCustomArgs)
		cmd := exec.Command("open", openArgs...)
		slog.Debug("Would run command (dry run)", "command", formatCommand(cmd.Path, cmd.Args))
		return nil
	}

	// Fast path: if target is a running Chromium browser, send directly over its
	// ProcessSingleton AF_UNIX socket (<1ms) instead of `open -n` spawning a second
	// Chrome process.
	if tryLaunchChromiumSingleton(config, matchedBrowser, profileArgs, openInBackground) {
		return nil
	}

	// Second fast path: launch/open in-process via NSWorkspace without spawning /usr/bin/open.
	if handled, err := launchViaNSWorkspace(config, matchedBrowser, profileArgs, ok, openInBackground); handled {
		if err != nil {
			return fmt.Errorf("command failed: %v", err)
		}
		return nil
	}

	// Fallback to /usr/bin/open
	openArgs := buildOpenArgs(config, openInBackground, profileArgs, ok, hasCustomArgs)
	cmd := exec.Command("open", openArgs...)
	slog.Debug("Run command", "command", formatCommand(cmd.Path, cmd.Args))

	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}

	if err := cmd.Start(); err != nil {
		return err
	}

	stderrBytes, err := io.ReadAll(stderr)
	if err != nil {
		return fmt.Errorf("error reading stderr: %v", err)
	}

	stdoutBytes, err := io.ReadAll(stdout)
	if err != nil {
		return fmt.Errorf("error reading stdout: %v", err)
	}

	cmdErr := cmd.Wait()

	if len(stderrBytes) > 0 {
		slog.Error("Command returned error", "error", string(stderrBytes))
	}
	if len(stdoutBytes) > 0 {
		slog.Debug("Command returned output", "output", string(stdoutBytes))
	}

	if cmdErr != nil {
		return fmt.Errorf("command failed: %v", cmdErr)
	}

	return nil
}

func buildOpenArgs(config BrowserConfig, openInBackground bool, profileArgs []string, hasProfile bool, hasCustomArgs bool) []string {
	var openArgs []string
	if config.AppType == "bundleId" {
		openArgs = []string{"-b", config.Name}
	} else {
		openArgs = []string{"-a", config.Name}
	}

	if openInBackground {
		openArgs = append(openArgs, "-g")
	}

	// Add -n flag if profile is used (required for profile switching)
	if hasProfile {
		openArgs = append(openArgs, "-n")
	}

	// Add --args if we have profile args or custom args
	if hasProfile || hasCustomArgs {
		if !slices.Contains(config.Args, "--args") {
			openArgs = append(openArgs, "--args")
		}
		if hasProfile {
			openArgs = append(openArgs, profileArgs...)
		}
		if hasCustomArgs {
			openArgs = append(openArgs, config.Args...)
		} else {
			openArgs = append(openArgs, config.URL)
		}
	} else {
		openArgs = append(openArgs, config.URL)
	}
	return openArgs
}

func resolveBrowserProfileArgs(identifier string, profile string) ([]string, bool) {
	_, args, ok := resolveBrowserProfileDetails(identifier, profile)
	return args, ok
}

func resolveBrowserProfileDetails(identifier string, profile string) (*browserInfo, []string, bool) {
	matchedBrowser := lookupBrowser(identifier)
	if matchedBrowser == nil {
		return nil, nil, false
	}

	slog.Debug("Browser found in browsers.json", "identifier", identifier, "type", matchedBrowser.Type)

	if profile != "" {
		switch matchedBrowser.Type {
		case "Chromium":
			homeDir, err := getCachedHomeDir()
			if err != nil {
				slog.Info("Error getting home directory", "error", err)
				return matchedBrowser, nil, false
			}

			localStatePath := filepath.Join(homeDir, "Library/Application Support", matchedBrowser.ConfigDirRelative, "Local State")
			profilePath, ok := parseProfiles(localStatePath, profile)
			if ok {
				return matchedBrowser, []string{"--profile-directory=" + profilePath}, true
			}
		case "Firefox":
			homeDir, err := getCachedHomeDir()
			if err != nil {
				slog.Info("Error getting home directory", "error", err)
				return matchedBrowser, nil, false
			}

			profilesIniPath := filepath.Join(homeDir, "Library/Application Support", matchedBrowser.ConfigDirRelative, "profiles.ini")
			profileName, ok := parseFirefoxProfiles(profilesIniPath, profile)
			if ok {
				return matchedBrowser, []string{"-P", profileName}, true
			}
		default:
			slog.Info("Browser is not a supported browser type, skipping profile detection", "identifier", identifier)
		}
	}

	return matchedBrowser, nil, false
}

func readFirefoxProfileNames(profilesIniPath string) []string {
	data, err := os.ReadFile(profilesIniPath)
	if err != nil {
		slog.Info("Error reading profiles.ini", "path", profilesIniPath, "error", err)
		return []string{}
	}

	names := []string{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if name, ok := strings.CutPrefix(line, "Name="); ok {
			names = append(names, name)
		}
	}
	return names
}

func parseFirefoxProfiles(profilesIniPath string, profile string) (string, bool) {
	names := readFirefoxProfileNames(profilesIniPath)
	for _, name := range names {
		if name == profile {
			return name, true
		}
	}
	slog.Warn("Could not find profile in Firefox profiles.", "Expected profile", profile, "Available profiles", strings.Join(names, ", "))
	return "", false
}

// loadChromiumLocalState loads and caches profile mappings from Chromium's Local State JSON,
// invalidating automatically when the file's mtime or size changes.
func loadChromiumLocalState(localStatePath string) (cachedLocalState, bool) {
	stat, err := os.Stat(localStatePath)
	if err != nil {
		slog.Info("Error reading Local State file", "path", localStatePath, "error", err)
		return cachedLocalState{}, false
	}

	modNano := stat.ModTime().UnixNano()
	size := stat.Size()

	localStateMu.RLock()
	cached, ok := localStateCache[localStatePath]
	localStateMu.RUnlock()
	if ok && cached.modTimeNano == modNano && cached.size == size {
		return cached, true
	}

	data, err := os.ReadFile(localStatePath)
	if err != nil {
		slog.Info("Error reading Local State file", "path", localStatePath, "error", err)
		return cachedLocalState{}, false
	}

	var parsed struct {
		Profile struct {
			InfoCache map[string]struct {
				Name string `json:"name"`
			} `json:"info_cache"`
		} `json:"profile"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		slog.Info("Error parsing Local State JSON", "error", err)
		return cachedLocalState{}, false
	}
	if parsed.Profile.InfoCache == nil {
		slog.Info("Could not find info_cache in profile section")
		return cachedLocalState{}, false
	}

	nameToPath := make(map[string]string, len(parsed.Profile.InfoCache))
	pathToName := make(map[string]string, len(parsed.Profile.InfoCache))
	sortedNames := make([]string, 0, len(parsed.Profile.InfoCache))
	for profilePath, info := range parsed.Profile.InfoCache {
		if info.Name != "" {
			if _, exists := nameToPath[info.Name]; !exists {
				nameToPath[info.Name] = profilePath
			}
			pathToName[profilePath] = info.Name
			sortedNames = append(sortedNames, info.Name)
		}
	}
	slices.Sort(sortedNames)

	entry := cachedLocalState{
		modTimeNano: modNano,
		size:        size,
		nameToPath:  nameToPath,
		pathToName:  pathToName,
		sortedNames: sortedNames,
	}

	localStateMu.Lock()
	localStateCache[localStatePath] = entry
	localStateMu.Unlock()
	return entry, true
}

func getAllChromiumProfiles(localStatePath string) []string {
	cached, ok := loadChromiumLocalState(localStatePath)
	if !ok {
		return []string{}
	}
	return append([]string(nil), cached.sortedNames...)
}

func parseProfiles(localStatePath string, profile string) (string, bool) {
	cached, ok := loadChromiumLocalState(localStatePath)
	if !ok {
		return "", false
	}

	if profilePath, found := cached.nameToPath[profile]; found {
		slog.Info("Found profile by name", "name", profile, "path", profilePath)
		return profilePath, true
	}

	// If we didn't find the profile, try to find it by profile folder name
	slog.Debug("Could not find profile in browser profiles, trying to find by profile path", "profile", profile)
	if name, found := cached.pathToName[profile]; found {
		slog.Warn("Found profile using profile path", "path", profile, "name", name, "suggestion", "Please use the profile name instead")
		return profile, true
	}

	slog.Warn("Could not find profile in browser profiles.", "Expected profile", profile, "Available profiles", strings.Join(cached.sortedNames, ", "))
	return "", false
}

// GetProfilesForBrowser returns available profile names for a given browser app name or bundle ID.
// Returns empty slice if browser not in browsers.json, not supported, or profile files are unreadable.
func GetProfilesForBrowser(identifier string) []string {
	matchedBrowser := lookupBrowser(identifier)
	if matchedBrowser == nil {
		return []string{}
	}

	homeDir, err := getCachedHomeDir()
	if err != nil {
		slog.Info("Error getting home directory", "error", err)
		return []string{}
	}

	switch matchedBrowser.Type {
	case "Chromium":
		localStatePath := filepath.Join(homeDir, "Library/Application Support", matchedBrowser.ConfigDirRelative, "Local State")
		return getAllChromiumProfiles(localStatePath)
	case "Firefox":
		profilesIniPath := filepath.Join(homeDir, "Library/Application Support", matchedBrowser.ConfigDirRelative, "profiles.ini")
		return readFirefoxProfileNames(profilesIniPath)
	default:
		return []string{}
	}
}

// formatCommand returns a properly shell-escaped string representation of the command
func formatCommand(path string, args []string) string {
	if len(args) == 0 {
		return shellescape.Quote(path)
	}

	quotedArgs := make([]string, len(args))
	for i, arg := range args {
		quotedArgs[i] = shellescape.Quote(arg)
	}

	return strings.Join(quotedArgs, " ")
}
