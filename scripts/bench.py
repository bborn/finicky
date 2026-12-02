#!/usr/bin/env python3
"""Repeatable Finicky performance benchmark suite.
Safely isolates HOME, CFFIXED_USER_HOME, bundle ID, and browser targets so
neither Bruno's live /Applications/Finicky.app nor his live Chrome session is touched.
"""
import os
import plistlib
import re
import shutil
import socket
import statistics
import subprocess
import sys
import tempfile
import threading
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
APP_SRC = ROOT / "apps" / "finicky" / "build" / "Finicky.app"
BRUNO_CONFIG = Path("/Users/bruno/.finicky.js")
GO_BIN = "/opt/homebrew/bin/go" if os.path.exists("/opt/homebrew/bin/go") else "go"


def pct(vals, p):
    s = sorted(vals)
    idx = min(len(s) - 1, int(len(s) * p / 100.0))
    return s[idx]


def fmt_stats(label, vals_ms):
    print(
        f"BENCH {label:<40} n={len(vals_ms):<3} "
        f"min={min(vals_ms):7.3f}ms p50={pct(vals_ms, 50):7.3f}ms "
        f"p95={pct(vals_ms, 95):7.3f}ms p99={pct(vals_ms, 99):7.3f}ms "
        f"max={max(vals_ms):7.3f}ms mean={statistics.mean(vals_ms):7.3f}ms"
    )


def run_go_benchmarks():
    print("\n=== 1. Go Package Microbenchmarks (Bruno's real ~/.finicky.js + Local State) ===")
    env = dict(os.environ)
    env["FINICKY_BENCH"] = "1"
    env["FINICKY_BENCH_CONFIG"] = str(BRUNO_CONFIG)
    env["CGO_LDFLAGS"] = "-Wl,-undefined,dynamic_lookup"
    cmd = [
        GO_BIN,
        "test",
        "-v",
        "-count=1",
        "-run",
        "TestPerf",
        "./version",
        "./config",
        "./resolver",
        "./browser",
    ]
    res = subprocess.run(cmd, cwd=ROOT / "apps" / "finicky" / "src", env=env, text=True, capture_output=True)
    for line in res.stdout.splitlines():
        if line.startswith("BENCH "):
            print(line)
    if res.returncode != 0:
        print(res.stdout)
        print(res.stderr, file=sys.stderr)
        sys.exit(res.returncode)


def make_isolated_app(tmp_dir: Path) -> Path:
    bench_app = tmp_dir / "Finicky-Bench.app"
    shutil.copytree(APP_SRC, bench_app)
    plist_path = bench_app / "Contents" / "Info.plist"
    with open(plist_path, "rb") as f:
        pl = plistlib.load(f)
    pl["CFBundleIdentifier"] = "se.johnste.finicky.bench"
    pl["CFBundleName"] = "FinickyBench"
    pl["CFBundleDisplayName"] = "FinickyBench"
    with open(plist_path, "wb") as f:
        plistlib.dump(pl, f)
    subprocess.run(["codesign", "--force", "--deep", "--sign", "-", str(bench_app)], check=True, capture_output=True)
    return bench_app


def make_dummy_browser_app(tmp_dir: Path) -> Path:
    dummy = tmp_dir / "DummyBrowser.app"
    macos = dummy / "Contents" / "MacOS"
    macos.mkdir(parents=True)
    src = tmp_dir / "dummy.c"
    src.write_text("#include <stdlib.h>\nint main(int argc, char** argv) { return 0; }\n")
    exe = macos / "DummyBrowser"
    subprocess.run(["clang", "-O2", str(src), "-o", str(exe)], check=True)
    plist = {
        "CFBundleExecutable": "DummyBrowser",
        "CFBundleIdentifier": "se.johnste.finicky.dummybrowser",
        "CFBundleName": "DummyBrowser",
        "CFBundlePackageType": "APPL",
        "CFBundleVersion": "1.0",
        "LSBackgroundOnly": True,
    }
    with open(dummy / "Contents" / "Info.plist", "wb") as f:
        plistlib.dump(plist, f)
    subprocess.run(["codesign", "--force", "--deep", "--sign", "-", str(dummy)], check=True, capture_output=True)
    return dummy


