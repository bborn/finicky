package resolver_test

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"finicky/config"
	. "finicky/resolver"
)

func perfStats(name string, samples []time.Duration) {
	cp := append([]time.Duration(nil), samples...)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	n := len(cp)
	var sum time.Duration
	for _, s := range cp {
		sum += s
	}
	p50 := cp[n/2]
	p95 := cp[(n*95)/100]
	p99 := cp[(n*99)/100]
	fmt.Printf("BENCH %-36s n=%-3d min=%7.3fms p50=%7.3fms p95=%7.3fms p99=%7.3fms max=%7.3fms mean=%7.3fms\n",
		name, n,
		float64(cp[0].Microseconds())/1000.0,
		float64(p50.Microseconds())/1000.0,
		float64(p95.Microseconds())/1000.0,
		float64(p99.Microseconds())/1000.0,
		float64(cp[n-1].Microseconds())/1000.0,
		float64(sum.Microseconds())/float64(n)/1000.0,
	)
}

func TestPerfResolveURL_BrunoConfig(t *testing.T) {
	if os.Getenv("FINICKY_BENCH") != "1" {
		t.Skip("set FINICKY_BENCH=1 to run performance benchmarks")
	}

	cfgSrc := os.Getenv("FINICKY_BENCH_CONFIG")
	if cfgSrc == "" {
		home, _ := os.UserHomeDir()
		cfgSrc = filepath.Join(home, ".finicky.js")
	}
	cfgBytes, err := os.ReadFile(cfgSrc)
	if err != nil {
		t.Fatalf("failed to read %s: %v", cfgSrc, err)
	}
	apiBytes := apiContent(t)
	plistPath, _ := filepath.Abs(filepath.Join("..", "..", "assets", "Info.plist"))
	t.Setenv("BUNDLE_PATH", plistPath)

	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("CFFIXED_USER_HOME", tmpHome)
	_ = os.MkdirAll(filepath.Join(tmpHome, "Library", "Caches"), 0755)

	cfgCopy := filepath.Join(tmpHome, ".finicky.js")
	if err := os.WriteFile(cfgCopy, cfgBytes, 0644); err != nil {
		t.Fatal(err)
	}

	cfw, err := config.NewConfigFileWatcher(cfgCopy, "finickyConfig", make(chan struct{}, 1))
	if err != nil {
		t.Fatal(err)
	}
	defer cfw.TearDown()

	bundlePath, _, err := cfw.BundleConfig()
	if err != nil {
		t.Fatal(err)
	}
	vm, err := config.New(apiBytes, "finickyConfig", bundlePath)
	if err != nil {
		t.Fatal(err)
	}

	opener := &OpenerInfo{
		Name:     "bb",
		BundleID: "dev.bb.desktop",
		Path:     "/Applications/bb.app",
	}

	cases := []struct {
		label       string
		url         string
		wantProfile string
	}{
		{"top-rule(x.com)", "https://x.com/bradgessler/status/2127982519668945337", "Personal"},
		{"mid-rule(influencekit)", "https://github.com/bborn/influencekit", "InfluenceKit"},
		{"late-rule(offerlab)", "https://app.offerlab.com/dashboard", "OfferLab"},
		{"worst-default(gmail)", "https://mail.google.com/mail/u/0/#inbox", "Personal"},
	}

	// Measure very first cold ResolveURL
	tCold := time.Now()
	resCold, err := ResolveURL(vm, cases[0].url, opener, false)
	coldDur := time.Since(tCold)
	if err != nil || resCold.Profile != cases[0].wantProfile {
		t.Fatalf("cold ResolveURL failed: res=%+v err=%v", resCold, err)
	}
	fmt.Printf("BENCH %-36s n=1   val=%7.3fms\n", "resolver.ResolveURL(cold-first)", float64(coldDur.Microseconds())/1000.0)

	// Measure per-class warm latency
	const iters = 100
	allSamples := make([]time.Duration, 0, iters*len(cases))
	for _, tc := range cases {
		samples := make([]time.Duration, 0, iters)
		for i := 0; i < iters; i++ {
			t0 := time.Now()
			res, err := ResolveURL(vm, tc.url, opener, false)
			dt := time.Since(t0)
			if err != nil {
				t.Fatalf("%s iter %d error: %v", tc.label, i, err)
			}
			if res.Name != "Google Chrome" || res.Profile != tc.wantProfile {
				t.Fatalf("%s got (%q, %q), want (%q, %q)", tc.label, res.Name, res.Profile, "Google Chrome", tc.wantProfile)
			}
			samples = append(samples, dt)
			allSamples = append(allSamples, dt)
		}
		perfStats("ResolveURL/"+tc.label, samples)
	}
	perfStats("ResolveURL/ALL-MIXED", allSamples)
}
