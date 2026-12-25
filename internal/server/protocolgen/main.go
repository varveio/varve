// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Command protocolgen writes the answer of listProtocols to the file it is
// given. The file is kept with the contract, so that a change of Swath shows
// what it adds to Varve.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"

	"github.com/varveio/varve/internal/server"
)

func main() {
	if err := write(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "protocolgen:", err)
		os.Exit(1)
	}
}

func write(path string) error {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(server.ProtocolList()); err != nil {
		return err
	}
	return os.WriteFile(path, out.Bytes(), 0o644)
}