def measure_cold_start(bench_app: Path, tmp_dir: Path):
    print("\n=== 2. Real App Cold Startup -> Ready ('Listening for events...') ===")
    exe = bench_app / "Contents" / "MacOS" / "Finicky"
    cfg_copy = tmp_dir / "bench-finicky.js"
    shutil.copy2(BRUNO_CONFIG, cfg_copy)

    def run_once(iso_home: Path):
        env = dict(os.environ)
        env["HOME"] = str(iso_home)
        env["CFFIXED_USER_HOME"] = str(iso_home)
        t0 = time.perf_counter()
        p = subprocess.Popen(
            [str(exe), "--config", str(cfg_copy), "--dry-run"],
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            env=env,
            text=True,
        )
        ready_ms = None
        try:
            assert p.stdout is not None
            for line in p.stdout:
                if "Listening for events" in line:
                    ready_ms = (time.perf_counter() - t0) * 1000.0
                    break
        finally:
            p.terminate()
            try:
                p.wait(timeout=2)
            except subprocess.TimeoutExpired:
                p.kill()
        return ready_ms

    cold_vals = []
    for i in range(5):
        h = tmp_dir / f"home-cold-{i}"
        (h / "Library" / "Caches").mkdir(parents=True)
        (h / "Library" / "Logs" / "Finicky").mkdir(parents=True)
        ms = run_once(h)
        if ms is not None:
            cold_vals.append(ms)
    fmt_stats("app.ColdStart(cold-cache)", cold_vals)

    warm_home = tmp_dir / "home-warm"
    (warm_home / "Library" / "Caches").mkdir(parents=True)
    (warm_home / "Library" / "Logs" / "Finicky").mkdir(parents=True)
    _ = run_once(warm_home)
    warm_vals = []
    for _ in range(10):
        ms = run_once(warm_home)
        if ms is not None:
            warm_vals.append(ms)
    fmt_stats("app.ColdStart(warm-cache)", warm_vals)


