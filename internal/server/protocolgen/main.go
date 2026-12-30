// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

// Command protocolgen writes the static answers of listProtocols or
// listReportFormats to the file it is given. Both files are kept with the
// contract, so that a change of Swath shows what it adds to Varve.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/varveio/varve/internal/server"
)

func main() {
	reportFormats := flag.Bool("report-formats", false, "write the static report format catalog instead of protocols")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: protocolgen [-report-formats] OUTPUT")
		os.Exit(2)
	}
	var value any = server.ProtocolList()
	if *reportFormats {
		value = server.StaticReportFormatPage()
	}
	if err := write(flag.Arg(0), value); err != nil {
		fmt.Fprintln(os.Stderr, "protocolgen:", err)
		os.Exit(1)
	}
}

func write(path string, value any) error {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return err
	}
	return os.WriteFile(path, out.Bytes(), 0o644)
}
