// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package loopback

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/varveio/varve/internal/testtemp"
)

const wellFormedToken = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestEnsureTokenCreatesAPrivateFileAndReusesIt(t *testing.T) {
	home := t.TempDir()

	first, path, err := ensureToken(home)
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(home, TokenFileName) {
		t.Fatalf("path = %q", path)
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatalf("token file = (%v, %v), want a regular 0600 file", info, err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := parseToken(content); !ok || len(content) != 65 {
		t.Fatalf("token file content is not 64 hex digits and a newline: %d bytes", len(content))
	}
	entries, _ := os.ReadDir(home)
	if len(entries) != 1 {
		t.Fatalf("home holds %d entries, want only the token file", len(entries))
	}

	second, _, err := ensureToken(home)
	if err != nil {
		t.Fatal(err)
	}
	if string(second.value()) != string(first.value()) {
		t.Fatal("a second run made a new token instead of reusing the file")
	}
}

func TestEnsureTokenKeepsAnExistingFile(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, TokenFileName)
	writeToken(t, path, wellFormedToken+"\n", 0o600)
	if err := createTokenForTest(home, path); err == nil {
		t.Fatal("creating over an existing token file succeeded")
	}

	secret, _, err := ensureToken(home)
	if err != nil || string(secret.value()) != wellFormedToken {
		t.Fatalf("ensureToken = (%v, %v), want the existing token", secret, err)
	}
}

func TestEnsureTokenRefusesAnUnsafeFile(t *testing.T) {
	for name, prepare := range map[string]func(t *testing.T, path string){
		"group readable": func(t *testing.T, path string) {
			writeToken(t, path, wellFormedToken+"\n", 0o640)
		},
		"world readable": func(t *testing.T, path string) {
			writeToken(t, path, wellFormedToken+"\n", 0o604)
		},
		"symbolic link": func(t *testing.T, path string) {
			target := filepath.Join(t.TempDir(), "target")
			if runtime.GOOS == "windows" {
				target = filepath.Join(filepath.Dir(target), TokenFileName)
			}
			writeToken(t, target, wellFormedToken+"\n", 0o600)
			testtemp.Symlink(t, target, path)
		},
		"directory": func(t *testing.T, path string) {
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		},
		"empty":     func(t *testing.T, path string) { writeToken(t, path, "", 0o600) },
		"partial":   func(t *testing.T, path string) { writeToken(t, path, wellFormedToken[:20], 0o600) },
		"uppercase": func(t *testing.T, path string) { writeToken(t, path, strings.ToUpper(wellFormedToken), 0o600) },
		"two lines": func(t *testing.T, path string) { writeToken(t, path, wellFormedToken+"\n\n", 0o600) },
		"spaces":    func(t *testing.T, path string) { writeToken(t, path, " "+wellFormedToken, 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			path := filepath.Join(home, TokenFileName)
			prepare(t, path)
			before, _ := os.Lstat(path)

			if _, _, err := ensureToken(home); err == nil {
				t.Fatal("ensureToken accepted the file")
			} else if strings.Contains(err.Error(), wellFormedToken[:16]) {
				t.Fatalf("the error reveals the token: %v", err)
			}
			after, _ := os.Lstat(path)
			if before.Mode() != after.Mode() {
				t.Fatalf("mode changed from %v to %v; a refused file is never repaired", before.Mode(), after.Mode())
			}
		})
	}
}

func TestEnsureTokenRefusesAWritableHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows home ACLs are outside the token privacy check")
	}
	for _, mode := range []os.FileMode{0o770, 0o702, 0o777} {
		home := t.TempDir()
		if err := os.Chmod(home, mode); err != nil {
			t.Fatal(err)
		}
		if _, _, err := ensureToken(home); err == nil || !strings.Contains(err.Error(), "writable by group or others") {
			t.Errorf("home mode %v: ensureToken = %v, want a refusal", mode, err)
		}
		if _, err := os.Lstat(filepath.Join(home, TokenFileName)); err == nil {
			t.Errorf("home mode %v: a token file was written", mode)
		}
	}
}

func TestTokenAndListenerFormatAsAPlaceholder(t *testing.T) {
	config, err := NewConfig(context.Background(), "127.0.0.1:0", nil)
	if err != nil {
		t.Fatal(err)
	}
	bound, err := config.Bind()
	if err != nil {
		t.Fatal(err)
	}
	listener, err := bound.Listen(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer listener.listener.Close()
	content, err := os.ReadFile(listener.TokenPath())
	if err != nil {
		t.Fatal(err)
	}
	secret := strings.TrimSpace(string(content))
	hexOfSecret := fmt.Sprintf("%x", secret)

	values := map[string]any{
		"token":            listener.secret,
		"listener":         listener,
		"listener value":   *listener,
		"struct of tokens": struct{ held token }{listener.secret},
	}
	for name, value := range values {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d"} {
			text := fmt.Sprintf(verb, value)
			if strings.Contains(text, secret) || strings.Contains(text, hexOfSecret) || strings.Contains(strings.ToLower(text), hexOfSecret) {
				t.Errorf("%s %s printed the token: %s", name, verb, text)
			}
		}
	}

	var logged bytes.Buffer
	text := slog.New(slog.NewTextHandler(&logged, nil))
	jsonLog := slog.New(slog.NewJSONHandler(&logged, nil))
	for name, value := range values {
		text.Info("serve", slog.Any(name, value))
		jsonLog.Info("serve", slog.Any(name, value))
	}
	if strings.Contains(logged.String(), secret) || strings.Contains(logged.String(), hexOfSecret) {
		t.Fatalf("slog printed the token: %s", logged.String())
	}
}

func writeToken(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if runtime.GOOS == "windows" && mode == 0o600 {
		if err := createTokenForTest(filepath.Dir(path), path); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}