def measure_apple_event_e2e(bench_app: Path, dummy_app: Path, tmp_dir: Path):
    print("\n=== 3. End-to-End AppleEvent (kAEGetURL) -> HandleURL -> Decide -> Launch ===")
    exe = bench_app / "Contents" / "MacOS" / "Finicky"
    iso_home = tmp_dir / "home-e2e"
    (iso_home / "Library" / "Caches").mkdir(parents=True)
    (iso_home / "Library" / "Logs" / "Finicky").mkdir(parents=True)

    # Persistent ObjC sender measures exact AESendMessage time (excluding sender spawn!)
    sender_m = tmp_dir / "send_url_loop.m"
    sender_bin = tmp_dir / "send_url_loop"
    sender_m.write_text(
        r"""
#import <Foundation/Foundation.h>
#import <ApplicationServices/ApplicationServices.h>
#import <Carbon/Carbon.h>
#include <stdio.h>
#include <mach/mach_time.h>

static double mach_ms(uint64_t dt) {
    static mach_timebase_info_data_t info = {0, 0};
    if (info.denom == 0) mach_timebase_info(&info);
    return (double)dt * (double)info.numer / (double)info.denom / 1e6;
}

int main(int argc, const char * argv[]) {
    char buf[4096];
    while (fgets(buf, sizeof(buf), stdin)) {
        int pid = 0;
        char url[4096] = {0};
        if (sscanf(buf, "%d %4095s", &pid, url) != 2) continue;
        @autoreleasepool {
            NSAppleEventDescriptor *target = [NSAppleEventDescriptor descriptorWithProcessIdentifier:pid];
            NSAppleEventDescriptor *event = [NSAppleEventDescriptor appleEventWithEventClass:kInternetEventClass
                                                                                     eventID:kAEGetURL
                                                                            targetDescriptor:target
                                                                                    returnID:kAutoGenerateReturnID
                                                                               transactionID:kAnyTransactionID];
            [event setParamDescriptor:[NSAppleEventDescriptor descriptorWithString:[NSString stringWithUTF8String:url]]
                           forKeyword:keyDirectObject];
            AEDesc reply = {typeNull, NULL};
            uint64_t t0 = mach_absolute_time();
            OSStatus err = AESendMessage([event aeDesc], &reply, kAEWaitReply | kAENeverInteract, kAEDefaultTimeout);
            uint64_t t1 = mach_absolute_time();
            AEDisposeDesc(&reply);
            printf("%d %.3f\n", (int)err, mach_ms(t1 - t0));
            fflush(stdout);
        }
    }
    return 0;
}
"""
    )
    subprocess.run(
        ["clang", "-O2", "-framework", "Foundation", "-framework", "ApplicationServices", str(sender_m), "-o", str(sender_bin)],
        check=True,
    )

    cfg_src = BRUNO_CONFIG.read_text()
    cfg_dummy = cfg_src.replace(
        'return { name: "Google Chrome", profile: d.profile };',
        f'return {{ name: "{dummy_app}", appType: "path" }};',
    ).replace(
        'defaultBrowser: "Google Chrome:Personal"',
        f'defaultBrowser: "{dummy_app}"',
    )
    cfg_path = tmp_dir / "e2e-finicky.js"
    cfg_path.write_text(cfg_dummy)

    # Also set up an isolated Chrome Local State + SingletonSocket inside iso_home
    # so we can measure real end-to-end AppleEvent -> Bruno .finicky.js -> Local State -> ProcessSingleton!
    chrome_dir = iso_home / "Library" / "Application Support" / "Google" / "Chrome"
    chrome_dir.mkdir(parents=True)
    shutil.copy2("/Users/bruno/Library/Application Support/Google/Chrome/Local State", chrome_dir / "Local State")
    chrome_cfg_path = tmp_dir / "e2e-chrome-finicky.js"
    chrome_cfg_path.write_text(cfg_src)

    sock_dir = Path(tempfile.mkdtemp(prefix="fk-e2e-sock-", dir="/tmp"))
    e2e_sock = sock_dir / "SingletonSocket"
    e2e_srv = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    e2e_srv.bind(str(e2e_sock))
    e2e_srv.listen(16)
    os.symlink(str(e2e_sock), chrome_dir / "SingletonSocket")
    os.symlink("112233445566", chrome_dir / "SingletonCookie")
    os.symlink("112233445566", sock_dir / "SingletonCookie")
    os.symlink(f"localhost-{os.getpid()}", chrome_dir / "SingletonLock")
    e2e_stop = threading.Event()

    def e2e_responder():
        while not e2e_stop.is_set():
            try:
                e2e_srv.settimeout(0.1)
                c, _ = e2e_srv.accept()
            except socket.timeout:
                continue
            except OSError:
                break
            while True:
                if not c.recv(4096):
                    break
            c.sendall(b"ACK")
            c.close()

    threading.Thread(target=e2e_responder, daemon=True).start()

    sender = subprocess.Popen(
        [str(sender_bin)],
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        text=True,
    )
    try:
        for mode_name, use_cfg, extra_flags in [
            ("AppleEvent->Resolve(dry-run)", cfg_path, ["--dry-run"]),
            ("AppleEvent->Chrome(SingletonSocket)", chrome_cfg_path, []),
            ("AppleEvent->open(DummyBrowser)", cfg_path, []),
        ]:
            env = dict(os.environ)
            env["HOME"] = str(iso_home)
            env["CFFIXED_USER_HOME"] = str(iso_home)
            p = subprocess.Popen(
                [str(exe), "--config", str(use_cfg), *extra_flags],
                stdout=subprocess.PIPE,
                stderr=subprocess.STDOUT,
                env=env,
                text=True,
            )
            try:
                assert p.stdout is not None
                for line in p.stdout:
                    if "Listening for events" in line:
                        break
                # Wait briefly for NSApp finishLaunching to register AppleEvent handler
                time.sleep(0.25)

                def send_one(u):
                    assert sender.stdin is not None and sender.stdout is not None
                    for attempt in range(10):
                        sender.stdin.write(f"{p.pid} {u}\n")
                        sender.stdin.flush()
                        resp = sender.stdout.readline().strip().split()
                        err = int(resp[0])
                        ae_ms = float(resp[1])
                        if err == 0:
                            return ae_ms
                        time.sleep(0.05)
                    raise RuntimeError(f"AESendMessage failed with OSStatus={err}")

                urls = [
                    "https://x.com/bradgessler/status/123",
                    "https://github.com/bborn/influencekit",
                    "https://app.offerlab.com/dashboard",
                    "https://mail.google.com/mail/u/0/#inbox",
                ]
                for u in urls[:2]:
                    _ = send_one(u)
                    for line in p.stdout:
                        if "Time taken evaluating URL" in line:
                            break

                ae_vals = []
                go_vals = []
                e2e_vals = []
                for i in range(40):
                    u = urls[i % len(urls)]
                    t0 = time.perf_counter()
                    ae_ms = send_one(u)
                    for line in p.stdout:
                        if "Time taken evaluating URL" in line:
                            t1 = time.perf_counter()
                            m = re.search(r'"duration":"([0-9.]+)ms"', line)
                            if m:
                                go_vals.append(float(m.group(1)))
                            ae_vals.append(ae_ms)
                            e2e_vals.append((t1 - t0) * 1000.0)
                            break
                fmt_stats(mode_name + " [ae-reply]", ae_vals)
                fmt_stats(mode_name + " [go-only]", go_vals)
                fmt_stats(mode_name + " [full-e2e]", e2e_vals)
            finally:
                p.terminate()
                try:
                    p.wait(timeout=2)
                except subprocess.TimeoutExpired:
                    p.kill()
    finally:
        sender.terminate()
        sender.wait(timeout=2)
        e2e_stop.set()
        e2e_srv.close()
        shutil.rmtree(sock_dir, ignore_errors=True)


