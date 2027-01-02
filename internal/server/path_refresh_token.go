// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// planLifetime is how long after it began a refresh plan can complete.
// A live read has no time limit of its own; the settlement fences a read
// that took long by its own rules.
const planLifetime = 24 * time.Hour

// planClaimVersion is the form of the claim a plan token signs.
const planClaimVersion = 5

// planKey is the key of a handler's refresh plans. It is made with the
// handler and kept in memory alone, so none can be forged from what is on
// disk, unless the host gives a secret to derive it from
// (HandlerLimits.PlanSecret).
type planKey [sha256.Size]byte

func newPlanKey() planKey {
	var key planKey
	if _, err := rand.Read(key[:]); err != nil {
		panic("server: no random key for refresh plans: " + err.Error())
	}
	return key
}

// planSecretLabel names what the key derived from a host's secret is for.
const planSecretLabel = "varve refresh plan secret v1\x00"

// planKeyFromSecret is the planKey of every handler given secret.
func planKeyFromSecret(secret []byte) planKey {
	sum := hmac.New(sha256.New, secret)
	sum.Write([]byte(planSecretLabel))
	return planKey(sum.Sum(nil))
}

// planSignerLabel names what a key derived from a planKey is for.
const planSignerLabel = "varve refresh plan scope v1\x00"

// signer signs the plans of the Backend whose path-anchor key is anchor
// (newOperations). A plan of one Backend is no plan of another's, unless
// their Services were given one cursor secret.
func (key planKey) signer(anchor [32]byte) planSigner {
	sum := hmac.New(sha256.New, key[:])
	sum.Write([]byte(planSignerLabel))
	sum.Write(anchor[:])
	return planSigner(sum.Sum(nil))
}

// planSigner is the key that signs the plans of one Backend.
type planSigner [sha256.Size]byte

// planMAC is a plan token's signature, which names its plan whatever
// spelling of the token base64 decoding takes (planSigner.open).
type planMAC [sha256.Size]byte

// newPlanNonce is the planClaim.Nonce of a new plan.
func newPlanNonce() []byte {
	nonce := make([]byte, 16)
	rand.Read(nonce)
	return nonce
}

// planInventoryBase is the inventory version bound into a refresh plan token.
type planInventoryBase struct {
	InventoryID    string `json:"inventory_id"`
	ManifestSHA256 string `json:"manifest_sha256"`
}

// planClaim is what a plan token binds. Nonce is random, so that no two plans
// share a token. PathsSHA256 is the digest of the paths it serves.
type planClaim struct {
	Version       int                `json:"v"`
	Nonce         []byte             `json:"nonce"`
	StorageID     string             `json:"storage_id"`
	Path          string             `json:"path"`
	BeganAt       time.Time          `json:"began_at"`
	ExpiresAt     time.Time          `json:"expires_at"`
	PathsSHA256   string             `json:"paths_sha256"`
	Registered    bool               `json:"registered"`
	InventoryBase *planInventoryBase `json:"inventory_base,omitempty"`
}

// planTokenDigest returns the SHA-256 hex digest of a plan's canonical MAC,
// stored in a drop-off's state file to bind it to one plan without writing
// the token or MAC to disk.
func planTokenDigest(mac planMAC) string {
	sum := sha256.Sum256(mac[:])
	return hex.EncodeToString(sum[:])
}

// pathsDigest is the SHA-256 of paths, each written as its length and its
// bytes, so that no two lists share one.
func pathsDigest(paths []string) string {
	digest := sha256.New()
	var size [8]byte
	for _, path := range paths {
		binary.BigEndian.PutUint64(size[:], uint64(len(path)))
		digest.Write(size[:])
		digest.Write([]byte(path))
	}
	return hex.EncodeToString(digest.Sum(nil))
}

// sign is the plan token of claim: the claim and its MAC, each in base64url.
func (signer planSigner) sign(claim planClaim) (string, error) {
	data, err := json.Marshal(claim)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(data) + "." + base64.RawURLEncoding.EncodeToString(signer.mac(data)), nil
}

func (signer planSigner) mac(data []byte) []byte {
	sum := hmac.New(sha256.New, signer[:])
	sum.Write(data)
	return sum.Sum(nil)
}

// errNotAPlan is the refusal of a malformed plan token (INVALID_REQUEST).
var errNotAPlan = invalidMember("plan_token", "is not a valid refresh plan token")

// errPlanUnknown is returned when a well-formed plan token was not signed by
// this handler (PATH_REFRESH_CONFLICT, plan_unknown).
var errPlanUnknown = errors.New("refresh plan is unknown to this handler")

// open is the claim of token, when this signer signed it, and its signature,
// which names the plan. A malformed token returns errNotAPlan (INVALID_REQUEST);
// a well-formed token signed by another key returns errPlanUnknown.
func (signer planSigner) open(token string) (planClaim, planMAC, error) {
	encoded, signature, found := strings.Cut(token, ".")
	if !found || encoded == "" || signature == "" || strings.Contains(signature, ".") {
		return planClaim{}, planMAC{}, errNotAPlan
	}
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return planClaim{}, planMAC{}, errNotAPlan
	}
	mac, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil || len(mac) != sha256.Size {
		return planClaim{}, planMAC{}, errNotAPlan
	}
	var claim planClaim
	if err := json.Unmarshal(data, &claim); err != nil || claim.Version != planClaimVersion {
		return planClaim{}, planMAC{}, errNotAPlan
	}
	if !hmac.Equal(mac, signer.mac(data)) {
		return planClaim{}, planMAC{}, errPlanUnknown
	}
	return claim, planMAC(mac), nil
}
