// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"fmt"
	"strings"

	"github.com/varveio/varve/internal/apierr"
)

// The reasons a slug tried for a resource cannot be its slug
// (SLUG_REQUIRED).
const (
	slugInvalid  = "invalid"
	slugReserved = "reserved"
	slugInUse    = "in_use"
)

// slugRefusal says why no new resource may take slug: slugInvalid outside the
// slug form, the shape of an ID included; slugReserved for a word that starts
// a URI or a single letter (ReservedSlug); "" when one may.
func slugRefusal(slug string) string {
	switch {
	case !ValidSlug(slug):
		return slugInvalid
	case ReservedSlug(slug):
		return slugReserved
	default:
		return ""
	}
}

// CheckSlug refuses, as INVALID_REQUEST naming the member slug, a slug that no
// storage, machine or cloud account may be given. The message does not repeat
// the slug, which can be any text a person typed.
func CheckSlug(slug string) error {
	switch slugRefusal(slug) {
	case slugInvalid:
		return invalidStorageMember("slug", "is not a slug: at most 222 lowercase letters, digits, '.', '_' and '-', starting and ending with a letter or digit, and not the shape of an ID")
	case slugReserved:
		if len(slug) == 1 {
			return invalidStorageMember("slug", "is reserved: a single letter before a colon reads as a Windows drive")
		}
		return invalidStorageMember("slug", "is reserved: it is the scheme of a URI")
	default:
		return nil
	}
}

// SlugRequired is SLUG_REQUIRED for a resource (machine, bucket, filesystem or
// cloud_account) that was given no slug, where candidate, the one its name
// gives, cannot be its slug for reason. An empty candidate is reported as
// null.
func SlugRequired(resource, candidate, reason string) error {
	noun := strings.ReplaceAll(resource, "_", " ")
	details := map[string]any{"resource": resource, "candidate": nil, "reason": reason}
	if candidate == "" {
		return apierr.New(apierr.CodeSlugRequired, "the "+noun+" has no slug and its name gives none; give it a slug", details)
	}

	details["candidate"] = candidate
	words := map[string]string{
		slugInvalid:  "it is not a valid slug",
		slugReserved: "it is reserved",
		slugInUse:    "it is in use",
	}[reason]
	return apierr.New(apierr.CodeSlugRequired, fmt.Sprintf("%q cannot be the slug of the %s: %s; give it a slug", candidate, noun, words), details)
}

// SlugInUse is SLUG_IN_USE for a slug that a machine, a Filesystem or a Bucket
// holds.
func SlugInUse(conflict *SlugConflictError) error {
	owner := OwnerKind(conflict.Owner.Type)
	return apierr.New(apierr.CodeSlugInUse, fmt.Sprintf("the slug %q is the %s %s", conflict.Slug, owner, conflict.Owner), map[string]any{
		"slug":     conflict.Slug,
		"resource": owner,
		"id":       conflict.Owner.String(),
	})
}
