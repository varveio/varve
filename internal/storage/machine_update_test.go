// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/storage"
)

// TestMachineUpdateRefusals patches the record's own machine before it
// exists and after: each patch below is refused whole, with the code and
// details the contract names, before anything is written, so the first
// creates no machine and the second leaves it as it was. A tag value is
// stored trimmed.
func TestMachineUpdateRefusals(t *testing.T) {
	ctx := context.Background()
	description, empty, blank, withNUL := "half an edit", "", "  ", "a\x00b"
	for _, test := range []struct {
		name    string
		update  storage.MachineUpdate
		code    apierr.Code
		details map[string]any
	}{
		{"AKeyOutsideTheGrammar", storage.MachineUpdate{SetDescription: true, Description: &description, Tags: map[string]*string{"Owner": stringPointer("dana")}}, apierr.CodeInvalidKey, map[string]any{"key": "Owner", "reason": "grammar"}},
		{"AKeyOfVarves", storage.MachineUpdate{SetDescription: true, Description: &description, Tags: map[string]*string{"varve.machine_slug": stringPointer("x")}}, apierr.CodeInvalidKey, map[string]any{"key": "varve.machine_slug", "reason": "reserved"}},
		{"ABlankTagValue", storage.MachineUpdate{SetDescription: true, Description: &description, Tags: map[string]*string{"owner": &blank}}, apierr.CodeInvalidRequest, map[string]any{"field": "tags.owner"}},
		{"AnEmptyDescription", storage.MachineUpdate{SetDescription: true, Description: &empty}, apierr.CodeInvalidRequest, map[string]any{"field": "description"}},
		{"ADescriptionWithNUL", storage.MachineUpdate{SetDescription: true, Description: &withNUL}, apierr.CodeInvalidRequest, map[string]any{"field": "description"}},
		{"AReservedSlug", storage.MachineUpdate{Slug: stringPointer("file")}, apierr.CodeInvalidRequest, map[string]any{"field": "slug"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			service := machineService(t, "lab-box")
			_, err := service.UpdateRecordMachine(ctx, test.update)
			wantRefusal(t, "patch before the machine exists", err, test.code, test.details)
			if machine, err := storeOf(t, service).GetRecordMachine(ctx); err != nil || machine != nil {
				t.Fatalf("after a refused patch, the record's machine = (%+v, %v), want none", machine, err)
			}

			created, err := service.UpdateRecordMachine(ctx, storage.MachineUpdate{Tags: map[string]*string{"owner": stringPointer(" dana ")}})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(created.Tags, map[string]string{"owner": "dana"}) {
				t.Fatalf("tags = %v, want the value trimmed", created.Tags)
			}
			_, err = service.UpdateMachine(ctx, created.ID, test.update)
			wantRefusal(t, "patch of the machine", err, test.code, test.details)
			if read, err := storeOf(t, service).GetMachineByID(ctx, created.ID); err != nil || !reflect.DeepEqual(read, created) {
				t.Fatalf("after a refused patch, the machine = (%+v, %v), want %+v", read, err, created)
			}
		})
	}
}

// wantRefusal fails the test unless err is code with exactly details.
func wantRefusal(t *testing.T, what string, err error, code apierr.Code, details map[string]any) {
	t.Helper()
	var failure *apierr.Error
	if !errors.As(err, &failure) || failure.Code() != code || !reflect.DeepEqual(failure.Details(), details) {
		t.Fatalf("%s = %v, want %s with %v", what, err, code, details)
	}
}

func TestAddMachineRefusesNULDescription(t *testing.T) {
	ctx := context.Background()
	service := machineService(t, "lab-box")
	desc := "bad\x00desc"
	_, _, err := service.AddMachine(ctx, storage.NewMachine{
		Slug:        "remote-box",
		Description: &desc,
	})
	wantRefusal(t, "add machine with NUL description", err, apierr.CodeInvalidRequest, map[string]any{"field": "description"})
}
