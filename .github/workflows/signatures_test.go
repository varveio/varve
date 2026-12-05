// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Package workflows tests the release checks with local signature fixtures.
package workflows

import (
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// verifier returns the shell command from the platform job so the fixtures run
// the same archive extraction and pass/fail decisions as a tagged release.
func verifier(t *testing.T, job string) string {
	t.Helper()
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct{ Run string }
		}
	}
	data, err := os.ReadFile("release.yml")
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		t.Fatal(err)
	}
	var commands []string
	for _, step := range workflow.Jobs[job].Steps {
		if step.Run != "" {
			commands = append(commands, step.Run)
		}
	}
	if len(commands) == 0 {
		t.Fatalf("missing verification command in %s", job)
	}
	return strings.Join(commands, "\n")
}

func runFixture(t *testing.T, failure string, shell string, args ...string) {
	t.Helper()
	cmd := exec.Command(shell, args...)
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "FAILURE="+failure)
	output, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if failure == "" {
		if err != nil {
			t.Fatalf("%v\n%s", err, output)
		}
		for _, arch := range []string{"amd64", "arm64"} {
			if !strings.Contains(string(output), "inspected "+arch+"/varve") {
				t.Fatalf("missing %s signature check\n%s", arch, output)
			}
		}
	} else if !errors.As(err, &exitErr) {
		t.Fatalf("expected %s to fail verification, got %v\n%s", failure, err, output)
	}
}

// TestMacSignatures checks that both archives must pass the notarization and team checks.
func TestMacSignatures(t *testing.T) {
	const setup = `
export APPLE_TEAM_ID=ABCDEFGHIJ
echo fixture > varve
for arch in amd64 arm64; do tar -czf "varve_darwin_${arch}.tar.gz" varve; done
codesign() {
    local file=${!#}
    [[ -f $file ]] || return 1
    if [[ $1 == --verify ]]; then
        echo "inspected $file"
        if [[ $file == arm64/varve && $FAILURE == unnotarized &&
              " $* " == *" --check-notarization "* && " $* " == *" -R=notarized "* ]]; then
            return 1
        fi
    elif [[ $1 == -dv ]]; then
        local team=ABCDEFGHIJ
        if [[ $file == arm64/varve && $FAILURE == wrong-team ]]; then team=OTHERTEAM1; fi
        echo "TeamIdentifier=$team" >&2
    else
        return 1
    fi
}
if [[ $FAILURE == missing-pin ]]; then APPLE_TEAM_ID=; fi
`
	script := setup + verifier(t, "check-mac")
	for _, failure := range []string{"", "unnotarized", "wrong-team", "missing-pin"} {
		runFixture(t, failure, "bash", "-e", "-c", script)
	}
}

// TestWindowsSignatures exercises the Windows trust, signer and timestamp decisions.
func TestWindowsSignatures(t *testing.T) {
	const setup = `
$ErrorActionPreference = 'Stop'
Set-Content varve.exe fixture
foreach ($arch in 'amd64', 'arm64') { Compress-Archive varve.exe "varve_windows_${arch}.zip" }
function Get-AuthenticodeSignature($LiteralPath) {
    if (!(Test-Path -LiteralPath $LiteralPath -PathType Leaf)) { throw "missing $LiteralPath" }
    [Console]::WriteLine("inspected $LiteralPath")
    $sig = @{
        Status = 'Valid'
        SignatureType = 'Authenticode'
        SignerCertificate = @{ Subject = 'C=IL, L=Tel Aviv, O=Varve Systems Ltd, CN=Varve Systems Ltd' }
        TimeStamperCertificate = @{ Subject = 'Test timestamp' }
    }
    if ($LiteralPath -eq 'arm64/varve.exe') {
        switch ($env:FAILURE) {
            untrusted { $sig.Status = 'NotTrusted' }
            corrupt { $sig.Status = 'HashMismatch' }
            catalog { $sig.SignatureType = 'Catalog' }
            signer { $sig.SignerCertificate.Subject = 'CN=Varve Systems Ltd' }
            timestamp { $sig.TimeStamperCertificate = $null }
        }
    }
    return [pscustomobject]$sig
}
`
	script := setup + verifier(t, "check-windows")
	for _, failure := range []string{"", "untrusted", "corrupt", "catalog", "signer", "timestamp"} {
		runFixture(t, failure, "pwsh", "-NoProfile", "-NonInteractive", "-Command", script)
	}
}
