package browser

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework AppKit
#import <AppKit/AppKit.h>
#include <dispatch/dispatch.h>
#include <stdlib.h>
#include <string.h>

static NSURL *resolveAppURL(const char *appNameOrBundleOrPath, const char *appType, const char *fallbackBundleID) {
    NSWorkspace *ws = [NSWorkspace sharedWorkspace];
    NSString *ident = appNameOrBundleOrPath ? [NSString stringWithUTF8String:appNameOrBundleOrPath] : @"";
    NSString *type = appType ? [NSString stringWithUTF8String:appType] : @"appName";

    if ([type isEqualToString:@"path"]) {
        NSString *expanded = [ident stringByExpandingTildeInPath];
        if ([[NSFileManager defaultManager] fileExistsAtPath:expanded]) {
            return [NSURL fileURLWithPath:expanded];
        }
        return nil;
    }

    if ([type isEqualToString:@"bundleId"]) {
        return [ws URLForApplicationWithBundleIdentifier:ident];
    }

    if (fallbackBundleID && fallbackBundleID[0] != '\0') {
        NSURL *byID = [ws URLForApplicationWithBundleIdentifier:[NSString stringWithUTF8String:fallbackBundleID]];
        if (byID) return byID;
    }

    // Standard application directories for appName lookup
    NSString *appSuffix = [ident hasSuffix:@".app"] ? ident : [ident stringByAppendingString:@".app"];
    NSArray<NSString *> *candidates = @[
        [@"/Applications" stringByAppendingPathComponent:appSuffix],
        [@"/System/Applications" stringByAppendingPathComponent:appSuffix],
        [[NSHomeDirectory() stringByAppendingPathComponent:@"Applications"] stringByAppendingPathComponent:appSuffix],
        [@"/System/Applications/Utilities" stringByAppendingPathComponent:appSuffix],
    ];
    NSFileManager *fm = [NSFileManager defaultManager];
    for (NSString *path in candidates) {
        if ([fm fileExistsAtPath:path]) {
            return [NSURL fileURLWithPath:path];
        }
    }

#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
    NSString *legacyPath = [ws fullPathForApplication:ident];
#pragma clang diagnostic pop
    if (legacyPath) {
        return [NSURL fileURLWithPath:legacyPath];
    }
    return nil;
}

static int launchWithNSWorkspace(
    const char *appIdent,
    const char *appType,
    const char *fallbackBundleID,
    const char *urlCStr,
    const char **argsCStr,
    int argsCount,
    bool openInBackground,
    bool newInstance,
    char **errOut
) {
    @autoreleasepool {
        NSURL *appURL = resolveAppURL(appIdent, appType, fallbackBundleID);
        if (!appURL) {
            return -1; // fallback to open CLI
        }

        NSWorkspaceOpenConfiguration *cfg = [NSWorkspaceOpenConfiguration configuration];
        cfg.activates = !openInBackground;
        cfg.createsNewApplicationInstance = newInstance;

        __block int resultCode = 0;
        __block NSError *launchErr = nil;
        dispatch_semaphore_t sem = dispatch_semaphore_create(0);

        if (argsCount > 0) {
            NSMutableArray<NSString *> *nsArgs = [NSMutableArray arrayWithCapacity:(NSUInteger)argsCount];
            for (int i = 0; i < argsCount; i++) {
                if (argsCStr[i]) {
                    [nsArgs addObject:[NSString stringWithUTF8String:argsCStr[i]]];
                }
            }
            cfg.arguments = nsArgs;
            [[NSWorkspace sharedWorkspace] openApplicationAtURL:appURL
                                                  configuration:cfg
                                              completionHandler:^(NSRunningApplication * _Nullable app, NSError * _Nullable error) {
                if (error) {
                    launchErr = error;
                    resultCode = 1;
                }
                dispatch_semaphore_signal(sem);
            }];
        } else {
            NSURL *targetURL = urlCStr ? [NSURL URLWithString:[NSString stringWithUTF8String:urlCStr]] : nil;
            if (!targetURL) {
                return -1;
            }
            [[NSWorkspace sharedWorkspace] openURLs:@[targetURL]
                               withApplicationAtURL:appURL
                                      configuration:cfg
                                  completionHandler:^(NSRunningApplication * _Nullable app, NSError * _Nullable error) {
                if (error) {
                    launchErr = error;
                    resultCode = 1;
                }
                dispatch_semaphore_signal(sem);
            }];
        }

        dispatch_time_t timeout = dispatch_time(DISPATCH_TIME_NOW, (int64_t)(5 * NSEC_PER_SEC));
        if (dispatch_semaphore_wait(sem, timeout) != 0) {
            if (errOut) {
                *errOut = strdup("NSWorkspace launch timed out");
            }
            return 1;
        }
        if (launchErr && errOut) {
            *errOut = strdup([[launchErr localizedDescription] UTF8String]);
        }
        return resultCode;
    }
}

