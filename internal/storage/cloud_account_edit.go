// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package storage

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/varveio/varve/internal/apierr"
	"github.com/varveio/varve/internal/extid"
)

// NewCloudAccount is a request to add a cloud account. A nil member is one
// the request leaves out.
type NewCloudAccount struct {
	Name              string
	Slug              *string
	Provider          CloudProvider
	ProviderAccountID *string
	Description       *string
	Tags              map[string]string
	// AWS reports that the request has the member only an AWS cloud
	// account takes; AWSProfile is its profile.
	AWS        bool
	AWSProfile *string
}

// PatchMember is one member of a JSON Merge Patch. Set false leaves the
// value as it is; Set with a nil Value removes it; otherwise Value
// replaces it.
type PatchMember[T any] struct {
	Set   bool
	Value *T
}

// CloudAccountEdit is a JSON Merge Patch of a cloud account. A nil Slug or
// Name leaves it as it is; neither can be removed.
type CloudAccountEdit struct {
	Slug              *string
	Name              *string
	ProviderAccountID PatchMember[string]
	Description       PatchMember[string]
	// ClearTags removes every tag before Tags applies.
	ClearTags bool
	// Tags sets each key to its value, or removes it at nil.
	Tags map[string]*string
	// AWS reports that the patch has the member only an AWS cloud account
	// takes; AWSProfile is its profile.
	AWS        bool
	AWSProfile PatchMember[string]
}

// AddCloudAccount adds a cloud account, or finds the one the request is
// about, in one transaction; created reports which. The request is checked
// before it is compared. A repeat changes nothing, and a member it gives
// that differs from what is recorded is CLOUD_ACCOUNT_CONFLICT. It
// contacts no provider.
func (s *Service) AddCloudAccount(ctx context.Context, request NewCloudAccount) (account CloudAccountRecord, created bool, err error) {
	request, err = checkNewCloudAccount(request)
	if err != nil {
		return CloudAccountRecord{}, false, err
	}

	now := Instant(s.now())
	id, err := extid.NewPayload(now, s.random)
	if err != nil {
		return CloudAccountRecord{}, false, fmt.Errorf("generate cloud account ID: %w", err)
	}

	account, created, err = s.repository.AddCloudAccount(ctx, func(accounts []CloudAccountRecord) (CloudAccountRecord, bool, error) {
		if found, ok := identifyCloudAccount(accounts, request); ok {
			if err := compareCloudAccount(found, request); err != nil {
				return CloudAccountRecord{}, false, err
			}
			return found, false, nil
		}

		slug, err := newCloudAccountSlug(accounts, request)
		if err != nil {
			return CloudAccountRecord{}, false, err
		}
		tags := request.Tags
		if tags == nil {
			tags = map[string]string{}
		}

		return CloudAccountRecord{
			ID:                id,
			Slug:              slug,
			Name:              request.Name,
			Provider:          request.Provider,
			ProviderAccountID: request.ProviderAccountID,
			AWSProfile:        request.AWSProfile,
			Description:       request.Description,
			Tags:              tags,
			CreatedAt:         now,
			UpdatedAt:         now,
		}, true, nil
	})

	if errors.Is(err, ErrCloudAccountConflict) {
		return CloudAccountRecord{}, false, lostCloudAccountConflict(nil, err)
	}

	return account, created, err
}

// EditCloudAccount applies a patch to the cloud account ref names in one
// transaction, whole or not at all, and returns it. A patch that changes
// nothing keeps its update time. One that is not recorded is
// ErrCloudAccountNotFound.
func (s *Service) EditCloudAccount(ctx context.Context, ref CloudAccountRef, edit CloudAccountEdit) (CloudAccountRecord, error) {
	if err := checkCloudAccountEdit(edit); err != nil {
		return CloudAccountRecord{}, err
	}

	account, err := s.repository.EditCloudAccount(ctx, ref, Instant(s.now()), func(current CloudAccountRecord, accounts []CloudAccountRecord) (CloudAccountRecord, error) {
		return applyCloudAccountEdit(current, accounts, edit)
	})
	if errors.Is(err, ErrCloudAccountConflict) {
		return CloudAccountRecord{}, cloudAccountEditConflict(err, edit)
	}

	return account, err
}

