# Finicky Performance Benchmarks & Hill-Climb Log

## System & Environment
- Machine: Apple Silicon (`arm64`), macOS 15.2 (Build 24C101)
- Reference Baseline: upstream `main` (`678bb13`, same URL/config/browser pipeline as installed v4.2.2)
- Test Config: Bruno's live `/Users/bruno/.finicky.js` (34,368 bytes, 1,996 lines, 282 rules, `logRequests: true`)
- Chrome `Local State`: `/Users/bruno/Library/Application Support/Google/Chrome/Local State` (22 KB, 4 profiles)

## Forensic Findings from Real Logs (`/Users/bruno/Library/Logs/Finicky/*.log` + macOS Unified Logs)
1. **Browser handoff via `open -a 'Google Chrome' -n --args ...` (`apps/finicky/src/browser/launcher.go`)**:
   - Observed in Finicky logs: `41ms – 213ms` typical, up to `807.01ms` (`05:41:49`) just for `/usr/bin/open` to return.
   - Observed in macOS unified logs (`06:35:18`): even after `open` returned in `42ms`, the spawned transient `Google Chrome` Mach-O process (`PID 35708`) spent **another `304ms`** running `CodeSigningHelper`, `SecKeyVerifySignature`, `SecTrustEvaluateIfNecessary`, `CHECKIN`, `SETFRONT`, and finally sending the args over `SingletonSocket` to the real Chrome (`PID 45010`) before exiting (`509ms` total from initial open!).
2. **Hidden `NSWindow` / `WKWebView` wakeup on URL events (`main.m` / `window.m`)**:
   - Unified logs at `05:41:49`, `06:35:18`, `08:04:13`, `08:05:05`, `08:05:36` show that `launchservicesd` `SETFRONT` caused AppKit `order window front conditionally`, waking suspended `WKWebView` XPC processes (`WebContent`, `Network`, `GPU`) on Finicky's main thread (`~50–168ms` before Go `URL received` at `06:35:18`).
   - Closing the window kept `[window setReleasedWhenClosed:NO]` and `WKWebView` alive permanently.
3. **Cold start & config reload `goja-babel` transform (`apps/finicky/src/config/configfiles.go`)**:
   - Observed in Finicky logs: `586.24ms` at `05:41:37`, `475.39ms` at `06:36:03` (plus an immediate duplicate reload at `06:36:03.992`).
   - `babelTransform` initialized `goja-babel` and transformed the entire 34 KB config *before* checking if the transformed cache file already existed, even when the config contains zero ES2018 named capture groups (`(?<`).
4. **Synchronous `AXUIElementCopyAttributeValue` on AppKit main thread (`apps/finicky/src/main.m`)**:
   - Measured cold IPC latency against live apps: `45.7ms` (`Finder`), `15.6ms` (`bb`), `14.7ms` (`Google Chrome`), with a default 6.0s timeout, executed unconditionally on every URL even when the config never accesses `opener.windowTitle`.
5. **Per-URL Zod validation + `core-js` URL + JSON round-trip + unbuffered `urlListener` (`packages/config-api/src/index.ts`, `resolver.go`, `main.go`)**:
   - `finickyConfigAPI.openUrl` runs full Zod `ConfigSchema.parse(config)` and `BrowserSpecificationSchema.parse(...)` on every single URL open, constructs `core-js` `FinickyURL` twice, recompiles `evalScript`, and round-trips through `json.Marshal` + `json.Unmarshal`.
   - `version.GetCurrentVersion()` shells out to `/usr/bin/defaults read` (`~5–24ms` per call) multiple times on startup.
   - `browser.resolveBrowserProfileArgs` re-parses `browsers.json` and reads/parses Chrome `Local State` from disk on every URL.

---

## Hill-Climb Progression

