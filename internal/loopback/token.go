// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package loopback

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"
)

// TokenFileName is the token file's name in the varve home.
const TokenFileName = "serve-token"

const tokenBytes = 32

// constantTimeCompare is the comparison every presented token goes through.
var constantTimeCompare = subtle.ConstantTimeCompare

// token is the listener's one bearer secret. Its value sits behind a
// function, which fmt and encoders print as an address at most, so a value
// holding a token cannot reveal it through reflection; the token itself
// formats as a placeholder.
type token struct {
	value func() []byte
}

func newToken(value []byte) token {
	return token{value: func() []byte { return value }}
}

func (secret token) matches(candidate string) bool {
	return constantTimeCompare([]byte(candidate), secret.value()) == 1
}

// Format prints a placeholder for every verb.
func (token) Format(state fmt.State, _ rune) {
	_, _ = io.WriteString(state, "[redacted]")
}

func generateTokenLine() (string, error) {
	raw := make([]byte, tokenBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	return hex.EncodeToString(raw) + "\n", nil
}

func readTokenContent(file *os.File, path string) (token, error) {
	content, err := readTokenBytes(file, 2*tokenBytes+1)
	if err != nil {
		return token{}, err
	}
	value, ok := parseToken(content)
	if !ok {
		return token{}, fmt.Errorf("token file %s does not hold one well-formed token; delete it to make a new one", path)
	}

	return newToken(value), nil
}

// parseToken accepts exactly 64 lowercase hex digits, optionally followed by
// one newline.
func parseToken(content []byte) ([]byte, bool) {
	if len(content) == 2*tokenBytes+1 && content[2*tokenBytes] == '\n' {
		content = content[:2*tokenBytes]
	}
	if len(content) != 2*tokenBytes {
		return nil, false
	}
	for _, character := range content {
		if (character < '0' || character > '9') && (character < 'a' || character > 'f') {
			return nil, false
		}
	}

	return content, true
}

// ReadBearerTokenFile reads an HTTP endpoint's token from a bounded regular
// file without following a final symlink.
func ReadBearerTokenFile(path string) (string, error) {
	file, err := openBearerTokenFile(path)
	if err != nil {
		return "", err
	}
	defer file.Close()

	// Allow tokens issued by other HTTP servers as well as local hex tokens.
	const maxBearerFileBytes = 16 << 10
	content, err := readTokenBytes(file, maxBearerFileBytes)
	if err != nil {
		return "", err
	}
	value := strings.TrimSpace(string(content))
	if value == "" {
		return "", fmt.Errorf("token file %s is empty", path)
	}

	return value, nil
}

func readTokenBytes(file *os.File, limit int64) ([]byte, error) {
	content, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read token file: %w", err)
	}
	if int64(len(content)) > limit {
		return nil, fmt.Errorf("token file %s is too large", file.Name())
	}

	return content, nil
}
