// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

// TestMachineMountsNamesDiskToAdd checks the step machine mounts writes
// after its table: the storage add, by its top alone, of the first mount
// that says add and has no Filesystem recorded. A path with control
// characters is one $'…' word that bash reads back as the path. There is no
// step without such a mount, or under -o json and -o tsv.
func TestMachineMountsNamesDiskToAdd(t *testing.T) {
	mount := func(path, recommendation, storageID string) string {
		quoted, err := json.Marshal(path)
		if err != nil {
			t.Fatal(err)
		}
		recorded := "null"
		if storageID != "" {
			recorded = `"` + storageID + `"`
		}
		return `{"path":` + string(quoted) + `,"kind":"local","filesystem_type":"ext4","device":"/dev/sda1","recommendation":"` + recommendation + `","storage_id":` + recorded + `}`
	}
	spaced, root, hostile := "/media/Dana Lee/data", "/", "/media/Dana\tLee\x1b/data"
	spacedWord, rootWord, hostileWord := "'/media/Dana Lee/data'", "/", `varve storage add $'/media/Dana\tLee\033/data' --mount-only`
	if runtime.GOOS == "windows" {
		spaced, root, hostile = `D:\media\Dana Lee\data`, `D:\`, "D:\\media\\Dana\tLee\x1b\\data"
		spacedWord, rootWord = `"D:\media\Dana Lee\data"`, `D:\`
		hostileWord = "no command can be printed, since it holds a character that cannot be typed here; -o json has it exactly"
	}
	skipped := mount("/srv/skipped", "skip", "")
	const one = "note: 1 disk marked add is not in the record yet\n  to add a disk: "

	for _, c := range []struct {
		name   string
		mounts []string
		flags  []string
		stderr string
	}{
		{"two to add", []string{skipped, mount(spaced, "add", ""), mount(root, "add", "")}, nil, "note: 2 disks marked add are not in the record yet\n  to add a disk: varve storage add " + spacedWord + " --mount-only\n"},
		{"-o json", []string{skipped, mount(spaced, "add", ""), mount(root, "add", "")}, []string{"-o", "json"}, ""},
		{"-o tsv", []string{skipped, mount(spaced, "add", ""), mount(root, "add", "")}, []string{"-o", "tsv"}, ""},
		{"the root", []string{skipped, mount(root, "add", "")}, nil, one + "varve storage add " + rootWord + " --mount-only\n"},
		{"control characters", []string{skipped, mount(hostile, "add", "")}, nil, one + hostileWord + "\n"},
		{"one recorded already", []string{skipped, mount(root, "add", "fs_d6jc2s8fctc5g3p2m7g0")}, nil, ""},
		{"none to add", []string{skipped}, nil, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			server, _ := serveRoutes(t, map[string][]standInAnswer{
				"GET /api/v1/machines/-/mounts":               {ok(`{"machine_id":null,"mounts":[` + strings.Join(c.mounts, ",") + `]}`)},
				"GET /api/v1/storage/fs_d6jc2s8fctc5g3p2m7g0": {ok(standInWork)},
			})
			got := runAgainst(t, server, append([]string{"machine", "mounts"}, c.flags...)...)
			if got.exit != 0 || got.stdout == "" || got.stderr != c.stderr {
				t.Errorf("exit %d, stdout %q, stderr %q; want exit 0, the mounts, and stderr %q", got.exit, got.stdout, got.stderr, c.stderr)
			}
		})
	}

	// bash reads the $'…' word back as the path.
	bash, err := exec.LookPath("bash")
	if runtime.GOOS == "windows" || err != nil {
		return
	}
	word := strings.TrimSuffix(strings.TrimPrefix(hostileWord, "varve storage add "), " --mount-only")
	if out, err := exec.Command(bash, "-c", "printf %s "+word).Output(); err != nil || string(out) != hostile {
		t.Errorf("bash reads %q back as %q (%v)", word, out, err)
	}
}

// TestMachineMountsRendersTheProposal checks the wide mount table, the TSV projection, and the query sent with --all.
func TestMachineMountsRendersTheProposal(t *testing.T) {
	const id = "fs_d6jc2s8fctc5g3p2m7g0"
	const route = "GET /api/v1/machines/-/mounts"
	server, stand := serveRoutes(t, map[string][]standInAnswer{
		route: {ok(`{"machine_id":null,"mounts":[
			{"path":"/","kind":"local","filesystem_type":"ext4","device":"/dev/sda1","recommendation":"add","storage_id":"` + id + `","omitted_mount_count":1,"space":{"total_bytes":2147483648,"available_bytes":536870912}},
			{"path":"/home/me","kind":"network","filesystem_type":"nfs4","device":"server:/home","recommendation":"skip"},
			{"path":"/home/me/cache","kind":"local","filesystem_type":"ext4","device":"/dev/sda1","recommendation":"skip","covered_by":"/home/me","docker_volume":"varve_cache"}
		]}`)},
		"GET /api/v1/storage/" + id: {ok(standInWork)},
	})

	runAgainst(t, server, "machine", "mounts", "-o", "wide").check(t, commandRun{
		stdout: "PATH            KIND     TYPE     SIZE       FREE  ADD   STORAGE  DEVICE        LABEL  MARKER  COVERED-BY  NOTES\n" +
			"/               local    ext4  2.0 GiB  512.0 MiB  add   work     /dev/sda1            —                   its walk leaves 1 mount out; 2.0 GiB, 512.0 MiB available\n" +
			"/home/me        network  nfs4        —          —  skip           server:/home         —                   —\n" +
			"/home/me/cache  local    ext4        —          —  skip           /dev/sda1            —       /home/me    Docker volume varve_cache\n",
	})
	got := runAgainst(t, server, "machine", "mounts", "--all", "-o", "tsv")
	lines := strings.Split(got.stdout, "\n")
	if got.exit != 0 || got.stderr != "" || len(lines) != 5 ||
		lines[0] != "path\tkind\tfilesystem_type\tspace.total_bytes\tspace.available_bytes\trecommendation\tstorage_id\tdevice\tlabel\tmarker_recommended\tcovered_by\tnotes" ||
		lines[3] != "/home/me/cache\tlocal\text4\t\\N\t\\N\tskip\t\\N\t/dev/sda1\t\\N\t\\N\t/home/me\tDocker volume varve_cache" {
		t.Errorf("mounts TSV = %+v", got)
	}
	if queries := strings.Join(stand.queries(route), "|"); queries != "|all=true" {
		t.Errorf("mount queries = %q, want |all=true", queries)
	}
}