// cloudAccountEditConflict is the refusal of edit for err, a store's
// ErrCloudAccountConflict. The store does not say which member is taken, so it
// is named only when edit gives one alone.
func cloudAccountEditConflict(err error, edit CloudAccountEdit) error {
	switch {
	case edit.Slug != nil && edit.ProviderAccountID.Value == nil:
		return cloudAccountSlugInUse(*edit.Slug, nil, err)
	case edit.Slug == nil && edit.ProviderAccountID.Value != nil:
		return lostCloudAccountConflict("provider_account_id", err)
	default:
		return lostCloudAccountConflict(nil, err)
	}
}

// cloudAccountSlugInUse is SLUG_IN_USE for a slug that holder has, nil when not
// known. cause is the store's refusal, if any.
func cloudAccountSlugInUse(slug string, holder *extid.Payload, cause error) error {
	details := map[string]any{"slug": slug, "resource": "cloud_account", "id": nil}
	if holder == nil {
		return apierr.Wrap(apierr.CodeSlugInUse, fmt.Sprintf("the slug %s is another cloud account's", slug), details, cause)
	}
	id := extid.ID{Type: extid.CloudAccount, Payload: *holder}.String()
	details["id"] = id

	return apierr.Wrap(apierr.CodeSlugInUse, fmt.Sprintf("the slug %s is the cloud account %s's", slug, id), details, cause)
}

// lostCloudAccountConflict is CLOUD_ACCOUNT_CONFLICT for cause, a store's
// ErrCloudAccountConflict: another writer took the slug or the account ID after
// the check. The store does not say which cloud account has it.
func lostCloudAccountConflict(field any, cause error) error {
	return apierr.Wrap(apierr.CodeCloudAccountConflict, "another cloud account has that slug or account ID", map[string]any{
		"cloud_account_id": nil,
		"field":            field,
	}, cause)
}

// RemoveCloudAccount deletes the cloud account ref names when no Bucket
// belongs to it, and returns it as it was. It deletes the cloud account's
// row alone; one that a Bucket belongs to is CLOUD_ACCOUNT_IN_USE and
// nothing is deleted. One that is not recorded is ErrCloudAccountNotFound.
func (s *Service) RemoveCloudAccount(ctx context.Context, ref CloudAccountRef) (CloudAccountRecord, error) {
	var checked CloudAccountRecord
	removed, err := s.repository.RemoveCloudAccount(ctx, ref, func(account CloudAccountRecord) error {
		checked = account
		if account.BucketCount > 0 {
			return cloudAccountInUse(account, nil)
		}

		return nil
	})
	if errors.Is(err, ErrCloudAccountInUse) {
		return CloudAccountRecord{}, cloudAccountInUse(checked, err)
	}

	return removed, err
}

// cloudAccountInUse is CLOUD_ACCOUNT_IN_USE for account. A cause that is not
// nil is the store's refusal for a Bucket that joined after account was read:
// the count is then not known, and bucket_count null.
func cloudAccountInUse(account CloudAccountRecord, cause error) error {
	message := fmt.Sprintf("Buckets belong to the cloud account %s (%d); unlink or remove them first", account.Slug, account.BucketCount)
	details := map[string]any{
		"cloud_account_id": extid.ID{Type: extid.CloudAccount, Payload: account.ID}.String(),
		"bucket_count":     account.BucketCount,
	}
	if cause != nil {
		message = fmt.Sprintf("Buckets belong to the cloud account %s; unlink or remove them first", account.Slug)
		details["bucket_count"] = nil
	}

	return apierr.Wrap(apierr.CodeCloudAccountInUse, message, details, cause)
}

// identifyCloudAccount finds the recorded cloud account a request to add one
// is about: first by the provider's own ID, then by slug.
func identifyCloudAccount(accounts []CloudAccountRecord, request NewCloudAccount) (CloudAccountRecord, bool) {
	if request.ProviderAccountID != nil {
		index := slices.IndexFunc(accounts, func(account CloudAccountRecord) bool {
			return account.Provider == request.Provider && equalText(account.ProviderAccountID, request.ProviderAccountID)
		})
		if index >= 0 {
			return accounts[index], true
		}
	}

	if request.Slug != nil {
		index := slices.IndexFunc(accounts, func(account CloudAccountRecord) bool {
			return account.Slug == *request.Slug
		})
		if index >= 0 {
			return accounts[index], true
		}
	}

	return CloudAccountRecord{}, false
}

