#!/usr/bin/env python3
"""End-to-end parity & compatibility verification for the built Finicky.app
using a copy of Bruno's ~/.finicky.js and real Chrome Local State copy,
completely isolated from live /Applications/Finicky.app and live Chrome.
"""
import json
import os
import plistlib
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
BUILT_APP = ROOT / "build" / "Finicky.app"
BRUNO_CONFIG = Path("/Users/bruno/.finicky.js")
CHROME_LOCAL_STATE = Path("/Users/bruno/Library/Application Support/Google/Chrome/Local State")


def main():
    assert BUILT_APP.exists(), f"Missing {BUILT_APP}"
    assert BRUNO_CONFIG.exists(), f"Missing {BRUNO_CONFIG}"
    assert CHROME_LOCAL_STATE.exists(), f"Missing {CHROME_LOCAL_STATE}"

    with tempfile.TemporaryDirectory(prefix="fk-parity-") as td:
        tmp = Path(td)
        iso_home = tmp / "home"
        logs_dir = iso_home / "Library" / "Logs" / "Finicky"
        caches_dir = iso_home / "Library" / "Caches"
        chrome_dir = iso_home / "Library" / "Application Support" / "Google" / "Chrome"
        logs_dir.mkdir(parents=True)
        caches_dir.mkdir(parents=True)
        chrome_dir.mkdir(parents=True)

        shutil.copy2(CHROME_LOCAL_STATE, chrome_dir / "Local State")
        cfg_copy = tmp / "finicky.js"
        shutil.copy2(BRUNO_CONFIG, cfg_copy)

        # Create isolated Finicky-Verify.app bundle (never touches live se.johnste.finicky)
        verify_app = tmp / "Finicky-Verify.app"
        shutil.copytree(BUILT_APP, verify_app)
        plist_path = verify_app / "Contents" / "Info.plist"
        with open(plist_path, "rb") as f:
            pl = plistlib.load(f)
        pl["CFBundleIdentifier"] = "se.johnste.finicky.verify"
        with open(plist_path, "wb") as f:
            plistlib.dump(pl, f)
        subprocess.run(["codesign", "--force", "--deep", "--sign", "-", str(verify_app)], check=True, capture_output=True)

        # Mock Chrome SingletonSocket capturing exact wire payloads
        sock_dir = Path(tempfile.mkdtemp(prefix="fk-ps-", dir="/tmp"))
        sock_path = sock_dir / "SingletonSocket"
        srv = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        srv.bind(str(sock_path))
        srv.listen(16)
        os.symlink(str(sock_path), chrome_dir / "SingletonSocket")
        os.symlink("deadbeef1234", chrome_dir / "SingletonCookie")
        os.symlink("deadbeef1234", sock_dir / "SingletonCookie")
        os.symlink(f"localhost-{os.getpid()}", chrome_dir / "SingletonLock")

        captured_payloads = []
        stop = threading.Event()

        def accept_loop():
            while not stop.is_set():
                try:
                    srv.settimeout(0.1)
                    c, _ = srv.accept()
                except socket.timeout:
                    continue
                except OSError:
                    break
                chunks = []
                while True:
                    b = c.recv(4096)
                    if not b:
                        break
                    chunks.append(b)
                captured_payloads.append(b"".join(chunks).split(b"\x00"))
                c.sendall(b"ACK")
                c.close()

        threading.Thread(target=accept_loop, daemon=True).start()

        # Compile AppleEvent sender
        sender_m = tmp / "send.m"
        sender_bin = tmp / "send"
        sender_m.write_text(
            r"""
#import <Cocoa/Cocoa.h>
#import <ApplicationServices/ApplicationServices.h>
#import <Carbon/Carbon.h>
int main(int argc, const char * argv[]) {
    @autoreleasepool {
        [NSApplication sharedApplication];
        pid_t pid = atoi(argv[1]);
        NSString *u = [NSString stringWithUTF8String:argv[2]];
        NSAppleEventDescriptor *target = [NSAppleEventDescriptor descriptorWithProcessIdentifier:pid];
        NSAppleEventDescriptor *ev = [NSAppleEventDescriptor appleEventWithEventClass:kInternetEventClass
                                                                              eventID:kAEGetURL
                                                                     targetDescriptor:target
                                                                             returnID:kAutoGenerateReturnID
                                                                        transactionID:kAnyTransactionID];
        [ev setParamDescriptor:[NSAppleEventDescriptor descriptorWithString:u] forKeyword:keyDirectObject];
        AEDesc reply = {typeNull, NULL};
        OSStatus err = AESendMessage([ev aeDesc], &reply, kAEWaitReply | kAENeverInteract, kAEDefaultTimeout);
        AEDisposeDesc(&reply);
        return err == noErr ? 0 : 1;
    }
}
"""
        )
        # Wrap sender in a tiny LSBackgroundOnly .app bundle so NSRunningApplication resolves its opener name!
        opener_app = tmp / "VerifyOpener.app"
        opener_macos = opener_app / "Contents" / "MacOS"
        opener_macos.mkdir(parents=True)
        opener_bin = opener_macos / "VerifyOpener"
        subprocess.run(["clang", "-O2", "-framework", "Cocoa", "-framework", "ApplicationServices", str(sender_m), "-o", str(opener_bin)], check=True)
        with open(opener_app / "Contents" / "Info.plist", "wb") as f:
            plistlib.dump({
                "CFBundleExecutable": "VerifyOpener",
                "CFBundleIdentifier": "se.johnste.finicky.verifyopener",
                "CFBundleName": "VerifyOpener",
                "CFBundlePackageType": "APPL",
                "LSBackgroundOnly": True,
            }, f)
        subprocess.run(["codesign", "--force", "--deep", "--sign", "-", str(opener_app)], check=True, capture_output=True)
        sender_bin = opener_bin

        env = dict(os.environ)
        env["HOME"] = str(iso_home)
        env["CFFIXED_USER_HOME"] = str(iso_home)

        proc = subprocess.Popen(
            [str(verify_app / "Contents" / "MacOS" / "Finicky"), "--config", str(cfg_copy)],
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            env=env,
            text=True,
        )
        try:
            assert proc.stdout is not None
            for line in proc.stdout:
                if "Listening for events" in line:
                    break
            time.sleep(0.25)

            test_cases = [
                ("https://x.com/bradgessler/status/2127982519668945337", "Personal", "Profile 2", "x.com"),
                ("https://github.com/bborn/influencekit", "InfluenceKit", "Profile 3", "github.com/bborn/influencekit"),
                ("https://linear.app/influencekit", "InfluenceKit", "Profile 3", "linear.app/influencekit"),
                ("https://github.com/offerlab/offerlab", "OfferLab", "Profile 4", "github.com/offerlab"),
                ("https://app.offerlab.com/", "OfferLab", "Profile 4", "offerlab.com"),
                ("https://mail.google.com/", "Personal", "Profile 2", "default"),
            ]

            for url, want_profile, want_dir, want_rule in test_cases:
                subprocess.run([str(sender_bin), str(proc.pid), url], check=True)
                for line in proc.stdout:
                    if "Time taken evaluating URL" in line:
                        break

            # Allow file flush
            time.sleep(0.1)
            log_files = list(logs_dir.glob("Finicky_*.log"))
            assert len(log_files) == 1, f"Expected 1 log file, got {log_files}"
            log_lines = [json.loads(l) for l in log_files[0].read_text().splitlines() if l.strip()]
            route_events = []
            for entry in log_lines:
                msg = entry.get("msg", "")
                if msg.startswith("ROUTE "):
                    route_events.append(json.loads(msg[len("ROUTE "):]))

            assert len(route_events) == len(test_cases), f"Expected {len(test_cases)} ROUTE lines, got {len(route_events)}"
            assert len(captured_payloads) == len(test_cases), f"Expected {len(test_cases)} SingletonSocket payloads, got {len(captured_payloads)}"

            for i, (url, want_profile, want_dir, want_rule) in enumerate(test_cases):
                r = route_events[i]
                assert r["profile"] == want_profile, f"{url}: profile={r['profile']} != {want_profile}"
                assert r["rule"] == want_rule, f"{url}: rule={r['rule']} != {want_rule}"
                assert r.get("opener") == "VerifyOpener", f"{url}: opener={r.get('opener')!r} != 'VerifyOpener'"
                assert "t" in r and "url" in r, f"Missing ROUTE keys: {r}"

                tokens = [x.decode("utf-8") for x in captured_payloads[i]]
                assert tokens[0] == "START" and tokens[1] == "/" and tokens[2] == "Google Chrome", f"Unexpected header: {tokens}"
                assert f"--profile-directory={want_dir}" in tokens, f"Missing profile dir {want_dir} in {tokens}"
                assert url in tokens, f"Missing URL {url} in {tokens}"
                print(f"PASS parity: {url} -> profile={r['profile']} ({want_dir}), rule={r['rule']}, opener={r['opener']}")

            print(f"\nALL {len(test_cases)} END-TO-END PARITY CHECKS PASSED! Log file: {log_files[0].name}")
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=2)
            except subprocess.TimeoutExpired:
                proc.kill()
            stop.set()
            srv.close()
            shutil.rmtree(sock_dir, ignore_errors=True)


if __name__ == "__main__":
    main()