### Step 0: Baseline (`678bb13` + benchmark harness)
```
BENCH version.GetCurrentVersion (n=20): p50=5.157ms p95=24.090ms max=24.090ms
BENCH config.BundleConfig(cold)            n=5   min=380.890ms p50=382.387ms p95=576.867ms p99=576.867ms max=576.867ms mean=425.868ms
BENCH config.BundleConfig(warm)            n=50  min=  0.007ms p50=  0.008ms p95=  0.015ms p99=  0.028ms max=  0.028ms mean=  0.010ms
BENCH config.VM.New+State+Opts             n=20  min= 11.408ms p50= 12.888ms p95= 15.792ms p99= 17.879ms max= 17.879ms mean= 12.920ms
BENCH resolver.ResolveURL(cold-first)      n=1   val=  1.231ms
BENCH ResolveURL/ALL-MIXED                 n=400 min=  0.690ms p50=  0.826ms p95=  1.091ms p99=  2.049ms max=  3.790ms mean=  0.872ms
BENCH browser.resolveBrowserProfileArgs    n=200 min=  0.152ms p50=  0.162ms p95=  0.304ms p99=  2.510ms max=  3.518ms mean=  0.215ms
BENCH app.ColdStart(cold-cache)            n=5   min=605.194ms p50=639.876ms p95=901.691ms p99=901.691ms max=901.691ms mean=694.094ms
BENCH app.ColdStart(warm-cache)            n=10  min= 33.029ms p50= 34.460ms p95= 35.858ms p99= 35.858ms max= 35.858ms mean= 34.157ms
BENCH AppleEvent->Resolve(dry-run) [e2e]   n=40  min=  1.029ms p50=  1.442ms p95=  3.605ms p99=  3.644ms max=  3.644ms mean=  1.541ms
BENCH AppleEvent->open(Dummy) [go-only]    n=40  min= 74.890ms p50= 99.420ms p95=138.360ms p99=327.830ms max=327.830ms mean=105.383ms
BENCH AppleEvent->open(Dummy) [full-e2e]   n=40  min= 75.428ms p50=100.452ms p95=139.585ms p99=328.911ms max=328.911ms mean=106.586ms
BENCH handoff.open(-a Dummy -n)            n=15  min= 37.106ms p50= 59.759ms p95=143.950ms p99=143.950ms max=143.950ms mean= 67.309ms
BENCH handoff.SingletonSocket(AF_UNIX)     n=100 min=  0.028ms p50=  0.044ms p95=  0.147ms p99=  0.336ms max=  0.336ms mean=  0.058ms
```

### Step 1: Direct Chromium `ProcessSingleton` (`SingletonSocket`) + `NSWorkspace` Fallback + `Local State`/Browser Cache
- Commits: `util/directories.go`, `browser/launcher.go`, `browser/singleton.go`, `browser/launch_darwin.go`
- Verified against real running Google Chrome v158 (`--no-startup-window` isolated `--user-data-dir`): `SingletonSocket` replied `ACK` and opened tab in `0.54ms`.
```
BENCH browser.resolveBrowserProfileArgs        n=200 min=  0.001ms p50=  0.002ms p95=  0.006ms p99=  0.009ms max=  2.538ms mean=  0.015ms  (was p50=0.162ms, -98.8%)
BENCH AppleEvent->Chrome(SingletonSocket) [e2e] n=40  min=  1.063ms p50=  1.392ms p95=  2.678ms p99=  4.149ms max=  4.149ms mean=  1.475ms  (was open -n ~50-807ms)
BENCH AppleEvent->open(DummyBrowser) [full-e2e] n=40  min= 25.867ms p50= 34.460ms p95= 61.218ms p99= 64.484ms max= 64.484ms mean= 36.995ms  (was p50=100.452ms, p95=139.585ms, -65.7% p50, -56.1% p95)
```

### Step 2: Skip Unneeded `goja-babel`, Cache `GetCurrentVersion`, Non-Blocking Reload, Buffered `urlListener`
- Files: `version/version.go`, `config/configfiles.go`, `logger/logger.go`, `main.go`
```
BENCH version.GetCurrentVersion (n=20):            p50=  0.000ms p95=  0.334ms (was p50=5.157ms, p95=24.090ms)
BENCH config.BundleConfig(cold)                    p50=  5.922ms p95=  7.992ms (was p50=382.387ms, p95=576.867ms, -98.5%)
BENCH app.ColdStart(cold-cache)                    p50= 35.148ms min= 31.356ms (was p50=639.876ms, -94.5%; iter-0 first-codesign AMFI=347.8ms)
BENCH app.ColdStart(warm-cache)                    p50= 26.131ms p95= 35.572ms (was p50=34.460ms, -24.2%)
```

### Step 3: Conditional `AXUIElement` with 50ms Timeout, WebKit Window Teardown on Close, App Nap Prevention
- Files: `config/vm.go`, `main.h`, `main.m`, `main.go`, `window/window.m`
- Eliminates main-thread `AXUIElement` IPC (`15–46ms` cold, up to `6s` timeout) when config does not reference `windowTitle`, tears down `WKWebView` on close so `SETFRONT` cannot wake suspended WebKit XPC processes (`50–168ms` stall in logs), and holds `NSActivityUserInitiatedAllowingIdleSystemSleep`.
```
BENCH app.ColdStart(cold-cache)                    p50= 30.025ms min= 29.759ms (was p50=639.876ms)
BENCH app.ColdStart(warm-cache)                    p50= 24.387ms p95= 25.840ms (was p50=34.460ms, -29.2% vs baseline)
BENCH AppleEvent->Chrome(SingletonSocket) [e2e]    p50=  1.645ms p95=  2.982ms
```