def measure_handoff_mechanisms(dummy_app: Path, tmp_dir: Path):
    print("\n=== 4. Browser Handoff & AXUIElement Overhead ===")
    vals_open_n = []
    for _ in range(15):
        t0 = time.perf_counter()
        subprocess.run(["open", "-a", str(dummy_app), "-n", "--args", "--profile-directory=Profile 2", "https://example.com"], check=True)
        vals_open_n.append((time.perf_counter() - t0) * 1000.0)
    fmt_stats("handoff.open(-a Dummy -n)", vals_open_n)

    sock_path = tmp_dir / "SingletonSocket"
    srv = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    srv.bind(str(sock_path))
    srv.listen(16)
    stop = threading.Event()

    def responder():
        while not stop.is_set():
            try:
                srv.settimeout(0.1)
                c, _ = srv.accept()
            except socket.timeout:
                continue
            except OSError:
                break
            while True:
                if not c.recv(4096):
                    break
            c.sendall(b"ACK")
            c.close()

    t = threading.Thread(target=responder, daemon=True)
    t.start()
    vals_sock = []
    payload = b"START\x00/\x00Google Chrome\x00--profile-directory=Profile 2\x00https://example.com"
    for _ in range(100):
        t0 = time.perf_counter()
        c = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        c.connect(str(sock_path))
        c.sendall(payload)
        c.shutdown(socket.SHUT_WR)
        resp = c.recv(16)
        c.close()
        assert resp == b"ACK"
        vals_sock.append((time.perf_counter() - t0) * 1000.0)
    stop.set()
    srv.close()
    fmt_stats("handoff.SingletonSocket(AF_UNIX)", vals_sock)


def main():
    if not APP_SRC.exists():
        print(f"Missing built app at {APP_SRC}", file=sys.stderr)
        sys.exit(1)
    if not BRUNO_CONFIG.exists():
        print(f"Missing {BRUNO_CONFIG}", file=sys.stderr)
        sys.exit(1)

    run_go_benchmarks()

    with tempfile.TemporaryDirectory(prefix="finicky-bench-") as td:
        tmp_dir = Path(td)
        bench_app = make_isolated_app(tmp_dir)
        dummy_app = make_dummy_browser_app(tmp_dir)
        measure_cold_start(bench_app, tmp_dir)
        measure_apple_event_e2e(bench_app, dummy_app, tmp_dir)
        measure_handoff_mechanisms(dummy_app, tmp_dir)


if __name__ == "__main__":
    main()