static void activateRunningPID(int pid) {
    @autoreleasepool {
        NSRunningApplication *app = [NSRunningApplication runningApplicationWithProcessIdentifier:(pid_t)pid];
        if (!app || [app isActive]) return;
        if (@available(macOS 14.0, *)) {
            if (NSApp) {
                dispatch_async(dispatch_get_main_queue(), ^{
                    [NSApp yieldActivationToApplication:app];
                });
            }
        }
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
        [app activateWithOptions:NSApplicationActivateIgnoringOtherApps];
#pragma clang diagnostic pop
    }
}
*/
import "C"
import (
	"fmt"
	"slices"
	"unsafe"
)

func activatePID(pid int) {
	if pid > 0 {
		C.activateRunningPID(C.int(pid))
	}
}

func launchViaNSWorkspace(config BrowserConfig, matched *browserInfo, profileArgs []string, hasProfile bool, openInBackground bool) (handled bool, err error) {
	if slices.Contains(config.Args, "--args") {
		return false, nil
	}

	var args []string
	if hasProfile || len(config.Args) > 0 {
		args = make([]string, 0, len(profileArgs)+max(len(config.Args), 1))
		if hasProfile {
			args = append(args, profileArgs...)
		}
		if len(config.Args) > 0 {
			args = append(args, config.Args...)
		} else if config.URL != "" {
			args = append(args, config.URL)
		}
	}

	cIdent := C.CString(config.Name)
	defer C.free(unsafe.Pointer(cIdent))
	cType := C.CString(config.AppType)
	defer C.free(unsafe.Pointer(cType))
	fallbackID := ""
	if matched != nil {
		fallbackID = matched.ID
	}
	cFallbackID := C.CString(fallbackID)
	defer C.free(unsafe.Pointer(cFallbackID))

	var cURL *C.char
	if config.URL != "" {
		cURL = C.CString(config.URL)
		defer C.free(unsafe.Pointer(cURL))
	}

	var cArgsPtr **C.char
	cArgs := make([]*C.char, len(args))
	for i, a := range args {
		cArgs[i] = C.CString(a)
		defer C.free(unsafe.Pointer(cArgs[i]))
	}
	if len(cArgs) > 0 {
		cArgsPtr = (**C.char)(unsafe.Pointer(&cArgs[0]))
	}

	var cErr *C.char
	rc := C.launchWithNSWorkspace(
		cIdent,
		cType,
		cFallbackID,
		cURL,
		cArgsPtr,
		C.int(len(cArgs)),
		C.bool(openInBackground),
		C.bool(hasProfile),
		&cErr,
	)
	if cErr != nil {
		defer C.free(unsafe.Pointer(cErr))
	}
	if rc == -1 {
		return false, nil
	}
	if rc != 0 {
		msg := "NSWorkspace launch failed"
		if cErr != nil {
			msg = C.GoString(cErr)
		}
		return true, fmt.Errorf("%s", msg)
	}
	return true, nil
}