// compareCloudAccount refuses a repeat whose members differ from the
// recorded cloud account's, naming the first that differs. An absent
// member is not compared, and tags are compared key by key in ascending
// order of their bytes, after every other member.
func compareCloudAccount(found CloudAccountRecord, request NewCloudAccount) error {
	field := ""
	switch {
	case found.Provider != request.Provider:
		field = "provider"
	case request.Slug != nil && *request.Slug != found.Slug:
		field = "slug"
	case request.Name != found.Name:
		field = "name"
	case request.ProviderAccountID != nil && !equalText(request.ProviderAccountID, found.ProviderAccountID):
		field = "provider_account_id"
	case request.Description != nil && !equalText(request.Description, found.Description):
		field = "description"
	case request.AWSProfile != nil && !equalText(request.AWSProfile, found.AWSProfile):
		field = "aws.profile"
	default:
		for _, key := range slices.Sorted(maps.Keys(request.Tags)) {
			if recorded, ok := found.Tags[key]; !ok || recorded != request.Tags[key] {
				field = "tags." + key
				break
			}
		}
	}
	if field == "" {
		return nil
	}

	return apierr.New(apierr.CodeCloudAccountConflict, fmt.Sprintf("the cloud account %s is recorded already, and its %s is not the one given", found.Slug, field), map[string]any{
		"cloud_account_id": extid.ID{Type: extid.CloudAccount, Payload: found.ID}.String(),
		"field":            field,
	})
}

// newCloudAccountSlug is the slug a new cloud account takes: the one given,
// which no cloud account has or the request would be about it, or else its
// name when that is a valid slug no cloud account has.
func newCloudAccountSlug(accounts []CloudAccountRecord, request NewCloudAccount) (string, error) {
	if request.Slug != nil {
		return *request.Slug, nil
	}

	candidate := request.Name
	reason := cloudAccountSlugProblem(candidate)
	if reason == "" && slices.ContainsFunc(accounts, func(account CloudAccountRecord) bool { return account.Slug == candidate }) {
		reason = "in_use"
	}
	if reason == "" {
		return candidate, nil
	}

	return "", apierr.New(apierr.CodeSlugRequired, fmt.Sprintf("the name %s gives no slug for the new cloud account; give one", candidate), map[string]any{
		"resource":  "cloud_account",
		"candidate": candidate,
		"reason":    reason,
	})
}

// applyCloudAccountEdit is current after edit, refusing a patch to an
// account of a provider, or with a stored setting, this binary does not
// know, one that breaks a rule of the provider, or one that names a slug or
// provider account ID that another cloud account has.
func applyCloudAccountEdit(current CloudAccountRecord, accounts []CloudAccountRecord, edit CloudAccountEdit) (CloudAccountRecord, error) {
	if !current.Provider.Known() {
		return CloudAccountRecord{}, UnknownProvider(string(current.Provider))
	}
	if current.UnreadSettings {
		return CloudAccountRecord{}, UnreadCloudAccountSettings(current.Provider)
	}
	if edit.AWS && current.Provider != CloudProviderAWS {
		return CloudAccountRecord{}, cloudAccountMember("aws", "is only for an aws cloud account")
	}

	changed := current
	if edit.Slug != nil {
		changed.Slug = *edit.Slug
	}
	if edit.Name != nil {
		changed.Name = *edit.Name
	}
	if edit.ProviderAccountID.Set {
		changed.ProviderAccountID = edit.ProviderAccountID.Value
		if changed.ProviderAccountID != nil {
			value, err := checkProviderAccountID(current.Provider, *changed.ProviderAccountID)
			if err != nil {
				return CloudAccountRecord{}, err
			}
			changed.ProviderAccountID = &value
		}
	}
	if edit.Description.Set {
		changed.Description = edit.Description.Value
	}
	if edit.AWSProfile.Set {
		changed.AWSProfile = edit.AWSProfile.Value
	}
	changed.Tags = EditedTags(current.Tags, edit.ClearTags, edit.Tags)

	others := slices.DeleteFunc(slices.Clone(accounts), func(other CloudAccountRecord) bool {
		return other.ID == current.ID
	})
	if index := slices.IndexFunc(others, func(other CloudAccountRecord) bool { return other.Slug == changed.Slug }); index >= 0 {
		return CloudAccountRecord{}, cloudAccountSlugInUse(changed.Slug, &others[index].ID, nil)
	}
	if index := slices.IndexFunc(others, func(other CloudAccountRecord) bool {
		return changed.ProviderAccountID != nil && other.Provider == changed.Provider && equalText(other.ProviderAccountID, changed.ProviderAccountID)
	}); index >= 0 {
		return CloudAccountRecord{}, apierr.New(apierr.CodeCloudAccountConflict, fmt.Sprintf("the cloud account %s has that account ID", others[index].Slug), map[string]any{
			"cloud_account_id": extid.ID{Type: extid.CloudAccount, Payload: others[index].ID}.String(),
			"field":            "provider_account_id",
		})
	}

	return changed, nil
}

