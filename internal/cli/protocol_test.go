// Copyright 2026 Varve Systems Ltd
// SPDX-License-Identifier: Apache-2.0

package cli

import "testing"

// TestProtocolList prints the protocols the server answers, those this varve
// does not know among them, as the words storage add takes: the flag of an
// option is this varve's, or for an option it does not know the one its
// protocol and name give.
func TestProtocolList(t *testing.T) {
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/protocols": {ok(`{"items":[
			{"name":"azure_blob","kind":"bucket","label":"Azure Blob Storage","scheme":"az","address":[{"name":"account","label":"Storage account"},{"name":"container","label":"Container"}],"options":[{"name":"assume_flat"}]},
			{"name":"future","kind":"bucket","label":"Future Store","scheme":"future","aliases":[{"scheme":"f1"},{"scheme":"f2"}],"address":[{"name":"vault","label":"Vault"}],"options":[{"name":"zone_name"},{"name":"tier"}]},
			{"name":"hdfs","kind":"filesystem","label":"HDFS","scheme":"hdfs","address":[{"name":"nameservice","label":"Nameservice"}],"options":[]}
		]}`)},
	})

	runAgainst(t, server, "protocol", "list").check(t, commandRun{
		stdout: "NAME        KIND        ADDRESS                 ALIASES      LABEL               OPTIONS\n" +
			"azure_blob  bucket      az://ACCOUNT/CONTAINER               Azure Blob Storage  --azure-assume-flat\n" +
			"future      bucket      future://VAULT          f1:// f2://  Future Store        --future-zone-name --future-tier\n" +
			"hdfs        filesystem  hdfs://NAMESERVICE                   HDFS                \n",
	})
	runAgainst(t, server, "protocol", "list", "-o", "tsv").check(t, commandRun{
		stdout: "name\tkind\taddress\taliases\tlabel\toptions\n" +
			"azure_blob\tbucket\taz://ACCOUNT/CONTAINER\t\tAzure Blob Storage\t--azure-assume-flat\n" +
			"future\tbucket\tfuture://VAULT\tf1:// f2://\tFuture Store\t--future-zone-name --future-tier\n" +
			"hdfs\tfilesystem\thdfs://NAMESERVICE\t\tHDFS\t\n",
	})
}

// TestAnonymousReadOfAProtocolWithoutOne refuses --anonymous for a store
// that has no public reads before any read of it.
func TestAnonymousReadOfAProtocolWithoutOne(t *testing.T) {
	server, _ := serveRoutes(t, map[string][]standInAnswer{
		"GET /api/v1/storage": {ok(`{"items":[],"next_cursor":null,"total":0}`)},
	})
	runAgainst(t, server, "ls", "--anonymous", "vercel://store_a1B2c3D4").check(t, commandRun{
		stderr: "error: --anonymous cannot be used with vercel://, which has no reads without credentials\n  see: varve ls --help\n",
		exit:   2,
	})
}
