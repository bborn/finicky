package browser

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestLocalStateCacheAndInvalidation(t *testing.T) {
	tmp := t.TempDir()
	localState := filepath.Join(tmp, "Local State")

	writeState := func(profileName, profileDir string) {
		content := fmt.Sprintf(`{"profile":{"info_cache":{%q:{"name":%q}}}}`, profileDir, profileName)
		if err := os.WriteFile(localState, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	writeState("Work", "Profile 5")
	got, ok := parseProfiles(localState, "Work")
	if !ok || got != "Profile 5" {
		t.Fatalf("got (%q, %v), want (%q, true)", got, ok, "Profile 5")
	}

	// Update file with new mtime + size -> cache must invalidate
	future := time.Now().Add(2 * time.Second)
	writeState("PersonalPlus", "Profile 9")
	if err := os.Chtimes(localState, future, future); err != nil {
		t.Fatal(err)
	}

	got, ok = parseProfiles(localState, "PersonalPlus")
	if !ok || got != "Profile 9" {
		t.Fatalf("after update got (%q, %v), want (%q, true)", got, ok, "Profile 9")
	}
}

func TestNotifyChromiumSingleton(t *testing.T) {
	userDataDir := t.TempDir()
	sockDir, err := os.MkdirTemp("/tmp", "fk-sock-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "SingletonSocket")

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	cookie := "9876543210"
	if err := os.Symlink(sockPath, filepath.Join(userDataDir, "SingletonSocket")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cookie, filepath.Join(userDataDir, "SingletonCookie")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(cookie, filepath.Join(sockDir, "SingletonCookie")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fmt.Sprintf("localhost-%d", os.Getpid()), filepath.Join(userDataDir, "SingletonLock")); err != nil {
		t.Fatal(err)
	}

	var received atomic.Value
	replyToken := "ACK"
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			buf := make([]byte, 4096)
			n, _ := c.Read(buf)
			received.Store(string(buf[:n]))
			_, _ = c.Write([]byte(replyToken))
			_ = c.Close()
		}
	}()

	pid, ok := notifyChromiumSingleton(userDataDir, "Google Chrome", []string{"--profile-directory=Profile 2", "https://example.com"})
	if !ok || pid != os.Getpid() {
		t.Fatalf("notifyChromiumSingleton = (%d, %v), want (%d, true)", pid, ok, os.Getpid())
	}
	wantPayload := "START\x00/\x00Google Chrome\x00--profile-directory=Profile 2\x00https://example.com"
	if gotPayload, _ := received.Load().(string); gotPayload != wantPayload {
		t.Fatalf("payload = %q, want %q", gotPayload, wantPayload)
	}

	// Non-ACK (SHUTDOWN) must cause fallback (ok == false)
	replyToken = "SHUTDOWN"
	if _, ok := notifyChromiumSingleton(userDataDir, "Google Chrome", []string{"https://example.com"}); ok {
		t.Fatal("expected false on SHUTDOWN reply")
	}

	// Cookie mismatch must be rejected without connecting
	_ = os.Remove(filepath.Join(sockDir, "SingletonCookie"))
	_ = os.Symlink("wrong-cookie", filepath.Join(sockDir, "SingletonCookie"))
	if _, ok := notifyChromiumSingleton(userDataDir, "Google Chrome", []string{"https://example.com"}); ok {
		t.Fatal("expected false on cookie mismatch")
	}

	_ = ln.Close()
	<-done
}
