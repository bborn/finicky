package browser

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

func TestPerfResolveBrowserProfileArgs(t *testing.T) {
	if os.Getenv("FINICKY_BENCH") != "1" {
		t.Skip("set FINICKY_BENCH=1 to run performance benchmarks")
	}

	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	localState := filepath.Join(home, "Library/Application Support/Google/Chrome/Local State")
	if _, err := os.Stat(localState); err != nil {
		t.Skipf("Chrome Local State not present: %v", err)
	}

	profiles := []struct {
		name string
		want string
	}{
		{"Personal", "--profile-directory=Profile 2"},
		{"InfluenceKit", "--profile-directory=Profile 3"},
		{"OfferLab", "--profile-directory=Profile 4"},
	}

	const iters = 200
	samples := make([]time.Duration, 0, iters)
	for i := 0; i < iters; i++ {
		p := profiles[i%len(profiles)]
		t0 := time.Now()
		args, ok := resolveBrowserProfileArgs("Google Chrome", p.name)
		dt := time.Since(t0)
		if !ok || len(args) != 1 || args[0] != p.want {
			t.Fatalf("resolveBrowserProfileArgs(%q) = (%v, %v), want %q", p.name, args, ok, p.want)
		}
		samples = append(samples, dt)
	}
	perfStats("browser.resolveBrowserProfileArgs", samples)
}
