package version

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

func TestPerfGetCurrentVersion(t *testing.T) {
	if os.Getenv("FINICKY_BENCH") != "1" {
		t.Skip("set FINICKY_BENCH=1 to run performance benchmarks")
	}

	plistPath, err := filepath.Abs(filepath.Join("..", "..", "assets", "Info.plist"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BUNDLE_PATH", plistPath)

	const iters = 20
	samples := make([]time.Duration, 0, iters)
	for i := 0; i < iters; i++ {
		t0 := time.Now()
		v := GetCurrentVersion()
		dt := time.Since(t0)
		if v == "" {
			t.Fatal("empty version")
		}
		samples = append(samples, dt)
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	fmt.Printf("BENCH version.GetCurrentVersion (n=%d): p50=%.3fms p95=%.3fms max=%.3fms\n",
		iters,
		float64(samples[iters/2].Microseconds())/1000.0,
		float64(samples[(iters*95)/100].Microseconds())/1000.0,
		float64(samples[iters-1].Microseconds())/1000.0,
	)
}
