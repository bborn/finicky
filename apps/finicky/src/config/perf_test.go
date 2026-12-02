package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"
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

func TestPerfConfigPipeline(t *testing.T) {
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
	apiBytes, err := os.ReadFile("../assets/finickyConfigAPI.js")
	if err != nil {
		t.Fatalf("failed to read finickyConfigAPI.js: %v", err)
	}
	plistPath, _ := filepath.Abs(filepath.Join("..", "..", "assets", "Info.plist"))
	t.Setenv("BUNDLE_PATH", plistPath)

	// Isolate home & cache dirs so we never touch Bruno's live ~/Library/Caches/Finicky.
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("CFFIXED_USER_HOME", tmpHome)

	cfgCopy := filepath.Join(tmpHome, ".finicky.js")
	if err := os.WriteFile(cfgCopy, cfgBytes, 0644); err != nil {
		t.Fatal(err)
	}

	// 1. Cold BundleConfig (cache miss, repeats with fresh cache dir per iter)
	const coldIters = 5
	coldBundleSamples := make([]time.Duration, 0, coldIters)
	var lastBundlePath string
	for i := 0; i < coldIters; i++ {
		iterHome := filepath.Join(tmpHome, fmt.Sprintf("cold-%d", i))
		_ = os.MkdirAll(filepath.Join(iterHome, "Library", "Caches"), 0755)
		os.Setenv("HOME", iterHome)
		os.Setenv("CFFIXED_USER_HOME", iterHome)

		cfw, err := NewConfigFileWatcher(cfgCopy, "finickyConfig", make(chan struct{}, 1))
		if err != nil {
			t.Fatal(err)
		}
		t0 := time.Now()
		bp, _, err := cfw.BundleConfig()
		dt := time.Since(t0)
		cfw.TearDown()
		if err != nil {
			t.Fatal(err)
		}
		lastBundlePath = bp
		coldBundleSamples = append(coldBundleSamples, dt)
	}
	perfStats("config.BundleConfig(cold)", coldBundleSamples)

	// Restore tmpHome for warm test
	os.Setenv("HOME", tmpHome)
	os.Setenv("CFFIXED_USER_HOME", tmpHome)
	_ = os.MkdirAll(filepath.Join(tmpHome, "Library", "Caches"), 0755)

	cfwWarm, err := NewConfigFileWatcher(cfgCopy, "finickyConfig", make(chan struct{}, 1))
	if err != nil {
		t.Fatal(err)
	}
	defer cfwWarm.TearDown()
	bpWarm, _, err := cfwWarm.BundleConfig()
	if err != nil {
		t.Fatal(err)
	}
	lastBundlePath = bpWarm

	// 2. Warm BundleConfig (cache hit)
	const warmIters = 50
	warmBundleSamples := make([]time.Duration, 0, warmIters)
	for i := 0; i < warmIters; i++ {
		t0 := time.Now()
		_, _, err := cfwWarm.BundleConfig()
		dt := time.Since(t0)
		if err != nil {
			t.Fatal(err)
		}
		warmBundleSamples = append(warmBundleSamples, dt)
	}
	perfStats("config.BundleConfig(warm)", warmBundleSamples)

	// 3. VM Init + API script + Config eval + Validate + GetConfigState + GetAllConfigOptions
	const vmIters = 20
	vmSamples := make([]time.Duration, 0, vmIters)
	for i := 0; i < vmIters; i++ {
		t0 := time.Now()
		vm, err := New(apiBytes, "finickyConfig", lastBundlePath)
		if err != nil {
			t.Fatal(err)
		}
		_ = vm.GetConfigState()
		_ = vm.GetAllConfigOptions()
		dt := time.Since(t0)
		vmSamples = append(vmSamples, dt)
	}
	perfStats("config.VM.New+State+Opts", vmSamples)
}