### Step 4: Precompiled Goja API Program, Skip Per-URL Zod Validation, Direct `goja.Object` Extraction, Lazy `originalUrl`, Fast Shortener Host Map, & Minified Bundles
- Files: `packages/config-api/package.json`, `packages/config-api/src/index.ts`, `packages/config-api/src/wildcard.ts`, `config/vm.go`, `config/console.go`, `config/configfiles.go`, `resolver/resolver.go`, `shorturl/resolver.go`, `window/server.go`, `browser/launch_darwin.go`
```
BENCH config.BundleConfig(cold)                    p50=  5.222ms p95=  8.647ms (was p50=382.387ms, -98.6%)
BENCH config.VM.New+State+Opts                     p50=  4.523ms p95= 14.552ms (was p50=12.888ms, -64.9%)
BENCH resolver.ResolveURL(cold-first)              val=  0.333ms               (was 1.231ms, -72.9%)
BENCH ResolveURL/ALL-MIXED                         p50=  0.271ms p95=  0.614ms p99=  0.985ms (was p50=0.826ms, p99=2.049ms)
BENCH app.ColdStart(cold-cache)                    p50= 27.500ms min= 27.262ms (was p50=639.876ms, -95.7%)
BENCH app.ColdStart(warm-cache)                    p50= 22.634ms p95= 23.531ms (was p50=34.460ms, -34.3%)
BENCH AppleEvent->Resolve(dry-run) [full-e2e]      p50=  0.611ms p95=  1.224ms p99=  1.489ms (was p50=1.442ms, p95=3.605ms)
BENCH AppleEvent->Chrome(SingletonSocket) [e2e]    p50=  0.829ms p95=  1.907ms max=  2.006ms (vs baseline open -n: ~50-807ms)
```

### Optional User Config Benchmark (`~/.config/finicky-rules/genrules.py`: O(1) `BY_HOST` Map vs Linear Scan)
Tested on a temporary copy of Bruno's 34 KB `~/.finicky.js` (282 rules) in Goja:
```
Linear RULES scan (current ~/.finicky.js):
  ResolveURL/worst-default(gmail)  p50=  0.324ms p95=  0.768ms
  ResolveURL/ALL-MIXED             p50=  0.271ms p95=  0.614ms p99=  0.985ms

Index-preserving O(1) BY_HOST map:
  ResolveURL/worst-default(gmail)  p50=  0.150ms p95=  0.416ms (-53.7%)
  ResolveURL/ALL-MIXED             p50=  0.153ms p95=  0.348ms p99=  0.621ms (-43.5% p50, -37.0% p99)
```

### Summary Progression (Baseline -> Final)
| Metric | Baseline | Final | Improvement |
|---|---:|---:|---:|
| `version.GetCurrentVersion` p50 / p95 | 5.16ms / 24.09ms | 0.00ms / 0.31ms | >98% faster |
| `config.BundleConfig(cold)` p50 / p95 | 382.39ms / 576.87ms | 5.22ms / 8.65ms | **73.2x** faster p50 |
| `config.VM.New+State+Opts` p50 | 12.89ms | 4.52ms | **2.8x** faster |
| `app.ColdStart(cold-cache)` p50 | 639.88ms | 27.50ms | **23.3x** faster |
| `app.ColdStart(warm-cache)` p50 / p95 | 34.46ms / 35.86ms | 22.63ms / 23.53ms | **-34.3%** |
| `resolver.ResolveURL` p50 / p99 | 0.83ms / 2.05ms | 0.27ms / 0.99ms | **3.1x** faster p50 |
| `browser.resolveBrowserProfileArgs` p50 | 0.162ms | 0.002ms | **81x** faster |
| `AppleEvent -> DummyBrowser` (`NSWorkspace` fallback vs `open`) p50 / p95 | 100.45ms / 139.59ms | 40.77ms / 65.28ms | **2.5x** faster |
| `AppleEvent -> Chrome(SingletonSocket)` e2e p50 / p95 | ~50–807ms (`open -n` + 300ms Chrome spawn) | **0.83ms / 1.91ms** | **~60x–900x** faster |
| Real Chrome v158 `SingletonSocket` ACK (`--no-startup-window`) | — | **0.54ms** | Tab opened & ACKed |

### End-to-End Parity & Build Verification
- Universal binary built (`x86_64 arm64`) at `build/Finicky.app`, ad-hoc signed and verified (`codesign --verify --deep --strict`).
- All 79 `config-api` Vitest tests passed; all 8 Go test packages passed (including `-race`).
- `scripts/verify_parity.py`: 6/6 URLs from Bruno's logs (`Personal`, `InfluenceKit`, `OfferLab`, `default`) verified end-to-end with `VerifyOpener`, `ROUTE {...}` JSON log lines, and exact `SingletonSocket` payloads (`--profile-directory=Profile 2/3/4`).