// EditedTags is tags after a tag patch, as a new map: clearAll removes every
// existing tag before patch applies, and each entry of patch sets its key
// to its value or removes it when nil.
func EditedTags(tags map[string]string, clearAll bool, patch map[string]*string) map[string]string {
	result := map[string]string{}
	if !clearAll {
		maps.Copy(result, tags)
	}
	for key, value := range patch {
		if value == nil {
			delete(result, key)
		} else {
			result[key] = *value
		}
	}

	return result
}

// checkNewCloudAccount checks a request to add a cloud account against the
// contract's rules and returns it with tag values trimmed and the provider
// account ID in its stored form.
func checkNewCloudAccount(request NewCloudAccount) (NewCloudAccount, error) {
	if !request.Provider.Known() {
		return NewCloudAccount{}, cloudAccountMember("provider", "is not aws, gcp or azure")
	}
	if err := checkCloudAccountName(request.Name); err != nil {
		return NewCloudAccount{}, err
	}
	if request.Slug != nil {
		if err := checkCloudAccountSlug(*request.Slug); err != nil {
			return NewCloudAccount{}, err
		}
	}
	if request.ProviderAccountID != nil {
		value, err := checkProviderAccountID(request.Provider, *request.ProviderAccountID)
		if err != nil {
			return NewCloudAccount{}, err
		}
		request.ProviderAccountID = &value
	}
	if err := checkCloudAccountDescription(request.Description); err != nil {
		return NewCloudAccount{}, err
	}
	if request.AWS && request.Provider != CloudProviderAWS {
		return NewCloudAccount{}, cloudAccountMember("aws", "is only for an aws cloud account")
	}
	if err := checkCloudAccountProfile(request.AWSProfile); err != nil {
		return NewCloudAccount{}, err
	}

	if request.Tags != nil {
		tags := make(map[string]string, len(request.Tags))
		for key, value := range request.Tags {
			trimmed, err := checkCloudAccountTag(key, &value)
			if err != nil {
				return NewCloudAccount{}, err
			}
			tags[key] = *trimmed
		}
		request.Tags = tags
	}

	return request, nil
}

// checkCloudAccountEdit checks the members of a patch that do not turn on
// the cloud account it applies to, and trims its tag values in place.
func checkCloudAccountEdit(edit CloudAccountEdit) error {
	if edit.Slug != nil {
		if err := checkCloudAccountSlug(*edit.Slug); err != nil {
			return err
		}
	}
	if edit.Name != nil {
		if err := checkCloudAccountName(*edit.Name); err != nil {
			return err
		}
	}
	if edit.ProviderAccountID.Value != nil && *edit.ProviderAccountID.Value == "" {
		return cloudAccountMember("provider_account_id", "is empty")
	}
	if err := checkCloudAccountDescription(edit.Description.Value); err != nil {
		return err
	}
	if err := checkCloudAccountProfile(edit.AWSProfile.Value); err != nil {
		return err
	}

	for key, value := range edit.Tags {
		trimmed, err := checkCloudAccountTag(key, value)
		if err != nil {
			return err
		}
		edit.Tags[key] = trimmed
	}

	return nil
}

// cloudAccountSlugProblem is why a slug cannot be a cloud account's:
// "invalid" for one outside the slug form or with the shape of an ID,
// "reserved" for a reserved one, and "" for none.
func cloudAccountSlugProblem(slug string) string {
	switch {
	case !ValidSlug(slug):
		return "invalid"
	case ReservedSlug(slug):
		return "reserved"
	default:
		return ""
	}
}

