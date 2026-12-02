package browser

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// singletonConnectTimeout bounds socket dial and read/write for Chromium ProcessSingleton.
const singletonIOBudget = 350 * time.Millisecond

// chromiumUserDataDir returns the effective --user-data-dir for a Chromium browser.
// If the user explicitly passed --user-data-dir in custom args, that path is returned.
func chromiumUserDataDir(homeDir string, info *browserInfo, customArgs []string) string {
	for i, arg := range customArgs {
		if val, ok := strings.CutPrefix(arg, "--user-data-dir="); ok && val != "" {
			return val
		}
		if arg == "--user-data-dir" && i+1 < len(customArgs) && customArgs[i+1] != "" {
			return customArgs[i+1]
		}
	}
	if info == nil || info.ConfigDirRelative == "" {
		return ""
	}
	return filepath.Join(homeDir, "Library/Application Support", info.ConfigDirRelative)
}

// parseSingletonLockPID parses "<hostname>-<pid>" from the SingletonLock symlink target
// and verifies that the process is alive on the current host.
func parseSingletonLockPID(lockPath string) (int, bool) {
	target, err := os.Readlink(lockPath)
	if err != nil {
		return 0, false
	}
	idx := strings.LastIndexByte(target, '-')
	if idx < 0 || idx+1 >= len(target) {
		return 0, false
	}
	pid, err := strconv.Atoi(target[idx+1:])
	if err != nil || pid <= 0 {
		return 0, false
	}
	if err := syscall.Kill(pid, 0); err != nil && !errors.Is(err, syscall.EPERM) {
		return 0, false
	}
	return pid, true
}

// resolveChromiumSingleton checks SingletonLock, SingletonSocket, and SingletonCookie
// matching Chromium's ProcessSingletonPosix validation, returning the socket path and PID.
func resolveChromiumSingleton(userDataDir string) (socketPath string, pid int, ok bool) {
	if userDataDir == "" {
		return "", 0, false
	}

	pid, alive := parseSingletonLockPID(filepath.Join(userDataDir, "SingletonLock"))
	if !alive {
		return "", 0, false
	}

	sockLink := filepath.Join(userDataDir, "SingletonSocket")
	sockTarget, err := os.Readlink(sockLink)
	if err != nil || sockTarget == "" {
		return "", 0, false
	}
	if !filepath.IsAbs(sockTarget) {
		sockTarget = filepath.Join(userDataDir, sockTarget)
	}

	dirCookie, err := os.Readlink(filepath.Join(userDataDir, "SingletonCookie"))
	if err != nil || dirCookie == "" {
		return "", 0, false
	}
	sockCookie, err := os.Readlink(filepath.Join(filepath.Dir(sockTarget), "SingletonCookie"))
	if err != nil || sockCookie != dirCookie {
		return "", 0, false
	}

	return sockTarget, pid, true
}

// notifyChromiumSingleton sends command-line args directly over Chromium's ProcessSingleton
// AF_UNIX socket ("START\0<cwd>\0<argv[0]>\0...\0<argv[n]>"), avoiding `open -n` and a
// duplicate Mach-O browser spawn. Returns the host browser PID and true if ACKed.
func notifyChromiumSingleton(userDataDir, appLabel string, args []string) (int, bool) {
	sockPath, pid, ok := resolveChromiumSingleton(userDataDir)
	if !ok {
		return 0, false
	}

	addr := &net.UnixAddr{Name: sockPath, Net: "unix"}
	conn, err := net.DialTimeout("unix", addr.Name, singletonIOBudget)
	if err != nil {
		slog.Debug("SingletonSocket dial failed, falling back", "socket", sockPath, "error", err)
		return 0, false
	}
	defer conn.Close()

	_ = conn.SetDeadline(time.Now().Add(singletonIOBudget))

	// Build Chromium ProcessSingleton payload: "START\0/\0<appLabel>\0<arg1>..."
	var buf bytes.Buffer
	buf.Grow(64 + len(appLabel) + len(args)*32)
	buf.WriteString("START\x00/\x00")
	buf.WriteString(appLabel)
	for _, a := range args {
		buf.WriteByte(0)
		buf.WriteString(a)
	}

	if _, err := conn.Write(buf.Bytes()); err != nil {
		slog.Debug("SingletonSocket write failed, falling back", "error", err)
		return 0, false
	}
	if uc, ok := conn.(*net.UnixConn); ok {
		_ = uc.CloseWrite()
	}

	var resp [16]byte
	n, err := conn.Read(resp[:])
	if err != nil && n == 0 {
		slog.Debug("SingletonSocket read failed, falling back", "error", err)
		return 0, false
	}
	reply := string(bytes.TrimRight(resp[:n], "\x00"))
	if reply != "ACK" {
		slog.Debug("SingletonSocket returned non-ACK, falling back", "reply", reply)
		return 0, false
	}
	return pid, true
}

func tryLaunchChromiumSingleton(config BrowserConfig, matched *browserInfo, profileArgs []string, openInBackground bool) bool {
	if matched == nil || matched.Type != "Chromium" {
		return false
	}
	for _, arg := range config.Args {
		if arg == "--args" {
			return false
		}
	}

	homeDir, err := utilHomeDir()
	if err != nil {
		return false
	}
	userDataDir := chromiumUserDataDir(homeDir, matched, config.Args)
	if userDataDir == "" {
		return false
	}

	launchArgs := make([]string, 0, len(profileArgs)+max(len(config.Args), 1))
	launchArgs = append(launchArgs, profileArgs...)
	if len(config.Args) > 0 {
		launchArgs = append(launchArgs, config.Args...)
	} else if config.URL != "" {
		launchArgs = append(launchArgs, config.URL)
	}

	appLabel := config.Name
	if appLabel == "" {
		appLabel = matched.AppName
	}

	pid, ok := notifyChromiumSingleton(userDataDir, appLabel, launchArgs)
	if !ok {
		return false
	}

	slog.Debug("Notified running Chromium via ProcessSingleton", "pid", pid, "args", launchArgs)
	if !openInBackground {
		activatePID(pid)
	}
	return true
}

func utilHomeDir() (string, error) {
	return getCachedHomeDir()
}

func fmtSingletonCommand(appLabel string, args []string) string {
	return fmt.Sprintf("ProcessSingleton(%s, %v)", appLabel, args)
}
