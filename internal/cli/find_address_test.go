// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/varveio/varve/internal/apiv1"
	"github.com/varveio/varve/internal/testtemp"
)

const (
	fixtureFilesystemID = "fs_d6jc2s8fctc5g3p2m7g0"
	fixtureMachineID    = "mch_d6jc2rofctc5g3p2m7f0"
)

func filesystemFixture(mount string, slug *string) apiv1.Storage {
	return apiv1.Storage{
		ID: fixtureFilesystemID, Slug: slug, Kind: apiv1.StorageKindFilesystem,
		InventoryRetention: apiv1.InventoryRetentionTwo,
		Settings:           filesystemSettingsFixture(apiv1.FilesystemSettings{Path: mount, MachineID: fixtureMachineID}),
	}
}

func filesystemSettingsFixture(filesystem apiv1.FilesystemSettings) apiv1.StorageSettings {
	var settings apiv1.StorageSettings
	if err := settings.FromFilesystemSettings(filesystem); err != nil {
		panic(err)
	}
	return settings
}

func filesystemRoutes(work apiv1.Storage) map[string][]standInAnswer {
	machine := apiv1.Machine{ID: fixtureMachineID, Slug: "devbox"}
	return map[string][]standInAnswer{
		"GET /api/v1/record":                 {fixtureAnswer(http.StatusOK, apiv1.Record{OwnMachine: &machine})},
		"GET /api/v1/machines/" + machine.ID: {fixtureAnswer(http.StatusOK, machine)},
		"GET /api/v1/storage":                {fixtureAnswer(http.StatusOK, apiv1.StoragePage{Items: []apiv1.Storage{work}, Total: 1})},
		"GET /api/v1/storage/" + work.ID:     {fixtureAnswer(http.StatusOK, work)},
	}
}

func fixtureAnswer(status int, value any) standInAnswer {
	body, err := json.Marshal(value)
	if err != nil {
		return refusal(http.StatusInternalServerError, "INTERNAL_ERROR", "{}")
	}
	return standInAnswer{status: status, body: string(body)}
}

func fixtureRegisteredAt() apiv1.Timestamp {
	return apiv1.Timestamp{Time: time.Date(2026, 11, 24, 3, 10, 0, 0, time.UTC)}
}

func filesystemQueryRows(rows ...string) standInAnswer {
	items := make([]apiv1.PathQueryItem, 0, len(rows))
	for _, path := range rows {
		items = append(items, apiv1.PathQueryItem{
			StorageID: fixtureFilesystemID, Path: path, RegisteredAt: fixtureRegisteredAt(),
		})
	}

	return fixtureAnswer(http.StatusOK, apiv1.PathQueryResult{
		Items: items, Total: int64(len(items)), Groups: map[string]apiv1.PathGroup{},
	})
}

// unnamedWorkRoutes answer find for a Filesystem without a slug mounted at
// /work on the record's own machine, devbox, whose query answers rows.
func unnamedWorkRoutes(rows ...string) map[string][]standInAnswer {
	return unnamedRoutes("/work", rows...)
}

// unnamedRoutes are unnamedWorkRoutes with the Filesystem mounted at mount.
func unnamedRoutes(mount string, rows ...string) map[string][]standInAnswer {
	routes := filesystemRoutes(filesystemFixture(mount, nil))
	routes["POST /api/v1/paths/query"] = []standInAnswer{filesystemQueryRows(rows...)}
	return routes
}

// TestFindInAFilesystemWithoutASlugPrintsItsMachinePath: find scoped to a
// Filesystem without a slug, typed by its ID, prints each row as its
// machine's path, as it prints the rows of a scope typed so.
func TestFindInAFilesystemWithoutASlugPrintsItsMachinePath(t *testing.T) {
	disk := testtemp.NewDisk(t)
	mount := disk.Path
	address := "devbox:" + mount
	child := "devbox:" + filepath.Join(mount, "a")

	server, _ := serveRoutes(t, unnamedRoutes(mount, "", "a"))

	got := runAgainst(t, server, "find", "fs_d6jc2s8fctc5g3p2m7g0:")
	if got.exit != 0 || !strings.Contains(got.stdout, child+" ") || !strings.Contains(got.stdout, address+" ") || strings.Contains(got.stdout, "fs_") {
		t.Errorf("find = %+v, want exit 0 and the rows %s and %s, no fs_", got, address, child)
	}
}