func checkCloudAccountSlug(slug string) error {
	switch cloudAccountSlugProblem(slug) {
	case "invalid":
		return cloudAccountMember("slug", "is not a slug: lowercase letters, digits, '.', '_' and '-', starting and ending with a letter or digit, and not the shape of an ID")
	case "reserved":
		return cloudAccountMember("slug", "is reserved")
	}

	return nil
}

func checkCloudAccountName(name string) error {
	if !utf8.ValidString(name) || name == "" || utf8.RuneCountInString(name) > 255 || strings.ContainsRune(name, '\x00') {
		return cloudAccountMember("name", "is not 1 to 255 characters")
	}

	return nil
}

func checkCloudAccountDescription(description *string) error {
	if description != nil && (*description == "" || !utf8.ValidString(*description) || strings.ContainsRune(*description, '\x00')) {
		return cloudAccountMember("description", "is empty or holds U+0000")
	}

	return nil
}

func checkCloudAccountProfile(profile *string) error {
	if profile != nil && !validAWSProfile(*profile) {
		return cloudAccountMember("aws.profile", "is not the name of an AWS profile: 1 to 128 characters, without white space or a control character")
	}

	return nil
}

// validAWSProfile reports whether value matches the contract's AWSProfile:
// 1 to 128 characters, none of them U+0000 to U+001F, U+007F or white
// space as the contract's pattern language counts it, which is Unicode
// space separators, U+FEFF, U+2028 and U+2029 beside the ASCII ones.
func validAWSProfile(value string) bool {
	if !utf8.ValidString(value) || value == "" || utf8.RuneCountInString(value) > 128 {
		return false
	}

	return !strings.ContainsFunc(value, func(character rune) bool {
		return character <= 0x1f || character == 0x7f || character == 0xfeff || character == 0x2028 || character == 0x2029 || unicode.Is(unicode.Zs, character)
	})
}

// checkProviderAccountID checks the provider's own ID for a cloud account
// against the provider's form and returns its stored form: an Azure
// subscription ID, which is case-insensitive, in lowercase.
func checkProviderAccountID(provider CloudProvider, value string) (string, error) {
	var pattern *regexp.Regexp
	var form string
	switch provider {
	case CloudProviderAWS:
		pattern, form = awsAccountIDPattern, "an AWS account ID is 12 digits"
	case CloudProviderGCP:
		pattern, form = gcpProjectIDPattern, gcpProjectIDForm
	default:
		pattern, form = azureSubscriptionIDPattern, "an Azure subscription ID is a UUID"
		value = strings.ToLower(value)
	}
	if !pattern.MatchString(value) {
		return "", cloudAccountMember("provider_account_id", "is not this provider's: "+form)
	}

	return value, nil
}

// cloudAccountKeyPattern is the contract's tag key grammar.
var cloudAccountKeyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// checkCloudAccountTag checks a tag key and, when it is not nil, its value,
// and returns the value trimmed as it is stored. A key outside the grammar
// or in Varve's namespace is INVALID_KEY.
func checkCloudAccountTag(key string, value *string) (*string, error) {
	if !cloudAccountKeyPattern.MatchString(key) || len(key) > 128 {
		return nil, apierr.New(apierr.CodeInvalidKey, fmt.Sprintf("%s is not a key: a key is at most 128 lowercase letters, digits, '.', '_' and '-', starting with a letter or digit", key), map[string]any{"key": key, "reason": "grammar"})
	}
	if strings.HasPrefix(key, reservedKeyPrefix) {
		return nil, apierr.New(apierr.CodeInvalidKey, fmt.Sprintf("tag keys beginning with %s are written by Varve itself", reservedKeyPrefix), map[string]any{"key": key, "reason": "reserved"})
	}
	if value == nil {
		return nil, nil
	}

	trimmed := strings.TrimSpace(*value)
	if trimmed == "" || !utf8.ValidString(trimmed) || strings.ContainsRune(trimmed, 0) {
		return nil, cloudAccountMember("tags."+key, "is not a tag value: free text, not empty, without U+0000")
	}

	return &trimmed, nil
}

// cloudAccountMember is INVALID_REQUEST for the one member at fault.
func cloudAccountMember(field, problem string) error {
	return apierr.New(apierr.CodeInvalidRequest, fmt.Sprintf("%s %s", field, problem), map[string]any{"field": field})
}

// equalText reports whether two optional texts are both absent or equal.
func equalText(left, right *string) bool {
	if left == nil || right == nil {
		return left == right
	}

	return *left == *right
}
